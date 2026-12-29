import React, { useState } from 'react';
import { Check, Copy } from 'lucide-react';
import { GoProjectConfig } from '../types';
import { buildLlamaServerCommand } from '../lib/goProjectGenerator';

interface CommandsViewProps {
  config: GoProjectConfig;
  onChangeConfig: (next: GoProjectConfig) => void;
}

type OsTarget = 'macos' | 'linux-cuda' | 'linux-cpu' | 'windows';

const HARDWARE_PRESETS: Array<{
  label: string;
  desc: string;
  apply: Partial<GoProjectConfig>;
}> = [
  {
    label: 'Portátil / CPU',
    desc: '8–16 GB RAM · Sin GPU dedicada',
    apply: { gpuLayers: 0, contextSize: 2048, threads: 6, batchSize: 256, enableFlashAttn: false },
  },
  {
    label: 'GPU 8–12 GB',
    desc: 'Modelos 7B–8B Q4_K_M',
    apply: { gpuLayers: 35, contextSize: 4096, threads: 8, batchSize: 512, enableFlashAttn: true },
  },
  {
    label: 'GPU 24+ GB',
    desc: 'Modelos 14B–32B · Contexto amplio',
    apply: { gpuLayers: 99, contextSize: 8192, threads: 12, batchSize: 1024, enableFlashAttn: true },
  },
];

const INSTALL_COMMANDS: Record<OsTarget, { note: string; command: string }> = {
  macos: {
    note: 'Incluye aceleración Metal automática en Apple Silicon.',
    command: 'brew install llama.cpp',
  },
  'linux-cuda': {
    note: 'Compila llama-server con soporte NVIDIA CUDA.',
    command: `git clone https://github.com/ggml-org/llama.cpp
cd llama.cpp
cmake -B build -DGGML_CUDA=ON
cmake --build build --config Release -j$(nproc)
sudo cp build/bin/llama-server /usr/local/bin/`,
  },
  'linux-cpu': {
    note: 'Compilación rápida solo CPU con instrucciones nativas.',
    command: `git clone https://github.com/ggml-org/llama.cpp
cd llama.cpp
cmake -B build
cmake --build build --config Release -j$(nproc)
sudo cp build/bin/llama-server /usr/local/bin/`,
  },
  windows: {
    note: 'Instalación directa con winget o compilación CUDA.',
    command: 'winget install ggml.llamacpp',
  },
};

const CommandBlock: React.FC<{ title: string; subtitle?: string; code: string }> = ({
  title,
  subtitle,
  code,
}) => {
  const [copied, setCopied] = useState(false);

  const handleCopy = async () => {
    try {
      await navigator.clipboard.writeText(code);
      setCopied(true);
      setTimeout(() => setCopied(false), 1600);
    } catch {
      // Clipboard unavailable
    }
  };

  return (
    <div className="rounded-lg border border-slate-200 dark:border-[#21262D] bg-slate-50 dark:bg-[#0B0F14] overflow-hidden">
      <div className="flex items-center justify-between gap-3 px-4 py-2.5 border-b border-slate-200 dark:border-[#21262D]">
        <div className="min-w-0">
          <h4 className="text-xs font-semibold text-slate-900 dark:text-white">{title}</h4>
          {subtitle && <p className="text-[12px] text-slate-500 dark:text-[#8B949E]">{subtitle}</p>}
        </div>
        <button
          type="button"
          onClick={handleCopy}
          className="inline-flex items-center gap-1.5 px-2.5 py-1 rounded-md border border-slate-200 dark:border-[#30363D] text-xs font-medium text-slate-700 dark:text-[#C9D1D9] hover:bg-slate-200/60 dark:hover:bg-[#161B22] whitespace-nowrap shrink-0 cursor-pointer"
        >
          {copied ? <Check className="w-3.5 h-3.5 text-emerald-500" /> : <Copy className="w-3.5 h-3.5" />}
          <span>{copied ? 'Copiado' : 'Copiar'}</span>
        </button>
      </div>
      <pre className="p-4 overflow-x-auto text-[13px] leading-relaxed font-mono text-slate-800 dark:text-[#E6EDF3]">
        <code>{code}</code>
      </pre>
    </div>
  );
};

export const CommandsView: React.FC<CommandsViewProps> = ({ config, onChangeConfig }) => {
  const [osTarget, setOsTarget] = useState<OsTarget>('macos');

  const llamaCommand = buildLlamaServerCommand(config);
  const runGoCommand = `unzip gollama.zip && cd gollama
go run . -mode ${config.mode} -addr :${config.serverPort} -llama-url ${config.llamaUrl}`;
  const buildGoCommand = `make build
./bin/gollama`;
  const dockerCommand = `docker build -t gollama .
docker run --rm -p ${config.serverPort}:${config.serverPort} \\
  -e LLAMA_URL=http://host.docker.internal:8080 \\
  gollama`;

  return (
    <div className="flex-1 overflow-y-auto px-4 sm:px-8 py-6">
      <div className="max-w-4xl mx-auto space-y-8">
        <header>
          <h2 className="text-xl font-semibold tracking-tight text-slate-900 dark:text-white">
            Arranque local con llama.cpp y Go
          </h2>
          <p className="mt-1.5 text-sm text-slate-600 dark:text-[#8B949E]">
            Ajusta los parámetros de tu hardware para generar el comando exacto de{' '}
            <code className="font-mono text-slate-900 dark:text-[#E6EDF3]">llama-server</code> y sincronizarlo con el proyecto Go descargable.
          </p>
        </header>

        {/* Hardware presets */}
        <section className="space-y-3">
          <h3 className="text-sm font-semibold text-slate-900 dark:text-white">01. Perfil de hardware</h3>
          <div className="grid grid-cols-1 sm:grid-cols-3 gap-3">
            {HARDWARE_PRESETS.map((preset) => (
              <button
                key={preset.label}
                type="button"
                onClick={() => onChangeConfig({ ...config, ...preset.apply })}
                className="text-left p-3.5 rounded-lg border border-slate-200 dark:border-[#21262D] hover:border-[#00ADD8] bg-white dark:bg-[#161B22] transition-colors cursor-pointer"
              >
                <div className="text-sm font-semibold text-slate-900 dark:text-white">{preset.label}</div>
                <div className="mt-1 text-xs text-slate-500 dark:text-[#8B949E]">{preset.desc}</div>
              </button>
            ))}
          </div>

          <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-4 gap-3 pt-2">
            <label className="block text-xs text-slate-600 dark:text-[#8B949E] sm:col-span-2">
              Ruta del modelo GGUF
              <input
                type="text"
                value={config.modelPath}
                onChange={(e) => onChangeConfig({ ...config, modelPath: e.target.value })}
                className="mt-1 w-full rounded-md border border-slate-300 dark:border-[#30363D] bg-white dark:bg-[#161B22] px-2.5 py-1.5 text-xs font-mono text-slate-900 dark:text-[#E6EDF3]"
              />
            </label>
            <label className="block text-xs text-slate-600 dark:text-[#8B949E]">
              Capas GPU (-ngl)
              <input
                type="number"
                min={0}
                max={200}
                value={config.gpuLayers}
                onChange={(e) =>
                  onChangeConfig({ ...config, gpuLayers: Math.max(0, Number(e.target.value) || 0) })
                }
                className="mt-1 w-full rounded-md border border-slate-300 dark:border-[#30363D] bg-white dark:bg-[#161B22] px-2.5 py-1.5 text-xs font-mono tabular-nums text-slate-900 dark:text-[#E6EDF3]"
              />
            </label>
            <label className="block text-xs text-slate-600 dark:text-[#8B949E]">
              Hilos CPU (-t)
              <input
                type="number"
                min={1}
                max={128}
                value={config.threads}
                onChange={(e) =>
                  onChangeConfig({ ...config, threads: Math.max(1, Number(e.target.value) || 1) })
                }
                className="mt-1 w-full rounded-md border border-slate-300 dark:border-[#30363D] bg-white dark:bg-[#161B22] px-2.5 py-1.5 text-xs font-mono tabular-nums text-slate-900 dark:text-[#E6EDF3]"
              />
            </label>
            <label className="block text-xs text-slate-600 dark:text-[#8B949E] sm:col-span-2">
              URL de llama-server
              <input
                type="text"
                value={config.llamaUrl}
                onChange={(e) => onChangeConfig({ ...config, llamaUrl: e.target.value })}
                className="mt-1 w-full rounded-md border border-slate-300 dark:border-[#30363D] bg-white dark:bg-[#161B22] px-2.5 py-1.5 text-xs font-mono text-slate-900 dark:text-[#E6EDF3]"
              />
            </label>
            <label className="block text-xs text-slate-600 dark:text-[#8B949E]">
              Contexto (-c)
              <input
                type="number"
                step={512}
                min={512}
                value={config.contextSize}
                onChange={(e) =>
                  onChangeConfig({ ...config, contextSize: Math.max(512, Number(e.target.value) || 4096) })
                }
                className="mt-1 w-full rounded-md border border-slate-300 dark:border-[#30363D] bg-white dark:bg-[#161B22] px-2.5 py-1.5 text-xs font-mono tabular-nums text-slate-900 dark:text-[#E6EDF3]"
              />
            </label>
            <label className="block text-xs text-slate-600 dark:text-[#8B949E]">
              Batch (-b)
              <input
                type="number"
                step={128}
                min={64}
                value={config.batchSize}
                onChange={(e) =>
                  onChangeConfig({ ...config, batchSize: Math.max(64, Number(e.target.value) || 512) })
                }
                className="mt-1 w-full rounded-md border border-slate-300 dark:border-[#30363D] bg-white dark:bg-[#161B22] px-2.5 py-1.5 text-xs font-mono tabular-nums text-slate-900 dark:text-[#E6EDF3]"
              />
            </label>
          </div>
          <label className="inline-flex items-center gap-2 text-xs text-slate-700 dark:text-[#C9D1D9] cursor-pointer">
            <input
              type="checkbox"
              checked={config.enableFlashAttn}
              onChange={(e) => onChangeConfig({ ...config, enableFlashAttn: e.target.checked })}
              className="accent-[#00ADD8]"
            />
            <span>Activar Flash Attention (--flash-attn)</span>
          </label>
        </section>

        {/* Step 2: Install llama.cpp */}
        <section className="space-y-3 pt-4 border-t border-slate-200 dark:border-[#21262D]">
          <div className="flex flex-wrap items-center justify-between gap-3">
            <h3 className="text-sm font-semibold text-slate-900 dark:text-white">02. Instalar llama.cpp</h3>
            <div className="inline-flex p-0.5 rounded-lg bg-slate-200/70 dark:bg-[#161B22] border border-slate-200 dark:border-[#21262D]">
              {(
                [
                  { id: 'macos', label: 'macOS' },
                  { id: 'linux-cuda', label: 'Linux CUDA' },
                  { id: 'linux-cpu', label: 'Linux CPU' },
                  { id: 'windows', label: 'Windows' },
                ] as const
              ).map((tab) => (
                <button
                  key={tab.id}
                  type="button"
                  onClick={() => setOsTarget(tab.id)}
                  className={`px-3 py-1 text-xs font-medium rounded-md transition-colors whitespace-nowrap shrink-0 cursor-pointer ${
                    osTarget === tab.id
                      ? 'bg-white dark:bg-[#21262D] text-slate-900 dark:text-white shadow-xs'
                      : 'text-slate-600 dark:text-[#8B949E] hover:text-slate-900 dark:hover:text-white'
                  }`}
                >
                  {tab.label}
                </button>
              ))}
            </div>
          </div>
          <CommandBlock
            title="Instalación de llama-server"
            subtitle={INSTALL_COMMANDS[osTarget].note}
            code={INSTALL_COMMANDS[osTarget].command}
          />
        </section>

        {/* Step 3: Launch server */}
        <section className="space-y-3 pt-4 border-t border-slate-200 dark:border-[#21262D]">
          <h3 className="text-sm font-semibold text-slate-900 dark:text-white">03. Iniciar llama-server</h3>
          <CommandBlock
            title="Servidor de inferencia compatible con OpenAI"
            subtitle="Expone /health, /v1/models y /v1/chat/completions con streaming SSE."
            code={llamaCommand}
          />
        </section>

        {/* Step 4: Run Go app */}
        <section className="space-y-3 pt-4 border-t border-slate-200 dark:border-[#21262D]">
          <h3 className="text-sm font-semibold text-slate-900 dark:text-white">04. Ejecutar y compilar la app en Go</h3>
          <div className="space-y-3">
            <CommandBlock
              title="Arranque directo con Go"
              subtitle="Sin dependencias externas: solo biblioteca estándar de Go 1.22+."
              code={runGoCommand}
            />
            <div className="grid grid-cols-1 md:grid-cols-2 gap-3">
              <CommandBlock title="Compilar binario estático" code={buildGoCommand} />
              <CommandBlock title="Ejecutar en Docker" code={dockerCommand} />
            </div>
          </div>
        </section>
      </div>
    </div>
  );
};
