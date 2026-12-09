import { describe, expect } from 'bun:test';
import { specTest } from '@putnami/spectest';
import {
  ArrayOf,
  DETECTED_FILE_TYPES,
  detectFileType,
  File,
  matchesFileType,
  Optional,
  validateSchema,
} from '../src/shared/schema';

const feature = 'typescript/declarative-schema';
const requirement = 'file-fields';

const PNG = new Uint8Array([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0, 0, 0, 13]);

function bytes(...parts: (string | number[])[]): Uint8Array {
  const out: number[] = [];
  for (const part of parts) {
    if (typeof part === 'string') out.push(...Array.from(part, (char) => char.charCodeAt(0)));
    else out.push(...part);
  }
  return new Uint8Array(out);
}

describe('File()', () => {
  specTest(
    'accepts a Blob within its bound, typed as the platform File',
    { feature, requirement, check: 'a-file-within-its-bound-is-accepted' },
    () => {
      const schema = { avatar: File({ type: 'image/png', maxBytes: 16 }), note: Optional(File({ maxBytes: 4 })) };
      const avatar = new globalThis.File([PNG], 'a.png', { type: 'image/png' });
      const { data, errors } = validateSchema(schema, { avatar });
      expect(errors).toEqual([]);
      expect(data['avatar']).toBe(avatar);
      // At the bound is within it.
      expect(validateSchema(schema, { avatar: new Blob([new Uint8Array(16)]) }).errors).toEqual([]);
    },
  );

  specTest(
    'reports a file past its bound, a missing file and a non-Blob value by their path',
    { feature, requirement, check: 'a-file-past-its-bound-or-not-a-blob-is-a-field-error' },
    () => {
      const schema = { avatar: File({ maxBytes: 4 }), photos: ArrayOf(File({ maxBytes: 2 })) };
      const { errors } = validateSchema(
        schema,
        { avatar: new Blob([new Uint8Array(5)]), photos: [new Blob(['ok']), 'text', new Blob(['big'])] },
        { label: 'body', coerce: true },
      );
      expect(errors).toEqual([
        { field: 'body.avatar', message: 'body.avatar must be at most 4 bytes' },
        { field: 'body.photos[1]', message: 'body.photos[1] must be of type file' },
        { field: 'body.photos[2]', message: 'body.photos[2] must be at most 2 bytes' },
      ]);
      expect(validateSchema(schema, { photos: [] }, { label: 'body' }).errors).toEqual([
        { field: 'body.avatar', message: 'body.avatar is required' },
      ]);
    },
  );

  specTest(
    'names common formats from their leading bytes, and nothing it does not know',
    { feature, requirement, check: 'common-formats-are-detected-from-their-leading-bytes' },
    () => {
      const cases: [Uint8Array, string | undefined][] = [
        [PNG, 'image/png'],
        [bytes([0xff, 0xd8, 0xff, 0xe0]), 'image/jpeg'],
        [bytes('GIF87a'), 'image/gif'],
        [bytes('GIF89a'), 'image/gif'],
        [bytes('RIFF', [0, 0, 0, 0], 'WEBP'), 'image/webp'],
        [bytes('RIFF', [0, 0, 0, 0], 'WAVE'), 'audio/wav'],
        [bytes([0, 0, 0, 0x20], 'ftypavif'), 'image/avif'],
        [bytes([0, 0, 0, 0x20], 'ftypheic'), 'image/heic'],
        [bytes([0, 0, 0, 0x20], 'ftypisom'), 'video/mp4'],
        [bytes('%PDF-1.7'), 'application/pdf'],
        [bytes('PK', [3, 4]), 'application/zip'],
        [bytes([0x1f, 0x8b, 8]), 'application/gzip'],
        [bytes('ID3', [4]), 'audio/mpeg'],
        [bytes([0xff, 0xfb, 0x90]), 'audio/mpeg'],
        [bytes('II*', [0]), 'image/tiff'],
        [bytes('BM', [0x3a, 0, 0, 0, 0, 0, 0, 0]), 'image/bmp'],
        [bytes('BMW is a text that opens like a bitmap'), undefined],
        [bytes([0xff, 0xfe], 'n', [0]), undefined],
        [bytes([0xff, 0xfe], 'h', [0]), undefined],
        [bytes([0, 0, 0, 0x20], 'ftypqt  '), undefined],
        [bytes('OggS'), 'audio/ogg'],
        [bytes('fLaC'), 'audio/flac'],
        [bytes([0x1a, 0x45, 0xdf, 0xa3]), 'video/webm'],
        [bytes([0, 0x61, 0x73, 0x6d]), 'application/wasm'],
        [bytes([0, 0, 1, 0]), 'image/x-icon'],
        [bytes('name,age\n'), undefined],
        [bytes('RIFF'), undefined],
        [new Uint8Array(0), undefined],
      ];
      for (const [head, type] of cases) {
        expect(detectFileType(head)).toBe(type);
      }
      // The list names each type a case detects, once, and no other.
      const detected = new Set(cases.flatMap(([, type]) => (type ? [type] : [])));
      expect([...DETECTED_FILE_TYPES].sort()).toEqual([...detected].sort());
      expect(matchesFileType('image/png', ['image/*'])).toBe(true);
      expect(matchesFileType('IMAGE/PNG', ['image/png'])).toBe(true);
      expect(matchesFileType('application/pdf', ['image/*'])).toBe(false);
      expect(matchesFileType('application/pdf', ['*/*'])).toBe(true);
    },
  );

  specTest(
    'keeps a declared detector on the descriptor for a format it names',
    { feature, requirement, check: 'a-declared-detector-extends-detection' },
    () => {
      const detect = (head: Uint8Array) => (head[0] === 0x7b ? 'application/json' : undefined);
      const descriptor = File({ type: ['application/json', 'image/png'], maxBytes: 64, detect });
      expect(descriptor.baseType).toBe('file');
      expect(descriptor.file).toEqual({ types: ['application/json', 'image/png'], maxBytes: 64, detect });
    },
  );

  specTest(
    'refuses a type no detector can name, a malformed type and a missing bound where they are declared',
    { feature, requirement, check: 'an-undetectable-declared-type-is-refused' },
    () => {
      expect(() => File({ type: 'text/csv', maxBytes: 10 })).toThrow(/cannot be detected .* detect function/);
      expect(() => File({ type: 'text/*', maxBytes: 10 })).toThrow(/cannot be detected/);
      expect(() => File({ type: 'png', maxBytes: 10 })).toThrow(/not a media type/);
      expect(() => File({ maxBytes: 0 })).toThrow(/strictly positive byte bound/);
      expect(() => File({ maxBytes: 1.5 })).toThrow(/strictly positive byte bound/);
      // A wildcard that covers a detected type, and any type at all, are declarable.
      expect(File({ type: 'image/*', maxBytes: 10 }).file?.types).toEqual(['image/*']);
      expect(File({ type: '*/*', maxBytes: 10 }).file?.types).toEqual(['*/*']);
    },
  );
});
