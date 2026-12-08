/**
 * The share links of a post: one plain address per network, which carries the
 * post's address and title to that network's own compose page. The post page
 * loads nothing from these networks; a reader leaves for one only by following
 * its link.
 */

/** What a share link carries. */
export interface ShareTarget {
  /** The post's absolute address, `https://putnami.dev/blog/<slug>`. */
  url: string;
  title: string;
}

export interface ShareLink {
  /** The network's name, and the link's text. */
  network: string;
  href: string;
}

/** The share links of a post, in the order the post lists them. */
export function shareLinks({ url, title }: ShareTarget): ShareLink[] {
  const address = encodeURIComponent(url);
  const text = encodeURIComponent(title);
  return [
    { network: 'LinkedIn', href: `https://www.linkedin.com/sharing/share-offsite/?url=${address}` },
    { network: 'X', href: `https://x.com/intent/post?text=${text}&url=${address}` },
    // Bluesky's compose page takes one text: the title, then the address.
    { network: 'Bluesky', href: `https://bsky.app/intent/compose?text=${encodeURIComponent(`${title} ${url}`)}` },
    { network: 'Hacker News', href: `https://news.ycombinator.com/submitlink?u=${address}&t=${text}` },
  ];
}

/** What the Copy link button writes to: the browser's clipboard, absent outside a secure context. */
export type AddressClipboard = Pick<Clipboard, 'writeText'> | undefined;

/** The outcome of a copy: the address is on the clipboard, or the clipboard is absent or refused it. */
export type CopyOutcome = 'copied' | 'failed';

/** Puts `url` on `clipboard`, and resolves to whether it did; it never rejects. */
export function copyAddress(url: string, clipboard: AddressClipboard): Promise<CopyOutcome> {
  return Promise.resolve()
    .then(() => {
      if (!clipboard) throw new Error('No clipboard in this context');
      return clipboard.writeText(url);
    })
    .then(
      (): CopyOutcome => 'copied',
      (): CopyOutcome => 'failed',
    );
}
