import type { MetaHTMLAttributes } from 'react';
import { useDocumentMeta } from './document-context';
import { documentHelper } from './document.helper';
import { useOwnedHeadTag } from './head-ownership';

type MetaAttr = MetaHTMLAttributes<HTMLMetaElement>;

export const Meta = (attr: MetaAttr) => {
  // Try React context first (works across Suspense/lazy boundaries)
  const contextMeta = useDocumentMeta();
  const inBrowser = !contextMeta && typeof window !== 'undefined';

  if (contextMeta) {
    // Use React context (preferred for SSR with lazy components)
    contextMeta.metas ||= [];
    const key = attr.name || attr.property || attr.httpEquiv;
    if (key) {
      const existingIndex = contextMeta.metas.findIndex((m) => (m.name || m.property || m.httpEquiv) === key);
      if (existingIndex >= 0) {
        contextMeta.metas[existingIndex] = attr;
      } else {
        contextMeta.metas.push(attr);
      }
    } else {
      contextMeta.metas.push(attr);
    }
  } else if (!inBrowser) {
    // SSR without the React context: the request-scoped document meta
    documentHelper().addMeta(attr);
  }

  // In the browser the tag stays in the head while this component is mounted.
  useOwnedHeadTag(inBrowser ? { kind: 'meta', attributes: attr } : undefined);

  return null;
};
