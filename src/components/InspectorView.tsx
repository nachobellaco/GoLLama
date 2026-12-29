import React, { useState } from 'react';
import { Check, Copy } from 'lucide-react';
import { CapturedWireExchange, WorkspaceView } from '../types';

interface InspectorViewProps {
  exchanges: CapturedWireExchange[];
  llamaUrl: string;
  onNavigate: (view: WorkspaceView) => void;
}

type InspectorTab = 'request' | 'sse' | 'curl' | 'go';

function buildCurlSnippet(ex: CapturedWireExchange, llamaUrl: string): string {
  const targetUrl = ex.backend === 'local' ? ex.endpoint : `${llamaUrl.replace(/\/+$/, '')}/v1/chat/completions`;
  const compact = ex.requestBody.replace(/'/g, "'\\''");
  return `curl -N ${targetUrl} \\
  -H "Content-Type: application/json" \\
  -d '${compact}'`;
}

function buildGoSnippet(ex: CapturedWireExchange, llamaUrl: string): string {
  const targetUrl = ex.backend === 'local' ? ex.endpoint : `${llamaUrl.replace(/\/+$/, '')}/v1/chat/completions`;
  return `package main

import (
\t"bufio"
\t"bytes"
\t"fmt"
\t"net/http"
\t"strings"
)

func main() {
\tbody := []byte(\`${ex.requestBody.replace(/`/g, '` + "`" + `')}\`)
\tresp, err := http.Post("${targetUrl}", "application/json", bytes.NewReader(body))
\tif err != nil {
\t\tpanic(err)
\t}
\tdefer resp.Body.Close()

\tscanner := bufio.NewScanner(resp.Body)
\tfor scanner.Scan() {
\t\tline := scanner.Text()
\t\tif strings.HasPrefix(line, "data:") {
\t\t\tfmt.Println(strings.TrimSpace(strings.TrimPrefix(line, "data:")))
\t\t}
\t}
}`;
}

export const InspectorView: React.FC<InspectorViewProps> = ({ exchanges, llamaUrl, onNavigate }) => {
  const [selectedId, setSelectedId] = useState<string | null>(exchanges[0]?.id ?? null);
  const [tab, setTab] = useState<InspectorTab>('request');
  const [copied, setCopied] = useState(false);

  const active = exchanges.find((e) => e.id === selectedId) ?? exchanges[0] ?? null;

  if (!active) {
    return (
      <div className="flex-1 flex flex-col items-center justify-center px-6 text-center">
        <h2 className="text-lg font-semibold text-slate-900 dark:text-white">Sin peticiones capturadas</h2>
        <p className="mt-2 max-w-md text-sm text-slate-600 dark:text-[#8B949E]">
          Envía un mensaje desde el chat para inspeccionar el cuerpo JSON, los fragmentos SSE y el código Go equivalente.
        </p>
        <button
          type="button"
          onClick={() => onNavigate('chat')}
          className="mt-5 px-4 py-2 rounded-lg bg-[#00ADD8] text-[#041820] text-sm font-semibold hover:bg-[#0099BF] transition-colors cursor-pointer"
        >
          Ir al chat
        </button>
      </div>
    );
  }

  const displayedCode =
    tab === 'request'
      ? active.requestBody
      : tab === 'sse'
        ? active.sseChunks.length > 0
          ? active.sseChunks.join('\n')
          : active.error
            ? `Error: ${active.error}`
            : 'Sin fragmentos SSE registrados.'
        : tab === 'curl'
          ? buildCurlSnippet(active, llamaUrl)
          : buildGoSnippet(active, llamaUrl);

  const handleCopy = async () => {
    try {
      await navigator.clipboard.writeText(displayedCode);
      setCopied(true);
      setTimeout(() => setCopied(false), 1600);
    } catch {
      // Clipboard unavailable
    }
  };

  return (
    <div className="flex flex-1 min-h-0 overflow-hidden flex-col lg:flex-row">
      {/* Exchange history list */}
      <aside className="w-full lg:w-80 shrink-0 border-b lg:border-b-0 lg:border-r border-slate-200 dark:border-[#21262D] bg-slate-50/70 dark:bg-[#0B0F14] overflow-y-auto max-h-52 lg:max-h-none">
        <div className="px-4 py-3 border-b border-slate-200 dark:border-[#21262D] text-xs font-semibold text-slate-900 dark:text-white">
          Historial de llamadas ({exchanges.length})
        </div>
        <div className="divide-y divide-slate-200 dark:divide-[#21262D]">
          {exchanges.map((ex) => {
            const isSelected = ex.id === active.id;
            const time = new Date(ex.timestamp).toLocaleTimeString('es-ES', {
              hour: '2-digit',
              minute: '2-digit',
              second: '2-digit',
            });
            return (
              <button
                key={ex.id}
                type="button"
                onClick={() => setSelectedId(ex.id)}
                className={`w-full text-left px-4 py-3 transition-colors cursor-pointer ${
                  isSelected
                    ? 'bg-[#00ADD8]/10'
                    : 'hover:bg-slate-200/40 dark:hover:bg-[#161B22]'
                }`}
              >
                <div className="flex items-center justify-between text-xs">
                  <span className="font-mono font-medium text-slate-900 dark:text-white">
                    {ex.method} {ex.status ?? '—'}
                  </span>
                  <span className="font-mono text-slate-500 dark:text-[#8B949E] tabular-nums">{time}</span>
                </div>
                <div className="mt-1 text-xs font-mono text-slate-600 dark:text-[#8B949E] truncate">
                  {ex.endpoint}
                </div>
                <div className="mt-1 flex items-center gap-1.5 text-[11px] text-slate-500 dark:text-[#8B949E] tabular-nums">
                  <span>{ex.backend === 'local' ? 'Local' : 'Prueba'}</span>
                  <span aria-hidden="true">·</span>
                  <span>{ex.elapsedMs} ms</span>
                  <span aria-hidden="true">·</span>
                  <span>{ex.sseChunks.length} eventos</span>
                </div>
              </button>
            );
          })}
        </div>
      </aside>

      {/* Payload detail */}
      <div className="flex flex-1 flex-col min-w-0 min-h-0">
        <div className="flex flex-wrap items-center justify-between gap-3 px-4 sm:px-6 py-3 border-b border-slate-200 dark:border-[#21262D] bg-white dark:bg-[#0D1117]">
          <div className="inline-flex p-0.5 rounded-lg bg-slate-200/70 dark:bg-[#161B22] border border-slate-200 dark:border-[#21262D]">
            {(
              [
                { id: 'request', label: 'Petición JSON' },
                { id: 'sse', label: 'Eventos SSE' },
                { id: 'curl', label: 'cURL' },
                { id: 'go', label: 'Go (net/http)' },
              ] as const
            ).map((item) => (
              <button
                key={item.id}
                type="button"
                onClick={() => setTab(item.id)}
                className={`px-3 py-1 text-xs font-medium rounded-md transition-colors whitespace-nowrap shrink-0 cursor-pointer ${
                  tab === item.id
                    ? 'bg-white dark:bg-[#21262D] text-slate-900 dark:text-white shadow-xs'
                    : 'text-slate-600 dark:text-[#8B949E] hover:text-slate-900 dark:hover:text-white'
                }`}
              >
                {item.label}
              </button>
            ))}
          </div>

          <button
            type="button"
            onClick={handleCopy}
            className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-md border border-slate-200 dark:border-[#30363D] text-xs font-medium text-slate-700 dark:text-[#C9D1D9] hover:bg-slate-100 dark:hover:bg-[#161B22] whitespace-nowrap cursor-pointer"
          >
            {copied ? <Check className="w-3.5 h-3.5 text-emerald-500" /> : <Copy className="w-3.5 h-3.5" />}
            <span>{copied ? 'Copiado' : 'Copiar'}</span>
          </button>
        </div>

        <div className="flex-1 overflow-auto bg-slate-50/40 dark:bg-[#0B0F14] p-4 sm:p-6">
          <pre className="text-[13px] leading-relaxed font-mono text-slate-800 dark:text-[#E6EDF3] whitespace-pre-wrap break-words">
            <code>{displayedCode}</code>
          </pre>
        </div>
      </div>
    </div>
  );
};
