import { island } from '@putnami/web';
import { useState } from 'react';

type CopyState = 'idle' | 'copied' | 'failed';

// A type alias, not an interface: island props must fit a string-keyed record.
type CopyCommandProps = {
  command: string;
  /** The button's accessible name. */
  label: string;
  /** Announced once the command is on the clipboard. */
  copiedLabel: string;
  /** Announced when the browser refuses the clipboard: the command stays selectable. */
  failedLabel: string;
};

/**
 * The copy button of a command: an icon named by its label, so it never
 * crowds the command on a narrow screen. The command stays selectable text in
 * the page; the button only puts it on the clipboard, shows and announces
 * that it is copied, or that the browser refused.
 */
function CopyCommand({ command, label, copiedLabel, failedLabel }: CopyCommandProps) {
  const [state, setState] = useState<CopyState>('idle');
  const show = (next: CopyState) => {
    setState(next);
    setTimeout(() => setState('idle'), 1500);
  };
  // The clipboard API is absent outside a secure context: the call then
  // throws, and the promise chain turns it into the failed state.
  const copy = () =>
    Promise.resolve()
      .then(() => navigator.clipboard.writeText(command))
      .then(
        () => show('copied'),
        () => show('failed'),
      );
  return (
    <>
      <button
        type='button'
        className='t-copy'
        aria-label={label}
        data-state={state}
        onClick={copy}
        style={{
          alignItems: 'center',
          justifyContent: 'center',
          gap: 8,
          minWidth: 32,
          minHeight: 32,
          padding: '0 8px',
          color: 'inherit',
          font: 'inherit',
          fontWeight: 600,
        }}
      >
        <svg
          width='16'
          height='16'
          viewBox='0 0 24 24'
          fill='none'
          stroke='currentColor'
          strokeWidth='2'
          aria-hidden='true'
        >
          <rect x='9' y='9' width='12' height='12' />
          <path d='M5 15H3V3h12v2' />
        </svg>
        {state === 'copied' ? <span>{copiedLabel}</span> : null}
      </button>
      <span role='status' className='t-sr'>
        {state === 'copied' ? copiedLabel : state === 'failed' ? failedLabel : ''}
      </span>
    </>
  );
}

// `idle`: the button sits in the hero, and the page needs it only once a
// reader reaches for it.
export default island().load('idle').render(CopyCommand);
