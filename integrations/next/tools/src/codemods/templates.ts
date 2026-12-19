// The modules a codemod writes once into the project.
export const TEMPLATES = {
  'lib/fetch-cache.ts': `// An in-memory cache of successful GET answers, in place of Next.js's
// fetch(url, { next: { revalidate } }).
const cache = new Map<string, { expires: number; body: ArrayBuffer; init: ResponseInit }>();

export async function fetchWithRevalidate(input: string | URL, seconds: number, init?: RequestInit): Promise<Response> {
  const key = String(input);
  const now = Date.now();
  const hit = (init?.method ?? "GET") === "GET" ? cache.get(key) : undefined;
  if (hit && hit.expires > now) return new Response(hit.body.slice(0), hit.init);
  const res = await fetch(input, init);
  if (res.ok && (init?.method ?? "GET") === "GET") {
    const body = await res.arrayBuffer();
    const headers: [string, string][] = [];
    res.headers.forEach((value, name) => headers.push([name, value]));
    cache.set(key, { expires: now + seconds * 1000, body, init: { status: res.status, headers } });
    return new Response(body.slice(0), { status: res.status, headers });
  }
  return res;
}
`,
} as const;
