import React, { useState } from 'react';
import { Check, Copy } from 'lucide-react';

function renderInline(text: string): React.ReactNode[] {
  const nodes: React.ReactNode[] = [];
  const pattern = /(`[^`]+`|\*\*[^*]+\*\*|\*[^*]+\*)/g;
  let lastIndex = 0;
  let match: RegExpExecArray | null;
  let key = 0;

  while ((match = pattern.exec(text)) !== null) {
    if (match.index > lastIndex) {
      nodes.push(text.slice(lastIndex, match.index));
    }
    const token = match[0];
    if (token.startsWith('`')) {
      nodes.push(
        <code
          key={key++}
          className="px-1.5 py-0.5 rounded bg-slate-200/70 dark:bg-white/10 font-mono text-[0.86em] text-slate-900 dark:text-[#E6EDF3]"
        >
          {token.slice(1, -1)}
        </code>
      );
    } else if (token.startsWith('**')) {
      nodes.push(
        <strong key={key++} className="font-semibold text-slate-900 dark:text-white">
          {token.slice(2, -2)}
        </strong>
      );
    } else if (token.startsWith('*')) {
      nodes.push(
        <em key={key++} className="italic">
          {token.slice(1, -1)}
        </em>
      );
    }
    lastIndex = match.index + token.length;
  }

  if (lastIndex < text.length) {
    nodes.push(text.slice(lastIndex));
  }
  return nodes;
}

const CodeBlock: React.FC<{ language: string; code: string }> = ({ language, code }) => {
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
    <div className="my-3 rounded-lg border border-slate-200 dark:border-[#30363D] bg-slate-50 dark:bg-[#0B0F14] overflow-hidden">
      <div className="flex items-center justify-between px-3 py-1.5 border-b border-slate-200 dark:border-[#21262D] text-xs text-slate-500 dark:text-[#8B949E]">
        <span className="font-mono">{language || 'texto'}</span>
        <button
          type="button"
          onClick={handleCopy}
          className="inline-flex items-center gap-1.5 px-2 py-0.5 rounded hover:bg-slate-200/70 dark:hover:bg-white/10 hover:text-slate-900 dark:hover:text-white transition-colors whitespace-nowrap shrink-0 cursor-pointer"
        >
          {copied ? <Check className="w-3.5 h-3.5 text-emerald-500" /> : <Copy className="w-3.5 h-3.5" />}
          <span>{copied ? 'Copiado' : 'Copiar'}</span>
        </button>
      </div>
      <pre className="p-3.5 overflow-x-auto text-[13px] leading-relaxed font-mono text-slate-800 dark:text-[#E6EDF3]">
        <code>{code}</code>
      </pre>
    </div>
  );
};

export const MarkdownContent: React.FC<{ content: string }> = ({ content }) => {
  const blocks: React.ReactNode[] = [];
  const fenceRegex = /```([a-zA-Z0-9_-]*)\n([\s\S]*?)```/g;
  let lastIndex = 0;
  let match: RegExpExecArray | null;
  let key = 0;

  const pushProse = (segment: string) => {
    const lines = segment.split('\n');
    let listItems: string[] = [];
    let orderedItems: string[] = [];

    const flushLists = () => {
      if (listItems.length > 0) {
        blocks.push(
          <ul key={key++} className="my-2 ml-5 list-disc space-y-1 text-[15px] leading-relaxed">
            {listItems.map((item, idx) => (
              <li key={idx}>{renderInline(item)}</li>
            ))}
          </ul>
        );
        listItems = [];
      }
      if (orderedItems.length > 0) {
        blocks.push(
          <ol key={key++} className="my-2 ml-5 list-decimal space-y-1 text-[15px] leading-relaxed">
            {orderedItems.map((item, idx) => (
              <li key={idx}>{renderInline(item)}</li>
            ))}
          </ol>
        );
        orderedItems = [];
      }
    };

    for (const rawLine of lines) {
      const line = rawLine.trimEnd();
      const trimmed = line.trim();
      if (!trimmed) {
        flushLists();
        continue;
      }
      if (trimmed.startsWith('### ')) {
        flushLists();
        blocks.push(
          <h4 key={key++} className="mt-4 mb-1.5 text-sm font-semibold text-slate-900 dark:text-white">
            {renderInline(trimmed.slice(4))}
          </h4>
        );
        continue;
      }
      if (trimmed.startsWith('## ')) {
        flushLists();
        blocks.push(
          <h3 key={key++} className="mt-4 mb-1.5 text-base font-semibold text-slate-900 dark:text-white">
            {renderInline(trimmed.slice(3))}
          </h3>
        );
        continue;
      }
      if (trimmed.startsWith('# ')) {
        flushLists();
        blocks.push(
          <h2 key={key++} className="mt-4 mb-2 text-lg font-semibold text-slate-900 dark:text-white">
            {renderInline(trimmed.slice(2))}
          </h2>
        );
        continue;
      }
      if (/^[-*]\s+/.test(trimmed)) {
        if (orderedItems.length > 0) flushLists();
        listItems.push(trimmed.replace(/^[-*]\s+/, ''));
        continue;
      }
      if (/^\d+\.\s+/.test(trimmed)) {
        if (listItems.length > 0) flushLists();
        orderedItems.push(trimmed.replace(/^\d+\.\s+/, ''));
        continue;
      }
      flushLists();
      blocks.push(
        <p key={key++} className="my-1.5 text-[15px] leading-relaxed">
          {renderInline(trimmed)}
        </p>
      );
    }
    flushLists();
  };

  while ((match = fenceRegex.exec(content)) !== null) {
    if (match.index > lastIndex) {
      pushProse(content.slice(lastIndex, match.index));
    }
    blocks.push(<CodeBlock key={key++} language={match[1]} code={match[2].replace(/\n$/, '')} />);
    lastIndex = match.index + match[0].length;
  }
  if (lastIndex < content.length) {
    pushProse(content.slice(lastIndex));
  }

  return <div className="max-w-[74ch] break-words">{blocks}</div>;
};
