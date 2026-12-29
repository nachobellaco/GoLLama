import React, { useEffect, useRef, useState } from 'react';
import {
  AlertCircle,
  ArrowUp,
  BookOpen,
  Copy,
  Check,
  Globe,
  RefreshCw,
  SlidersHorizontal,
  Square,
  Wrench,
  X,
} from 'lucide-react';
import {
  ChatBackendMode,
  ChatMessage,
  ChatProfileId,
  Conversation,
  EnabledTools,
  GenerationParams,
  LocalConnectionStatus,
  PendingMemoryProposal,
  WorkspaceView,
} from '../types';
import { MarkdownContent } from '../lib/markdown';
import {
  ALL_ENABLED_TOOLS,
  COMMAND_CATALOG,
  COMMAND_CATEGORIES,
  TOOL_CATALOG,
  getToolTokenStats,
} from '../lib/catalog';

interface ChatViewProps {
  conversation: Conversation;
  backend: ChatBackendMode;
  onChangeBackend: (mode: ChatBackendMode) => void;
  activeProfile: ChatProfileId;
  onChangeProfile: (profile: ChatProfileId) => void;
  onResetToCharla: () => void;
  llamaUrl: string;
  onChangeLlamaUrl: (url: string) => void;
  localStatus: LocalConnectionStatus;
  localError: string | null;
  localModels: string[];
  localModel: string;
  onChangeLocalModel: (m: string) => void;
  onProbeLocal: () => void;
  geminiModel: 'gemini-helium' | 'gemini-3.5-flash-lite';
  onChangeGeminiModel: (m: 'gemini-helium' | 'gemini-3.5-flash-lite') => void;
  params: GenerationParams;
  onChangeParams: (next: GenerationParams) => void;
  isStreaming: boolean;
  onSendMessage: (text: string) => void;
  onStopStreaming: () => void;
  onNavigate: (view: WorkspaceView) => void;
  memoryCount: number;
  pendingMemory: PendingMemoryProposal | null;
  onConfirmPendingMemory: (proposal: PendingMemoryProposal) => void;
  onDismissPendingMemory: () => void;
  onProposeFromMessage: (message: ChatMessage) => void;
}

const STARTER_PROMPTS = [
  '¿Cómo funciona el streaming SSE entre Go y llama-server?',
  '¿Qué modelo GGUF Q4_K_M me recomiendas para 8 GB de RAM?',
  'Explícame los parámetros -c, -ngl y -t de llama.cpp.',
];

export const ChatView: React.FC<ChatViewProps> = ({
  conversation,
  backend,
  onChangeBackend,
  activeProfile,
  onChangeProfile,
  onResetToCharla,
  llamaUrl,
  onChangeLlamaUrl,
  localStatus,
  localError,
  localModels,
  localModel,
  onChangeLocalModel,
  onProbeLocal,
  geminiModel,
  onChangeGeminiModel,
  params,
  onChangeParams,
  isStreaming,
  onSendMessage,
  onStopStreaming,
  onNavigate,
  memoryCount,
  pendingMemory,
  onConfirmPendingMemory,
  onDismissPendingMemory,
  onProposeFromMessage,
}) => {
  const [input, setInput] = useState('');
  const [activeDrawer, setActiveDrawer] = useState<'none' | 'settings' | 'tools' | 'commands'>('none');
  const [copiedId, setCopiedId] = useState<string | null>(null);
  const [draftMemory, setDraftMemory] = useState<PendingMemoryProposal | null>(null);
  const scrollRef = useRef<HTMLDivElement | null>(null);
  const textareaRef = useRef<HTMLTextAreaElement | null>(null);

  const toolStats = getToolTokenStats(params.enabledTools);

  const updateTools = (next: EnabledTools) => {
    onChangeParams({
      ...params,
      enabledTools: next,
      useMemory: next.guardar_error || next.buscar_errores,
      useWebSearch: next.buscar_web || next.leer_pagina,
    });
  };

  useEffect(() => {
    setDraftMemory(pendingMemory);
  }, [pendingMemory]);

  useEffect(() => {
    const el = scrollRef.current;
    if (el) {
      el.scrollTop = el.scrollHeight;
    }
  }, [conversation.messages, isStreaming]);

  const submit = (text?: string) => {
    const value = (text ?? input).trim();
    if (!value || isStreaming) return;
    const lower = value.toLowerCase();
    if (lower === '/ayuda' || lower === '/help' || lower === '/comandos' || lower === '/?') {
      setInput('');
      setActiveDrawer('commands');
      return;
    }
    if (lower === '/herramientas' || lower === '/tools') {
      setInput('');
      setActiveDrawer('tools');
      return;
    }
    setInput('');
    if (textareaRef.current) {
      textareaRef.current.style.height = 'auto';
    }
    onSendMessage(value);
  };

  const handleKeyDown = (e: React.KeyboardEvent<HTMLTextAreaElement>) => {
    if (e.key === 'Enter' && !e.shiftKey) {
      e.preventDefault();
      submit();
    }
  };

  const handleCopy = async (id: string, content: string) => {
    try {
      await navigator.clipboard.writeText(content);
      setCopiedId(id);
      setTimeout(() => setCopiedId(null), 1500);
    } catch {
      // Clipboard unavailable
    }
  };

  const connectionLabel =
    localStatus === 'checking'
      ? 'Comprobando...'
      : localStatus === 'connected'
        ? 'Conectado'
        : localStatus === 'error'
          ? 'Sin conexión'
          : 'Sin comprobar';

  return (
    <div className="flex flex-1 min-h-0 overflow-hidden">
      {/* Main chat column */}
      <div className="flex flex-1 flex-col min-w-0 min-h-0">
        {/* Workspace toolbar */}
        <div className="flex flex-wrap items-center justify-between gap-3 px-4 sm:px-6 py-2.5 border-b border-slate-200 dark:border-[#21262D] bg-slate-50/70 dark:bg-[#0D1117]">
          <div className="flex items-center gap-3 min-w-0">
            <div
              className="inline-flex items-center p-0.5 rounded-lg bg-slate-200/70 dark:bg-[#161B22] border border-slate-200 dark:border-[#21262D]"
              role="group"
              aria-label="Modo de motor de IA"
            >
              <button
                type="button"
                onClick={() => onChangeBackend('gemini')}
                className={`px-3 py-1 text-xs font-medium rounded-md transition-colors whitespace-nowrap shrink-0 cursor-pointer ${
                  backend === 'gemini'
                    ? 'bg-white dark:bg-[#21262D] text-slate-900 dark:text-white shadow-xs'
                    : 'text-slate-600 dark:text-[#8B949E] hover:text-slate-900 dark:hover:text-white'
                }`}
              >
                Prueba en vivo
              </button>
              <button
                type="button"
                onClick={() => onChangeBackend('local')}
                className={`px-3 py-1 text-xs font-medium rounded-md transition-colors whitespace-nowrap shrink-0 cursor-pointer ${
                  backend === 'local'
                    ? 'bg-white dark:bg-[#21262D] text-slate-900 dark:text-white shadow-xs'
                    : 'text-slate-600 dark:text-[#8B949E] hover:text-slate-900 dark:hover:text-white'
                }`}
              >
                Local llama.cpp
              </button>
            </div>

            <div
              className="inline-flex items-center p-0.5 rounded-lg bg-slate-200/70 dark:bg-[#161B22] border border-slate-200 dark:border-[#21262D]"
              role="group"
              aria-label="Perfil de conversación"
            >
              {(
                [
                  { id: 'charla', label: 'Charla' },
                  { id: 'programador', label: 'Programador' },
                  { id: 'agente', label: 'Agente' },
                ] as const
              ).map((p) => (
                <button
                  key={p.id}
                  type="button"
                  onClick={() => onChangeProfile(p.id)}
                  className={`px-2.5 py-1 text-xs font-medium rounded-md transition-colors whitespace-nowrap shrink-0 cursor-pointer ${
                    activeProfile === p.id
                      ? 'bg-[#00ADD8]/15 text-[#007D9C] dark:text-[#56C8E8]'
                      : 'text-slate-600 dark:text-[#8B949E] hover:text-slate-900 dark:hover:text-white'
                  }`}
                >
                  {p.label}
                </button>
              ))}
            </div>

            {backend === 'gemini' ? (
              <select
                aria-label="Modelo de prueba"
                value={geminiModel}
                onChange={(e) => onChangeGeminiModel(e.target.value as 'gemini-helium' | 'gemini-3.5-flash-lite')}
                className="hidden md:block text-xs font-mono bg-transparent border border-slate-200 dark:border-[#30363D] rounded-md px-2.5 py-1.5 text-slate-700 dark:text-[#C9D1D9] cursor-pointer"
              >
                <option value="gemini-helium">gemini-helium</option>
                <option value="gemini-3.5-flash-lite">gemini-3.5-flash-lite (rápido)</option>
              </select>
            ) : (
              <div className="hidden xl:flex items-center gap-2 text-xs text-slate-600 dark:text-[#8B949E] min-w-0">
                <span className="font-mono truncate max-w-[180px]">{llamaUrl}</span>
                <span aria-hidden="true">·</span>
                <span
                  className={
                    localStatus === 'connected'
                      ? 'text-emerald-600 dark:text-emerald-400 font-medium whitespace-nowrap'
                      : localStatus === 'error'
                        ? 'text-rose-600 dark:text-rose-400 whitespace-nowrap'
                        : 'whitespace-nowrap'
                  }
                >
                  {connectionLabel}
                </span>
              </div>
            )}
          </div>

          <div className="flex items-center gap-2 shrink-0">
            <button
              type="button"
              onClick={() => setActiveDrawer((prev) => (prev === 'tools' ? 'none' : 'tools'))}
              className={`inline-flex items-center gap-1.5 px-2.5 py-1.5 text-xs font-medium rounded-md border transition-colors whitespace-nowrap shrink-0 cursor-pointer tabular-nums ${
                activeDrawer === 'tools'
                  ? 'border-[#00ADD8] text-[#007D9C] dark:text-[#56C8E8] bg-[#00ADD8]/10'
                  : 'border-slate-200 dark:border-[#30363D] text-slate-700 dark:text-[#C9D1D9] hover:bg-slate-100 dark:hover:bg-[#161B22]'
              }`}
            >
              <Wrench className="w-3.5 h-3.5" />
              <span>Herramientas ({toolStats.activeCount}/{toolStats.totalCount})</span>
            </button>
            <button
              type="button"
              onClick={() => setActiveDrawer((prev) => (prev === 'commands' ? 'none' : 'commands'))}
              className={`inline-flex items-center gap-1.5 px-2.5 py-1.5 text-xs font-medium rounded-md border transition-colors whitespace-nowrap shrink-0 cursor-pointer ${
                activeDrawer === 'commands'
                  ? 'border-[#00ADD8] text-[#007D9C] dark:text-[#56C8E8] bg-[#00ADD8]/10'
                  : 'border-slate-200 dark:border-[#30363D] text-slate-700 dark:text-[#C9D1D9] hover:bg-slate-100 dark:hover:bg-[#161B22]'
              }`}
            >
              <BookOpen className="w-3.5 h-3.5" />
              <span className="hidden sm:inline">Comandos</span>
            </button>
            {params.useMemory && (
              <button
                type="button"
                onClick={() => onNavigate('memory')}
                className="hidden md:inline-flex items-center gap-1.5 text-xs text-slate-600 dark:text-[#8B949E] hover:text-slate-900 dark:hover:text-white whitespace-nowrap shrink-0 cursor-pointer tabular-nums px-1"
              >
                <span>Memoria</span>
                <span aria-hidden="true">·</span>
                <span>{memoryCount}</span>
              </button>
            )}
            <button
              type="button"
              onClick={() => setActiveDrawer((prev) => (prev === 'settings' ? 'none' : 'settings'))}
              className={`inline-flex items-center gap-1.5 px-2.5 py-1.5 text-xs font-medium rounded-md border transition-colors whitespace-nowrap shrink-0 cursor-pointer ${
                activeDrawer === 'settings'
                  ? 'border-[#00ADD8] text-[#007D9C] dark:text-[#56C8E8] bg-[#00ADD8]/10'
                  : 'border-slate-200 dark:border-[#30363D] text-slate-700 dark:text-[#C9D1D9] hover:bg-slate-100 dark:hover:bg-[#161B22]'
              }`}
            >
              <SlidersHorizontal className="w-3.5 h-3.5" />
              <span className="hidden sm:inline">Parámetros</span>
            </button>
          </div>
        </div>

        {/* Local connection notice strip */}
        {backend === 'local' && localStatus === 'error' && localError && (
          <div className="px-4 sm:px-6 py-2.5 bg-rose-50 dark:bg-rose-950/30 border-b border-rose-200 dark:border-rose-900/50 text-xs text-rose-800 dark:text-rose-200 flex flex-wrap items-center justify-between gap-2">
            <div className="flex items-start gap-2 max-w-3xl">
              <AlertCircle className="w-4 h-4 shrink-0 mt-0.5 text-rose-600 dark:text-rose-400" />
              <span>{localError}</span>
            </div>
            <button
              type="button"
              onClick={() => onNavigate('commands')}
              className="font-medium underline underline-offset-2 whitespace-nowrap shrink-0 cursor-pointer"
            >
              Ver comandos de arranque
            </button>
          </div>
        )}

        {/* Messages area */}
        <div ref={scrollRef} className="flex-1 overflow-y-auto px-4 sm:px-6 py-6">
          {conversation.messages.length === 0 ? (
            <div className="h-full flex flex-col items-center justify-center max-w-2xl mx-auto text-center">
              <h2 className="text-2xl sm:text-3xl font-semibold tracking-tight text-slate-900 dark:text-white text-balance">
                Chat con IA local en Go y llama.cpp
              </h2>
              <p className="mt-3 text-sm sm:text-[15px] leading-relaxed text-slate-600 dark:text-[#8B949E] max-w-xl">
                Prueba respuestas en tiempo real aquí mismo o conéctate a tu propio{' '}
                <code className="px-1.5 py-0.5 rounded bg-slate-100 dark:bg-[#161B22] font-mono text-[13px] text-slate-900 dark:text-[#E6EDF3]">
                  llama-server
                </code>
                . En la pestaña Código Go puedes personalizar y descargar el proyecto completo listo para{' '}
                <code className="px-1.5 py-0.5 rounded bg-slate-100 dark:bg-[#161B22] font-mono text-[13px] text-slate-900 dark:text-[#E6EDF3]">
                  go run .
                </code>
                .
              </p>

              <div className="mt-8 w-full divide-y divide-slate-200 dark:divide-[#21262D] border-t border-b border-slate-200 dark:border-[#21262D] text-left">
                {STARTER_PROMPTS.map((prompt) => (
                  <button
                    key={prompt}
                    type="button"
                    onClick={() => submit(prompt)}
                    className="w-full py-3.5 px-2 flex items-center justify-between gap-4 text-sm text-slate-700 dark:text-[#C9D1D9] hover:text-[#007D9C] dark:hover:text-[#56C8E8] transition-colors text-left cursor-pointer"
                  >
                    <span>{prompt}</span>
                    <ArrowUp className="w-4 h-4 rotate-45 shrink-0 opacity-60" />
                  </button>
                ))}
              </div>
            </div>
          ) : (
            <div className="max-w-3xl mx-auto space-y-6">
              {conversation.messages.map((msg: ChatMessage) => {
                const isUser = msg.role === 'user';
                return (
                  <div key={msg.id} className={isUser ? 'flex justify-end' : 'flex justify-start'}>
                    <div
                      className={
                        isUser
                          ? 'max-w-[85%] rounded-xl px-4 py-3 bg-slate-100 dark:bg-[#161B22] border border-slate-200 dark:border-[#30363D] text-[15px] leading-relaxed text-slate-900 dark:text-[#E6EDF3] whitespace-pre-wrap'
                          : 'w-full text-slate-800 dark:text-[#E6EDF3]'
                      }
                    >
                      {isUser ? (
                        msg.content
                      ) : msg.error ? (
                        <div className="rounded-lg border border-rose-200 dark:border-rose-900/60 bg-rose-50 dark:bg-rose-950/30 px-4 py-3 text-sm text-rose-800 dark:text-rose-200 flex items-start gap-2.5">
                          <AlertCircle className="w-4 h-4 mt-0.5 shrink-0" />
                          <span>{msg.content}</span>
                        </div>
                      ) : (
                        <>
                          <div className="text-xs text-slate-500 dark:text-[#8B949E] mb-1.5 flex items-center gap-2">
                            <span className="font-medium text-slate-700 dark:text-[#C9D1D9]">Asistente</span>
                            {msg.metrics && (
                              <>
                                <span aria-hidden="true">·</span>
                                <span className="font-mono">{msg.metrics.model}</span>
                              </>
                            )}
                          </div>
                          {msg.content ? (
                            <MarkdownContent content={msg.content} />
                          ) : (
                            <span className="text-sm text-slate-400 dark:text-[#8B949E]">Generando respuesta...</span>
                          )}
                          {msg.content && (
                            <>
                              {msg.sources && msg.sources.length > 0 && (
                                <div className="mt-3 pt-2.5 border-t border-slate-200 dark:border-[#21262D] flex flex-wrap items-center gap-x-3 gap-y-1.5 text-xs">
                                  <span className="inline-flex items-center gap-1 text-slate-500 dark:text-[#8B949E] font-medium">
                                    <Globe className="w-3 h-3" />
                                    Fuentes:
                                  </span>
                                  {msg.sources
                                    .filter((s) => /^https?:\/\//i.test(s.url))
                                    .map((src) => (
                                      <a
                                        key={src.url}
                                        href={src.url}
                                        target="_blank"
                                        rel="noopener noreferrer"
                                        className="text-[#007D9C] dark:text-[#56C8E8] hover:underline truncate max-w-[260px]"
                                        title={src.url}
                                      >
                                        {src.title || src.url}
                                      </a>
                                    ))}
                                </div>
                              )}
                              <div className="mt-2 flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-slate-500 dark:text-[#8B949E] tabular-nums">
                                {msg.metrics && (
                                  <>
                                    <span>{msg.metrics.tokens} tokens</span>
                                    <span aria-hidden="true">·</span>
                                    <span>{msg.metrics.tokensPerSec} tok/s</span>
                                    <span aria-hidden="true">·</span>
                                    <span>{(msg.metrics.elapsedMs / 1000).toFixed(2)} s</span>
                                    <span aria-hidden="true">·</span>
                                  </>
                                )}
                                <button
                                  type="button"
                                  onClick={() => handleCopy(msg.id, msg.content)}
                                  className="inline-flex items-center gap-1 hover:text-slate-900 dark:hover:text-white transition-colors cursor-pointer"
                                >
                                  {copiedId === msg.id ? (
                                    <Check className="w-3.5 h-3.5 text-emerald-500" />
                                  ) : (
                                    <Copy className="w-3.5 h-3.5" />
                                  )}
                                  <span>{copiedId === msg.id ? 'Copiado' : 'Copiar'}</span>
                                </button>
                                <span aria-hidden="true">·</span>
                                <button
                                  type="button"
                                  onClick={() => onProposeFromMessage(msg)}
                                  className="hover:text-[#007D9C] dark:hover:text-[#56C8E8] transition-colors cursor-pointer"
                                >
                                  Guardar en memoria
                                </button>
                              </div>
                            </>
                          )}
                        </>
                      )}
                    </div>
                  </div>
                );
              })}
            </div>
          )}
        </div>

        {/* Pending memory confirmation prompt */}
        {draftMemory && (
          <div className="px-4 sm:px-6 py-3 border-t border-slate-200 dark:border-[#30363D] bg-slate-50 dark:bg-[#161B22]">
            <div className="max-w-3xl mx-auto space-y-2.5">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="text-xs font-semibold text-slate-900 dark:text-white">
                  ¿Guardar este error en memoria para no repetirlo?
                </div>
                <span className="text-[11px] text-slate-500 dark:text-[#8B949E]">
                  {draftMemory.source === 'assistant'
                    ? 'Sugerencia detectada'
                    : draftMemory.source === 'tool_call'
                      ? 'Solicitado por herramienta'
                      : 'Guardado manual'}
                </span>
              </div>

              <div className="grid grid-cols-1 sm:grid-cols-2 gap-2">
                <input
                  type="text"
                  value={draftMemory.error}
                  onChange={(e) => setDraftMemory({ ...draftMemory, error: e.target.value })}
                  placeholder="Error detectado"
                  className="rounded-md border border-slate-300 dark:border-[#30363D] bg-white dark:bg-[#0D1117] px-2.5 py-1.5 text-xs font-mono text-slate-900 dark:text-[#E6EDF3]"
                />
                <input
                  type="text"
                  value={draftMemory.context}
                  onChange={(e) => setDraftMemory({ ...draftMemory, context: e.target.value })}
                  placeholder="Contexto (opcional)"
                  className="rounded-md border border-slate-300 dark:border-[#30363D] bg-white dark:bg-[#0D1117] px-2.5 py-1.5 text-xs text-slate-900 dark:text-[#E6EDF3]"
                />
              </div>

              <textarea
                rows={2}
                value={draftMemory.solution}
                onChange={(e) => setDraftMemory({ ...draftMemory, solution: e.target.value })}
                placeholder="Solución o regla para evitarlo..."
                className="w-full rounded-md border border-slate-300 dark:border-[#30363D] bg-white dark:bg-[#0D1117] px-2.5 py-1.5 text-xs text-slate-900 dark:text-[#E6EDF3]"
              />

              <div className="flex items-center justify-end gap-2">
                <button
                  type="button"
                  onClick={onDismissPendingMemory}
                  className="px-3 py-1.5 rounded-md border border-slate-300 dark:border-[#30363D] text-xs font-medium text-slate-700 dark:text-[#C9D1D9] hover:bg-slate-200/50 dark:hover:bg-[#0D1117] cursor-pointer"
                >
                  Descartar
                </button>
                <button
                  type="button"
                  disabled={!draftMemory.error.trim() || !draftMemory.solution.trim()}
                  onClick={() => onConfirmPendingMemory(draftMemory)}
                  className="px-3 py-1.5 rounded-md bg-[#00ADD8] text-[#041820] text-xs font-semibold hover:bg-[#0099BF] disabled:opacity-40 cursor-pointer"
                >
                  Confirmar y guardar
                </button>
              </div>
            </div>
          </div>
        )}

        {/* Input composer */}
        <div className="px-4 sm:px-6 pb-4 pt-2 border-t border-slate-200 dark:border-[#21262D] bg-white dark:bg-[#0D1117]">
          <form
            onSubmit={(e) => {
              e.preventDefault();
              submit();
            }}
            className="max-w-3xl mx-auto"
          >
            <div className="flex items-end gap-2 rounded-xl border border-slate-300 dark:border-[#30363D] bg-slate-50 dark:bg-[#161B22] px-3 py-2 focus-within:border-[#00ADD8] transition-colors">
              <textarea
                ref={textareaRef}
                rows={1}
                value={input}
                onChange={(e) => {
                  setInput(e.target.value);
                  e.target.style.height = 'auto';
                  e.target.style.height = `${Math.min(e.target.scrollHeight, 160)}px`;
                }}
                onKeyDown={handleKeyDown}
                placeholder={
                  backend === 'local'
                    ? 'Escribe un mensaje, /buscar <tema> o /web <url> <pregunta>...'
                    : 'Escribe un mensaje, /buscar <tema> o /web <url> <pregunta>...'
                }
                className="flex-1 resize-none bg-transparent text-sm sm:text-[15px] leading-relaxed text-slate-900 dark:text-[#E6EDF3] placeholder:text-slate-400 dark:placeholder:text-[#6E7681] focus:outline-none py-1 max-h-40"
              />
              {isStreaming ? (
                <button
                  type="button"
                  onClick={onStopStreaming}
                  aria-label="Detener generación"
                  className="p-2 rounded-lg bg-slate-900 dark:bg-[#E6EDF3] text-white dark:text-[#0D1117] hover:opacity-90 transition-opacity shrink-0 cursor-pointer"
                >
                  <Square className="w-4 h-4 fill-current" />
                </button>
              ) : (
                <button
                  type="submit"
                  disabled={!input.trim()}
                  aria-label="Enviar mensaje"
                  className="p-2 rounded-lg bg-[#00ADD8] text-[#041820] hover:bg-[#0099BF] disabled:opacity-40 disabled:cursor-not-allowed transition-colors shrink-0 cursor-pointer"
                >
                  <ArrowUp className="w-4 h-4" />
                </button>
              )}
            </div>
            <div className="mt-1.5 flex items-center justify-between text-[12px] text-slate-500 dark:text-[#8B949E]">
              <span>
                {backend === 'local'
                  ? `Destino directo: ${llamaUrl}/v1/chat/completions`
                  : 'Simulación con respuesta en streaming SSE compatible con llama.cpp'}
              </span>
              <button
                type="button"
                onClick={() => onNavigate('inspector')}
                className="hover:text-slate-900 dark:hover:text-white transition-colors whitespace-nowrap shrink-0 cursor-pointer"
              >
                Ver tráfico SSE
              </button>
            </div>
          </form>
        </div>
      </div>

      {/* Tools drawer */}
      {activeDrawer === 'tools' && (
        <aside className="w-80 lg:w-96 shrink-0 border-l border-slate-200 dark:border-[#21262D] bg-slate-50 dark:bg-[#0B0F14] overflow-y-auto p-4 space-y-4">
          <div className="flex items-center justify-between gap-2">
            <div>
              <h3 className="text-sm font-semibold text-slate-900 dark:text-white">Herramientas</h3>
              <p className="text-[11px] text-slate-500 dark:text-[#8B949E] mt-0.5 tabular-nums">
                {toolStats.activeCount}/{toolStats.totalCount} activas · ~{toolStats.activeTokens} tok/turno
                {toolStats.savedTokens > 0 ? ` · ahorro ~${toolStats.savedTokens} tok` : ''}
              </p>
            </div>
            <button
              type="button"
              onClick={() => setActiveDrawer('none')}
              aria-label="Cerrar menú de herramientas"
              className="p-1 rounded text-slate-500 hover:text-slate-900 dark:hover:text-white cursor-pointer"
            >
              <X className="w-4 h-4" />
            </button>
          </div>

          <p className="text-xs leading-relaxed text-slate-600 dark:text-[#8B949E]">
            Activa solo lo que necesites para reducir tokens en cada mensaje. Los comandos{' '}
            <code className="font-mono text-[11px] text-slate-900 dark:text-[#E6EDF3]">/buscar</code> y{' '}
            <code className="font-mono text-[11px] text-slate-900 dark:text-[#E6EDF3]">/web</code>{' '}
            funcionan siempre aunque las herramientas automáticas estén apagadas.
          </p>

          <div className="flex items-center gap-2">
            <button
              type="button"
              onClick={() => updateTools({ ...ALL_ENABLED_TOOLS })}
              className="flex-1 px-2.5 py-1.5 rounded-md border border-slate-300 dark:border-[#30363D] text-xs font-medium text-slate-700 dark:text-[#C9D1D9] hover:bg-slate-100 dark:hover:bg-[#161B22] cursor-pointer"
            >
              Activar todas
            </button>
            <button
              type="button"
              onClick={() =>
                updateTools({
                  guardar_error: false,
                  buscar_errores: false,
                  buscar_web: false,
                  leer_pagina: false,
                })
              }
              className="flex-1 px-2.5 py-1.5 rounded-md border border-slate-300 dark:border-[#30363D] text-xs font-medium text-slate-700 dark:text-[#C9D1D9] hover:bg-slate-100 dark:hover:bg-[#161B22] cursor-pointer"
            >
              Apagar todas
            </button>
          </div>

          <div className="space-y-2.5">
            {TOOL_CATALOG.map((tool) => {
              const checked = params.enabledTools[tool.key];
              return (
                <label
                  key={tool.key}
                  className={`flex items-start justify-between gap-3 p-3 rounded-lg border transition-colors cursor-pointer ${
                    checked
                      ? 'border-[#00ADD8]/50 bg-[#00ADD8]/5'
                      : 'border-slate-200 dark:border-[#21262D] bg-white dark:bg-[#0D1117]'
                  }`}
                >
                  <div className="min-w-0">
                    <div className="text-xs font-semibold text-slate-900 dark:text-white flex items-center gap-2">
                      <span>{tool.label}</span>
                      <span className="font-mono font-normal text-[10px] text-slate-500 dark:text-[#8B949E] tabular-nums">
                        ~{tool.estimatedTokens} tok
                      </span>
                    </div>
                    <p className="mt-1 text-[11px] leading-relaxed text-slate-600 dark:text-[#8B949E]">
                      {tool.description}
                    </p>
                    <code className="mt-1 inline-block text-[10px] font-mono text-slate-500 dark:text-[#6E7681]">
                      {tool.key}
                    </code>
                  </div>
                  <input
                    type="checkbox"
                    checked={checked}
                    onChange={(e) =>
                      updateTools({
                        ...params.enabledTools,
                        [tool.key]: e.target.checked,
                      })
                    }
                    className="accent-[#00ADD8] w-4 h-4 mt-0.5 shrink-0"
                  />
                </label>
              );
            })}
          </div>
        </aside>
      )}

      {/* Commands reference drawer */}
      {activeDrawer === 'commands' && (
        <aside className="w-80 lg:w-96 shrink-0 border-l border-slate-200 dark:border-[#21262D] bg-slate-50 dark:bg-[#0B0F14] overflow-y-auto p-4 space-y-5">
          <div className="flex items-center justify-between gap-2">
            <div>
              <h3 className="text-sm font-semibold text-slate-900 dark:text-white">Menú de comandos</h3>
              <p className="text-[11px] text-slate-500 dark:text-[#8B949E] mt-0.5">
                Guía completa de uso en web y CLI Go
              </p>
            </div>
            <button
              type="button"
              onClick={() => setActiveDrawer('none')}
              aria-label="Cerrar menú de comandos"
              className="p-1 rounded text-slate-500 hover:text-slate-900 dark:hover:text-white cursor-pointer"
            >
              <X className="w-4 h-4" />
            </button>
          </div>

          {COMMAND_CATEGORIES.map((category) => {
            const items = COMMAND_CATALOG.filter((c) => c.category === category);
            return (
              <div key={category} className="space-y-2">
                <h4 className="text-[11px] font-semibold uppercase tracking-wide text-slate-500 dark:text-[#8B949E]">
                  {category}
                </h4>
                <div className="space-y-2">
                  {items.map((cmd) => (
                    <div
                      key={cmd.syntax}
                      className="rounded-lg border border-slate-200 dark:border-[#21262D] bg-white dark:bg-[#0D1117] p-3 space-y-1.5"
                    >
                      <div className="flex items-start justify-between gap-2">
                        <code className="text-xs font-mono font-semibold text-[#007D9C] dark:text-[#56C8E8] break-all">
                          {cmd.syntax}
                        </code>
                        <span className="text-[10px] text-slate-400 dark:text-[#6E7681] whitespace-nowrap shrink-0">
                          {cmd.scope}
                        </span>
                      </div>
                      <p className="text-[11px] leading-relaxed text-slate-600 dark:text-[#8B949E]">
                        {cmd.description}
                      </p>
                      {cmd.example && (
                        <p className="text-[10px] font-mono text-slate-500 dark:text-[#6E7681] break-all">
                          Ej: {cmd.example}
                        </p>
                      )}
                      {cmd.insertText && (
                        <button
                          type="button"
                          onClick={() => {
                            const txt = cmd.insertText!;
                            if (txt === '/herramientas') {
                              setActiveDrawer('tools');
                            } else if (txt === '/ayuda') {
                              setActiveDrawer('commands');
                            } else {
                              setInput(txt);
                              textareaRef.current?.focus();
                              setActiveDrawer('none');
                            }
                          }}
                          className="mt-1 inline-flex items-center text-[11px] font-medium text-[#007D9C] dark:text-[#56C8E8] hover:underline cursor-pointer"
                        >
                          {cmd.insertText === '/herramientas' ? 'Abrir herramientas' : cmd.insertText === '/ayuda' ? 'Ya estás aquí' : 'Insertar en el chat'}
                        </button>
                      )}
                    </div>
                  ))}
                </div>
              </div>
            );
          })}
        </aside>
      )}

      {/* Collapsible parameters panel */}
      {activeDrawer === 'settings' && (
        <aside className="w-72 lg:w-80 shrink-0 border-l border-slate-200 dark:border-[#21262D] bg-slate-50 dark:bg-[#0B0F14] overflow-y-auto p-4 space-y-5">
          <div className="flex items-center justify-between">
            <h3 className="text-sm font-semibold text-slate-900 dark:text-white">Parámetros</h3>
            <button
              type="button"
              onClick={() => setActiveDrawer('none')}
              aria-label="Cerrar panel de parámetros"
              className="p-1 rounded text-slate-500 hover:text-slate-900 dark:hover:text-white cursor-pointer"
            >
              <X className="w-4 h-4" />
            </button>
          </div>

          {backend === 'local' && (
            <div className="space-y-3 pb-4 border-b border-slate-200 dark:border-[#21262D]">
              <label className="block text-xs font-medium text-slate-700 dark:text-[#C9D1D9]">
                URL de llama-server
                <input
                  type="url"
                  value={llamaUrl}
                  onChange={(e) => onChangeLlamaUrl(e.target.value)}
                  placeholder="http://127.0.0.1:8080"
                  className="mt-1.5 w-full rounded-md border border-slate-300 dark:border-[#30363D] bg-white dark:bg-[#161B22] px-2.5 py-1.5 text-xs font-mono text-slate-900 dark:text-[#E6EDF3]"
                />
              </label>

              <button
                type="button"
                onClick={onProbeLocal}
                disabled={localStatus === 'checking'}
                className="w-full inline-flex items-center justify-center gap-2 px-3 py-1.5 rounded-md border border-slate-300 dark:border-[#30363D] text-xs font-medium text-slate-800 dark:text-[#E6EDF3] hover:bg-slate-100 dark:hover:bg-[#161B22] disabled:opacity-60 transition-colors cursor-pointer"
              >
                <RefreshCw className={`w-3.5 h-3.5 ${localStatus === 'checking' ? 'animate-spin' : ''}`} />
                <span>{localStatus === 'checking' ? 'Comprobando...' : 'Probar conexión'}</span>
              </button>

              <p className="text-xs text-slate-500 dark:text-[#8B949E]">Estado: {connectionLabel}</p>

              {localModels.length > 0 && (
                <label className="block text-xs font-medium text-slate-700 dark:text-[#C9D1D9]">
                  Modelo detectado
                  <select
                    value={localModel}
                    onChange={(e) => onChangeLocalModel(e.target.value)}
                    className="mt-1.5 w-full rounded-md border border-slate-300 dark:border-[#30363D] bg-white dark:bg-[#161B22] px-2.5 py-1.5 text-xs font-mono text-slate-900 dark:text-[#E6EDF3]"
                  >
                    {localModels.map((m) => (
                      <option key={m} value={m}>
                        {m}
                      </option>
                    ))}
                  </select>
                </label>
              )}
            </div>
          )}

          <label className="block text-xs font-medium text-slate-700 dark:text-[#C9D1D9]">
            Prompt del sistema
            <textarea
              rows={4}
              value={params.systemPrompt}
              onChange={(e) => onChangeParams({ ...params, systemPrompt: e.target.value })}
              className="mt-1.5 w-full rounded-md border border-slate-300 dark:border-[#30363D] bg-white dark:bg-[#161B22] px-2.5 py-2 text-xs leading-relaxed text-slate-900 dark:text-[#E6EDF3]"
            />
          </label>

          <div className="space-y-4">
            <div>
              <div className="flex justify-between text-xs text-slate-700 dark:text-[#C9D1D9] mb-1">
                <span>Temperatura</span>
                <span className="font-mono tabular-nums">{params.temperature.toFixed(2)}</span>
              </div>
              <input
                type="range"
                min={0}
                max={2}
                step={0.05}
                value={params.temperature}
                onChange={(e) => onChangeParams({ ...params, temperature: Number(e.target.value) })}
                className="w-full accent-[#00ADD8]"
              />
            </div>

            <div>
              <div className="flex justify-between text-xs text-slate-700 dark:text-[#C9D1D9] mb-1">
                <span>Top P</span>
                <span className="font-mono tabular-nums">{params.topP.toFixed(2)}</span>
              </div>
              <input
                type="range"
                min={0.1}
                max={1}
                step={0.05}
                value={params.topP}
                onChange={(e) => onChangeParams({ ...params, topP: Number(e.target.value) })}
                className="w-full accent-[#00ADD8]"
              />
            </div>

            <div>
              <div className="flex justify-between text-xs text-slate-700 dark:text-[#C9D1D9] mb-1">
                <span>Max tokens</span>
                <span className="font-mono tabular-nums">{params.maxTokens}</span>
              </div>
              <input
                type="range"
                min={128}
                max={4096}
                step={128}
                value={params.maxTokens}
                onChange={(e) => onChangeParams({ ...params, maxTokens: Number(e.target.value) })}
                className="w-full accent-[#00ADD8]"
              />
            </div>

            <div>
              <div className="flex justify-between text-xs text-slate-700 dark:text-[#C9D1D9] mb-1">
                <span>Penalización de repetición</span>
                <span className="font-mono tabular-nums">{params.repeatPenalty.toFixed(2)}</span>
              </div>
              <input
                type="range"
                min={1}
                max={1.5}
                step={0.05}
                value={params.repeatPenalty}
                onChange={(e) => onChangeParams({ ...params, repeatPenalty: Number(e.target.value) })}
                className="w-full accent-[#00ADD8]"
              />
            </div>

            <label className="flex items-center justify-between text-xs text-slate-700 dark:text-[#C9D1D9] cursor-pointer">
              <span>Streaming SSE (llama.cpp)</span>
              <input
                type="checkbox"
                checked={params.stream}
                onChange={(e) => onChangeParams({ ...params, stream: e.target.checked })}
                className="accent-[#00ADD8] w-4 h-4"
              />
            </label>

            <button
              type="button"
              onClick={onResetToCharla}
              className="w-full mt-2 px-3 py-2 rounded-md border border-slate-300 dark:border-[#30363D] text-xs font-medium text-slate-700 dark:text-[#C9D1D9] hover:bg-slate-100 dark:hover:bg-[#161B22] transition-colors cursor-pointer"
            >
              Restablecer ajustes (Charla)
            </button>
          </div>
          {backend === 'gemini' && (
            <p className="text-[11px] leading-relaxed text-slate-500 dark:text-[#8B949E]">
              Los controles de muestreo se envían al conectar con llama.cpp local y también se reflejan en el Inspector API.
            </p>
          )}
        </aside>
      )}
    </div>
  );
};
