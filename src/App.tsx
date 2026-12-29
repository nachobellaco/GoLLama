import React, { useEffect, useMemo, useRef, useState } from 'react';
import {
  Activity,
  BookMarked,
  Code2,
  Download,
  Menu,
  MessageSquare,
  Moon,
  Plus,
  Sun,
  Terminal,
  Trash2,
  X,
} from 'lucide-react';
import {
  CapturedWireExchange,
  ChatBackendMode,
  ChatMessage,
  ChatProfileId,
  Conversation,
  GenerationParams,
  GoProjectConfig,
  LocalConnectionStatus,
  MemoryEntry,
  PendingMemoryProposal,
  ProfileSettings,
  WebSource,
  WorkspaceView,
} from './types';
import { DEFAULT_GO_CONFIG, generateGoProject } from './lib/goProjectGenerator';
import { downloadProjectZip } from './lib/downloadZip';
import { fetchWebPage, probeLocalLlama, searchWeb, streamChatCompletion } from './lib/chatClient';
import { formatMemoriesForSystemPrompt } from './lib/memoryUtils';
import { ALL_ENABLED_TOOLS, DEFAULT_ENABLED_TOOLS_CHARLA } from './lib/catalog';
import { ChatView } from './components/ChatView';
import { MemoryView } from './components/MemoryView';
import { CodeExplorerView } from './components/CodeExplorerView';
import { CommandsView } from './components/CommandsView';
import { InspectorView } from './components/InspectorView';

const STORAGE_KEYS = {
  conversations: 'gollama_conversations_v1',
  goConfig: 'gollama_config_v1',
  customFiles: 'gollama_custom_files_v1',
  params: 'gollama_params_v1',
  theme: 'gollama_theme_v1',
  memories: 'gollama_memories_v1',
  profiles: 'gollama_profiles_v1',
  activeProfile: 'gollama_active_profile_v1',
};

const DEFAULT_PROFILES: Record<ChatProfileId, ProfileSettings> = {
  charla: {
    id: 'charla',
    label: 'Charla',
    model: '',
    temperature: 0.55,
    topP: 0.85,
    maxTokens: 1024,
    repeatPenalty: 1.1,
    enableTools: true,
    enabledTools: { ...DEFAULT_ENABLED_TOOLS_CHARLA },
    systemPrompt:
      'Eres un asistente local amable, claro y directo. Responde siempre en español. Si hay hechos confirmados del usuario en memoria, úsalos exactamente sin inventar datos distintos.',
  },
  programador: {
    id: 'programador',
    label: 'Programador',
    model: '',
    temperature: 0.2,
    topP: 0.9,
    maxTokens: 2048,
    repeatPenalty: 1.05,
    enableTools: true,
    enabledTools: { ...ALL_ENABLED_TOOLS },
    systemPrompt:
      'Eres un ingeniero de software senior experto en Go, llama.cpp y arquitectura limpia. Responde en español con código completo, idiomático, seguro y sin rodeos. Explica solo lo esencial y evita repetir errores guardados en memoria.',
  },
  agente: {
    id: 'agente',
    label: 'Agente',
    model: '',
    temperature: 0.15,
    topP: 0.8,
    maxTokens: 2048,
    repeatPenalty: 1.1,
    enableTools: true,
    enabledTools: { ...ALL_ENABLED_TOOLS },
    systemPrompt:
      'Eres un agente técnico preciso y metódico. Responde en español en pasos breves y accionables. Verifica la memoria cuando corresponda, usa buscar_web o leer_pagina si el usuario pide datos externos o una URL, propón guardar errores con solución usando guardar_error (nunca sin confirmación del usuario) y jamás inventes hechos ni resultados.',
  },
};

const DEFAULT_PARAMS: GenerationParams = {
  temperature: DEFAULT_PROFILES.charla.temperature,
  topP: DEFAULT_PROFILES.charla.topP,
  maxTokens: DEFAULT_PROFILES.charla.maxTokens,
  repeatPenalty: DEFAULT_PROFILES.charla.repeatPenalty,
  stream: true,
  useMemory: true,
  useWebSearch: false,
  enabledTools: { ...DEFAULT_ENABLED_TOOLS_CHARLA },
  systemPrompt: DEFAULT_PROFILES.charla.systemPrompt,
};

function createEmptyConversation(): Conversation {
  const now = Date.now();
  return {
    id: `conv-${now}-${Math.random().toString(36).slice(2, 7)}`,
    title: 'Nueva conversación',
    createdAt: now,
    updatedAt: now,
    messages: [],
  };
}

function loadFromStorage<T>(key: string, fallback: T): T {
  try {
    const raw = localStorage.getItem(key);
    if (!raw) return fallback;
    return JSON.parse(raw) as T;
  } catch {
    return fallback;
  }
}

const VIEW_META: Record<WorkspaceView, { label: string; breadcrumb: string }> = {
  chat: { label: 'Chat', breadcrumb: 'Chat' },
  memory: { label: 'Memoria', breadcrumb: 'Memoria de errores' },
  code: { label: 'Código Go', breadcrumb: 'Código Go' },
  commands: { label: 'Comandos', breadcrumb: 'Comandos de arranque' },
  inspector: { label: 'Inspector API', breadcrumb: 'Inspector SSE' },
};

export default function App() {
  const [view, setView] = useState<WorkspaceView>('chat');
  const [sidebarOpen, setSidebarOpen] = useState(false);
  const [darkMode, setDarkMode] = useState<boolean>(() => {
    const saved = loadFromStorage<string | null>(STORAGE_KEYS.theme, null);
    return saved !== 'light';
  });

  const [goConfig, setGoConfig] = useState<GoProjectConfig>(() => ({
    ...DEFAULT_GO_CONFIG,
    ...loadFromStorage<Partial<GoProjectConfig>>(STORAGE_KEYS.goConfig, {}),
  }));

  const [customFiles, setCustomFiles] = useState<Record<string, { content: string; description?: string }>>(() =>
    loadFromStorage(STORAGE_KEYS.customFiles, {})
  );

  const [conversations, setConversations] = useState<Conversation[]>(() => {
    const saved = loadFromStorage<Conversation[]>(STORAGE_KEYS.conversations, []);
    return saved.length > 0 ? saved : [createEmptyConversation()];
  });
  const [activeConvId, setActiveConvId] = useState<string>(() => conversations[0]?.id ?? '');

  const [backend, setBackend] = useState<ChatBackendMode>('gemini');
  const [geminiModel, setGeminiModel] = useState<'gemini-helium' | 'gemini-3.5-flash-lite'>('gemini-helium');
  const [localModels, setLocalModels] = useState<string[]>([]);
  const [localModel, setLocalModel] = useState<string>('');
  const [localStatus, setLocalStatus] = useState<LocalConnectionStatus>('idle');
  const [localError, setLocalError] = useState<string | null>(null);
  const [profiles, setProfiles] = useState<Record<ChatProfileId, ProfileSettings>>(() => {
    const saved = loadFromStorage<Partial<Record<ChatProfileId, ProfileSettings>>>(STORAGE_KEYS.profiles, {});
    return {
      charla: { ...DEFAULT_PROFILES.charla, ...saved.charla },
      programador: { ...DEFAULT_PROFILES.programador, ...saved.programador },
      agente: { ...DEFAULT_PROFILES.agente, ...saved.agente },
    };
  });
  const [activeProfile, setActiveProfile] = useState<ChatProfileId>(() => {
    const saved = loadFromStorage<ChatProfileId>(STORAGE_KEYS.activeProfile, 'charla');
    return saved === 'programador' || saved === 'agente' ? saved : 'charla';
  });
  const [params, setParams] = useState<GenerationParams>(() => {
    const saved = loadFromStorage<Partial<GenerationParams>>(STORAGE_KEYS.params, {});
    return {
      ...DEFAULT_PARAMS,
      ...saved,
      enabledTools: {
        ...DEFAULT_ENABLED_TOOLS_CHARLA,
        ...(saved.enabledTools ?? {}),
      },
    };
  });

  const [isStreaming, setIsStreaming] = useState(false);
  const [exchanges, setExchanges] = useState<CapturedWireExchange[]>([]);
  const [memories, setMemories] = useState<MemoryEntry[]>(() =>
    loadFromStorage<MemoryEntry[]>(STORAGE_KEYS.memories, [])
  );
  const [pendingMemory, setPendingMemory] = useState<PendingMemoryProposal | null>(null);
  const [zipNotice, setZipNotice] = useState(false);
  const abortRef = useRef<AbortController | null>(null);

  // Sync dark mode class on <html>
  useEffect(() => {
    const root = document.documentElement;
    if (darkMode) root.classList.add('dark');
    else root.classList.remove('dark');
    try {
      localStorage.setItem(STORAGE_KEYS.theme, JSON.stringify(darkMode ? 'dark' : 'light'));
    } catch {
      // Ignore storage quota errors
    }
  }, [darkMode]);

  useEffect(() => {
    try {
      localStorage.setItem(STORAGE_KEYS.conversations, JSON.stringify(conversations));
    } catch {
      // Ignore
    }
  }, [conversations]);

  useEffect(() => {
    try {
      localStorage.setItem(STORAGE_KEYS.goConfig, JSON.stringify(goConfig));
    } catch {
      // Ignore
    }
  }, [goConfig]);

  useEffect(() => {
    try {
      localStorage.setItem(STORAGE_KEYS.customFiles, JSON.stringify(customFiles));
    } catch {
      // Ignore
    }
  }, [customFiles]);

  useEffect(() => {
    try {
      localStorage.setItem(STORAGE_KEYS.params, JSON.stringify(params));
    } catch {
      // Ignore
    }
  }, [params]);

  useEffect(() => {
    try {
      localStorage.setItem(STORAGE_KEYS.memories, JSON.stringify(memories));
    } catch {
      // Ignore
    }
  }, [memories]);

  useEffect(() => {
    try {
      localStorage.setItem(STORAGE_KEYS.profiles, JSON.stringify(profiles));
      localStorage.setItem(STORAGE_KEYS.activeProfile, JSON.stringify(activeProfile));
    } catch {
      // Ignore
    }
  }, [profiles, activeProfile]);

  const handleChangeParams = (next: GenerationParams) => {
    setParams(next);
    setProfiles((prev) => ({
      ...prev,
      [activeProfile]: {
        ...prev[activeProfile],
        temperature: next.temperature,
        topP: next.topP,
        maxTokens: next.maxTokens,
        repeatPenalty: next.repeatPenalty,
        systemPrompt: next.systemPrompt,
        enableTools: next.enabledTools.guardar_error || next.enabledTools.buscar_errores,
        enabledTools: { ...next.enabledTools },
      },
    }));
  };

  const handleChangeProfile = (nextId: ChatProfileId) => {
    const target = profiles[nextId];
    const nextTools = target.enabledTools ?? DEFAULT_PROFILES[nextId].enabledTools ?? DEFAULT_ENABLED_TOOLS_CHARLA;
    setActiveProfile(nextId);
    setParams((prev) => ({
      ...prev,
      temperature: target.temperature,
      topP: target.topP,
      maxTokens: target.maxTokens,
      repeatPenalty: target.repeatPenalty,
      systemPrompt: target.systemPrompt,
      enabledTools: { ...nextTools },
      useMemory: nextTools.guardar_error || nextTools.buscar_errores,
      useWebSearch: nextTools.buscar_web || nextTools.leer_pagina,
    }));
    if (target.model) {
      setLocalModel(target.model);
    }
  };

  const handleResetToCharla = () => {
    setProfiles({
      charla: { ...DEFAULT_PROFILES.charla, enabledTools: { ...DEFAULT_ENABLED_TOOLS_CHARLA } },
      programador: { ...DEFAULT_PROFILES.programador, enabledTools: { ...ALL_ENABLED_TOOLS } },
      agente: { ...DEFAULT_PROFILES.agente, enabledTools: { ...ALL_ENABLED_TOOLS } },
    });
    setActiveProfile('charla');
    setParams({ ...DEFAULT_PARAMS, enabledTools: { ...DEFAULT_ENABLED_TOOLS_CHARLA } });
  };

  const generatedFiles = useMemo(
    () => generateGoProject(goConfig, customFiles),
    [goConfig, customFiles]
  );

  const customFilePaths = useMemo(() => new Set(Object.keys(customFiles)), [customFiles]);

  const activeConversation =
    conversations.find((c) => c.id === activeConvId) ?? conversations[0];

  const handleNewConversation = () => {
    const fresh = createEmptyConversation();
    setConversations((prev) => [fresh, ...prev]);
    setActiveConvId(fresh.id);
    setView('chat');
    setSidebarOpen(false);
  };

  const handleDeleteConversation = (id: string) => {
    setConversations((prev) => {
      const next = prev.filter((c) => c.id !== id);
      if (next.length === 0) {
        const fresh = createEmptyConversation();
        setActiveConvId(fresh.id);
        return [fresh];
      }
      if (id === activeConvId) {
        setActiveConvId(next[0].id);
      }
      return next;
    });
  };

  const handleProbeLocal = async () => {
    setLocalStatus('checking');
    setLocalError(null);
    const res = await probeLocalLlama(goConfig.llamaUrl);
    if (res.ok) {
      setLocalStatus('connected');
      setLocalModels(res.models);
      if (res.models.length > 0 && !res.models.includes(localModel)) {
        setLocalModel(res.models[0]);
      }
    } else {
      setLocalStatus('error');
      setLocalError(res.error ?? 'No se pudo conectar a llama-server.');
    }
  };

  const handleSendMessage = async (text: string) => {
    const convId = activeConversation.id;
    const now = Date.now();
    const userMsg: ChatMessage = {
      id: `u-${now}`,
      role: 'user',
      content: text,
      createdAt: now,
    };
    const assistantMsgId = `a-${now + 1}`;
    const placeholderMsg: ChatMessage = {
      id: assistantMsgId,
      role: 'assistant',
      content: '',
      createdAt: now + 1,
    };

    const priorMessages = [...activeConversation.messages, userMsg];

    setConversations((prev) =>
      prev.map((c) => {
        if (c.id !== convId) return c;
        const isFirst = c.messages.length === 0;
        const title = isFirst ? (text.length > 42 ? `${text.slice(0, 42)}...` : text) : c.title;
        return {
          ...c,
          title,
          updatedAt: now,
          messages: [...c.messages, userMsg, placeholderMsg],
        };
      })
    );

    const controller = new AbortController();
    abortRef.current = controller;
    setIsStreaming(true);

    try {
      const trimmed = text.trim();
      let requestMessages = priorMessages;
      let gatheredSources: WebSource[] = [];

      if (backend === 'local') {
        if (/^\/buscar\s+/i.test(trimmed)) {
          const query = trimmed.replace(/^\/buscar\s+/i, '').trim();
          const results = await searchWeb(query, 5);
          gatheredSources = results.map((r) => ({ title: r.title, url: r.url }));
          const formatted =
            results.length === 0
              ? `Búsqueda web para "${query}": no se encontraron resultados.`
              : `Resultados de búsqueda web para "${query}":\n` +
                results
                  .map((r, i) => `${i + 1}. ${r.title}\n   URL: ${r.url}\n   Resumen: ${r.snippet}`)
                  .join('\n');
          requestMessages = [
            ...activeConversation.messages,
            { ...userMsg, content: `Pregunta del usuario: ${query}\n\n${formatted}\n\nUsa estos datos para responder con precisión.` },
          ];
        } else if (/^\/web\s+/i.test(trimmed)) {
          const rest = trimmed.replace(/^\/web\s+/i, '').trim();
          const spaceIdx = rest.indexOf(' ');
          const targetUrl = spaceIdx === -1 ? rest : rest.slice(0, spaceIdx);
          const question =
            spaceIdx === -1 || !rest.slice(spaceIdx + 1).trim()
              ? 'Resume los datos principales de esta página en español.'
              : rest.slice(spaceIdx + 1).trim();
          const page = await fetchWebPage(targetUrl);
          gatheredSources = [{ title: page.title || page.url, url: page.url }];
          requestMessages = [
            ...activeConversation.messages,
            {
              ...userMsg,
              content: `Indicación del usuario: ${question}\n\nContenido extraído de ${page.url}:\n\n${page.text}\n\nResponde basándote en el texto anterior.`,
            },
          ];
        } else if (params.enabledTools.buscar_web) {
          const results = await searchWeb(trimmed, 5);
          if (results.length > 0) {
            gatheredSources = results.map((r) => ({ title: r.title, url: r.url }));
            const formatted = results
              .map((r, i) => `${i + 1}. ${r.title}\n   URL: ${r.url}\n   Resumen: ${r.snippet}`)
              .join('\n');
            requestMessages = [
              ...activeConversation.messages,
              {
                ...userMsg,
                content: `${text}\n\nResultados de búsqueda web:\n${formatted}\n\nUsa estos datos si son relevantes y cita las fuentes.`,
              },
            ];
          }
        }
      }

      const memorySuffix =
        params.enabledTools.buscar_errores && memories.length > 0
          ? formatMemoriesForSystemPrompt(memories, text)
          : '';
      const effectiveParams: GenerationParams = memorySuffix
        ? { ...params, systemPrompt: `${params.systemPrompt}${memorySuffix}` }
        : params;

      const result = await streamChatCompletion({
        backend,
        llamaUrl: goConfig.llamaUrl,
        localModel,
        geminiModel,
        messages: requestMessages,
        params: effectiveParams,
        signal: controller.signal,
        callbacks: {
          onDelta: (delta) => {
            setConversations((prev) =>
              prev.map((c) =>
                c.id !== convId
                  ? c
                  : {
                      ...c,
                      messages: c.messages.map((m) =>
                        m.id === assistantMsgId ? { ...m, content: m.content + delta } : m
                      ),
                    }
              )
            );
          },
        },
      });

      const finalSources = result.sources && result.sources.length > 0 ? result.sources : gatheredSources;

      setExchanges((prev) => [result.exchange, ...prev].slice(0, 30));

      setConversations((prev) =>
        prev.map((c) =>
          c.id !== convId
            ? c
            : {
                ...c,
                updatedAt: Date.now(),
                messages: c.messages.map((m) =>
                  m.id === assistantMsgId
                    ? {
                        ...m,
                        content: result.fullText,
                        sources: finalSources.length > 0 ? finalSources : undefined,
                        metrics: {
                          tokens: result.tokens,
                          elapsedMs: result.elapsedMs,
                          ttftMs: result.ttftMs,
                          tokensPerSec: result.tokensPerSec,
                          model: result.model,
                          backend,
                        },
                      }
                    : m
                ),
              }
        )
      );

      // Ask backend whether this turn contains a reusable error+solution.
      // Never auto-save: only open a confirmation card for the user.
      if (params.enabledTools.guardar_error && result.fullText.trim().length > 20) {
        fetch('/api/memory/suggest', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({
            userMessage: text,
            assistantMessage: result.fullText,
            existingErrors: memories.map((m) => m.error),
          }),
        })
          .then((r) => (r.ok ? r.json() : null))
          .then((data: { shouldSave?: boolean; entry?: { context: string; error: string; solution: string; tags: string[] } } | null) => {
            if (data?.shouldSave && data.entry) {
              setPendingMemory({
                id: `prop-${Date.now()}`,
                messageId: assistantMsgId,
                context: data.entry.context,
                error: data.entry.error,
                solution: data.entry.solution,
                tags: data.entry.tags,
                source: 'assistant',
              });
            }
          })
          .catch(() => {
            // Silent optional suggestion
          });
      }
    } catch (err) {
      if (err instanceof DOMException && err.name === 'AbortError') {
        return;
      }
      const message =
        err instanceof Error ? err.message : 'Ocurrió un error al generar la respuesta.';
      const maybeExchange = (err as { exchange?: CapturedWireExchange }).exchange;
      if (maybeExchange) {
        setExchanges((prev) => [maybeExchange, ...prev].slice(0, 30));
      }
      setConversations((prev) =>
        prev.map((c) =>
          c.id !== convId
            ? c
            : {
                ...c,
                messages: c.messages.map((m) =>
                  m.id === assistantMsgId ? { ...m, content: message, error: true } : m
                ),
              }
        )
      );
    } finally {
      setIsStreaming(false);
      abortRef.current = null;
    }
  };

  const handleStopStreaming = () => {
    abortRef.current?.abort();
    setIsStreaming(false);
  };

  const handleDownloadZip = async () => {
    await downloadProjectZip(generatedFiles, 'gollama');
    setZipNotice(true);
    setTimeout(() => setZipNotice(false), 2000);
  };

  const handleApplyCustomFile = (path: string, content: string, description: string) => {
    setCustomFiles((prev) => ({
      ...prev,
      [path]: { content, description },
    }));
  };

  const handleResetCustomFile = (path: string) => {
    setCustomFiles((prev) => {
      const next = { ...prev };
      delete next[path];
      return next;
    });
  };

  const handleAddMemory = (entry: { context: string; error: string; solution: string; tags: string[] }) => {
    const now = Date.now();
    setMemories((prev) => {
      const existingIdx = prev.findIndex(
        (m) => m.error.toLowerCase() === entry.error.toLowerCase()
      );
      if (existingIdx >= 0) {
        const updated = [...prev];
        updated[existingIdx] = {
          ...updated[existingIdx],
          context: entry.context || updated[existingIdx].context,
          solution: entry.solution,
          tags: entry.tags.length > 0 ? entry.tags : updated[existingIdx].tags,
          hits: updated[existingIdx].hits + 1,
          updatedAt: now,
        };
        return updated;
      }
      const next: MemoryEntry = {
        id: `err-${now}-${Math.random().toString(36).slice(2, 6)}`,
        context: entry.context,
        error: entry.error,
        solution: entry.solution,
        tags: entry.tags,
        hits: 1,
        createdAt: now,
        updatedAt: now,
      };
      return [next, ...prev];
    });
  };

  const handleConfirmPendingMemory = (proposal: PendingMemoryProposal) => {
    handleAddMemory({
      context: proposal.context.trim(),
      error: proposal.error.trim(),
      solution: proposal.solution.trim(),
      tags: proposal.tags,
    });
    setPendingMemory(null);
  };

  const handleProposeFromMessage = (msg: ChatMessage) => {
    const idx = activeConversation.messages.findIndex((m) => m.id === msg.id);
    const prevUser = idx > 0 ? activeConversation.messages[idx - 1] : null;
    setPendingMemory({
      id: `manual-${Date.now()}`,
      messageId: msg.id,
      context: prevUser?.role === 'user' ? prevUser.content.slice(0, 80) : '',
      error: prevUser?.role === 'user' ? prevUser.content.slice(0, 120) : '',
      solution: msg.content.slice(0, 400),
      tags: ['go', 'llama.cpp'],
      source: 'manual',
    });
  };

  const handleDeleteMemory = (id: string) => {
    setMemories((prev) => prev.filter((m) => m.id !== id));
  };

  const handleImportMemories = (imported: MemoryEntry[]) => {
    setMemories((prev) => {
      const byError = new Map(prev.map((m) => [m.error.toLowerCase(), m]));
      for (const item of imported) {
        byError.set(item.error.toLowerCase(), item);
      }
      return Array.from(byError.values()).sort((a, b) => b.updatedAt - a.updatedAt);
    });
  };

  const navItems: Array<{ id: WorkspaceView; label: string; icon: React.ComponentType<{ className?: string }> }> = [
    { id: 'chat', label: 'Chat', icon: MessageSquare },
    { id: 'memory', label: 'Memoria', icon: BookMarked },
    { id: 'code', label: 'Código Go', icon: Code2 },
    { id: 'commands', label: 'Comandos', icon: Terminal },
    { id: 'inspector', label: 'Inspector API', icon: Activity },
  ];

  const sidebarContent = (
    <div className="flex h-full flex-col bg-slate-50 dark:bg-[#0B0F14] border-r border-slate-200 dark:border-[#21262D]">
      {/* Brand */}
      <div className="h-14 px-5 flex items-center justify-between border-b border-slate-200 dark:border-[#21262D] shrink-0">
        <span className="text-base font-bold tracking-tight text-slate-900 dark:text-white whitespace-nowrap shrink-0">
          GoLlama
        </span>
        <button
          type="button"
          onClick={() => setSidebarOpen(false)}
          aria-label="Cerrar menú lateral"
          className="lg:hidden p-1 text-slate-500 hover:text-slate-900 dark:hover:text-white cursor-pointer"
        >
          <X className="w-5 h-5" />
        </button>
      </div>

      {/* Primary Navigation */}
      <nav className="p-3 space-y-1 border-b border-slate-200 dark:border-[#21262D]" aria-label="Navegación principal">
        {navItems.map((item) => {
          const Icon = item.icon;
          const active = view === item.id;
          return (
            <button
              key={item.id}
              type="button"
              onClick={() => {
                setView(item.id);
                setSidebarOpen(false);
              }}
              className={`w-full flex items-center gap-2.5 px-3 py-2 rounded-lg text-sm font-medium transition-colors whitespace-nowrap shrink-0 cursor-pointer ${
                active
                  ? 'bg-[#00ADD8]/12 text-[#007D9C] dark:text-[#56C8E8]'
                  : 'text-slate-700 dark:text-[#C9D1D9] hover:bg-slate-200/60 dark:hover:bg-[#161B22]'
              }`}
            >
              <Icon className="w-4 h-4 shrink-0" />
              <span>{item.label}</span>
            </button>
          );
        })}
      </nav>

      {/* Conversations list */}
      <div className="flex-1 min-h-0 flex flex-col overflow-hidden">
        <div className="px-4 pt-3 pb-2 flex items-center justify-between">
          <span className="text-xs font-medium text-slate-500 dark:text-[#8B949E]">
            Conversaciones
          </span>
          <button
            type="button"
            onClick={handleNewConversation}
            aria-label="Nueva conversación"
            className="p-1 rounded hover:bg-slate-200/70 dark:hover:bg-[#161B22] text-slate-600 dark:text-[#8B949E] hover:text-slate-900 dark:hover:text-white cursor-pointer"
          >
            <Plus className="w-4 h-4" />
          </button>
        </div>

        <div className="flex-1 overflow-y-auto px-2 pb-3 space-y-0.5">
          {conversations.map((conv) => {
            const isActive = view === 'chat' && conv.id === activeConversation.id;
            return (
              <div
                key={conv.id}
                className={`group flex items-center justify-between gap-1 rounded-md px-2.5 py-2 text-xs transition-colors ${
                  isActive
                    ? 'bg-slate-200/80 dark:bg-[#161B22] text-slate-900 dark:text-white font-medium'
                    : 'text-slate-600 dark:text-[#8B949E] hover:bg-slate-200/40 dark:hover:bg-[#161B22]/60 hover:text-slate-900 dark:hover:text-[#E6EDF3]'
                }`}
              >
                <button
                  type="button"
                  onClick={() => {
                    setActiveConvId(conv.id);
                    setView('chat');
                    setSidebarOpen(false);
                  }}
                  className="flex-1 text-left truncate cursor-pointer"
                >
                  {conv.title}
                </button>
                <button
                  type="button"
                  onClick={() => handleDeleteConversation(conv.id)}
                  aria-label="Eliminar conversación"
                  className="opacity-0 group-hover:opacity-100 focus:opacity-100 p-0.5 text-slate-400 hover:text-rose-500 transition-opacity cursor-pointer"
                >
                  <Trash2 className="w-3.5 h-3.5" />
                </button>
              </div>
            );
          })}
        </div>
      </div>

      {/* Footer */}
      <div className="px-4 py-3 border-t border-slate-200 dark:border-[#21262D] flex items-center justify-between text-xs text-slate-500 dark:text-[#8B949E]">
        <span>Go 1.22 · llama.cpp</span>
        <button
          type="button"
          onClick={() => setDarkMode((d) => !d)}
          aria-label={darkMode ? 'Cambiar a tema claro' : 'Cambiar a tema oscuro'}
          className="p-1.5 rounded-md border border-slate-200 dark:border-[#30363D] hover:bg-slate-200/60 dark:hover:bg-[#161B22] text-slate-700 dark:text-[#C9D1D9] transition-colors cursor-pointer"
        >
          {darkMode ? <Sun className="w-3.5 h-3.5" /> : <Moon className="w-3.5 h-3.5" />}
        </button>
      </div>
    </div>
  );

  return (
    <div className="h-screen w-screen flex overflow-hidden bg-white dark:bg-[#0D1117] text-slate-900 dark:text-[#E6EDF3]">
      {/* Desktop sidebar */}
      <aside className="hidden lg:block w-64 shrink-0 h-full">{sidebarContent}</aside>

      {/* Mobile drawer */}
      {sidebarOpen && (
        <div className="fixed inset-0 z-50 lg:hidden flex">
          <div className="w-64 h-full shadow-2xl">{sidebarContent}</div>
          <button
            type="button"
            aria-label="Cerrar menú"
            onClick={() => setSidebarOpen(false)}
            className="flex-1 bg-black/50"
          />
        </div>
      )}

      {/* Main workspace column */}
      <div className="flex flex-1 flex-col min-w-0 min-h-0">
        {/* Single-row top header */}
        <header className="h-14 shrink-0 px-4 sm:px-6 flex items-center justify-between gap-4 border-b border-slate-200 dark:border-[#21262D] bg-white dark:bg-[#0D1117]">
          <div className="flex items-center gap-3 min-w-0">
            <button
              type="button"
              onClick={() => setSidebarOpen(true)}
              aria-label="Abrir navegación"
              className="lg:hidden p-1.5 -ml-1.5 rounded-md text-slate-600 dark:text-[#C9D1D9] hover:bg-slate-100 dark:hover:bg-[#161B22] cursor-pointer"
            >
              <Menu className="w-5 h-5" />
            </button>
            <div className="flex items-center gap-2 text-sm min-w-0">
              <span className="text-slate-500 dark:text-[#8B949E] whitespace-nowrap hidden sm:inline">
                GoLlama
              </span>
              <span className="text-slate-400 dark:text-[#484F58] hidden sm:inline" aria-hidden="true">
                /
              </span>
              <h1 className="font-semibold text-slate-900 dark:text-white truncate">
                {VIEW_META[view].breadcrumb}
              </h1>
            </div>
          </div>

          <div className="flex items-center gap-2 shrink-0">
            {view === 'chat' ? (
              <button
                type="button"
                onClick={handleNewConversation}
                className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-lg bg-[#00ADD8] text-[#041820] text-xs font-semibold hover:bg-[#0099BF] transition-colors whitespace-nowrap shrink-0 cursor-pointer"
              >
                <Plus className="w-3.5 h-3.5" />
                <span>Nuevo chat</span>
              </button>
            ) : (
              <button
                type="button"
                onClick={handleDownloadZip}
                className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-lg bg-[#00ADD8] text-[#041820] text-xs font-semibold hover:bg-[#0099BF] transition-colors whitespace-nowrap shrink-0 cursor-pointer"
              >
                <Download className="w-3.5 h-3.5" />
                <span>{zipNotice ? 'Descargado' : 'Descargar proyecto'}</span>
              </button>
            )}
          </div>
        </header>

        {/* Active view */}
        <main className="flex flex-1 min-h-0 overflow-hidden">
          {view === 'chat' && (
            <ChatView
              conversation={activeConversation}
              backend={backend}
              onChangeBackend={setBackend}
              activeProfile={activeProfile}
              onChangeProfile={handleChangeProfile}
              onResetToCharla={handleResetToCharla}
              llamaUrl={goConfig.llamaUrl}
              onChangeLlamaUrl={(url) => setGoConfig((prev) => ({ ...prev, llamaUrl: url }))}
              localStatus={localStatus}
              localError={localError}
              localModels={localModels}
              localModel={localModel}
              onChangeLocalModel={setLocalModel}
              onProbeLocal={handleProbeLocal}
              geminiModel={geminiModel}
              onChangeGeminiModel={setGeminiModel}
              params={params}
              onChangeParams={handleChangeParams}
              isStreaming={isStreaming}
              onSendMessage={handleSendMessage}
              onStopStreaming={handleStopStreaming}
              onNavigate={setView}
              memoryCount={memories.length}
              pendingMemory={pendingMemory}
              onConfirmPendingMemory={handleConfirmPendingMemory}
              onDismissPendingMemory={() => setPendingMemory(null)}
              onProposeFromMessage={handleProposeFromMessage}
            />
          )}

          {view === 'memory' && (
            <MemoryView
              entries={memories}
              useMemory={params.useMemory}
              onToggleUseMemory={(next) =>
                handleChangeParams({
                  ...params,
                  useMemory: next,
                  enabledTools: {
                    ...params.enabledTools,
                    guardar_error: next,
                    buscar_errores: next,
                  },
                })
              }
              onAddEntry={handleAddMemory}
              onDeleteEntry={handleDeleteMemory}
              onImportEntries={handleImportMemories}
            />
          )}

          {view === 'code' && (
            <CodeExplorerView
              config={goConfig}
              onChangeConfig={setGoConfig}
              files={generatedFiles}
              customFilePaths={customFilePaths}
              onApplyCustomFile={handleApplyCustomFile}
              onResetCustomFile={handleResetCustomFile}
              onDownloadZip={handleDownloadZip}
            />
          )}

          {view === 'commands' && (
            <CommandsView config={goConfig} onChangeConfig={setGoConfig} />
          )}

          {view === 'inspector' && (
            <InspectorView
              exchanges={exchanges}
              llamaUrl={goConfig.llamaUrl}
              onNavigate={setView}
            />
          )}
        </main>
      </div>
    </div>
  );
}
