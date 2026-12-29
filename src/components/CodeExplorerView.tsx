import React, { useState } from 'react';
import {
  Check,
  Copy,
  Download,
  FileCode2,
  Loader2,
  RotateCcw,
  Send,
  Sliders,
} from 'lucide-react';
import { CodeAssistResult, GeneratedFile, GoProjectConfig, GoProjectMode } from '../types';
import { CodeLine } from '../lib/syntaxHighlight';
import { downloadSingleFile } from '../lib/downloadZip';

interface CodeExplorerViewProps {
  config: GoProjectConfig;
  onChangeConfig: (next: GoProjectConfig) => void;
  files: GeneratedFile[];
  customFilePaths: Set<string>;
  onApplyCustomFile: (path: string, content: string, description: string) => void;
  onResetCustomFile: (path: string) => void;
  onDownloadZip: () => void;
}

const QUICK_AI_REQUESTS = [
  'Añade autenticación con Bearer token al servidor HTTP',
  'Agrega un endpoint /api/models/pull con instrucciones GGUF',
  'Añade soporte para exportar una conversación en Markdown',
];

export const CodeExplorerView: React.FC<CodeExplorerViewProps> = ({
  config,
  onChangeConfig,
  files,
  customFilePaths,
  onApplyCustomFile,
  onResetCustomFile,
  onDownloadZip,
}) => {
  const [activePath, setActivePath] = useState<string>('main.go');
  const [copied, setCopied] = useState(false);
  const [showConfig, setShowConfig] = useState(true);
  const [instruction, setInstruction] = useState('');
  const [assistLoading, setAssistLoading] = useState(false);
  const [assistError, setAssistError] = useState<string | null>(null);
  const [assistResult, setAssistResult] = useState<CodeAssistResult | null>(null);

  const activeFile = files.find((f) => f.path === activePath) ?? files[0];
  const lines = activeFile.content.split('\n');

  const handleCopy = async () => {
    try {
      await navigator.clipboard.writeText(activeFile.content);
      setCopied(true);
      setTimeout(() => setCopied(false), 1600);
    } catch {
      // Clipboard unavailable
    }
  };

  const runCodeAssist = async (promptText?: string) => {
    const q = (promptText ?? instruction).trim();
    if (!q || assistLoading) return;
    setAssistLoading(true);
    setAssistError(null);
    setAssistResult(null);

    try {
      const res = await fetch('/api/code-assist', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          instruction: q,
          currentFile: { path: activeFile.path, content: activeFile.content },
          config,
        }),
      });
      const data = (await res.json()) as CodeAssistResult & { error?: string };
      if (!res.ok) {
        throw new Error(data.error || `Error HTTP ${res.status}`);
      }
      setAssistResult(data);
      setInstruction('');
    } catch (err) {
      setAssistError(err instanceof Error ? err.message : 'No se pudo generar el cambio.');
    } finally {
      setAssistLoading(false);
    }
  };

  return (
    <div className="flex flex-1 min-h-0 overflow-hidden flex-col lg:flex-row">
      {/* Left file list + config */}
      <aside className="w-full lg:w-72 shrink-0 border-b lg:border-b-0 lg:border-r border-slate-200 dark:border-[#21262D] bg-slate-50/70 dark:bg-[#0B0F14] flex flex-col max-h-64 lg:max-h-none overflow-y-auto">
        <div className="px-4 py-3 border-b border-slate-200 dark:border-[#21262D] flex items-center justify-between">
          <span className="text-xs font-semibold text-slate-900 dark:text-white">
            Archivos ({files.length})
          </span>
          <button
            type="button"
            onClick={() => setShowConfig((v) => !v)}
            className="inline-flex items-center gap-1 text-xs text-slate-600 dark:text-[#8B949E] hover:text-slate-900 dark:hover:text-white cursor-pointer"
          >
            <Sliders className="w-3.5 h-3.5" />
            <span>{showConfig ? 'Ocultar ajustes' : 'Ajustes'}</span>
          </button>
        </div>

        <nav className="py-1.5 divide-y divide-transparent" aria-label="Archivos del proyecto Go">
          {files.map((file) => {
            const isSelected = file.path === activeFile.path;
            const isCustom = customFilePaths.has(file.path);
            return (
              <button
                key={file.path}
                type="button"
                onClick={() => setActivePath(file.path)}
                className={`w-full px-4 py-2 flex items-center justify-between gap-2 text-left text-xs transition-colors cursor-pointer ${
                  isSelected
                    ? 'bg-[#00ADD8]/12 text-[#007D9C] dark:text-[#56C8E8] font-medium'
                    : 'text-slate-700 dark:text-[#C9D1D9] hover:bg-slate-200/50 dark:hover:bg-[#161B22]'
                }`}
              >
                <span className="flex items-center gap-2 min-w-0 font-mono truncate">
                  <FileCode2 className="w-3.5 h-3.5 shrink-0 opacity-75" />
                  <span className="truncate">{file.path}</span>
                </span>
                {isCustom && <span className="text-[11px] text-amber-600 dark:text-amber-400 shrink-0">editado</span>}
              </button>
            );
          })}
        </nav>

        {showConfig && (
          <div className="mt-auto border-t border-slate-200 dark:border-[#21262D] p-4 space-y-3 bg-white/40 dark:bg-[#0D1117]/60">
            <h4 className="text-xs font-semibold text-slate-900 dark:text-white">Personalizar proyecto Go</h4>

            <label className="block text-[11px] text-slate-600 dark:text-[#8B949E]">
              Modo de ejecución
              <select
                value={config.mode}
                onChange={(e) => onChangeConfig({ ...config, mode: e.target.value as GoProjectMode })}
                className="mt-1 w-full rounded border border-slate-300 dark:border-[#30363D] bg-white dark:bg-[#161B22] px-2 py-1 text-xs text-slate-900 dark:text-[#E6EDF3]"
              >
                <option value="both">Web + Terminal CLI</option>
                <option value="web">Solo servidor Web</option>
                <option value="cli">Solo Terminal CLI</option>
              </select>
            </label>

            <label className="block text-[11px] text-slate-600 dark:text-[#8B949E]">
              Módulo Go
              <input
                type="text"
                value={config.moduleName}
                onChange={(e) => onChangeConfig({ ...config, moduleName: e.target.value })}
                className="mt-1 w-full rounded border border-slate-300 dark:border-[#30363D] bg-white dark:bg-[#161B22] px-2 py-1 text-xs font-mono text-slate-900 dark:text-[#E6EDF3]"
              />
            </label>

            <div className="grid grid-cols-2 gap-2">
              <label className="block text-[11px] text-slate-600 dark:text-[#8B949E]">
                Puerto Go
                <input
                  type="number"
                  value={config.serverPort}
                  onChange={(e) =>
                    onChangeConfig({ ...config, serverPort: Math.max(1, Number(e.target.value) || 8081) })
                  }
                  className="mt-1 w-full rounded border border-slate-300 dark:border-[#30363D] bg-white dark:bg-[#161B22] px-2 py-1 text-xs font-mono tabular-nums text-slate-900 dark:text-[#E6EDF3]"
                />
              </label>
              <label className="block text-[11px] text-slate-600 dark:text-[#8B949E]">
                Contexto (-c)
                <input
                  type="number"
                  step={512}
                  value={config.contextSize}
                  onChange={(e) =>
                    onChangeConfig({ ...config, contextSize: Math.max(512, Number(e.target.value) || 4096) })
                  }
                  className="mt-1 w-full rounded border border-slate-300 dark:border-[#30363D] bg-white dark:bg-[#161B22] px-2 py-1 text-xs font-mono tabular-nums text-slate-900 dark:text-[#E6EDF3]"
                />
              </label>
            </div>

            <div className="space-y-1.5 pt-1">
              {[
                { key: 'enableStreaming', label: 'Streaming SSE' },
                { key: 'enablePersistence', label: 'Guardar historial en JSON' },
                { key: 'enableCors', label: 'Habilitar CORS' },
                { key: 'enableMetricsLog', label: 'Logs de latencia HTTP' },
              ].map((opt) => (
                <label
                  key={opt.key}
                  className="flex items-center gap-2 text-xs text-slate-700 dark:text-[#C9D1D9] cursor-pointer"
                >
                  <input
                    type="checkbox"
                    checked={Boolean(config[opt.key as keyof GoProjectConfig])}
                    onChange={(e) =>
                      onChangeConfig({ ...config, [opt.key]: e.target.checked })
                    }
                    className="accent-[#00ADD8]"
                  />
                  <span>{opt.label}</span>
                </label>
              ))}
            </div>
          </div>
        )}
      </aside>

      {/* Main code panel */}
      <div className="flex flex-1 flex-col min-w-0 min-h-0">
        {/* File header */}
        <div className="flex flex-wrap items-center justify-between gap-3 px-4 sm:px-6 py-3 border-b border-slate-200 dark:border-[#21262D] bg-white dark:bg-[#0D1117]">
          <div className="min-w-0">
            <div className="flex items-center gap-2 text-sm font-mono font-medium text-slate-900 dark:text-white truncate">
              <span>{activeFile.path}</span>
              <span className="text-slate-400" aria-hidden="true">·</span>
              <span className="text-xs font-sans font-normal text-slate-500 dark:text-[#8B949E] tabular-nums">
                {lines.length} líneas
              </span>
            </div>
            <p className="text-xs text-slate-500 dark:text-[#8B949E] mt-0.5 truncate">
              {activeFile.description}
            </p>
          </div>

          <div className="flex items-center gap-2 shrink-0">
            {customFilePaths.has(activeFile.path) && (
              <button
                type="button"
                onClick={() => onResetCustomFile(activeFile.path)}
                className="inline-flex items-center gap-1.5 px-2.5 py-1.5 rounded-md border border-slate-200 dark:border-[#30363D] text-xs font-medium text-slate-700 dark:text-[#C9D1D9] hover:bg-slate-100 dark:hover:bg-[#161B22] whitespace-nowrap cursor-pointer"
              >
                <RotateCcw className="w-3.5 h-3.5" />
                <span>Restaurar</span>
              </button>
            )}
            <button
              type="button"
              onClick={handleCopy}
              className="inline-flex items-center gap-1.5 px-2.5 py-1.5 rounded-md border border-slate-200 dark:border-[#30363D] text-xs font-medium text-slate-700 dark:text-[#C9D1D9] hover:bg-slate-100 dark:hover:bg-[#161B22] whitespace-nowrap cursor-pointer"
            >
              {copied ? <Check className="w-3.5 h-3.5 text-emerald-500" /> : <Copy className="w-3.5 h-3.5" />}
              <span>{copied ? 'Copiado' : 'Copiar'}</span>
            </button>
            <button
              type="button"
              onClick={() => downloadSingleFile(activeFile)}
              className="inline-flex items-center gap-1.5 px-2.5 py-1.5 rounded-md border border-slate-200 dark:border-[#30363D] text-xs font-medium text-slate-700 dark:text-[#C9D1D9] hover:bg-slate-100 dark:hover:bg-[#161B22] whitespace-nowrap cursor-pointer"
            >
              <Download className="w-3.5 h-3.5" />
              <span>Archivo</span>
            </button>
            <button
              type="button"
              onClick={onDownloadZip}
              className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-md bg-[#00ADD8] text-[#041820] text-xs font-semibold hover:bg-[#0099BF] transition-colors whitespace-nowrap cursor-pointer"
            >
              <Download className="w-3.5 h-3.5" />
              <span>Descargar .zip</span>
            </button>
          </div>
        </div>

        {/* Code content */}
        <div className="flex-1 overflow-auto bg-slate-50/40 dark:bg-[#0B0F14]">
          <table className="w-full border-collapse font-mono text-[13px] leading-[1.6]">
            <tbody>
              {lines.map((line, idx) => (
                <tr key={idx} className="hover:bg-slate-200/30 dark:hover:bg-white/[0.03]">
                  <td className="select-none text-right pr-4 pl-4 py-0 text-slate-400 dark:text-[#484F58] w-12 align-top tabular-nums">
                    {idx + 1}
                  </td>
                  <td className="pr-6 py-0 whitespace-pre text-slate-800 dark:text-[#E6EDF3]">
                    <CodeLine line={line} language={activeFile.language} />
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>

        {/* AI assistant result preview */}
        {assistResult && (
          <div className="border-t border-slate-200 dark:border-[#30363D] bg-white dark:bg-[#161B22] px-4 sm:px-6 py-3 flex flex-wrap items-center justify-between gap-3">
            <div className="min-w-0 max-w-2xl">
              <div className="text-xs font-semibold text-slate-900 dark:text-white flex items-center gap-2">
                <span>Propuesta lista para</span>
                <code className="font-mono text-[#007D9C] dark:text-[#56C8E8]">{assistResult.filename}</code>
              </div>
              <p className="text-xs text-slate-600 dark:text-[#8B949E] mt-0.5">{assistResult.summary}</p>
            </div>
            <div className="flex items-center gap-2 shrink-0">
              <button
                type="button"
                onClick={() => setAssistResult(null)}
                className="px-3 py-1.5 rounded-md border border-slate-300 dark:border-[#30363D] text-xs font-medium text-slate-700 dark:text-[#C9D1D9] cursor-pointer"
              >
                Descartar
              </button>
              <button
                type="button"
                onClick={() => {
                  onApplyCustomFile(assistResult.filename, assistResult.code, assistResult.explanation);
                  setActivePath(assistResult.filename);
                  setAssistResult(null);
                }}
                className="px-3 py-1.5 rounded-md bg-[#00ADD8] text-[#041820] text-xs font-semibold hover:bg-[#0099BF] cursor-pointer"
              >
                Aplicar al proyecto
              </button>
            </div>
          </div>
        )}

        {/* Code assistant input bar */}
        <div className="border-t border-slate-200 dark:border-[#21262D] bg-white dark:bg-[#0D1117] px-4 sm:px-6 py-3">
          {assistError && (
            <p className="text-xs text-rose-600 dark:text-rose-400 mb-2">{assistError}</p>
          )}
          <form
            onSubmit={(e) => {
              e.preventDefault();
              runCodeAssist();
            }}
            className="flex items-center gap-2"
          >
            <input
              type="text"
              value={instruction}
              onChange={(e) => setInstruction(e.target.value)}
              placeholder={`Pedir un cambio o nuevo archivo Go (ej. basado en ${activeFile.path})...`}
              className="flex-1 rounded-lg border border-slate-300 dark:border-[#30363D] bg-slate-50 dark:bg-[#161B22] px-3 py-2 text-sm text-slate-900 dark:text-[#E6EDF3] placeholder:text-slate-400 dark:placeholder:text-[#6E7681]"
            />
            <button
              type="submit"
              disabled={!instruction.trim() || assistLoading}
              className="inline-flex items-center gap-1.5 px-4 py-2 rounded-lg bg-slate-900 dark:bg-[#E6EDF3] text-white dark:text-[#0D1117] text-xs font-semibold hover:opacity-90 disabled:opacity-40 whitespace-nowrap shrink-0 cursor-pointer"
            >
              {assistLoading ? <Loader2 className="w-3.5 h-3.5 animate-spin" /> : <Send className="w-3.5 h-3.5" />}
              <span>{assistLoading ? 'Generando...' : 'Generar cambio'}</span>
            </button>
          </form>
          <div className="mt-2 flex flex-wrap items-center gap-x-4 gap-y-1 text-[12px] text-slate-500 dark:text-[#8B949E]">
            <span>Ideas rápidas:</span>
            {QUICK_AI_REQUESTS.map((req) => (
              <button
                key={req}
                type="button"
                onClick={() => runCodeAssist(req)}
                disabled={assistLoading}
                className="hover:text-[#007D9C] dark:hover:text-[#56C8E8] underline decoration-slate-300 dark:decoration-[#30363D] underline-offset-2 transition-colors cursor-pointer"
              >
                {req}
              </button>
            ))}
          </div>
        </div>
      </div>
    </div>
  );
};
