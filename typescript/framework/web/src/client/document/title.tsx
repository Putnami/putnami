import type { HtmlHTMLAttributes } from 'react';
import { useDocumentMeta } from './document-context';
import { documentHelper } from './document.helper';
import { useOwnedHeadTag } from './head-ownership';

type TitleAttr = HtmlHTMLAttributes<HTMLTitleElement>;

export const Title = (attr: TitleAttr) => {
  // Try React context first (works across Suspense/lazy boundaries)
  const contextMeta = useDocumentMeta();
  const inBrowser = !contextMeta && typeof window !== 'undefined';

  const title = typeof attr.children === 'string' ? attr.children : attr.title;

  if (title && !inBrowser) {
    if (contextMeta) {
      // Use React context (preferred for SSR with lazy components)
      contextMeta.title = title;
    } else {
      // SSR without the React context: the request-scoped document meta
      documentHelper().title = title;
    }
  }

  // In the browser the title stays while this component is mounted.
  useOwnedHeadTag(inBrowser && title ? { kind: 'title', title } : undefined);

  return null;
};
