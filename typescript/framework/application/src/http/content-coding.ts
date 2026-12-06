/**
 * Content-coding negotiation from a request's `Accept-Encoding` header (RFC 9110, section 12.5.3).
 */

/** The quality of each coding an `Accept-Encoding` header lists, by lower-case name. */
type CodingQualities = ReadonlyMap<string, number>;

const NO_CODING: CodingQualities = new Map();

/** A quality value: `0` to `1`, with at most three decimals. */
const QUALITY = /^q\s*=\s*((?:0(?:\.\d{0,3})?)|(?:1(?:\.0{0,3})?))$/i;

/**
 * The parsed `Accept-Encoding` values, by header value: clients send a handful of
 * distinct values. The cache is cleared when full, so a flood of distinct values
 * keeps it bounded.
 */
const parsedHeaders = new Map<string, CodingQualities>();
const PARSED_HEADERS_SIZE = 64;
/** A longer header is parsed each time rather than kept. */
const PARSED_HEADERS_MAX_HEADER = 256;

function parseCodings(header: string): CodingQualities {
  const qualities = new Map<string, number>();
  for (const entry of header.split(',')) {
    const [rawName = '', ...params] = entry.split(';');
    const name = rawName.trim().toLowerCase();
    if (!name) continue;
    let quality = 1;
    for (const param of params) {
      const trimmed = param.trim();
      if (!/^q\s*=/i.test(trimmed)) continue;
      // A weight that is not a quality value accepts nothing: the plain body suits every client.
      const match = QUALITY.exec(trimmed);
      quality = match ? Number.parseFloat(match[1] ?? '0') : 0;
    }
    // `x-gzip` names gzip (RFC 9110, section 8.4.1.3). The first entry for a coding counts.
    const coding = name === 'x-gzip' ? 'gzip' : name;
    if (!qualities.has(coding)) qualities.set(coding, quality);
  }
  return qualities;
}

function codingsOf(header: string): CodingQualities {
  const cached = parsedHeaders.get(header);
  if (cached) return cached;
  const parsed = parseCodings(header);
  if (header.length <= PARSED_HEADERS_MAX_HEADER) {
    if (parsedHeaders.size >= PARSED_HEADERS_SIZE) parsedHeaders.clear();
    parsedHeaders.set(header, parsed);
  }
  return parsed;
}

/**
 * The content coding a response takes among the `offered` codings, listed in the
 * server's order of preference, for a request's `Accept-Encoding` header, or
 * `undefined` for no coding: the plain body.
 *
 * - A request without the header, or with an empty one, gets the plain body.
 * - A coding is acceptable when the header lists it, or `*`, with a quality above
 *   `0`: `gzip;q=0` refuses gzip. `x-gzip` names gzip. Names ignore case.
 * - The acceptable coding of highest quality wins; on a tie, the first offered.
 * - The plain body wins when the header lists `identity` with a higher quality.
 *
 * ```typescript
 * negotiateContentEncoding('br, gzip', ['gzip']); // 'gzip'
 * negotiateContentEncoding('gzip;q=0', ['gzip']); // undefined
 * negotiateContentEncoding(null, ['gzip']); // undefined
 * ```
 */
export function negotiateContentEncoding<T extends string>(
  header: string | null | undefined,
  offered: readonly T[],
): T | undefined {
  const codings = header ? codingsOf(header) : NO_CODING;
  if (codings.size === 0) return undefined;
  const any = codings.get('*');
  let chosen: T | undefined;
  let best = 0;
  for (const coding of offered) {
    const quality = codings.get(coding) ?? any ?? 0;
    if (quality > best) {
      chosen = coding;
      best = quality;
    }
  }
  const identity = codings.get('identity');
  return identity !== undefined && identity > best ? undefined : chosen;
}
