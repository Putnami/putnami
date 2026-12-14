import { island, LocaleSuggestion } from '@putnami/web';
import suggestion from './locale-suggestion.messages';
import styles from './locale-suggestion.module.css';

/**
 * Offers the page in the reader's language, once the browser knows it: the
 * pages are pre-rendered and the same for every reader.
 */
function Suggestion() {
  return (
    <div className={styles.suggestionBar}>
      <LocaleSuggestion messages={suggestion} />
    </div>
  );
}

// One quiet line above the page; the link and the button read as text.
export default island().load('idle').render(Suggestion);
