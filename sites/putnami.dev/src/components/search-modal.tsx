'use client';

import { useTrack } from '@putnami/analytics';
import { type ChangeEvent, type KeyboardEvent, useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { createPortal } from 'react-dom';
import { copyPageAsMarkdown } from '../lib/page-markdown';
import type { SearchResult } from '../lib/search/types';
import { TOOL_ORDER, TOOLS } from '../lib/tools';
import styles from './search-modal.module.css';
import { ToolGlyph } from './tool-glyph';

// Debounce delay in ms
const DEBOUNCE_MS = 80;

interface SearchModalProps {
  isOpen: boolean;
  onClose: () => void;
}

// ── Command palette entries ────────────────────────────────────────────────
// The palette is two things at once: a scoped doc search AND a command runner.
// Actions + tool jumps render above page results; everything is one keyboard
// list. Commands are "islands" of behaviour the static site can't express
// inline (copy-for-LLM), surfaced where they're discoverable. The site is
// dark only, so the palette offers no theme toggle.

type ActionId = 'copymd';

interface ActionRow {
  kind: 'action';
  id: ActionId;
  label: string;
  hint: string;
}

interface ToolRowData {
  kind: 'tool';
  id: string;
  label: string;
  hint: string;
  href: string;
}

interface ResultRow {
  kind: 'result';
  result: SearchResult;
}

type Row = ActionRow | ToolRowData | ResultRow;

const ACTIONS: ActionRow[] = [
  { kind: 'action', id: 'copymd', label: 'Copy page as Markdown', hint: 'for LLMs & agents' },
];

const TOOL_ROWS: ToolRowData[] = TOOL_ORDER.map((id) => ({
  kind: 'tool',
  id,
  label: `${TOOLS[id].short} docs`,
  hint: TOOLS[id].subtitle,
  href: TOOLS[id].href,
}));

/**
 * Highlight matching query tokens in text using <mark> tags.
 * Returns an array of React elements.
 */
function highlightMatches(text: string, queryTokens: string[]): React.ReactNode[] {
  if (!queryTokens.length || !text) return [text];

  // Build a regex matching any token
  const escaped = queryTokens.map((t) => t.replace(/[.*+?^${}()|[\]\\]/g, '\\$&'));
  const regex = new RegExp(`(${escaped.join('|')})`, 'gi');
  const parts = text.split(regex);

  // Use character offset as key instead of array index
  const result: React.ReactNode[] = [];
  let offset = 0;
  for (const part of parts) {
    if (regex.test(part)) {
      result.push(
        <mark className={styles.mark} key={`mark-${offset}`}>
          {part}
        </mark>,
      );
    } else {
      result.push(part);
    }
    offset += part.length;
  }
  return result;
}

export function SearchModal({ isOpen, onClose }: SearchModalProps) {
  const [query, setQuery] = useState('');
  const [results, setResults] = useState<SearchResult[]>([]);
  const [activeIndex, setActiveIndex] = useState(0);
  const [queryTokens, setQueryTokens] = useState<string[]>([]);
  const [copied, setCopied] = useState(false);
  const inputRef = useRef<HTMLInputElement>(null);
  const listRef = useRef<HTMLDivElement>(null);
  const debounceRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  // Reads `window.__putnamiAnalytics` at call time, so it is a no-op wherever
  // the tracker is not installed — during SSR, and in the docs prerender.
  const track = useTrack();

  // Focus input when modal opens
  useEffect(() => {
    if (!isOpen) return;
    setQuery('');
    setResults([]);
    setActiveIndex(0);
    setQueryTokens([]);
    setCopied(false);
    // Small delay to ensure portal is rendered
    const t = setTimeout(() => inputRef.current?.focus(), 50);
    return () => clearTimeout(t);
  }, [isOpen]);

  // Lock body scroll when open
  useEffect(() => {
    if (!isOpen) return;
    document.body.style.overflow = 'hidden';
    return () => {
      document.body.style.overflow = '';
    };
  }, [isOpen]);

  const performSearch = useCallback(async (q: string) => {
    if (!q.trim()) {
      setResults([]);
      setQueryTokens([]);
      return;
    }

    // Dynamic import to keep bundle small - only load search code when needed
    const { search, tokenize } = await import('../lib/search');
    const tokens = tokenize(q.trim());
    setQueryTokens(tokens);
    const searchResults = await search(q, 10);
    setResults(searchResults);
  }, []);

  const handleInputChange = useCallback(
    (e: ChangeEvent<HTMLInputElement>) => {
      const value = e.target.value;
      setQuery(value);
      setActiveIndex(0);
      if (debounceRef.current) clearTimeout(debounceRef.current);
      debounceRef.current = setTimeout(() => performSearch(value), DEBOUNCE_MS);
    },
    [performSearch],
  );

  // Build the combined, keyboard-navigable row list (the "selectable" entries).
  const rows = useMemo<Row[]>(() => {
    const q = query.trim().toLowerCase();
    const actions = ACTIONS.filter((a) => !q || a.label.toLowerCase().includes(q));
    const tools = TOOL_ROWS.filter((t) => !q || t.label.toLowerCase().includes(q));
    const pages: ResultRow[] = results.map((result) => ({ kind: 'result', result }));
    return [...actions, ...tools, ...pages];
  }, [query, results]);

  const navigate = useCallback(
    (url: string) => {
      onClose();
      // Router-free: the modal hydrates in an isolated island root with no
      // Router context, so navigate via a full-page load (correct on a
      // zero-base-JS static site).
      window.location.assign(url);
    },
    [onClose],
  );

  const runRow = useCallback(
    (row: Row | undefined) => {
      if (!row) return;
      if (row.kind === 'tool') {
        navigate(row.href);
        return;
      }
      if (row.kind === 'result') {
        // The query itself is never sent: it is text a visitor typed. How many
        // results it produced is what says whether the search is working.
        track('docs_search_open', { hits: results.length });
        navigate(row.result.url);
        return;
      }
      // Action rows keep the palette open after running.
      copyPageAsMarkdown()
        .then((ok) => {
          if (ok) {
            track('doc_copy_markdown', { surface: 'palette' });
            setCopied(true);
            setTimeout(() => setCopied(false), 1600);
          }
        })
        .catch(() => {});
    },
    [navigate, results.length, track],
  );

  const scrollToItem = useCallback((index: number) => {
    const list = listRef.current;
    if (!list) return;
    const item = list.querySelector<HTMLElement>(`[data-row-index="${index}"]`);
    if (item) item.scrollIntoView({ block: 'nearest' });
  }, []);

  const handleKeyDown = useCallback(
    (e: KeyboardEvent) => {
      switch (e.key) {
        case 'ArrowDown':
          e.preventDefault();
          setActiveIndex((prev) => {
            const next = Math.min(prev + 1, rows.length - 1);
            scrollToItem(next);
            return next;
          });
          break;
        case 'ArrowUp':
          e.preventDefault();
          setActiveIndex((prev) => {
            const next = Math.max(prev - 1, 0);
            scrollToItem(next);
            return next;
          });
          break;
        case 'Enter':
          e.preventDefault();
          runRow(rows[activeIndex]);
          break;
        case 'Escape':
          e.preventDefault();
          onClose();
          break;
      }
    },
    [rows, activeIndex, runRow, onClose, scrollToItem],
  );

  if (!isOpen || typeof document === 'undefined') return null;

  const hasQuery = query.trim().length > 0;
  const groupLabel = (kind: Row['kind']): string =>
    kind === 'action' ? 'Actions' : kind === 'tool' ? 'Go to surface' : hasQuery ? 'Pages' : 'Suggested pages';

  return createPortal(
    // The backdrop click is a pointer shortcut: Escape closes the palette from the keyboard (handleKeyDown).
    // biome-ignore lint/a11y/useKeyWithClickEvents: the keyboard closes the palette with Escape, handled on the dialog
    // biome-ignore lint/a11y/noStaticElementInteractions: a backdrop is not a control
    <div className={styles.overlay} onClick={onClose}>
      {/* biome-ignore lint/a11y/noStaticElementInteractions: the dialog only contains clicks and routes the palette's keys */}
      <div className={styles.dialog} onClick={(e) => e.stopPropagation()} onKeyDown={handleKeyDown}>
        <div className={styles.searchHeader}>
          <SearchIcon />
          <input
            className={styles.searchInput}
            ref={inputRef}
            type='text'
            placeholder='Search docs or run a command…'
            value={query}
            onChange={handleInputChange}
            aria-label='Search documentation or run a command'
            aria-activedescendant={rows[activeIndex] ? `palette-row-${activeIndex}` : undefined}
            role='combobox'
            aria-expanded={rows.length > 0}
            aria-controls='palette-results'
            aria-autocomplete='list'
          />
          <span className={styles.scopeChip}>docs</span>
        </div>

        {rows.length > 0 && (
          <div className={styles.resultsList} ref={listRef} id='palette-results' role='listbox'>
            {rows.map((row, i) => (
              <PaletteRow
                key={rowKey(row)}
                row={row}
                index={i}
                active={i === activeIndex}
                copied={copied}
                queryTokens={queryTokens}
                header={i === 0 || rows[i - 1].kind !== row.kind ? groupLabel(row.kind) : null}
                onRun={runRow}
                onHover={setActiveIndex}
              />
            ))}
          </div>
        )}

        {hasQuery && rows.length === 0 && (
          <div className={styles.emptyState}>
            <EmptyIcon />
            <span>No matches for &ldquo;{query}&rdquo;</span>
          </div>
        )}

        <div className={styles.searchFooter}>
          <div className={styles.footerHint}>
            <kbd className={styles.kbd}>↑</kbd>
            <kbd className={styles.kbd}>↓</kbd>
            <span>navigate</span>
          </div>
          <div className={styles.footerHint}>
            <kbd className={styles.kbd}>↵</kbd>
            <span>select</span>
          </div>
          <div className={styles.footerHint}>
            <kbd className={styles.kbd}>esc</kbd>
            <span>close</span>
          </div>
        </div>
      </div>
    </div>,
    document.body,
  );
}

function PaletteRow({
  row,
  index,
  active,
  copied,
  queryTokens,
  header,
  onRun,
  onHover,
}: {
  row: Row;
  index: number;
  active: boolean;
  copied: boolean;
  queryTokens: string[];
  header: string | null;
  onRun: (row: Row) => void;
  onHover: (index: number) => void;
}) {
  return (
    <div>
      {header && <div className={styles.groupHeader}>{header}</div>}
      {/* biome-ignore lint/a11y/useKeyWithClickEvents: the input drives the rows by the keyboard (aria-activedescendant) */}
      {/* biome-ignore lint/a11y/useFocusableInteractive: focus stays on the combobox input, which names the active row */}
      <div
        className={styles.resultItem}
        id={`palette-row-${index}`}
        data-row-index={index}
        role='option'
        aria-selected={active}
        data-active={active}
        onClick={() => onRun(row)}
        onMouseEnter={() => onHover(index)}
      >
        <RowIcon row={row} copied={copied} />
        <span className={styles.rowBody}>
          <div className={styles.resultTitle}>{rowTitle(row, queryTokens, copied)}</div>
          <div className={styles.resultMeta}>{rowMeta(row, queryTokens)}</div>
        </span>
        {active && <span className={styles.enterHint}>↵</span>}
      </div>
    </div>
  );
}

function rowKey(row: Row): string {
  if (row.kind === 'action') return `action-${row.id}`;
  if (row.kind === 'tool') return `tool-${row.id}`;
  return `result-${row.result.url}`;
}

function rowTitle(row: Row, tokens: string[], copied: boolean): React.ReactNode {
  if (row.kind === 'action') {
    return row.id === 'copymd' && copied ? 'Copied for LLM' : row.label;
  }
  if (row.kind === 'tool') return row.label;
  return highlightMatches(row.result.title, tokens);
}

function rowMeta(row: Row, tokens: string[]): React.ReactNode {
  if (row.kind === 'action') return row.hint;
  if (row.kind === 'tool') return row.hint;
  const { breadcrumbs, snippet } = row.result;
  if (breadcrumbs.length > 0) return breadcrumbs.join(' / ');
  if (snippet) return highlightMatches(snippet, tokens);
  return null;
}

function RowIcon({ row, copied }: { row: Row; copied: boolean }) {
  if (row.kind === 'tool') return <ToolGlyph tool={row.id} size={28} />;
  if (row.kind === 'action') {
    return <span className={styles.iconBox}>{copied ? <CheckIcon /> : <ClipboardIcon />}</span>;
  }
  return (
    <span className={styles.iconBox}>
      <FileIcon />
    </span>
  );
}

// ---------------------------------------------------------------------------
// Hook: Cmd+K / Ctrl+K keyboard shortcut to open search
// ---------------------------------------------------------------------------

export function useDocSearch() {
  const [isOpen, setIsOpen] = useState(false);

  useEffect(() => {
    const handler = (e: globalThis.KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.key === 'k') {
        e.preventDefault();
        setIsOpen((prev) => !prev);
      }
    };

    document.addEventListener('keydown', handler);
    return () => document.removeEventListener('keydown', handler);
  }, []);

  const open = useCallback(() => setIsOpen(true), []);
  const close = useCallback(() => setIsOpen(false), []);

  return { isOpen, open, close };
}

// ---------------------------------------------------------------------------
// Icons
// ---------------------------------------------------------------------------

function SearchIcon() {
  return (
    <svg
      width='20'
      height='20'
      viewBox='0 0 24 24'
      fill='none'
      stroke='currentColor'
      strokeWidth='2'
      strokeLinecap='round'
      strokeLinejoin='round'
      aria-hidden='true'
    >
      <circle cx='11' cy='11' r='8' />
      <line x1='21' y1='21' x2='16.65' y2='16.65' />
    </svg>
  );
}

function ClipboardIcon() {
  return (
    <svg
      width='15'
      height='15'
      viewBox='0 0 24 24'
      fill='none'
      stroke='currentColor'
      strokeWidth='2'
      strokeLinecap='round'
      strokeLinejoin='round'
      aria-hidden='true'
    >
      <rect width='8' height='4' x='8' y='2' rx='1' ry='1' />
      <path d='M16 4h2a2 2 0 0 1 2 2v14a2 2 0 0 1-2 2H6a2 2 0 0 1-2-2V6a2 2 0 0 1 2-2h2' />
    </svg>
  );
}

function CheckIcon() {
  return (
    <svg
      width='15'
      height='15'
      viewBox='0 0 24 24'
      fill='none'
      stroke='var(--color-success)'
      strokeWidth='2.5'
      strokeLinecap='round'
      strokeLinejoin='round'
      aria-hidden='true'
    >
      <path d='M20 6 9 17l-5-5' />
    </svg>
  );
}

function FileIcon() {
  return (
    <svg
      width='15'
      height='15'
      viewBox='0 0 24 24'
      fill='none'
      stroke='currentColor'
      strokeWidth='2'
      strokeLinecap='round'
      strokeLinejoin='round'
      aria-hidden='true'
    >
      <path d='M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z' />
      <path d='M14 2v6h6' />
    </svg>
  );
}

function EmptyIcon() {
  return (
    <svg
      width='40'
      height='40'
      viewBox='0 0 24 24'
      fill='none'
      stroke='currentColor'
      strokeWidth='1.5'
      strokeLinecap='round'
      strokeLinejoin='round'
      aria-hidden='true'
      style={{ opacity: 0.4 }}
    >
      <circle cx='11' cy='11' r='8' />
      <line x1='21' y1='21' x2='16.65' y2='16.65' />
      <line x1='8' y1='11' x2='14' y2='11' />
    </svg>
  );
}
