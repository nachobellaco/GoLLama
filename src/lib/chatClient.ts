import { CapturedWireExchange, ChatBackendMode, ChatMessage, GenerationParams, WebSource } from '../types';

export interface StreamCallbacks {
  onDelta: (text: string) => void;
  onChunk?: (rawLine: string) => void;
}

export interface StreamResult {
  fullText: string;
  tokens: number;
  elapsedMs: number;
  ttftMs: number;
  tokensPerSec: number;
  model: string;
  sources?: WebSource[];
  exchange: CapturedWireExchange;
}

export interface WebSearchResultItem {
  title: string;
  url: string;
  snippet: string;
}

export async function searchWeb(query: string, maxResults = 5): Promise<WebSearchResultItem[]> {
  const res = await fetch('/api/web/search', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ query, maxResults }),
  });
  if (!res.ok) {
    let msg = `Error buscando en web (${res.status})`;
    try {
      const data = (await res.json()) as { error?: string };
      if (data.error) msg = data.error;
    } catch {
      // ignore
    }
    throw new Error(msg);
  }
  const data = (await res.json()) as { results?: WebSearchResultItem[] };
  return Array.isArray(data.results) ? data.results : [];
}

export async function fetchWebPage(url: string): Promise<{ url: string; title: string; text: string }> {
  const res = await fetch('/api/web/fetch', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ url }),
  });
  if (!res.ok) {
    let msg = `Error leyendo la página (${res.status})`;
    try {
      const data = (await res.json()) as { error?: string };
      if (data.error) msg = data.error;
    } catch {
      // ignore
    }
    throw new Error(msg);
  }
  return (await res.json()) as { url: string; title: string; text: string };
}

function normalizeBaseUrl(raw: string): string {
  return raw.trim().replace(/\/+$/, '');
}

export async function probeLocalLlama(baseUrl: string): Promise<{
  ok: boolean;
  models: string[];
  error?: string;
}> {
  const url = normalizeBaseUrl(baseUrl);
  if (!url) {
    return { ok: false, models: [], error: 'Introduce la URL de llama-server (ej. http://127.0.0.1:8080).' };
  }

  try {
    const healthRes = await fetch(`${url}/health`, { method: 'GET' });
    if (!healthRes.ok && healthRes.status !== 503) {
      return {
        ok: false,
        models: [],
        error: `llama-server respondió con estado ${healthRes.status} en /health.`,
      };
    }

    let models: string[] = [];
    try {
      const modelsRes = await fetch(`${url}/v1/models`, { method: 'GET' });
      if (modelsRes.ok) {
        const data = (await modelsRes.json()) as { data?: Array<{ id?: string }> };
        models = (data.data ?? []).map((m) => m.id).filter((id): id is string => Boolean(id));
      }
    } catch {
      // /v1/models may be omitted on older builds
    }

    return { ok: true, models };
  } catch {
    return {
      ok: false,
      models: [],
      error:
        'No se pudo contactar con llama-server desde el navegador. Verifica que esté activo en esa dirección, que tenga CORS permitido o ejecuta el proyecto Go descargado localmente.',
    };
  }
}

export async function streamChatCompletion(options: {
  backend: ChatBackendMode;
  llamaUrl: string;
  localModel: string;
  geminiModel: 'gemini-helium' | 'gemini-3.5-flash-lite';
  messages: ChatMessage[];
  params: GenerationParams;
  signal: AbortSignal;
  callbacks: StreamCallbacks;
}): Promise<StreamResult> {
  const { backend, llamaUrl, localModel, geminiModel, messages, params, signal, callbacks } = options;

  const isLocal = backend === 'local';
  const endpoint = isLocal
    ? `${normalizeBaseUrl(llamaUrl)}/v1/chat/completions`
    : '/api/chat';

  const requestHeaders: Record<string, string> = {
    'Content-Type': 'application/json',
  };

  const payload = isLocal
    ? {
        model: localModel || undefined,
        messages: [
          ...(params.systemPrompt.trim() ? [{ role: 'system', content: params.systemPrompt.trim() }] : []),
          ...messages.map((m) => ({ role: m.role, content: m.content })),
        ],
        stream: params.stream,
        temperature: params.temperature,
        top_p: params.topP,
        max_tokens: params.maxTokens,
        repeat_penalty: params.repeatPenalty,
      }
    : {
        model: geminiModel,
        systemPrompt: params.systemPrompt,
        messages: messages.map((m) => ({ role: m.role, content: m.content })),
        webSearch: params.enabledTools.buscar_web || params.useWebSearch,
        webTools: {
          search: params.enabledTools.buscar_web,
          url: params.enabledTools.leer_pagina,
        },
      };

  const requestBody = JSON.stringify(payload, null, 2);
  const startMs = performance.now();
  let firstTokenMs: number | null = null;
  let fullText = '';
  let serverTokens = 0;
  let serverTps = 0;
  let webSources: WebSource[] = [];
  let resolvedModel = isLocal ? localModel || 'local-gguf' : geminiModel;
  const sseChunks: string[] = [];

  const exchange: CapturedWireExchange = {
    id: `wire-${Date.now()}`,
    timestamp: Date.now(),
    backend,
    endpoint,
    method: 'POST',
    status: null,
    requestHeaders,
    requestBody,
    sseChunks,
    elapsedMs: 0,
    model: resolvedModel,
  };

  const res = await fetch(endpoint, {
    method: 'POST',
    headers: requestHeaders,
    body: requestBody,
    signal,
  });

  exchange.status = res.status;

  if (!res.ok) {
    let errMsg = `Error HTTP ${res.status}`;
    try {
      const text = await res.text();
      const parsed = JSON.parse(text) as { error?: string | { message?: string } };
      if (typeof parsed.error === 'string') errMsg = parsed.error;
      else if (parsed.error?.message) errMsg = parsed.error.message;
      else if (text) errMsg = text.slice(0, 300);
    } catch {
      // Keep default message
    }
    exchange.error = errMsg;
    exchange.elapsedMs = Math.round(performance.now() - startMs);
    throw Object.assign(new Error(errMsg), { exchange });
  }

  // Non-streaming local llama.cpp response
  if (isLocal && !params.stream) {
    const json = (await res.json()) as {
      model?: string;
      choices?: Array<{ message?: { content?: string } }>;
      usage?: { completion_tokens?: number };
      timings?: { predicted_n?: number; predicted_per_second?: number };
    };
    fullText = json.choices?.[0]?.message?.content ?? '';
    if (json.model) resolvedModel = json.model;
    const elapsedMs = Math.max(1, Math.round(performance.now() - startMs));
    const tokens = json.timings?.predicted_n ?? json.usage?.completion_tokens ?? Math.max(1, Math.round(fullText.length / 4));
    const tps = json.timings?.predicted_per_second ?? Number((tokens / (elapsedMs / 1000)).toFixed(1));
    sseChunks.push(JSON.stringify(json, null, 2));
    callbacks.onDelta(fullText);
    exchange.elapsedMs = elapsedMs;
    exchange.model = resolvedModel;
    return {
      fullText,
      tokens,
      elapsedMs,
      ttftMs: elapsedMs,
      tokensPerSec: Number(tps.toFixed(1)),
      model: resolvedModel,
      exchange,
    };
  }

  if (!res.body) {
    throw Object.assign(new Error('El servidor no devolvió un flujo legible.'), { exchange });
  }

  const reader = res.body.getReader();
  const decoder = new TextDecoder();
  let buffer = '';

  while (true) {
    const { value, done } = await reader.read();
    if (done) break;
    buffer += decoder.decode(value, { stream: true });
    const lines = buffer.split('\n');
    buffer = lines.pop() ?? '';

    for (const rawLine of lines) {
      const line = rawLine.trim();
      if (!line || !line.startsWith('data:')) continue;
      if (sseChunks.length < 80) {
        sseChunks.push(line);
      }
      callbacks.onChunk?.(line);

      const dataStr = line.slice(5).trim();
      if (dataStr === '[DONE]') continue;

      let parsed: {
        model?: string;
        error?: { message?: string } | string;
        choices?: Array<{ delta?: { content?: string } }>;
        usage?: { completion_tokens?: number };
        timings?: { predicted_n?: number; predicted_per_second?: number; ttft_ms?: number };
        web_sources?: WebSource[];
      };
      try {
        parsed = JSON.parse(dataStr);
      } catch {
        continue;
      }

      if (parsed.error) {
        const msg = typeof parsed.error === 'string' ? parsed.error : parsed.error.message || 'Error en el flujo SSE';
        exchange.error = msg;
        exchange.elapsedMs = Math.round(performance.now() - startMs);
        throw Object.assign(new Error(msg), { exchange });
      }

      if (parsed.model) resolvedModel = parsed.model;
      const delta = parsed.choices?.[0]?.delta?.content;
      if (delta) {
        if (firstTokenMs === null) {
          firstTokenMs = Math.round(performance.now() - startMs);
        }
        fullText += delta;
        callbacks.onDelta(delta);
      }

      if (parsed.timings?.predicted_n) serverTokens = parsed.timings.predicted_n;
      if (parsed.usage?.completion_tokens) serverTokens = parsed.usage.completion_tokens;
      if (parsed.timings?.predicted_per_second) serverTps = parsed.timings.predicted_per_second;
      if (Array.isArray(parsed.web_sources) && parsed.web_sources.length > 0) {
        webSources = parsed.web_sources.filter(
          (s) => s && typeof s.url === 'string' && /^https?:\/\//i.test(s.url)
        );
      }
    }
  }

  const elapsedMs = Math.max(1, Math.round(performance.now() - startMs));
  const tokens = serverTokens || Math.max(1, Math.round(fullText.length / 4));
  const tokensPerSec = serverTps ? Number(serverTps.toFixed(1)) : Number((tokens / (elapsedMs / 1000)).toFixed(1));
  exchange.elapsedMs = elapsedMs;
  exchange.model = resolvedModel;

  return {
    fullText,
    tokens,
    elapsedMs,
    ttftMs: firstTokenMs ?? elapsedMs,
    tokensPerSec,
    model: resolvedModel,
    sources: webSources.length > 0 ? webSources : undefined,
    exchange,
  };
}
