import { createHmac, randomBytes } from 'node:crypto';
import { UUID_V7_RE } from './sanitize/vocabulary';

/** How many leading bytes of a page-view id its tag is computed over. */
const TAGGED_BYTES = 12;

/** Domain separation of the page-view tag from every other HMAC under the same key. */
const PAGE_VIEW_TAG_LABEL = 'putnami.analytics.page-view-id\0';

/**
 * Generates a UUID version 7 (body §D.12).
 *
 * Time-ordered by construction: the first 48 bits are the Unix millisecond,
 * so the primary key of `analytics_event` clusters by arrival instead of
 * scattering an index the way UUID v4 does. The browser generates the same
 * shape from `crypto.getRandomValues`, and the id is what makes a retried
 * beacon idempotent — it must never change across a retry.
 *
 * @param now - The millisecond timestamp to encode; defaults to the clock.
 * @returns A lowercase, dashed UUID v7.
 */
export function uuidv7(now: number = Date.now()): string {
  return format(uuidv7Bytes(now));
}

/**
 * Generates the id of a page view the server records (ADR 0006).
 *
 * A UUID v7 whose last 32 bits are an HMAC of its first 96 bits under the
 * analytics secret, so any instance holding the secret tells an id the server
 * minted from one the browser minted, with no shared state. The remaining 42
 * random bits keep two ids minted in one millisecond apart.
 *
 * @param secret - The analytics secret.
 * @param now - The millisecond timestamp to encode; defaults to the clock.
 * @returns A lowercase, dashed UUID v7 that {@link isPageViewId} accepts.
 */
export function pageViewId(secret: string, now: number = Date.now()): string {
  const bytes = uuidv7Bytes(now);
  bytes.set(pageViewTag(secret, bytes), TAGGED_BYTES);
  return format(bytes);
}

/**
 * Reports whether the server minted this page-view id under this secret.
 *
 * A browser-minted UUID v7 passes with a probability of 2^-32.
 *
 * @param id - A page-view event id.
 * @param secret - The analytics secret.
 * @returns True for an id {@link pageViewId} minted under `secret`.
 */
export function isPageViewId(id: string, secret: string): boolean {
  if (!UUID_V7_RE.test(id)) {
    return false;
  }
  const bytes = Buffer.from(id.replaceAll('-', ''), 'hex');
  return pageViewTag(secret, bytes).equals(bytes.subarray(TAGGED_BYTES));
}

/** The 16 bytes of a UUID v7: the millisecond, the version, the variant, and random bits. */
function uuidv7Bytes(now: number): Buffer {
  const bytes = Buffer.alloc(16);
  let ms = Math.floor(now);
  for (let index = 5; index >= 0; index--) {
    bytes[index] = ms % 256;
    ms = Math.floor(ms / 256);
  }
  const random = randomBytes(10);
  bytes[6] = 0x70 | (random[0] & 0x0f);
  bytes[7] = random[1];
  bytes[8] = 0x80 | (random[2] & 0x3f);
  bytes.set(random.subarray(3), 9);
  return bytes;
}

/** The 4-byte tag of a page-view id, over its first {@link TAGGED_BYTES} bytes. */
function pageViewTag(secret: string, bytes: Buffer): Buffer {
  return createHmac('sha256', secret)
    .update(PAGE_VIEW_TAG_LABEL)
    .update(bytes.subarray(0, TAGGED_BYTES))
    .digest()
    .subarray(0, 4);
}

/** The lowercase, dashed spelling of 16 bytes. */
function format(bytes: Buffer): string {
  const hex = bytes.toString('hex');
  return [hex.slice(0, 8), hex.slice(8, 12), hex.slice(12, 16), hex.slice(16, 20), hex.slice(20)].join('-');
}
