import type { CSSProperties, HTMLAttributes, ReactNode } from 'react';
import { Link } from '@putnami/web';
import { SITE_COLORS as C, PAGE_MAX_WIDTH } from '../theme';

/*
 * The building blocks of the terminal-first pages. Each one carries the
 * measures of the design as inline styles; the shared classes (hover, tabs,
 * lists) live in design/site-css.ts.
 */

/** A section of a designed page, at the one page width (theme.ts). */
export function Section({
  padding,
  className,
  children,
}: {
  /** The CSS padding of the section; the sides stay 24px. */
  padding: string;
  className?: string;
  children: ReactNode;
}) {
  return (
    <section className={className} style={{ maxWidth: PAGE_MAX_WIDTH, margin: '0 auto', padding }}>
      {children}
    </section>
  );
}

/**
 * The full-width band of a hero, on the grid background; its content takes
 * the one page width. Other attributes (a `data-*` marker) go on the band.
 */
export function HeroBand({
  inner,
  children,
  ...attributes
}: { inner: CSSProperties; children: ReactNode } & HTMLAttributes<HTMLElement>) {
  return (
    <section {...attributes} className='t-grid' style={{ borderBottom: `1px solid ${C.border}` }}>
      <div style={{ maxWidth: PAGE_MAX_WIDTH, margin: '0 auto', ...inner }}>{children}</div>
    </section>
  );
}

/** The small square that opens a kicker; it flows with the text, so it stays beside the first word when the kicker wraps. */
export function Dot() {
  return (
    <span
      aria-hidden='true'
      style={{
        display: 'inline-block',
        width: 8,
        height: 8,
        marginRight: 10,
        verticalAlign: 'middle',
        background: C.accent,
      }}
    />
  );
}

/** The lowercase label above a heading; with `dot`, it opens with the accent square. */
export function Kicker({
  children,
  dot = false,
  style,
}: {
  children: ReactNode;
  dot?: boolean;
  style?: CSSProperties;
}) {
  return (
    <div className='t-kicker' style={style}>
      {dot ? <Dot /> : null}
      {children}
    </div>
  );
}

/** A box of monospace text: a command, a snippet, an output. */
export function CodeBox({
  children,
  style,
  background = C.bg,
}: {
  children: ReactNode;
  style?: CSSProperties;
  background?: string;
}) {
  return (
    <div className='t-mono' style={{ background, border: `1px solid ${C.border}`, padding: '14px 16px', ...style }}>
      {children}
    </div>
  );
}

/** The `$` that opens a shell command. */
export function Prompt() {
  return <span style={{ color: C.muted }}>$</span>;
}

/**
 * A terminal window: a title bar with three squares, then its body. `outlined`
 * draws the squares as outlines, like the agent sessions of the design.
 */
export function TermWindow({
  title,
  outlined = false,
  centered = false,
  style,
  children,
}: {
  title: ReactNode;
  outlined?: boolean;
  centered?: boolean;
  style?: CSSProperties;
  children: ReactNode;
}) {
  const square: CSSProperties = outlined
    ? { width: 10, height: 10, border: `1px solid ${C.border}` }
    : { width: 10, height: 10, background: C.border };
  return (
    <div style={{ border: `1px solid ${C.border}`, background: C.raised, ...style }}>
      <div
        className={outlined ? 't-mono' : undefined}
        style={
          outlined
            ? {
                display: 'flex',
                alignItems: 'center',
                gap: 8,
                padding: '10px 14px',
                borderBottom: `1px solid ${C.border}`,
                fontSize: 12,
                color: C.muted,
              }
            : {
                display: 'flex',
                alignItems: 'center',
                gap: 8,
                padding: '12px 16px',
                borderBottom: `1px solid ${C.border}`,
              }
        }
      >
        <span aria-hidden='true' style={square} />
        <span aria-hidden='true' style={square} />
        <span aria-hidden='true' style={square} />
        {centered ? (
          <span className='t-mono' style={{ flex: 1, textAlign: 'center', fontSize: 12, color: C.muted }}>
            {title}
          </span>
        ) : (
          <span style={{ marginLeft: 8 }}>{title}</span>
        )}
      </div>
      {children}
    </div>
  );
}

/** A row of cells separated by 1px lines, as the design draws its grids. */
export function CellGrid({ children, style }: { children: ReactNode; style?: CSSProperties }) {
  return (
    <div
      style={{
        display: 'flex',
        flexWrap: 'wrap',
        gap: 1,
        background: C.border,
        border: `1px solid ${C.border}`,
        ...style,
      }}
    >
      {children}
    </div>
  );
}

/** One cell of a `CellGrid`. */
export function Cell({
  basis,
  padding,
  gap,
  children,
}: {
  basis: string;
  padding: number;
  gap: number;
  children: ReactNode;
}) {
  return (
    <div
      style={{
        flex: `1 1 ${basis}`,
        minWidth: 0,
        background: C.bg,
        padding,
        display: 'flex',
        flexDirection: 'column',
        gap,
      }}
    >
      {children}
    </div>
  );
}

/** A heading in the type scale of the design. */
export function Heading({
  as: Tag = 'h2',
  size,
  style,
  children,
}: {
  as?: 'h1' | 'h2' | 'h3';
  /** The CSS font size, a clamp for a responsive heading. */
  size: string;
  style?: CSSProperties;
  children: ReactNode;
}) {
  return (
    <Tag
      style={{ margin: 0, fontSize: size, letterSpacing: '-0.02em', fontWeight: 700, lineHeight: 'normal', ...style }}
    >
      {children}
    </Tag>
  );
}

/** A paragraph in the soft text color of the design. */
export function Text({ style, children }: { style?: CSSProperties; children: ReactNode }) {
  return <p style={{ margin: 0, color: C.textSoft, lineHeight: 1.6, ...style }}>{children}</p>;
}

/** The accent button of the design: a site path, kept in the current locale. */
export function PrimaryLink({ to, style, children }: { to: string; style?: CSSProperties; children: ReactNode }) {
  return (
    <Link to={to} style={{ background: C.accent, color: C.bg, textDecoration: 'none', fontWeight: 600, ...style }}>
      {children}
    </Link>
  );
}
