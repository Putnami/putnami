import { island } from '@putnami/web';
import { useEffect, useRef, useState } from 'react';
import { type CopyOutcome, copyAddress } from '../../../lib/blog/share';

type CopyState = 'idle' | CopyOutcome;

// A type alias, not an interface: island props must fit a string-keyed record.
type CopyLinkProps = {
  /** The post's absolute address. */
  url: string;
};

const OUTCOME: Record<CopyOutcome, string> = {
  copied: 'Link copied',
  failed: 'Copy failed',
};

/**
 * The Copy link button of a post. It puts the post's address on the
 * clipboard; then, for 1.5 s, a status next to it shows and announces that
 * the link is copied, or that the copy failed. The button's label stays
 * "Copy link". Only the outcome of the latest click shows, and none once the
 * button is gone. Without JavaScript the button does nothing, and the address
 * stays in the browser's address bar.
 */
function CopyLink({ url }: CopyLinkProps) {
  const [state, setState] = useState<CopyState>('idle');
  // The number of the latest click: an outcome of an older click, or one
  // that arrives after unmount, is stale and ignored.
  const latest = useRef(0);
  const reset = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
  useEffect(
    () => () => {
      latest.current += 1;
      clearTimeout(reset.current);
    },
    [],
  );

  const copy = () => {
    latest.current += 1;
    const click = latest.current;
    clearTimeout(reset.current);
    setState('idle');
    void copyAddress(url, navigator.clipboard).then((outcome) => {
      if (click !== latest.current) return;
      setState(outcome);
      reset.current = setTimeout(() => setState('idle'), 1500);
    });
  };
  return (
    <>
      <button type='button' className='copy-link' onClick={copy}>
        Copy link
      </button>
      <span role='status' className='copy-outcome' data-state={state}>
        {state === 'idle' ? '' : OUTCOME[state]}
      </span>
    </>
  );
}

// `visible`: the button sits at the end of the post, and hydrates once a
// reader scrolls to it.
export default island().load('visible').render(CopyLink);
