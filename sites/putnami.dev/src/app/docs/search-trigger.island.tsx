import { island } from '@putnami/web';
import styles from './search-trigger.module.css';

/**
 * The docs-hub search field. A static page ships zero JS, so this prominent
 * "search across every tool" trigger hydrates as its own small island: clicking
 * it dispatches a synthetic ⌘K keydown, which the search island's document
 * listener picks up across island boundaries and opens the command palette.
 */
function HubSearch() {
  const openPalette = () => document.dispatchEvent(new KeyboardEvent('keydown', { key: 'k', metaKey: true }));
  return (
    <button className={styles.trigger} type='button' onClick={openPalette} aria-label='Search the documentation'>
      <SearchIcon />
      <span className={styles.label}>Search across every tool…</span>
      <span className={styles.kbd}>
        <kbd>⌘</kbd>
        <kbd>K</kbd>
      </span>
    </button>
  );
}

function SearchIcon() {
  return (
    <svg
      width='19'
      height='19'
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

export default island().load('idle').render(HubSearch);
