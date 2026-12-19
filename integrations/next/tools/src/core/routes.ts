// The App Router file conventions: which file of `app/` is a page, a layout,
// a route handler..., and the URL path its folder serves.
import { posix } from 'node:path';

export const APP_CONVENTIONS = [
  'page',
  'layout',
  'route',
  'loading',
  'error',
  'global-error',
  'not-found',
  'forbidden',
  'unauthorized',
  'template',
  'default',
] as const;
export type AppConvention = (typeof APP_CONVENTIONS)[number];

export const METADATA_FILES = [
  'opengraph-image',
  'twitter-image',
  'icon',
  'apple-icon',
  'favicon',
  'sitemap',
  'robots',
  'manifest',
];

export type AppFile = {
  path: string;
  /** Path inside the app directory, e.g. `(chat)/chat/[id]/page.tsx`. */
  inner: string;
  convention: AppConvention | 'metadata' | 'other';
  /** The metadata file name, for convention "metadata". */
  metadataName?: string;
  segments: string[];
  url: string;
  groups: string[];
  dynamic: string[];
  catchAll: boolean;
  optionalCatchAll: boolean;
  parallelSlots: string[];
  intercepting: boolean;
  privateFolder: boolean;
};

export function classifyAppFile(appDir: string, path: string): AppFile {
  const inner = path.slice(appDir.length + 1);
  const parts = inner.split('/');
  const file = parts.pop() as string;
  const base = file.replace(/\.[^.]+$/, '');
  const ext = file.slice(base.length);
  const isCode = /\.(t|j)sx?$/.test(ext);
  let convention: AppFile['convention'] = 'other';
  let metadataName: string | undefined;
  if (isCode && (APP_CONVENTIONS as readonly string[]).includes(base)) {
    convention = base as AppConvention;
  } else {
    const meta = METADATA_FILES.find((m) => base === m || new RegExp(`^${m}\\d*$`).test(base));
    if (meta) {
      convention = 'metadata';
      metadataName = meta;
    }
  }
  const groups: string[] = [];
  const dynamic: string[] = [];
  const parallelSlots: string[] = [];
  let catchAll = false;
  let optionalCatchAll = false;
  let intercepting = false;
  let privateFolder = false;
  const urlParts: string[] = [];
  for (const seg of parts) {
    if (/^\(\.{1,3}\)/.test(seg) || seg.startsWith('(..)')) {
      intercepting = true;
      urlParts.push(seg.replace(/^\((\.{1,3})\)/, ''));
    } else if (/^\(.+\)$/.test(seg)) {
      groups.push(seg);
    } else if (seg.startsWith('@')) {
      parallelSlots.push(seg);
    } else if (seg.startsWith('_')) {
      privateFolder = true;
      urlParts.push(seg);
    } else if (/^\[\[\.\.\..+\]\]$/.test(seg)) {
      optionalCatchAll = true;
      dynamic.push(seg.slice(5, -2));
      urlParts.push(`*${seg.slice(5, -2)}?`);
    } else if (/^\[\.\.\..+\]$/.test(seg)) {
      catchAll = true;
      dynamic.push(seg.slice(4, -1));
      urlParts.push(`*${seg.slice(4, -1)}`);
    } else if (/^\[.+\]$/.test(seg)) {
      dynamic.push(seg.slice(1, -1));
      urlParts.push(`:${seg.slice(1, -1)}`);
    } else {
      urlParts.push(seg);
    }
  }
  return {
    path,
    inner,
    convention,
    metadataName,
    segments: parts,
    url: `/${urlParts.join('/')}`,
    groups,
    dynamic,
    catchAll,
    optionalCatchAll,
    parallelSlots,
    intercepting,
    privateFolder,
  };
}

/** The folder of an app file inside the app dir with route groups removed. */
export function folderWithoutGroups(inner: string): string {
  return posix
    .dirname(inner)
    .split('/')
    .filter((s) => s !== '.' && !/^\(.+\)$/.test(s))
    .join('/');
}

export const HTTP_METHODS = ['GET', 'HEAD', 'POST', 'PUT', 'PATCH', 'DELETE', 'OPTIONS'] as const;

export const SEGMENT_CONFIG = [
  'dynamic',
  'dynamicParams',
  'revalidate',
  'fetchCache',
  'runtime',
  'preferredRegion',
  'maxDuration',
  'experimental_ppr',
];
