import type { SupportStatus } from '../lib/support/catalog';
import { UNCLASSIFIED_LABEL } from '../lib/support/languages';

/**
 * A support status tag. Its word is the catalog's status, handed in by the
 * page, so the page never claims one itself.
 */
export function StatusTag({ status }: { status: SupportStatus | undefined }) {
  const tone = status === 'preview' ? ' t-pv' : status === 'stable' ? ' t-on' : '';
  return <span className={`t-mono t-st${tone}`}>{status ?? UNCLASSIFIED_LABEL}</span>;
}

const COUNT_WORDS = ['No', 'One', 'Two', 'Three', 'Four', 'Five', 'Six', 'Seven', 'Eight', 'Nine', 'Ten'];

/** A count that opens a heading: a word up to ten, digits above. */
export function countWord(count: number): string {
  return COUNT_WORDS[count] ?? String(count);
}
