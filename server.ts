import 'dotenv/config';
import dns from 'dns/promises';
import net from 'net';
import express from 'express';
import type { Request, Response } from 'express';
import path from 'path';
import { fileURLToPath } from 'url';
import { GoogleGenAI } from '@google/genai';

const __filename = fileURLToPath(import.meta.url);
const __dirname = path.dirname(__filename);

const PORT = Number(process.env.PORT) || 3000;
const isProduction = process.env.NODE_ENV === 'production';

const ai = new GoogleGenAI({
  apiKey: process.env.GEMINI_API_KEY,
  httpOptions: { headers: { 'User-Agent': 'aistudio-build' } },
});

const ALLOWED_MODELS = new Set(['gemini-helium', 'gemini-3.5-flash-lite']);

interface ChatMessageInput {
  role: 'user' | 'assistant' | 'system';
  content: string;
}

interface GoProjectConfigInput {
  moduleName?: string;
  mode?: string;
  serverPort?: number;
  llamaUrl?: string;
  modelPath?: string;
  contextSize?: number;
  gpuLayers?: number;
  threads?: number;
  enableStreaming?: boolean;
  enablePersistence?: boolean;
  enableCors?: boolean;
}

function getApiErrorMessage(err: unknown): { status: number; message: string } {
  const raw = err instanceof Error ? err.message : String(err);
  const lower = raw.toLowerCase();
  if (lower.includes('api_key_invalid') || lower.includes('permission_denied') || lower.includes('api key')) {
    return {
      status: 401,
      message: 'No se encontró una clave de API válida. Configúrala en el panel Settings > Secrets.',
    };
  }
  if (lower.includes('resource_exhausted') || lower.includes('429') || lower.includes('quota')) {
    return {
      status: 429,
      message: 'Se alcanzó el límite de cuota de la API. Intenta nuevamente en unos segundos o revisa tu clave en Settings > Secrets.',
    };
  }
  if (lower.includes('not_found') || lower.includes('404')) {
    return {
      status: 404,
      message: 'El modelo solicitado no está disponible.',
    };
  }
  return {
    status: 500,
    message: raw || 'Error interno al comunicarse con el servicio de IA.',
  };
}

function writeSseEvent(res: Response, payload: unknown) {
  res.write(`data: ${JSON.stringify(payload)}\n\n`);
}

function buildConversationInput(messages: ChatMessageInput[]) {
  const filtered = messages.filter(
    (m) => (m.role === 'user' || m.role === 'assistant') && typeof m.content === 'string' && m.content.trim().length > 0
  );
  if (filtered.length === 0) return '';
  if (filtered.length === 1 && filtered[0].role === 'user') {
    return filtered[0].content;
  }
  return filtered.map((m) =>
    m.role === 'user'
      ? { type: 'user_input' as const, content: [{ type: 'text' as const, text: m.content }] }
      : { type: 'model_output' as const, content: [{ type: 'text' as const, text: m.content }] }
  );
}

interface WebSource {
  title: string;
  url: string;
}

interface WebSearchResult {
  title: string;
  url: string;
  snippet: string;
}

function decodeHtmlEntities(input: string): string {
  return input
    .replace(/&amp;/g, '&')
    .replace(/&lt;/g, '<')
    .replace(/&gt;/g, '>')
    .replace(/&quot;/g, '"')
    .replace(/&#39;|&apos;/g, "'")
    .replace(/&nbsp;/g, ' ')
    .replace(/&#(\d+);/g, (_m, dec) => {
      const code = Number(dec);
      return Number.isFinite(code) ? String.fromCodePoint(code) : '';
    })
    .replace(/&#x([0-9a-f]+);/gi, (_m, hex) => {
      const code = Number.parseInt(hex, 16);
      return Number.isFinite(code) ? String.fromCodePoint(code) : '';
    });
}

function stripTags(html: string): string {
  return decodeHtmlEntities(html.replace(/<[^>]+>/g, ' ')).replace(/\s+/g, ' ').trim();
}

function stripHtmlDocument(html: string): string {
  return decodeHtmlEntities(
    html
      .replace(/<!--[\s\S]*?-->/g, ' ')
      .replace(/<script\b[^>]*>[\s\S]*?<\/script>/gi, ' ')
      .replace(/<style\b[^>]*>[\s\S]*?<\/style>/gi, ' ')
      .replace(/<noscript\b[^>]*>[\s\S]*?<\/noscript>/gi, ' ')
      .replace(/<svg\b[^>]*>[\s\S]*?<\/svg>/gi, ' ')
      .replace(/<[^>]+>/g, ' ')
  )
    .replace(/\s+/g, ' ')
    .trim();
}

function isDisallowedIpv4(ip: string): boolean {
  const parts = ip.split('.').map(Number);
  if (parts.length !== 4 || parts.some((n) => !Number.isInteger(n) || n < 0 || n > 255)) {
    return true;
  }
  const [a, b] = parts;
  if (a === 0 || a === 10 || a === 127) return true;
  if (a === 169 && b === 254) return true;
  if (a === 172 && b >= 16 && b <= 31) return true;
  if (a === 192 && b === 168) return true;
  if (a === 100 && b >= 64 && b <= 127) return true;
  if (a >= 224) return true;
  return false;
}

function isDisallowedIp(address: string): boolean {
  const lower = address.toLowerCase();
  const kind = net.isIP(lower);
  if (kind === 4) return isDisallowedIpv4(lower);
  if (kind === 6) {
    if (lower === '::' || lower === '::1') return true;
    if (lower.startsWith('fc') || lower.startsWith('fd')) return true;
    if (lower.startsWith('fe8') || lower.startsWith('fe9') || lower.startsWith('fea') || lower.startsWith('feb')) return true;
    if (lower.startsWith('ff')) return true;
    if (lower.startsWith('::ffff:')) {
      return isDisallowedIpv4(lower.slice(7));
    }
    return false;
  }
  return true;
}

async function validatePublicUrl(rawUrl: string): Promise<URL> {
  let parsed: URL;
  try {
    parsed = new URL(rawUrl);
  } catch {
    throw new Error('La URL no es válida.');
  }
  if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:') {
    throw new Error('Solo se permiten URLs con http:// o https://.');
  }
  const hostname = parsed.hostname.toLowerCase();
  if (!hostname || hostname === 'localhost' || hostname.endsWith('.local') || hostname.endsWith('.internal')) {
    throw new Error('Por seguridad no se permiten direcciones locales o internas.');
  }
  if (net.isIP(hostname)) {
    if (isDisallowedIp(hostname)) {
      throw new Error('Por seguridad no se permiten direcciones IP privadas o locales.');
    }
    return parsed;
  }
  const records = await dns.lookup(hostname, { all: true });
  if (records.length === 0) {
    throw new Error('No se pudo resolver el dominio solicitado.');
  }
  for (const rec of records) {
    if (isDisallowedIp(rec.address)) {
      throw new Error('Por seguridad no se permiten direcciones IP privadas o locales.');
    }
  }
  return parsed;
}

function unwrapDdgUrl(raw: string): string {
  const trimmed = decodeHtmlEntities(raw.trim());
  const normalized = trimmed.startsWith('//') ? `https:${trimmed}` : trimmed;
  try {
    const u = new URL(normalized);
    if (u.hostname.includes('duckduckgo.com')) {
      const uddg = u.searchParams.get('uddg');
      if (uddg) return uddg;
    }
    return u.toString();
  } catch {
    return '';
  }
}

async function readLimitedText(resp: globalThis.Response, maxBytes = 1024 * 1024): Promise<string> {
  if (!resp.body) return '';
  const reader = resp.body.getReader();
  const chunks: Uint8Array[] = [];
  let total = 0;
  while (true) {
    const { value, done } = await reader.read();
    if (done) break;
    total += value.byteLength;
    if (total > maxBytes) {
      chunks.push(value.subarray(0, value.byteLength - (total - maxBytes)));
      await reader.cancel();
      break;
    }
    chunks.push(value);
  }
  const merged = new Uint8Array(Math.min(total, maxBytes));
  let offset = 0;
  for (const chunk of chunks) {
    merged.set(chunk, offset);
    offset += chunk.byteLength;
  }
  return new TextDecoder('utf-8', { fatal: false }).decode(merged);
}

const BROWSER_USER_AGENT =
  'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36';
const ACCEPT_HTML = 'text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8';
const ACCEPT_LANG_ES = 'es-ES,es;q=0.9,en;q=0.8';

function extractHtmlAttr(attrs: string, name: string): string {
  const re = new RegExp(`\\b${name}\\s*=\\s*(?:"([^"]+)"|'([^']+)')`, 'i');
  const m = re.exec(attrs);
  return m ? m[1] || m[2] || '' : '';
}

function hasCssClass(classAttr: string, target: string): boolean {
  return classAttr.split(/\s+/).some((cls) => cls === target);
}

function isDdgChallenge(body: string): boolean {
  const lower = body.toLowerCase();
  return (
    lower.includes('anomaly-modal') ||
    lower.includes('challenge-form') ||
    lower.includes('cc=botnet') ||
    lower.includes('unfortunately, bots use duckduckgo too')
  );
}

function parseDdgHtml(body: string, linkClass: string, snippetRegex: RegExp, maxResults: number): WebSearchResult[] {
  const anchorRegex = /<a\b([^>]*)>([\s\S]*?)<\/a>/gi;
  const matched: Array<{ start: number; end: number; href: string; title: string }> = [];
  let m: RegExpExecArray | null;
  while ((m = anchorRegex.exec(body)) !== null && matched.length < maxResults * 2) {
    const attrs = m[1];
    const cls = extractHtmlAttr(attrs, 'class');
    if (!hasCssClass(cls, linkClass)) continue;
    const href = decodeHtmlEntities(extractHtmlAttr(attrs, 'href'));
    const title = stripTags(m[2]);
    if (!href || !title) continue;
    matched.push({
      start: m.index,
      end: m.index + m[0].length,
      href,
      title,
    });
  }

  const results: WebSearchResult[] = [];
  for (let i = 0; i < matched.length && results.length < maxResults; i++) {
    const item = matched[i];
    const targetUrl = unwrapDdgUrl(item.href);
    if (!targetUrl || !/^https?:\/\//i.test(targetUrl)) continue;
    const segEnd = i + 1 < matched.length ? matched[i + 1].start : body.length;
    const segment = segEnd > item.end ? body.slice(item.end, segEnd) : '';
    const snippetMatch = snippetRegex.exec(segment);
    results.push({
      title: item.title,
      url: targetUrl,
      snippet: snippetMatch ? stripTags(snippetMatch[1]) : '',
    });
  }
  return results;
}

const CURRENCY_PATTERNS: Array<{ code: string; re: RegExp }> = [
  { code: 'EUR', re: /\b(?:eur|euros?)\b/ },
  { code: 'USD', re: /\b(?:usd|dolares?(?: americanos?| estadounidenses?)?|dollars?)\b/ },
  { code: 'GBP', re: /\b(?:gbp|libras?(?: esterlinas?)?|pounds?)\b/ },
  { code: 'JPY', re: /\b(?:jpy|yenes?|yen)\b/ },
  { code: 'CHF', re: /\b(?:chf|francos?(?: suizos?)?)\b/ },
  { code: 'MXN', re: /\b(?:mxn|pesos? mexicanos?)\b/ },
  { code: 'BRL', re: /\b(?:brl|reales?(?: brasilenos?)?)\b/ },
  { code: 'CAD', re: /\b(?:cad|dolares? canadienses?)\b/ },
  { code: 'AUD', re: /\b(?:aud|dolares? australianos?)\b/ },
];

const FX_INTENT_RE =
  /\b(?:precio|valor|cotizacion|cambio|cuanto|cuantos|equivalente|equivale|vale|convertir|conversion|tasa|hoy|actual|en|a)\b/;

function foldSpanishAccents(input: string): string {
  return input
    .toLowerCase()
    .normalize('NFD')
    .replace(/[\u0300-\u036f]/g, '');
}

function detectCurrencyPair(query: string): { from: string; to: string } | null {
  const norm = foldSpanishAccents(query);
  if (!FX_INTENT_RE.test(norm)) return null;

  const found: Array<{ code: string; pos: number }> = [];
  const seen = new Set<string>();

  for (const cp of CURRENCY_PATTERNS) {
    const match = cp.re.exec(norm);
    if (!match || seen.has(cp.code)) continue;
    if (
      cp.code === 'USD' &&
      (norm.includes('dolar canadiense') ||
        norm.includes('dolares canadienses') ||
        norm.includes('dolar australiano') ||
        norm.includes('dolares australianos'))
    ) {
      const stripped = norm
        .replace(/dolares canadienses|dolar canadiense|dolares australianos|dolar australiano/g, '');
      if (!cp.re.test(stripped)) continue;
    }
    seen.add(cp.code);
    found.push({ code: cp.code, pos: match.index });
  }

  if (found.length !== 2) return null;
  found.sort((a, b) => a.pos - b.pos);
  return { from: found[0].code, to: found[1].code };
}

async function tryCurrencyLookup(query: string): Promise<WebSearchResult | null> {
  const pair = detectCurrencyPair(query);
  if (!pair) return null;
  const apiUrl = `https://api.frankfurter.app/latest?from=${encodeURIComponent(pair.from)}&to=${encodeURIComponent(pair.to)}`;
  try {
    const resp = await fetch(apiUrl, {
      headers: {
        Accept: 'application/json',
        'User-Agent': BROWSER_USER_AGENT,
      },
      signal: AbortSignal.timeout(4000),
    });
    if (!resp.ok) return null;
    const data = (await resp.json()) as { date?: string; rates?: Record<string, number> };
    const rate = data.rates?.[pair.to];
    if (typeof rate !== 'number' || !Number.isFinite(rate) || rate <= 0) return null;
    const inverse = 1 / rate;
    const dateStr = data.date || 'última disponible';
    return {
      title: `Tipo de cambio actual: 1 ${pair.from} = ${rate.toFixed(4)} ${pair.to}`,
      url: apiUrl,
      snippet: `Cotización de referencia oficial (BCE vía Frankfurter, fecha ${dateStr}): 1 ${pair.from} equivale a ${rate.toFixed(4)} ${pair.to} (1 ${pair.to} = ${inverse.toFixed(4)} ${pair.from}).`,
    };
  } catch {
    return null;
  }
}

async function searchWebDuckDuckGo(query: string, maxResults = 5): Promise<WebSearchResult[]> {
  const cleanQuery = query.trim();
  if (!cleanQuery) return [];
  const limit = Math.min(8, Math.max(1, maxResults));

  const results: WebSearchResult[] = [];
  const fx = await tryCurrencyLookup(cleanQuery);
  if (fx) results.push(fx);

  const webLimit = limit - results.length;
  if (webLimit <= 0) return results;

  const endpoints = [
    {
      url: `https://html.duckduckgo.com/html/?q=${encodeURIComponent(cleanQuery)}&kl=es-es`,
      linkClass: 'result__a',
      snippetRegex: /<(?:a|div)\b[^>]*class\s*=\s*["'][^"']*result__snippet[^"']*["'][^>]*>([\s\S]*?)<\/(?:a|div)>/i,
    },
    {
      url: `https://lite.duckduckgo.com/lite/?q=${encodeURIComponent(cleanQuery)}&kl=es-es`,
      linkClass: 'result-link',
      snippetRegex: /<td\b[^>]*class\s*=\s*["'][^"']*result-snippet[^"']*["'][^>]*>([\s\S]*?)<\/td>/i,
    },
  ];

  let lastError: Error | null = null;
  let challenged = false;

  for (const ep of endpoints) {
    try {
      const resp = await fetch(ep.url, {
        headers: {
          'User-Agent': BROWSER_USER_AGENT,
          Accept: ACCEPT_HTML,
          'Accept-Language': ACCEPT_LANG_ES,
        },
        signal: AbortSignal.timeout(12000),
      });
      if (resp.status === 202) {
        challenged = true;
        continue;
      }
      if (!resp.ok) {
        lastError = new Error(`El buscador web respondió estado ${resp.status}.`);
        continue;
      }
      const body = await readLimitedText(resp);
      if (isDdgChallenge(body)) {
        challenged = true;
        continue;
      }
      const items = parseDdgHtml(body, ep.linkClass, ep.snippetRegex, webLimit);
      if (items.length > 0) {
        return [...results, ...items];
      }
    } catch (err) {
      lastError = err instanceof Error ? err : new Error(String(err));
    }
  }

  if (results.length > 0) return results;
  if (challenged) {
    throw new Error('El buscador pidió verificación antibot (estado 202); intenta de nuevo en unos segundos o usa /web <url>.');
  }
  if (lastError) throw lastError;
  return results;
}

async function fetchPublicWebPage(rawUrl: string, maxChars = 4000): Promise<{ url: string; title: string; text: string }> {
  const withScheme = rawUrl.includes('://') ? rawUrl.trim() : `https://${rawUrl.trim()}`;
  let currentUrl = (await validatePublicUrl(withScheme)).toString();
  let resp: globalThis.Response | null = null;

  for (let hop = 0; hop <= 3; hop++) {
    resp = await fetch(currentUrl, {
      redirect: 'manual',
      headers: {
        'User-Agent': BROWSER_USER_AGENT,
        Accept: 'text/html,application/xhtml+xml,text/plain;q=0.9,*/*;q=0.5',
        'Accept-Language': ACCEPT_LANG_ES,
      },
      signal: AbortSignal.timeout(12000),
    });

    if (resp.status >= 300 && resp.status < 400) {
      const loc = resp.headers.get('location');
      if (!loc) throw new Error('Redirección sin destino válido.');
      const next = new URL(loc, currentUrl).toString();
      currentUrl = (await validatePublicUrl(next)).toString();
      continue;
    }
    break;
  }

  if (resp && (resp.status === 403 || resp.status === 503)) {
    const wikiPage = await tryMediaWikiApi(currentUrl, maxChars);
    if (wikiPage) return wikiPage;
  }

  if (!resp || !resp.ok) {
    throw new Error(`No se pudo abrir la página (estado ${resp?.status ?? 'desconocido'}).`);
  }

  const contentType = (resp.headers.get('content-type') || '').toLowerCase();
  if (contentType && !contentType.includes('text/') && !contentType.includes('json') && !contentType.includes('xml')) {
    throw new Error(`Tipo de contenido no soportado: ${contentType}`);
  }

  const raw = await readLimitedText(resp);
  if (raw.slice(0, 1024).toLowerCase().includes('just a moment')) {
    const wikiPage = await tryMediaWikiApi(currentUrl, maxChars);
    if (wikiPage) return wikiPage;
  }

  const titleMatch = /<title\b[^>]*>([\s\S]*?)<\/title>/i.exec(raw);
  const title = titleMatch ? stripTags(titleMatch[1]) : '';
  const isHtml = contentType.includes('html') || /<html|<body/i.test(raw.slice(0, 512));
  const fullText = isHtml ? stripHtmlDocument(raw) : raw.replace(/\s+/g, ' ').trim();
  const limit = Math.min(12000, Math.max(500, maxChars));
  const text = fullText.length > limit ? `${fullText.slice(0, limit)}…` : fullText;

  return { url: currentUrl, title, text };
}

function buildMediaWikiApiUrl(rawUrl: string): string | null {
  let u: URL;
  try {
    u = new URL(rawUrl);
  } catch {
    return null;
  }
  const host = u.hostname.toLowerCase();
  const isFandom = host.endsWith('.fandom.com') || host === 'fandom.com';
  const isWiki = host.endsWith('.wikipedia.org') || host.endsWith('.wiktionary.org');
  if (!isFandom && !isWiki) return null;

  const idx = u.pathname.indexOf('/wiki/');
  if (idx === -1) return null;
  const prefix = u.pathname.slice(0, idx).replace(/\/+$/, '');
  const rawPage = u.pathname.slice(idx + '/wiki/'.length);
  let pageTitle = rawPage;
  try {
    pageTitle = decodeURIComponent(rawPage);
  } catch {
    return null;
  }
  if (!pageTitle.trim()) return null;

  const apiBase = isWiki && !prefix ? '/w' : prefix;
  return `https://${u.host}${apiBase}/api.php?action=parse&page=${encodeURIComponent(pageTitle)}&prop=text&format=json&formatversion=2&redirects=1`;
}

async function tryMediaWikiApi(originalUrl: string, maxChars: number): Promise<{ url: string; title: string; text: string } | null> {
  const apiUrl = buildMediaWikiApiUrl(originalUrl);
  if (!apiUrl) return null;
  try {
    await validatePublicUrl(apiUrl);
    const resp = await fetch(apiUrl, {
      headers: {
        'User-Agent': BROWSER_USER_AGENT,
        Accept: 'application/json',
        'Accept-Language': ACCEPT_LANG_ES,
      },
      signal: AbortSignal.timeout(12000),
    });
    if (!resp.ok) return null;
    const data = (await resp.json()) as { parse?: { title?: string; text?: string } };
    const html = data.parse?.text || '';
    if (!html.trim()) return null;
    const fullText = stripHtmlDocument(html);
    if (!fullText) return null;
    const limit = Math.min(12000, Math.max(500, maxChars));
    const text = fullText.length > limit ? `${fullText.slice(0, limit)}…` : fullText;
    return {
      url: originalUrl,
      title: (data.parse?.title || '').trim(),
      text,
    };
  } catch {
    return null;
  }
}

function extractSourcesFromSteps(steps: unknown): WebSource[] {
  if (!Array.isArray(steps)) return [];
  const seen = new Set<string>();
  const sources: WebSource[] = [];
  for (const step of steps) {
    if (!step || typeof step !== 'object') continue;
    const s = step as { type?: string; content?: Array<{ type?: string; annotations?: Array<{ type?: string; url?: string; title?: string }> }> };
    if (s.type !== 'model_output' || !Array.isArray(s.content)) continue;
    for (const block of s.content) {
      if (block.type !== 'text' || !Array.isArray(block.annotations)) continue;
      for (const ann of block.annotations) {
        if (ann.type === 'url_citation' && typeof ann.url === 'string' && /^https?:\/\//i.test(ann.url)) {
          if (!seen.has(ann.url)) {
            seen.add(ann.url);
            sources.push({ url: ann.url, title: ann.title || ann.url });
          }
        }
      }
    }
  }
  return sources;
}

async function startServer() {
  const app = express();
  app.use(express.json({ limit: '2mb' }));

  app.get('/api/health', (_req: Request, res: Response) => {
    res.json({
      ok: true,
      hasApiKey: Boolean(process.env.GEMINI_API_KEY),
    });
  });

  app.post('/api/web/search', async (req: Request, res: Response) => {
    const body = req.body as { query?: string; maxResults?: number };
    const query = typeof body.query === 'string' ? body.query.trim() : '';
    if (!query) {
      res.status(400).json({ error: 'Escribe qué deseas buscar en la web.' });
      return;
    }
    try {
      const results = await searchWebDuckDuckGo(query, typeof body.maxResults === 'number' ? body.maxResults : 5);
      res.json({ query, results });
    } catch (err) {
      const message = err instanceof Error ? err.message : 'Error consultando la web.';
      res.status(502).json({ error: message });
    }
  });

  app.post('/api/web/fetch', async (req: Request, res: Response) => {
    const body = req.body as { url?: string };
    const url = typeof body.url === 'string' ? body.url.trim() : '';
    if (!url) {
      res.status(400).json({ error: 'Indica una URL válida (http:// o https://).' });
      return;
    }
    try {
      const page = await fetchPublicWebPage(url, 4000);
      res.json(page);
    } catch (err) {
      const message = err instanceof Error ? err.message : 'No se pudo leer la página.';
      res.status(400).json({ error: message });
    }
  });

  app.post('/api/chat', async (req: Request, res: Response) => {
    const body = req.body as {
      messages?: ChatMessageInput[];
      systemPrompt?: string;
      model?: string;
      fastMode?: boolean;
      webSearch?: boolean;
      webTools?: { search?: boolean; url?: boolean };
    };

    if (!process.env.GEMINI_API_KEY) {
      res.status(401).json({
        error: 'No hay GEMINI_API_KEY configurada en el servidor. Puedes usar el modo Local (llama.cpp) o configurar la clave en Settings > Secrets.',
      });
      return;
    }

    const messages = Array.isArray(body.messages) ? body.messages : [];
    const input = buildConversationInput(messages);
    if (!input || (Array.isArray(input) && input.length === 0)) {
      res.status(400).json({ error: 'Debes enviar al menos un mensaje válido.' });
      return;
    }

    const lastUserText = [...messages].reverse().find((m) => m.role === 'user')?.content ?? '';
    const hasUrl = /https?:\/\/\S+/i.test(lastUserText);
    const allowSearch = body.webTools?.search ?? Boolean(body.webSearch);
    const allowUrl = body.webTools?.url ?? Boolean(body.webSearch);
    const wantsSearch = allowSearch || /^\/buscar\s+/i.test(lastUserText.trim());
    const wantsUrl = hasUrl && (allowUrl || /^\/web\s+/i.test(lastUserText.trim()));

    const tools: Array<{ type: 'google_search' } | { type: 'url_context' }> = [];
    if (wantsSearch || wantsUrl) {
      if (wantsUrl) {
        tools.push({ type: 'url_context' });
      }
      if (wantsSearch) {
        tools.push({ type: 'google_search' });
      }
    }

    const requestedModel = typeof body.model === 'string' && ALLOWED_MODELS.has(body.model)
      ? body.model
      : body.fastMode
        ? 'gemini-3.5-flash-lite'
        : 'gemini-helium';

    const systemInstruction =
      typeof body.systemPrompt === 'string' && body.systemPrompt.trim().length > 0
        ? body.systemPrompt.trim()
        : 'Eres un asistente técnico útil especializado en Go, llama.cpp, modelos GGUF e inferencia local. Responde en español de forma clara y concisa.';

    let clientClosed = false;
    req.on('close', () => {
      clientClosed = true;
    });

    const startMs = Date.now();
    let firstTokenMs: number | null = null;
    let totalChars = 0;
    let chunkIndex = 0;
    let webSources: WebSource[] = [];
    const completionId = `chatcmpl-${Date.now()}`;

    res.setHeader('Content-Type', 'text/event-stream; charset=utf-8');
    res.setHeader('Cache-Control', 'no-cache, no-transform');
    res.setHeader('Connection', 'keep-alive');
    res.setHeader('X-Accel-Buffering', 'no');
    res.flushHeaders?.();

    try {
      const stream = await ai.interactions.create({
        model: requestedModel,
        input,
        system_instruction: systemInstruction,
        generation_config: requestedModel === 'gemini-helium' ? { thinking_level: 'low' } : undefined,
        tools: tools.length > 0 ? tools : undefined,
        stream: true,
        store: false,
      });

      for await (const event of stream) {
        if (clientClosed) break;
        if (event.event_type === 'interaction.completed' && 'interaction' in event && event.interaction) {
          const extracted = extractSourcesFromSteps((event.interaction as { steps?: unknown }).steps);
          if (extracted.length > 0) webSources = extracted;
        }
        if (event.event_type === 'step.delta' && event.delta.type === 'text' && event.delta.text) {
          if (firstTokenMs === null) {
            firstTokenMs = Date.now() - startMs;
          }
          totalChars += event.delta.text.length;
          chunkIndex += 1;

          writeSseEvent(res, {
            id: completionId,
            object: 'chat.completion.chunk',
            created: Math.floor(Date.now() / 1000),
            model: requestedModel,
            choices: [
              {
                index: 0,
                delta: { content: event.delta.text },
                finish_reason: null,
              },
            ],
          });
        }
      }

      if (!clientClosed) {
        const elapsedMs = Math.max(1, Date.now() - startMs);
        const estimatedTokens = Math.max(1, Math.round(totalChars / 4));
        const tokensPerSec = Number((estimatedTokens / (elapsedMs / 1000)).toFixed(1));

        writeSseEvent(res, {
          id: completionId,
          object: 'chat.completion.chunk',
          created: Math.floor(Date.now() / 1000),
          model: requestedModel,
          choices: [{ index: 0, delta: {}, finish_reason: 'stop' }],
          usage: {
            completion_tokens: estimatedTokens,
            prompt_tokens: Math.max(1, Math.round(JSON.stringify(messages).length / 4)),
            total_tokens: estimatedTokens + Math.max(1, Math.round(JSON.stringify(messages).length / 4)),
          },
          timings: {
            predicted_n: estimatedTokens,
            predicted_ms: elapsedMs,
            predicted_per_second: tokensPerSec,
            ttft_ms: firstTokenMs ?? elapsedMs,
            chunks: chunkIndex,
          },
          web_sources: webSources.length > 0 ? webSources : undefined,
        });
        res.write('data: [DONE]\n\n');
      }
      res.end();
    } catch (err) {
      const { status, message } = getApiErrorMessage(err);
      if (!clientClosed) {
        writeSseEvent(res, { error: { message, status } });
        res.write('data: [DONE]\n\n');
        res.end();
      }
    }
  });

  app.post('/api/code-assist', async (req: Request, res: Response) => {
    const body = req.body as {
      instruction?: string;
      currentFile?: { path: string; content: string };
      config?: GoProjectConfigInput;
    };

    if (!process.env.GEMINI_API_KEY) {
      res.status(401).json({
        error: 'No hay GEMINI_API_KEY configurada en el servidor.',
      });
      return;
    }

    const instruction = typeof body.instruction === 'string' ? body.instruction.trim() : '';
    if (!instruction) {
      res.status(400).json({ error: 'Escribe una instrucción para modificar o añadir código Go.' });
      return;
    }

    const cfg = body.config ?? {};
    const currentFilePath = body.currentFile?.path ?? 'internal/server/handlers.go';
    const currentFileContent = typeof body.currentFile?.content === 'string'
      ? body.currentFile.content.slice(0, 12000)
      : '';

    const prompt = [
      'Configuración actual del proyecto Go + llama.cpp:',
      `- Módulo Go: ${cfg.moduleName ?? 'github.com/usuario/gollama'}`,
      `- Modo: ${cfg.mode ?? 'both'}`,
      `- Puerto HTTP: ${cfg.serverPort ?? 8081}`,
      `- URL llama-server: ${cfg.llamaUrl ?? 'http://127.0.0.1:8080'}`,
      `- Ruta modelo GGUF: ${cfg.modelPath ?? './models/qwen2.5-7b-instruct-q4_k_m.gguf'}`,
      `- Contexto (-c): ${cfg.contextSize ?? 4096}`,
      `- Capas GPU (-ngl): ${cfg.gpuLayers ?? 35}`,
      `- Hilos CPU (-t): ${cfg.threads ?? 8}`,
      `- Streaming SSE: ${cfg.enableStreaming !== false ? 'sí' : 'no'}`,
      `- Persistencia JSON: ${cfg.enablePersistence !== false ? 'sí' : 'no'}`,
      `- CORS: ${cfg.enableCors !== false ? 'sí' : 'no'}`,
      '',
      `Archivo activo: ${currentFilePath}`,
      '```go',
      currentFileContent,
      '```',
      '',
      `Solicitud del usuario: ${instruction}`,
    ].join('\n');

    try {
      const interaction = await ai.interactions.create({
        model: 'gemini-helium',
        input: prompt,
        system_instruction:
          'Eres un ingeniero senior de Go especializado en integración con llama.cpp (llama-server API compatible con OpenAI). Genera código Go idiomático, compilable y limpio, usando solo la biblioteca estándar siempre que sea posible. Devuelve únicamente el objeto JSON solicitado.',
        store: false,
        response_format: {
          type: 'text',
          mime_type: 'application/json',
          schema: {
            type: 'object',
            properties: {
              filename: {
                type: 'string',
                description: 'Ruta relativa del archivo Go a crear o actualizar (ej: internal/middleware/auth.go o el archivo activo).',
              },
              summary: {
                type: 'string',
                description: 'Resumen breve en español (1 frase) de lo que implementa el cambio.',
              },
              explanation: {
                type: 'string',
                description: 'Explicación técnica concisa en español sobre cómo integrar o usar este archivo.',
              },
              code: {
                type: 'string',
                description: 'Contenido completo del archivo listo para compilar con Go.',
              },
            },
            required: ['filename', 'summary', 'explanation', 'code'],
          },
        },
      });

      const rawJson = interaction.output_text?.trim();
      if (!rawJson) {
        res.status(502).json({ error: 'La respuesta del modelo llegó vacía.' });
        return;
      }

      const parsed = JSON.parse(rawJson) as {
        filename: string;
        summary: string;
        explanation: string;
        code: string;
      };

      res.json(parsed);
    } catch (err) {
      const { status, message } = getApiErrorMessage(err);
      res.status(status).json({ error: message });
    }
  });

  app.post('/api/memory/suggest', async (req: Request, res: Response) => {
    const body = req.body as {
      userMessage?: string;
      assistantMessage?: string;
      existingErrors?: string[];
    };

    if (!process.env.GEMINI_API_KEY) {
      res.json({ shouldSave: false });
      return;
    }

    const userMessage = typeof body.userMessage === 'string' ? body.userMessage.trim() : '';
    const assistantMessage = typeof body.assistantMessage === 'string' ? body.assistantMessage.trim() : '';
    if (!userMessage || !assistantMessage) {
      res.json({ shouldSave: false });
      return;
    }

    const existing = Array.isArray(body.existingErrors)
      ? body.existingErrors.slice(0, 20).map((e) => `- ${String(e).slice(0, 140)}`).join('\n')
      : '';

    const prompt = [
      'Analiza este intercambio de chat técnico y decide si contiene un ERROR concreto con su SOLUCIÓN que valga la pena guardar en memoria para no repetirlo en el futuro.',
      'Solo marca shouldSave=true si hay un error/fallo real (de compilación, ejecución, red, configuración, comando o lógica) y una solución clara.',
      'No propongas duplicados si ya existen en la memoria actual.',
      existing ? `\nErrores ya guardados:\n${existing}` : '',
      `\nMensaje del usuario:\n${userMessage.slice(0, 1500)}`,
      `\nRespuesta del asistente:\n${assistantMessage.slice(0, 2500)}`,
    ].join('\n');

    try {
      const interaction = await ai.interactions.create({
        model: 'gemini-helium',
        input: prompt,
        system_instruction:
          'Eres un extractor estricto de lecciones de errores técnicos en español. Nunca inventes errores en preguntas generales. Devuelve solo el JSON pedido.',
        generation_config: { thinking_level: 'low' },
        store: false,
        response_format: {
          type: 'text',
          mime_type: 'application/json',
          schema: {
            type: 'object',
            properties: {
              shouldSave: { type: 'boolean' },
              context: { type: 'string' },
              error: { type: 'string' },
              solution: { type: 'string' },
              tags: {
                type: 'array',
                items: { type: 'string' },
              },
            },
            required: ['shouldSave', 'context', 'error', 'solution', 'tags'],
          },
        },
      });

      const raw = interaction.output_text?.trim();
      if (!raw) {
        res.json({ shouldSave: false });
        return;
      }
      const parsed = JSON.parse(raw) as {
        shouldSave: boolean;
        context: string;
        error: string;
        solution: string;
        tags: string[];
      };

      if (!parsed.shouldSave || !parsed.error.trim() || !parsed.solution.trim()) {
        res.json({ shouldSave: false });
        return;
      }

      res.json({
        shouldSave: true,
        entry: {
          context: parsed.context.trim(),
          error: parsed.error.trim(),
          solution: parsed.solution.trim(),
          tags: Array.isArray(parsed.tags)
            ? parsed.tags.map((t) => String(t).trim()).filter(Boolean).slice(0, 5)
            : [],
        },
      });
    } catch {
      res.json({ shouldSave: false });
    }
  });

  if (isProduction) {
    const distPath = path.resolve(__dirname, 'dist');
    app.use(express.static(distPath));
    app.get('*', (_req: Request, res: Response) => {
      res.sendFile(path.join(distPath, 'index.html'));
    });
  } else {
    const { createServer: createViteServer } = await import('vite');
    const vite = await createViteServer({
      server: {
        middlewareMode: true,
        hmr: false,
        ws: false,
      },
      appType: 'spa',
    });

    // Vite 8 injects /@vite/client and unconditionally runs transport.connect()
    // even with hmr: false / ws: false, causing an unhandled WebSocket rejection
    // behind reverse proxies. Keep all client exports intact while skipping WS connect.
    app.get('/@vite/client', async (_req: Request, res: Response, next) => {
      try {
        const result = await vite.transformRequest('/@vite/client');
        if (!result?.code) {
          next();
          return;
        }
        const patched = result.code.replace(
          'transport.connect(createHMRHandler(handleMessage));',
          '/* HMR WebSocket disabled */'
        );
        res.setHeader('Content-Type', 'application/javascript; charset=utf-8');
        res.setHeader('Cache-Control', 'no-cache');
        res.send(patched);
      } catch {
        next();
      }
    });

    app.use(vite.middlewares);
  }

  app.listen(PORT, '0.0.0.0', () => {
    console.log(`GoLlama server listening on http://localhost:${PORT}`);
  });
}

startServer().catch((err) => {
  console.error('Failed to start server:', err);
  process.exit(1);
});
