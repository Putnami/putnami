/**
 * Content-based file type detection.
 *
 * An uploaded part carries a content type its sender chose, so it proves
 * nothing. The leading bytes of the file do: most binary formats open with a
 * fixed signature. This table names the common ones, with no third-party
 * dependency; a text format (CSV, JSON, SVG) has no signature, and a field
 * that accepts one plugs its own detector.
 */

/** How many leading bytes a detector is handed: enough for every signature below. */
export const FILE_HEAD_BYTES = 64;

/**
 * A detector reads the leading bytes of a file, at most {@link FILE_HEAD_BYTES},
 * and names its media type, or `undefined` when it does not recognize them.
 */
export type FileTypeDetector = (head: Uint8Array) => string | undefined;

interface Signature {
  readonly type: string;
  readonly offset?: number;
  readonly bytes: readonly number[];
}

/**
 * The fixed signatures, in the order they are tried: a longer one before a
 * prefix of it. Every entry is a literal, with its ASCII text beside it, so a
 * bundle that never reads the table drops it, the package as published
 * included: its build strips the annotations that would mark a call pure.
 */
const SIGNATURES: readonly Signature[] = [
  { type: 'image/png', bytes: [0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a] },
  { type: 'image/jpeg', bytes: [0xff, 0xd8, 0xff] },
  { type: 'image/gif', bytes: [0x47, 0x49, 0x46, 0x38, 0x37, 0x61] /* GIF87a */ },
  { type: 'image/gif', bytes: [0x47, 0x49, 0x46, 0x38, 0x39, 0x61] /* GIF89a */ },
  { type: 'image/tiff', bytes: [0x49, 0x49, 0x2a, 0x00] },
  { type: 'image/tiff', bytes: [0x4d, 0x4d, 0x00, 0x2a] },
  { type: 'image/x-icon', bytes: [0x00, 0x00, 0x01, 0x00] },
  { type: 'application/pdf', bytes: [0x25, 0x50, 0x44, 0x46, 0x2d] /* %PDF- */ },
  { type: 'application/zip', bytes: [0x50, 0x4b, 0x03, 0x04] },
  { type: 'application/zip', bytes: [0x50, 0x4b, 0x05, 0x06] },
  { type: 'application/gzip', bytes: [0x1f, 0x8b] },
  { type: 'application/wasm', bytes: [0x00, 0x61, 0x73, 0x6d] },
  { type: 'audio/flac', bytes: [0x66, 0x4c, 0x61, 0x43] /* fLaC */ },
  { type: 'audio/ogg', bytes: [0x4f, 0x67, 0x67, 0x53] /* OggS */ },
  { type: 'audio/mpeg', bytes: [0x49, 0x44, 0x33] /* ID3 */ },
  { type: 'video/webm', bytes: [0x1a, 0x45, 0xdf, 0xa3] },
];

/** The ISO base media brands this detector names, by major brand. */
const BRANDS: Readonly<Record<string, string>> = {
  avif: 'image/avif',
  avis: 'image/avif',
  heic: 'image/heic',
  heix: 'image/heic',
  isom: 'video/mp4',
  iso2: 'video/mp4',
  mp41: 'video/mp4',
  mp42: 'video/mp4',
  avc1: 'video/mp4',
  dash: 'video/mp4',
  'M4V ': 'video/mp4',
};

/**
 * Every media type the built-in detector can name: the types of the table
 * above, then those the detector names from a container (RIFF, ISO base media)
 * or a frame (BMP, MPEG audio). A literal, like the table, for the same reason;
 * `readonly` is its only guard, since a call to `Object.freeze` would keep it
 * in every bundle.
 */
export const DETECTED_FILE_TYPES: readonly string[] = [
  'image/png',
  'image/jpeg',
  'image/gif',
  'image/tiff',
  'image/x-icon',
  'application/pdf',
  'application/zip',
  'application/gzip',
  'application/wasm',
  'audio/flac',
  'audio/ogg',
  'audio/mpeg',
  'video/webm',
  'image/webp',
  'image/bmp',
  'audio/wav',
  'image/avif',
  'image/heic',
  'video/mp4',
];

function startsWith(head: Uint8Array, bytes: readonly number[], offset = 0): boolean {
  if (head.length < offset + bytes.length) return false;
  for (let index = 0; index < bytes.length; index++) {
    if (head[offset + index] !== bytes[index]) return false;
  }
  return true;
}

function text(head: Uint8Array, offset: number, length: number): string {
  if (head.length < offset + length) return '';
  return String.fromCharCode(...head.subarray(offset, offset + length));
}

/**
 * An MPEG audio frame without an ID3 tag: an 11-bit frame sync, then a valid
 * version, layer, bitrate and sample rate. A UTF-16 byte order mark also opens
 * with 0xFF, so every field is checked, not the sync alone.
 */
function isMpegFrame(head: Uint8Array): boolean {
  if (head.length < 3 || head[0] !== 0xff || (head[1] & 0xe0) !== 0xe0) return false;
  // FF FE is the UTF-16LE byte order mark: text, whatever follows it.
  if (head[1] === 0xfe) return false;
  const version = (head[1] >> 3) & 0b11;
  const layer = (head[1] >> 1) & 0b11;
  const bitrate = head[2] >> 4;
  const sampleRate = (head[2] >> 2) & 0b11;
  return version !== 0b01 && layer !== 0b00 && bitrate !== 0b1111 && bitrate !== 0 && sampleRate !== 0b11;
}

/**
 * Name the media type of a file from its leading bytes, or `undefined` when no
 * built-in signature matches. A container format is named by its container:
 * a DOCX is an `application/zip`.
 */
export function detectFileType(head: Uint8Array): string | undefined {
  for (const signature of SIGNATURES) {
    if (startsWith(head, signature.bytes, signature.offset)) return signature.type;
  }
  if (text(head, 0, 4) === 'RIFF') {
    const form = text(head, 8, 4);
    if (form === 'WEBP') return 'image/webp';
    if (form === 'WAVE') return 'audio/wav';
  }
  if (text(head, 4, 4) === 'ftyp') return BRANDS[text(head, 8, 4)];
  // A BMP file header: "BM", the file size, then four reserved zero bytes.
  if (
    text(head, 0, 2) === 'BM' &&
    head.length >= 10 &&
    head[6] === 0 &&
    head[7] === 0 &&
    head[8] === 0 &&
    head[9] === 0
  )
    return 'image/bmp';
  if (isMpegFrame(head)) return 'audio/mpeg';
  return undefined;
}

/** Whether `detected` is one of the `accepted` media types, `image/*` style wildcards included. */
export function matchesFileType(detected: string, accepted: readonly string[]): boolean {
  const lower = detected.toLowerCase();
  return accepted.some((type) => {
    const declared = type.toLowerCase();
    if (declared === '*/*') return true;
    if (declared.endsWith('/*')) return lower.startsWith(declared.slice(0, -1));
    return lower === declared;
  });
}
