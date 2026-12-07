import { type MetaHTMLAttributes, useLayoutEffect, useState } from 'react';
import { BrowserDocumentHelper } from './document-browser.helper';

/** A head tag that a mounted component holds in the browser. */
export type OwnedHeadTag =
  | { kind: 'title'; title: string }
  | { kind: 'meta'; attributes: MetaHTMLAttributes<HTMLMetaElement> };

interface Owner {
  /**
   * The order of the first render of the component: the owner that rendered
   * last wins. A page that mounts with its layout renders after the layout's
   * tags when the layout renders them before its outlet, and a page that a
   * navigation mounts renders after its layout in every case.
   */
  readonly order: number;
  readonly tag: OwnedHeadTag;
}

const ownersByKey = new Map<string, Owner[]>();
let renderOrder = 0;

/**
 * The key that identifies a head tag: two tags with one key are one tag in the
 * head. A meta tag has the key of its name, property or http-equiv; a meta tag
 * with none of them is keyed by all its attributes.
 */
function headTagKey(tag: OwnedHeadTag): string {
  if (tag.kind === 'title') return 'title';
  const { name, property, httpEquiv } = tag.attributes;
  if (name) return `meta:name:${name}`;
  if (property) return `meta:property:${property}`;
  if (httpEquiv) return `meta:http-equiv:${httpEquiv}`;
  // Sorted, so the order of the props gives no other key.
  const attributes = Object.entries(tag.attributes)
    .filter(([, value]) => value !== undefined && value !== null)
    .sort(([a], [b]) => (a < b ? -1 : a > b ? 1 : 0));
  return `meta:${JSON.stringify(attributes)}`;
}

/**
 * Write the tag of the latest owner of `key` into the head. Without an owner,
 * a meta tag leaves the head and the title stays as it is.
 */
function applyHeadTag(key: string, released: OwnedHeadTag): void {
  const helper = new BrowserDocumentHelper();
  const owners = ownersByKey.get(key) ?? [];
  const latest = owners.reduce<Owner | undefined>(
    (current, owner) => (current === undefined || owner.order > current.order ? owner : current),
    undefined,
  );
  const tag = latest?.tag;
  if (tag?.kind === 'title') {
    helper.title = tag.title;
  } else if (tag?.kind === 'meta') {
    helper.addMeta(tag.attributes);
  } else if (released.kind === 'meta') {
    helper.removeMeta(released.attributes);
  }
}

function own(key: string, owner: Owner): void {
  const owners = ownersByKey.get(key) ?? [];
  owners.push(owner);
  ownersByKey.set(key, owners);
  applyHeadTag(key, owner.tag);
}

function release(key: string, owner: Owner): void {
  const owners = (ownersByKey.get(key) ?? []).filter((candidate) => candidate !== owner);
  if (owners.length > 0) {
    ownersByKey.set(key, owners);
  } else {
    ownersByKey.delete(key);
  }
  applyHeadTag(key, owner.tag);
}

/**
 * Hold `tag` in the browser head while the calling component is mounted.
 *
 * After a client navigation, the head holds the tags of the routes now
 * rendered: a tag no mounted component renders leaves the head, and the tag of
 * a layout comes back when the page that replaced it unmounts. The write runs
 * before the browser paints the new route. `undefined` holds nothing, as on
 * the server, where layout effects do not run.
 */
export function useOwnedHeadTag(tag: OwnedHeadTag | undefined): void {
  const [order] = useState(() => ++renderOrder);
  // The effect depends on the tag's content, not on the object a render makes.
  const content = tag === undefined ? undefined : JSON.stringify(tag);
  useLayoutEffect(() => {
    if (content === undefined) return;
    const owner: Owner = { order, tag: JSON.parse(content) as OwnedHeadTag };
    const key = headTagKey(owner.tag);
    own(key, owner);
    return () => release(key, owner);
  }, [order, content]);
}
