import React, { useRef, useState } from 'react';
import {
  Check,
  Download,
  Plus,
  Search,
  Trash2,
  Upload,
} from 'lucide-react';
import { MemoryEntry } from '../types';
import { exportMemoriesJson, parseImportedMemories } from '../lib/memoryUtils';

interface MemoryViewProps {
  entries: MemoryEntry[];
  useMemory: boolean;
  onToggleUseMemory: (next: boolean) => void;
  onAddEntry: (entry: { context: string; error: string; solution: string; tags: string[] }) => void;
  onDeleteEntry: (id: string) => void;
  onImportEntries: (entries: MemoryEntry[]) => void;
}

export const MemoryView: React.FC<MemoryViewProps> = ({
  entries,
  useMemory,
  onToggleUseMemory,
  onAddEntry,
  onDeleteEntry,
  onImportEntries,
}) => {
  const [query, setQuery] = useState('');
  const [showAdd, setShowAdd] = useState(false);
  const [context, setContext] = useState('');
  const [errorText, setErrorText] = useState('');
  const [solution, setSolution] = useState('');
  const [tagsText, setTagsText] = useState('');
  const [confirmPending, setConfirmPending] = useState(false);
  const [notice, setNotice] = useState<string | null>(null);
  const [importError, setImportError] = useState<string | null>(null);
  const fileInputRef = useRef<HTMLInputElement | null>(null);

  const normalizedQuery = query.trim().toLowerCase();
  const filtered = normalizedQuery
    ? entries.filter((e) =>
        `${e.context} ${e.error} ${e.solution} ${e.tags.join(' ')}`
          .toLowerCase()
          .includes(normalizedQuery)
      )
    : entries;

  const showTempNotice = (msg: string) => {
    setNotice(msg);
    setTimeout(() => setNotice(null), 2200);
  };

  const handleRequestConfirm = (e: React.FormEvent) => {
    e.preventDefault();
    if (!errorText.trim() || !solution.trim()) return;
    setConfirmPending(true);
  };

  const handleConfirmSave = () => {
    const tags = tagsText
      .split(',')
      .map((t) => t.trim())
      .filter(Boolean);
    onAddEntry({
      context: context.trim(),
      error: errorText.trim(),
      solution: solution.trim(),
      tags,
    });
    setContext('');
    setErrorText('');
    setSolution('');
    setTagsText('');
    setConfirmPending(false);
    setShowAdd(false);
    showTempNotice('Error guardado en memoria.');
  };

  const handleExport = () => {
    const json = exportMemoriesJson(entries);
    const blob = new Blob([json], { type: 'application/json;charset=utf-8' });
    const url = URL.createObjectURL(blob);
    const a = document.createElement('a');
    a.href = url;
    a.download = 'errors_memory.json';
    document.body.appendChild(a);
    a.click();
    document.body.removeChild(a);
    setTimeout(() => URL.revokeObjectURL(url), 1000);
    showTempNotice('Exportado como errors_memory.json.');
  };

  const handleFileChange = async (e: React.ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0];
    if (!file) return;
    setImportError(null);
    try {
      const text = await file.text();
      const parsed = parseImportedMemories(text);
      if (parsed.length === 0) {
        setImportError('No se encontraron registros válidos en ese JSON.');
        return;
      }
      onImportEntries(parsed);
      showTempNotice(`Se importaron ${parsed.length} reglas.`);
    } catch (err) {
      setImportError(err instanceof Error ? err.message : 'JSON inválido.');
    } finally {
      e.target.value = '';
    }
  };

  return (
    <div className="flex-1 overflow-y-auto px-4 sm:px-8 py-6">
      <div className="max-w-4xl mx-auto space-y-6">
        {/* Header */}
        <header className="flex flex-wrap items-start justify-between gap-4">
          <div className="max-w-xl">
            <h2 className="text-xl font-semibold tracking-tight text-slate-900 dark:text-white">
              Memoria de errores
            </h2>
            <p className="mt-1 text-sm text-slate-600 dark:text-[#8B949E]">
              Registra fallos resueltos para que el asistente no los repita. Nada se guarda sin tu confirmación explícita. Compatible con{' '}
              <code className="font-mono text-slate-900 dark:text-[#E6EDF3]">gollama/data/errors_memory.json</code>.
            </p>
          </div>

          <div className="flex items-center gap-2 shrink-0">
            <input
              ref={fileInputRef}
              type="file"
              accept="application/json"
              onChange={handleFileChange}
              className="hidden"
            />
            <button
              type="button"
              onClick={() => fileInputRef.current?.click()}
              className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-md border border-slate-200 dark:border-[#30363D] text-xs font-medium text-slate-700 dark:text-[#C9D1D9] hover:bg-slate-100 dark:hover:bg-[#161B22] whitespace-nowrap cursor-pointer"
            >
              <Upload className="w-3.5 h-3.5" />
              <span>Importar</span>
            </button>
            <button
              type="button"
              onClick={handleExport}
              disabled={entries.length === 0}
              className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-md border border-slate-200 dark:border-[#30363D] text-xs font-medium text-slate-700 dark:text-[#C9D1D9] hover:bg-slate-100 dark:hover:bg-[#161B22] disabled:opacity-40 whitespace-nowrap cursor-pointer"
            >
              <Download className="w-3.5 h-3.5" />
              <span>Exportar JSON</span>
            </button>
            <button
              type="button"
              onClick={() => {
                setShowAdd((v) => !v);
                setConfirmPending(false);
              }}
              className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-md bg-[#00ADD8] text-[#041820] text-xs font-semibold hover:bg-[#0099BF] whitespace-nowrap cursor-pointer"
            >
              <Plus className="w-3.5 h-3.5" />
              <span>Añadir regla</span>
            </button>
          </div>
        </header>

        {/* Controls row */}
        <div className="flex flex-wrap items-center justify-between gap-3 py-3 border-y border-slate-200 dark:border-[#21262D]">
          <div className="relative flex-1 min-w-[200px] max-w-sm">
            <Search className="w-4 h-4 text-slate-400 absolute left-3 top-1/2 -translate-y-1/2 pointer-events-none" />
            <input
              type="search"
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              placeholder="Buscar error, solución o etiqueta..."
              className="w-full pl-9 pr-3 py-1.5 rounded-md border border-slate-200 dark:border-[#30363D] bg-white dark:bg-[#161B22] text-sm text-slate-900 dark:text-[#E6EDF3]"
            />
          </div>

          <label className="inline-flex items-center gap-2 text-xs text-slate-700 dark:text-[#C9D1D9] cursor-pointer">
            <input
              type="checkbox"
              checked={useMemory}
              onChange={(e) => onToggleUseMemory(e.target.checked)}
              className="accent-[#00ADD8] w-4 h-4"
            />
            <span>Inyectar recuerdos en el chat</span>
          </label>
        </div>

        {notice && (
          <div className="flex items-center gap-2 text-xs text-emerald-700 dark:text-emerald-400">
            <Check className="w-4 h-4" />
            <span>{notice}</span>
          </div>
        )}
        {importError && <p className="text-xs text-rose-600 dark:text-rose-400">{importError}</p>}

        {/* Add form with explicit confirmation step */}
        {showAdd && (
          <form
            onSubmit={handleRequestConfirm}
            className="rounded-lg border border-slate-200 dark:border-[#30363D] bg-slate-50 dark:bg-[#161B22] p-4 space-y-3"
          >
            <h3 className="text-sm font-semibold text-slate-900 dark:text-white">
              Nueva regla de error
            </h3>
            <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
              <label className="block text-xs text-slate-600 dark:text-[#8B949E]">
                Contexto (opcional)
                <input
                  type="text"
                  value={context}
                  onChange={(e) => {
                    setContext(e.target.value);
                    setConfirmPending(false);
                  }}
                  placeholder="Ej: go build en gollama/"
                  className="mt-1 w-full rounded-md border border-slate-300 dark:border-[#30363D] bg-white dark:bg-[#0D1117] px-2.5 py-1.5 text-sm text-slate-900 dark:text-[#E6EDF3]"
                />
              </label>
              <label className="block text-xs text-slate-600 dark:text-[#8B949E]">
                Etiquetas (separadas por coma)
                <input
                  type="text"
                  value={tagsText}
                  onChange={(e) => {
                    setTagsText(e.target.value);
                    setConfirmPending(false);
                  }}
                  placeholder="go, llama.cpp, compilacion"
                  className="mt-1 w-full rounded-md border border-slate-300 dark:border-[#30363D] bg-white dark:bg-[#0D1117] px-2.5 py-1.5 text-sm text-slate-900 dark:text-[#E6EDF3]"
                />
              </label>
            </div>
            <label className="block text-xs text-slate-600 dark:text-[#8B949E]">
              Error detectado
              <input
                type="text"
                required
                value={errorText}
                onChange={(e) => {
                  setErrorText(e.target.value);
                  setConfirmPending(false);
                }}
                placeholder='Ej: imported and not used: "log"'
                className="mt-1 w-full rounded-md border border-slate-300 dark:border-[#30363D] bg-white dark:bg-[#0D1117] px-2.5 py-1.5 text-sm font-mono text-slate-900 dark:text-[#E6EDF3]"
              />
            </label>
            <label className="block text-xs text-slate-600 dark:text-[#8B949E]">
              Solución / regla para no repetirlo
              <textarea
                rows={2}
                required
                value={solution}
                onChange={(e) => {
                  setSolution(e.target.value);
                  setConfirmPending(false);
                }}
                placeholder="Ej: Importar el paquete log solo cuando enableMetricsLog está activado."
                className="mt-1 w-full rounded-md border border-slate-300 dark:border-[#30363D] bg-white dark:bg-[#0D1117] px-2.5 py-1.5 text-sm text-slate-900 dark:text-[#E6EDF3]"
              />
            </label>

            {confirmPending ? (
              <div className="pt-2 border-t border-slate-200 dark:border-[#30363D] flex flex-wrap items-center justify-between gap-3">
                <span className="text-xs font-medium text-slate-800 dark:text-[#E6EDF3]">
                  ¿Confirmas guardar esta regla en tu memoria local?
                </span>
                <div className="flex items-center gap-2">
                  <button
                    type="button"
                    onClick={() => setConfirmPending(false)}
                    className="px-3 py-1.5 rounded-md border border-slate-300 dark:border-[#30363D] text-xs font-medium text-slate-700 dark:text-[#C9D1D9] cursor-pointer"
                  >
                    Editar
                  </button>
                  <button
                    type="button"
                    onClick={handleConfirmSave}
                    className="px-3 py-1.5 rounded-md bg-[#00ADD8] text-[#041820] text-xs font-semibold hover:bg-[#0099BF] cursor-pointer"
                  >
                    Confirmar guardado
                  </button>
                </div>
              </div>
            ) : (
              <div className="flex justify-end gap-2 pt-1">
                <button
                  type="button"
                  onClick={() => setShowAdd(false)}
                  className="px-3 py-1.5 rounded-md border border-slate-300 dark:border-[#30363D] text-xs font-medium text-slate-700 dark:text-[#C9D1D9] cursor-pointer"
                >
                  Cancelar
                </button>
                <button
                  type="submit"
                  className="px-3 py-1.5 rounded-md bg-slate-900 dark:bg-[#E6EDF3] text-white dark:text-[#0D1117] text-xs font-semibold hover:opacity-90 cursor-pointer"
                >
                  Revisar y guardar
                </button>
              </div>
            )}
          </form>
        )}

        {/* List */}
        {filtered.length === 0 ? (
          <div className="py-16 text-center">
            <p className="text-sm font-medium text-slate-900 dark:text-white">
              {entries.length === 0 ? 'Todavía no hay errores guardados' : 'Sin coincidencias para tu búsqueda'}
            </p>
            <p className="mt-1.5 text-xs text-slate-500 dark:text-[#8B949E] max-w-md mx-auto">
              Cuando ocurra un error resuelto en el chat, te aparecerá una confirmación para guardarlo aquí. También puedes añadir una regla manualmente.
            </p>
          </div>
        ) : (
          <div className="divide-y divide-slate-200 dark:divide-[#21262D] border-b border-slate-200 dark:border-[#21262D]">
            {filtered.map((entry) => (
              <article key={entry.id} className="py-4 flex items-start justify-between gap-4">
                <div className="min-w-0 space-y-1">
                  <div className="text-sm font-mono font-medium text-slate-900 dark:text-white break-words">
                    {entry.error}
                  </div>
                  <p className="text-sm text-slate-700 dark:text-[#C9D1D9] leading-relaxed">
                    {entry.solution}
                  </p>
                  <div className="flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-slate-500 dark:text-[#8B949E] tabular-nums">
                    {entry.context && (
                      <>
                        <span>{entry.context}</span>
                        <span aria-hidden="true">·</span>
                      </>
                    )}
                    {entry.tags.length > 0 && (
                      <>
                        <span>{entry.tags.join(', ')}</span>
                        <span aria-hidden="true">·</span>
                      </>
                    )}
                    <span>{entry.hits} {entry.hits === 1 ? 'registro' : 'registros'}</span>
                  </div>
                </div>
                <button
                  type="button"
                  onClick={() => onDeleteEntry(entry.id)}
                  aria-label="Eliminar regla"
                  className="p-1.5 rounded text-slate-400 hover:text-rose-500 hover:bg-rose-50 dark:hover:bg-rose-950/30 transition-colors shrink-0 cursor-pointer"
                >
                  <Trash2 className="w-4 h-4" />
                </button>
              </article>
            ))}
          </div>
        )}
      </div>
    </div>
  );
};
