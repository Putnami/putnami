import { RECORDING_MAX_SLOT, RECORDING_SLOT_MS, RECORDING_TYPING_SLOTS } from '../lib/recording';
import { MONO_FONT, SANS_FONT, SITE_COLORS as C } from '../theme';

/**
 * The stylesheet of the terminal-first design: the font faces, the page
 * root, and the classes that the header, the footer and the designed pages
 * share. Everything else sits in the components, as inline styles.
 *
 * The designed pages size their boxes from the content, like the design
 * does, so `.t-root` restores `content-box` under the theme reset, which
 * loads after this sheet: the class selector outranks its `*`. The other
 * rules on elements use `:where()`, so a class always overrides them.
 */
export const SITE_CSS = `@font-face {
  font-family: 'JetBrains Mono';
  font-style: normal;
  font-weight: 400 500;
  font-display: swap;
  src: url(/fonts/jetbrains-mono-regular.woff2) format('woff2');
}
html {
  color-scheme: dark !important;
  background: ${C.bg};
}
.t-root {
  font-family: ${SANS_FONT};
  color: ${C.text};
  background: ${C.bg};
  line-height: normal;
  -webkit-font-smoothing: auto;
  -moz-osx-font-smoothing: auto;
}
.t-root *,
.t-root *::before,
.t-root *::after {
  box-sizing: content-box;
}
:where(.t-root) a {
  color: ${C.accent};
}
:where(.t-root) a:hover {
  color: ${C.accentHover};
}
:where(.t-root) code {
  font-family: ${MONO_FONT};
  font-size: 0.9em;
  color: ${C.text};
}
.t-mono {
  font-family: ${MONO_FONT};
}
.t-grid {
  background-image: linear-gradient(rgba(48, 54, 61, 0.5) 1px, transparent 1px),
    linear-gradient(90deg, rgba(48, 54, 61, 0.5) 1px, transparent 1px);
  background-size: 56px 56px;
}
.t-navlink {
  color: ${C.textSoft};
  text-decoration: none;
}
.t-navlink:hover {
  color: ${C.white};
}
.t-navlink[aria-current='page'] {
  color: ${C.white};
  border-bottom: 2px solid ${C.accent};
  padding-bottom: 2px;
}
/* A nav link in a row that centres its items keeps the current page's
   underline space in every state, so it never moves when it becomes current. */
.t-navlink-steady {
  border-bottom: 2px solid transparent;
  padding-bottom: 2px;
}
/* The footer: 3 columns of the same width on every screen, so a visitor
   scans them in one look. */
.t-footer-cols {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 200px));
  gap: 24px;
}
@media (max-width: 479px) {
  .t-footer-cols {
    grid-template-columns: repeat(3, minmax(0, 1fr));
    gap: 16px;
  }
}
.t-locale {
  color: ${C.muted};
  text-decoration: none;
}
.t-locale:hover,
.t-locale[aria-current='page'] {
  color: ${C.text};
}
.t-kicker {
  font-family: ${MONO_FONT};
  font-size: 13px;
  letter-spacing: 0.18em;
  color: ${C.muted};
}
.t-k { color: #ff7b72; }
.t-s { color: #a5d6ff; }
.t-f { color: #d2a8ff; }
.t-c { color: ${C.muted}; }
.t-t { color: #79c0ff; }
.t-ok { color: ${C.green}; }
.t-dim { color: ${C.muted}; }
.t-list {
  margin: 0;
  padding: 0;
  list-style: none;
  display: flex;
  flex-direction: column;
  gap: 12px;
  color: ${C.textSoft};
  line-height: 1.5;
  font-size: 15px;
}
.t-list li {
  display: flex;
  gap: 10px;
}
.t-list li::before {
  content: '';
  flex: 0 0 6px;
  height: 6px;
  margin-top: 9px;
  background: ${C.accent};
}
.t-tabs {
  position: relative;
}
.t-tabs > input {
  position: absolute;
  opacity: 0;
  width: 1px;
  height: 1px;
  pointer-events: none;
}
.t-tabbar {
  display: flex;
  flex-wrap: wrap;
  border-bottom: 1px solid ${C.border};
}
.t-tabbar label {
  cursor: pointer;
  color: ${C.muted};
  padding: 11px 16px;
  border-right: 1px solid ${C.border};
  font-size: 12px;
}
.t-tabbar label:hover {
  color: ${C.text};
}
.t-panel {
  display: none;
}
${[1, 2, 3, 4]
  .map(
    (n) => `.t-tabs > input:nth-of-type(${n}):checked ~ .t-panel[data-tab='${n}'] {
  display: block;
}
.t-tabs > input:nth-of-type(${n}):checked ~ .t-tabbar label:nth-of-type(${n}) {
  color: ${C.text};
  background: ${C.bg};
  box-shadow: inset 0 2px 0 ${C.accent};
}
.t-tabs > input:nth-of-type(${n}):focus-visible ~ .t-tabbar label:nth-of-type(${n}) {
  outline: 2px solid ${C.blue};
  outline-offset: -2px;
}`,
  )
  .join('\n')}
.t-btable {
  width: 100%;
  border-collapse: collapse;
  font-size: 13.5px;
}
.t-btable th,
.t-btable td {
  padding: 12px 0 12px 16px;
  border-bottom: 1px solid ${C.border};
  text-align: right;
  font-weight: 400;
  white-space: nowrap;
}
.t-btable th:first-child,
.t-btable td:first-child {
  text-align: left;
  padding-left: 0;
}
.t-btable th {
  color: ${C.muted};
  font-size: 12px;
}
.t-btable .t-hi {
  color: ${C.accent};
  font-weight: 500;
}
.t-btable .t-lo {
  color: ${C.muted};
}
.t-ctable td {
  white-space: normal;
  vertical-align: top;
}
.t-ctable td:first-child {
  color: ${C.text};
  white-space: nowrap;
}
.t-note {
  margin: 14px 0 0;
  font-size: 12.5px;
  line-height: 1.6;
  color: ${C.muted};
}
/* The header of a single static panel: drawn like a selected tab. */
.t-btab {
  flex: 1 1 220px;
  display: flex;
  flex-direction: column;
  gap: 6px;
  padding: 16px 20px;
  border-right: 1px solid ${C.border};
  font-size: 12px;
  color: ${C.text};
  background: ${C.bg};
  box-shadow: inset 0 2px 0 ${C.accent};
}
.t-btab strong {
  font-family: ${SANS_FONT};
  font-size: 17px;
  font-weight: 600;
  color: ${C.textSoft};
  letter-spacing: -0.01em;
}
.t-out {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px 14px;
  padding: 14px 18px;
  border-bottom: 1px solid ${C.border};
}
.t-out:last-child {
  border-bottom: 0;
}
.t-tag {
  flex: 0 0 auto;
  font-size: 12px;
  padding: 3px 8px;
}
.t-vt {
  width: 100%;
  border-collapse: collapse;
  font-size: 14px;
}
.t-vt th,
.t-vt td {
  padding: 13px 16px 13px 0;
  border-bottom: 1px solid ${C.border};
  text-align: left;
  vertical-align: top;
  font-weight: 400;
}
.t-vt th {
  color: ${C.muted};
  font-size: 12px;
}
.t-vt td:first-child {
  color: ${C.accent};
  white-space: nowrap;
}
.t-vt td:last-child {
  color: ${C.muted};
  white-space: nowrap;
}
.t-st {
  font-size: 11.5px;
  padding: 2px 7px;
  border: 1px solid ${C.border};
  color: ${C.muted};
  white-space: nowrap;
}
.t-st.t-pv {
  border-color: ${C.blue};
  color: ${C.blue};
}
.t-st.t-on {
  border-color: ${C.accent};
  color: ${C.accent};
}
.t-card {
  flex: 1 1 300px;
  min-width: 0;
  background: ${C.bg};
  padding: 24px;
  display: flex;
  flex-direction: column;
  gap: 10px;
}
.t-mx {
  width: 100%;
  border-collapse: collapse;
  font-size: 13.5px;
}
.t-mx th,
.t-mx td {
  padding: 12px 0 12px 14px;
  border-bottom: 1px solid ${C.border};
  text-align: center;
  font-weight: 400;
}
.t-mx th:first-child,
.t-mx td:first-child {
  text-align: left;
  padding-left: 0;
  color: ${C.text};
  white-space: nowrap;
}
.t-mx th {
  color: ${C.muted};
  font-size: 12px;
}
.t-y { color: ${C.accent}; }
.t-n { color: ${C.muted}; }
.t-copy {
  background: none;
  border: 0;
  color: ${C.muted};
  cursor: pointer;
  padding: 0;
  display: flex;
}
.t-copy:hover {
  color: ${C.text};
}
.t-copy[data-state='copied'] {
  color: ${C.accent};
}
.t-copy[data-state='failed'] {
  color: ${C.red};
}
.t-sr {
  position: absolute;
  width: 1px;
  height: 1px;
  overflow: hidden;
  clip: rect(0 0 0 0);
  white-space: nowrap;
}

/* A terminal recording in a docs page (lib/recording.ts): each line shows
   at its delay, a command types itself out, then the browser frame shows
   the page that answers. */
.rec {
  margin: 24px 0;
  display: grid;
  gap: 16px;
}
.rec-term,
.rec-browser {
  border: 1px solid ${C.border};
  background: ${C.surface};
  min-width: 0;
}
.rec-bar {
  display: flex;
  align-items: center;
  gap: 12px;
  padding: 9px 14px;
  border-bottom: 1px solid ${C.border};
  font-family: ${MONO_FONT};
  font-size: 12px;
  color: ${C.muted};
}
.rec-dots {
  flex: 0 0 auto;
  width: 8px;
  height: 8px;
  border-radius: 50%;
  background: ${C.border};
  box-shadow: 14px 0 0 ${C.border}, 28px 0 0 ${C.border};
  margin-right: 28px;
}
.rec-url {
  flex: 1 1 auto;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  padding: 3px 10px;
  background: ${C.bg};
  color: ${C.textSoft};
}
.rec-screen {
  padding: 14px 16px;
  overflow-x: auto;
  font-family: ${MONO_FONT};
  font-size: 12.5px;
  line-height: 1.6;
  color: ${C.textSoft};
  white-space: pre;
}
.rec-cmd {
  color: ${C.white};
}
.rec-prompt {
  color: ${C.accent};
}
.rec-ok {
  color: ${C.green};
}
.rec-elided {
  color: ${C.muted};
}
.rec-typed {
  display: inline-block;
  vertical-align: bottom;
  overflow: hidden;
}
.rec-page {
  padding: 32px 20px;
  text-align: center;
  background: #ffffff;
  color: #1f2328;
}
.rec-heading {
  font-family: ${SANS_FONT};
  color: #1f2328;
  font-size: 28px;
  font-weight: 700;
}
.rec-text {
  margin-top: 8px;
  font-family: ${SANS_FONT};
  font-size: 17px;
  color: #59636e;
}
@keyframes rec-show {
  from {
    visibility: hidden;
  }
  to {
    visibility: visible;
  }
}
@keyframes rec-type {
  from {
    clip-path: inset(0 100% 0 0);
  }
}
@keyframes rec-open {
  from {
    opacity: 0;
    transform: translateY(8px);
  }
}
.rec-line {
  animation: rec-show 1ms linear both;
}
.rec-typed {
  animation: rec-type ${RECORDING_TYPING_SLOTS * RECORDING_SLOT_MS}ms steps(24) both;
}
.rec-browser {
  animation: rec-open 400ms ease-out both;
}
${Array.from(
  { length: RECORDING_MAX_SLOT + 1 },
  (_, at) => `.rec [data-at='${at}'] { animation-delay: ${at * RECORDING_SLOT_MS}ms; }`,
).join('\n')}
@media (prefers-reduced-motion: reduce) {
  .rec-line,
  .rec-typed,
  .rec-browser {
    animation: none;
  }
}
.t-docs-tree {
  margin-bottom: 24px;
  border: 1px solid ${C.border};
  background: ${C.surface};
}
.t-docs-tree > summary {
  cursor: pointer;
  padding: 12px 16px;
  font-family: ${MONO_FONT};
  font-size: 13px;
  color: ${C.textSoft};
}
.t-docs-tree[open] > summary {
  border-bottom: 1px solid ${C.border};
}
.t-docs-tree > :not(summary) {
  padding: 16px;
}
@media (min-width: 768px) {
  .t-docs-tree {
    display: none;
  }
}
/* Below the md breakpoint a table wider than the column scrolls inside it,
   and a long token breaks, so the page itself never scrolls sideways. */
@media (max-width: 767px) {
  .t-docs-body {
    overflow-wrap: break-word;
  }
  .t-docs-body table {
    display: block;
    overflow-x: auto;
  }
}
`;
