import 'dotenv/config';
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

async function startServer() {
  const app = express();
  app.use(express.json({ limit: '2mb' }));

  app.get('/api/health', (_req: Request, res: Response) => {
    res.json({
      ok: true,
      hasApiKey: Boolean(process.env.GEMINI_API_KEY),
    });
  });

  app.post('/api/chat', async (req: Request, res: Response) => {
    const body = req.body as {
      messages?: ChatMessageInput[];
      systemPrompt?: string;
      model?: string;
      fastMode?: boolean;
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
        stream: true,
        store: false,
      });

      for await (const event of stream) {
        if (clientClosed) break;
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
