import { ArrayOf, endpoint, File, Optional } from '@putnami/application';
import { detectFileType } from '@putnami/runtime';
import { storage } from '@putnami/storage';
import '../../store';

/** The largest photo this sample accepts; the server's own body limit (1 MiB) bounds the request. */
export const PHOTO_MAX_BYTES = 512 * 1024;

// POST /photos — upload a photo and its optional scans as multipart/form-data.
//
// `File()` makes the body multipart and declares what each part may be. The
// endpoint checks every bound before the handler runs: a photo whose leading
// bytes are not PNG or JPEG, whatever content type its sender wrote, or one
// past its bound, answers 400 with the field path (`body.photo`,
// `body.scans[1]`). OpenAPI publishes the multipart body, and the generated
// TypeScript client sends it as FormData.
//
// Demo-only and unauthenticated, like POST /files: gate uploads with
// `.secure()` in a real application.
export const POST = endpoint()
  .body({
    caption: String,
    photo: File({ type: ['image/png', 'image/jpeg'], maxBytes: PHOTO_MAX_BYTES }),
    scans: Optional(ArrayOf(File({ type: 'application/pdf', maxBytes: 64 * 1024 }))),
  })
  .returns({ key: String, caption: String, size: Number, scans: Number })
  .handle(async (ctx) => {
    const { caption, photo, scans } = await ctx.body();
    const client = await storage('files');
    const bytes = Buffer.from(await photo.arrayBuffer());
    // Stored under the type its content proved, not the one its sender wrote,
    // and under a key the server chose: a file name is the sender's text, and
    // two uploads with the same one must not overwrite each other.
    const contentType = detectFileType(bytes.subarray(0, 64)) ?? 'application/octet-stream';
    const extension = contentType === 'image/png' ? 'png' : 'jpg';
    const stored = await client.put(`photo-${crypto.randomUUID()}.${extension}`, bytes, { contentType });
    return { key: stored.key, caption, size: stored.size, scans: scans?.length ?? 0 };
  });
