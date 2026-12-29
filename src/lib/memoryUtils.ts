import { MemoryEntry } from '../types';

function tokenize(text: string): string[] {
  return text
    .toLowerCase()
    .normalize('NFD')
    .replace(/[\u0300-\u036f]/g, '')
    .split(/[^a-z0-9]+/)
    .filter((t) => t.length >= 3);
}

export function searchMemories(entries: MemoryEntry[], query: string, limit = 5): MemoryEntry[] {
  if (entries.length === 0) return [];
  const terms = new Set(tokenize(query));
  if (terms.size === 0) {
    return [...entries].sort((a, b) => b.updatedAt - a.updatedAt).slice(0, limit);
  }

  const scored = entries
    .map((entry) => {
      const haystack = tokenize(
        `${entry.context} ${entry.error} ${entry.solution} ${entry.tags.join(' ')}`
      );
      let score = 0;
      for (const word of haystack) {
        if (terms.has(word)) score += 1;
      }
      return { entry, score };
    })
    .filter((item) => item.score > 0)
    .sort((a, b) => b.score - a.score || b.entry.hits - a.entry.hits);

  if (scored.length === 0) {
    return [...entries].sort((a, b) => b.updatedAt - a.updatedAt).slice(0, Math.min(3, limit));
  }
  return scored.slice(0, limit).map((item) => item.entry);
}

export function formatMemoriesForSystemPrompt(entries: MemoryEntry[], query: string): string {
  const relevant = searchMemories(entries, query, 8);
  if (relevant.length === 0) return '';

  const notes = relevant.filter((e) => e.context === 'nota' || e.error === e.solution);
  const errs = relevant.filter((e) => e.context !== 'nota' && e.error !== e.solution);

  let out = '';
  if (notes.length > 0) {
    out += `\n\nHechos confirmados del usuario (respóndelos SIEMPRE exactamente así, sin inventar datos distintos):\n${notes
      .map((e, idx) => `${idx + 1}. ${e.solution}`)
      .join('\n')}`;
  }
  if (errs.length > 0) {
    out += `\n\nErrores previos resueltos (evita repetir estos fallos):\n${errs
      .map(
        (e, idx) =>
          `${idx + 1}. Error: "${e.error}"${e.context ? ` (contexto: ${e.context})` : ''} -> Solución: ${e.solution}`
      )
      .join('\n')}`;
  }
  return out;
}

export function exportMemoriesJson(entries: MemoryEntry[]): string {
  // Exported in the exact schema used by gollama/data/errors_memory.json
  const formatted = entries.map((e) => ({
    id: e.id,
    contexto: e.context,
    error: e.error,
    solucion: e.solution,
    etiquetas: e.tags,
    veces: e.hits,
    created_at: new Date(e.createdAt).toISOString(),
    updated_at: new Date(e.updatedAt).toISOString(),
  }));
  return JSON.stringify(formatted, null, 2);
}

export function parseImportedMemories(raw: string): MemoryEntry[] {
  const parsed = JSON.parse(raw) as unknown;
  if (!Array.isArray(parsed)) {
    throw new Error('El archivo JSON debe contener una lista de errores.');
  }
  const now = Date.now();
  return parsed
    .filter((item): item is Record<string, unknown> => Boolean(item && typeof item === 'object'))
    .map((item, idx) => {
      const errText = String(item.error ?? '').trim();
      const solText = String(item.solucion ?? item.solution ?? '').trim();
      if (!errText || !solText) return null;
      const rawTags = item.etiquetas ?? item.tags;
      const tags = Array.isArray(rawTags)
        ? rawTags.map((t) => String(t).trim()).filter(Boolean)
        : [];
      const created = item.created_at ? Date.parse(String(item.created_at)) : now;
      const updated = item.updated_at ? Date.parse(String(item.updated_at)) : now;
      return {
        id: String(item.id || `err-${now}-${idx}`),
        context: String(item.contexto ?? item.context ?? '').trim(),
        error: errText,
        solution: solText,
        tags,
        hits: Math.max(1, Number(item.veces ?? item.hits ?? 1) || 1),
        createdAt: Number.isFinite(created) ? created : now,
        updatedAt: Number.isFinite(updated) ? updated : now,
      };
    })
    .filter((x): x is MemoryEntry => x !== null);
}
