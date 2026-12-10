/** The token a CSRF value masked by `maskCsrfToken` carries: `base64url(pad || token XOR pad)`. */
export function unmaskCsrfToken(value: string | undefined): string {
  const bytes = Buffer.from(value ?? '', 'base64url');
  const half = bytes.length / 2;
  return Buffer.from(bytes.subarray(half).map((b, i) => b ^ (bytes[i] as number))).toString('utf8');
}
