/**
 * A terminal recording, written in Markdown as a fenced `recording` block and
 * played with HTML and CSS only: no video, no script, no library.
 *
 * The block is a plain transcript, so Copy as Markdown and llms.txt readers
 * get the same lines as text:
 *
 * - `$ <command>` is a command the reader types;
 * - `…` alone marks output left out;
 * - `--- browser <url>` ends the terminal: the next line is the heading the
 *   page shows, the lines after it are its text;
 * - any other line is output, copied from a real run.
 *
 * Each line appears after the one before it, and a command types itself out.
 * A reader who asks for reduced motion sees the whole transcript at once.
 */

/**
 * The recording's clock. The docs sanitizer keeps no inline style, so a line
 * carries its start as a slot number in `data-at`, and the site stylesheet
 * maps each slot to its delay (design/site-css.ts).
 */
export const RECORDING_SLOT_MS = 150;
/** The last slot the stylesheet maps: a longer recording waits there. */
export const RECORDING_MAX_SLOT = 160;

/** How many slots a command takes to type itself out. */
export const RECORDING_TYPING_SLOTS = 6;

const START = 3;
const AFTER_COMMAND = 2;
const LINE = 1;
const ELIDED = 5;
const AFTER_OUTPUT = 3;

interface Browser {
  url: string;
  heading: string;
  text: string[];
}

function escapeHtml(value: string): string {
  return value.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;');
}

/** An output line, with its check marks drawn in the success color. */
function outputHtml(line: string): string {
  return escapeHtml(line).replace(/✓/g, '<span class="rec-ok">✓</span>');
}

/** Render a `recording` block's source as the recording's HTML. */
export function renderRecording(source: string): string {
  const lines = source.replace(/\n+$/, '').split('\n');
  const browserAt = lines.findIndex((line) => line.startsWith('--- browser '));
  const terminal = browserAt === -1 ? lines : lines.slice(0, browserAt);
  const browser: Browser | undefined =
    browserAt === -1
      ? undefined
      : {
          url: lines[browserAt].slice('--- browser '.length).trim(),
          heading: lines[browserAt + 1] ?? '',
          text: lines.slice(browserAt + 2).filter((line) => line.trim() !== ''),
        };

  let at = START;
  const slot = () => Math.min(at, RECORDING_MAX_SLOT);
  const rows: string[] = [];
  let lastWasCommand = false;
  for (const line of terminal) {
    if (line.startsWith('$ ')) {
      if (rows.length > 0 && !lastWasCommand) at += AFTER_OUTPUT;
      rows.push(
        `<div class="rec-line rec-cmd" data-at="${slot()}"><span class="rec-prompt">$ </span>` +
          `<span class="rec-typed" data-at="${slot()}">${escapeHtml(line.slice(2))}</span></div>`,
      );
      at += RECORDING_TYPING_SLOTS + AFTER_COMMAND;
      lastWasCommand = true;
      continue;
    }
    const elided = line.trim() === '…';
    rows.push(
      `<div class="rec-line${elided ? ' rec-elided' : ''}" data-at="${slot()}">` +
        `${line === '' ? ' ' : outputHtml(line)}</div>`,
    );
    at += elided ? ELIDED : LINE;
    lastWasCommand = false;
  }
  at += AFTER_OUTPUT;

  const browserHtml = browser
    ? `<div class="rec-browser" data-at="${slot()}">` +
      `<div class="rec-bar"><span class="rec-dots" aria-hidden="true"></span>` +
      `<span class="rec-url">${escapeHtml(browser.url)}</span></div>` +
      `<div class="rec-page"><div class="rec-heading">${escapeHtml(browser.heading)}</div>` +
      browser.text.map((line) => `<div class="rec-text">${escapeHtml(line)}</div>`).join('') +
      `</div></div>`
    : '';

  return (
    `<figure class="rec">` +
    `<div class="rec-term"><div class="rec-bar"><span class="rec-dots" aria-hidden="true"></span>` +
    `<span class="rec-title">terminal</span></div>` +
    `<div class="rec-screen">${rows.join('')}</div></div>` +
    browserHtml +
    `</figure>`
  );
}
