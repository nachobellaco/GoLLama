export type WorkspaceView = 'chat' | 'memory' | 'code' | 'commands' | 'inspector';

export type ChatBackendMode = 'gemini' | 'local';

export type ChatProfileId = 'charla' | 'programador' | 'agente';

export type GoProjectMode = 'both' | 'web' | 'cli';

export type LocalConnectionStatus = 'idle' | 'checking' | 'connected' | 'error';

export interface EnabledTools {
  guardar_error: boolean;
  buscar_errores: boolean;
  buscar_web: boolean;
  leer_pagina: boolean;
}

export interface ProfileSettings {
  id: ChatProfileId;
  label: string;
  model: string;
  temperature: number;
  topP: number;
  maxTokens: number;
  repeatPenalty: number;
  systemPrompt: string;
  enableTools: boolean;
  enabledTools?: EnabledTools;
}

export interface MemoryEntry {
  id: string;
  context: string;
  error: string;
  solution: string;
  tags: string[];
  hits: number;
  createdAt: number;
  updatedAt: number;
}

export interface PendingMemoryProposal {
  id: string;
  messageId?: string;
  context: string;
  error: string;
  solution: string;
  tags: string[];
  source: 'assistant' | 'tool_call' | 'manual';
}

export interface WebSource {
  title: string;
  url: string;
}

export interface GenerationParams {
  temperature: number;
  topP: number;
  maxTokens: number;
  repeatPenalty: number;
  stream: boolean;
  systemPrompt: string;
  useMemory: boolean;
  useWebSearch: boolean;
  enabledTools: EnabledTools;
}

export interface ChatMetrics {
  tokens: number;
  elapsedMs: number;
  ttftMs: number;
  tokensPerSec: number;
  model: string;
  backend: ChatBackendMode;
}

export interface ChatMessage {
  id: string;
  role: 'user' | 'assistant';
  content: string;
  createdAt: number;
  metrics?: ChatMetrics;
  sources?: WebSource[];
  error?: boolean;
}

export interface Conversation {
  id: string;
  title: string;
  createdAt: number;
  updatedAt: number;
  messages: ChatMessage[];
}

export interface GoProjectConfig {
  moduleName: string;
  mode: GoProjectMode;
  serverPort: number;
  llamaUrl: string;
  modelPath: string;
  contextSize: number;
  gpuLayers: number;
  threads: number;
  batchSize: number;
  enableStreaming: boolean;
  enablePersistence: boolean;
  enableCors: boolean;
  enableFlashAttn: boolean;
  enableMetricsLog: boolean;
  dataDir: string;
}

export interface GeneratedFile {
  path: string;
  language: 'go' | 'mod' | 'html' | 'makefile' | 'dockerfile' | 'markdown' | 'json' | 'env';
  description: string;
  content: string;
  custom?: boolean;
}

export interface CapturedWireExchange {
  id: string;
  timestamp: number;
  backend: ChatBackendMode;
  endpoint: string;
  method: string;
  status: number | null;
  requestHeaders: Record<string, string>;
  requestBody: string;
  sseChunks: string[];
  elapsedMs: number;
  model: string;
  error?: string;
}

export interface CodeAssistResult {
  filename: string;
  summary: string;
  explanation: string;
  code: string;
}
