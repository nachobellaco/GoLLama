export type WorkspaceView = 'chat' | 'code' | 'commands' | 'inspector';

export type ChatBackendMode = 'gemini' | 'local';

export type GoProjectMode = 'both' | 'web' | 'cli';

export type LocalConnectionStatus = 'idle' | 'checking' | 'connected' | 'error';

export interface GenerationParams {
  temperature: number;
  topP: number;
  maxTokens: number;
  repeatPenalty: number;
  stream: boolean;
  systemPrompt: string;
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
  language: 'go' | 'mod' | 'html' | 'makefile' | 'dockerfile' | 'markdown' | 'json';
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
