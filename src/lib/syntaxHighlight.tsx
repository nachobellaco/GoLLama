import React from 'react';
import { GeneratedFile } from '../types';

const GO_KEYWORDS = new Set([
  'package', 'import', 'type', 'struct', 'interface', 'func', 'return', 'var', 'const',
  'if', 'else', 'for', 'range', 'switch', 'case', 'default', 'defer', 'go', 'chan',
  'select', 'break', 'continue', 'map', 'make', 'new', 'nil', 'true', 'false', 'error',
  'string', 'int', 'int64', 'float64', 'bool', 'byte', 'any', 'rune',
]);

const MAKE_KEYWORDS = new Set(['.PHONY', 'FROM', 'AS', 'WORKDIR', 'COPY', 'RUN', 'ENV', 'EXPOSE', 'ENTRYPOINT']);

interface Token {
  text: string;
  kind: 'plain' | 'keyword' | 'string' | 'comment' | 'number' | 'tag';
}

function tokenizeLine(line: string, language: GeneratedFile['language']): Token[] {
  if (language === 'markdown') {
    if (line.startsWith('#')) return [{ text: line, kind: 'keyword' }];
    if (line.trim().startsWith('```')) return [{ text: line, kind: 'comment' }];
    return [{ text: line, kind: 'plain' }];
  }

  const trimmed = line.trimStart();
  if (
    (language === 'go' && trimmed.startsWith('//')) ||
    ((language === 'makefile' || language === 'dockerfile' || language === 'mod' || language === 'env') && trimmed.startsWith('#'))
  ) {
    return [{ text: line, kind: 'comment' }];
  }

  const tokens: Token[] = [];
  let i = 0;

  while (i < line.length) {
    const ch = line[i];

    // Inline Go comment
    if (language === 'go' && ch === '/' && line[i + 1] === '/') {
      tokens.push({ text: line.slice(i), kind: 'comment' });
      break;
    }

    // String literals ("...", '...', `...`)
    if (ch === '"' || ch === '`' || ch === "'") {
      const quote = ch;
      let j = i + 1;
      while (j < line.length) {
        if (line[j] === '\\' && quote !== '`') {
          j += 2;
          continue;
        }
        if (line[j] === quote) {
          j += 1;
          break;
        }
        j += 1;
      }
      tokens.push({ text: line.slice(i, j), kind: quote === '`' ? 'tag' : 'string' });
      i = j;
      continue;
    }

    // Numbers
    if (/[0-9]/.test(ch) && (i === 0 || !/[A-Za-z_]/.test(line[i - 1]))) {
      let j = i + 1;
      while (j < line.length && /[0-9.xXa-fA-Fo]/.test(line[j])) j++;
      tokens.push({ text: line.slice(i, j), kind: 'number' });
      i = j;
      continue;
    }

    // Identifiers & keywords
    if (/[A-Za-z_.]/.test(ch)) {
      let j = i + 1;
      while (j < line.length && /[A-Za-z0-9_.]/.test(line[j])) j++;
      const word = line.slice(i, j);
      const isKw =
        (language === 'go' && GO_KEYWORDS.has(word)) ||
        ((language === 'makefile' || language === 'dockerfile') && MAKE_KEYWORDS.has(word)) ||
        (language === 'mod' && (word === 'module' || word === 'go' || word === 'require'));
      tokens.push({ text: word, kind: isKw ? 'keyword' : 'plain' });
      i = j;
      continue;
    }

    tokens.push({ text: ch, kind: 'plain' });
    i += 1;
  }

  return tokens;
}

function tokenClass(kind: Token['kind']): string {
  switch (kind) {
    case 'keyword':
      return 'text-[#007D9C] dark:text-[#56C8E8] font-medium';
    case 'string':
      return 'text-emerald-700 dark:text-[#7EE787]';
    case 'tag':
      return 'text-amber-700 dark:text-[#F2CC60]';
    case 'comment':
      return 'text-slate-400 dark:text-[#8B949E] italic';
    case 'number':
      return 'text-orange-700 dark:text-[#FFA657]';
    default:
      return '';
  }
}

export const CodeLine: React.FC<{
  line: string;
  language: GeneratedFile['language'];
}> = ({ line, language }) => {
  const tokens = tokenizeLine(line, language);
  return (
    <>
      {tokens.map((t, idx) =>
        t.kind === 'plain' ? (
          <React.Fragment key={idx}>{t.text}</React.Fragment>
        ) : (
          <span key={idx} className={tokenClass(t.kind)}>
            {t.text}
          </span>
        )
      )}
    </>
  );
};
