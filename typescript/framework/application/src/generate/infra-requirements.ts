/**
 * The committed infra declaration of a project generated with Bun alone.
 *
 * The preBuild hooks write their infra fragments under `.gen/infra/*.json`.
 * `putnami build` merges them into the committed `infra/requirements.json`
 * (go.putnami.dev/protocol/infra SyncGeneratedRequirements); this module
 * writes the same bytes, so `putnami-generate` declares the project's database
 * without the CLI. The merge identity, the conflict rule and the Biome fixed
 * point it renders mirror protocols/infra/merge.go and committed_format.go.
 */

import { randomBytes } from 'node:crypto';
import { existsSync, mkdirSync, readdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { basename, dirname, join } from 'node:path';
import { robustRenameSync } from '@putnami/runtime/robustio';

/** The schema URL of a per-project infra manifest. */
export const INFRA_SCHEMA_URL = 'https://putnami.dev/schemas/putnami-infra.json';

/** The infra protocol version this module writes. */
export const INFRA_PROTOCOL_VERSION = 2;

/** The one older version a generated fragment may carry, wire-compatible with the current one. */
const LEGACY_GENERATED_PROTOCOL_VERSION = 1;

/** Biome's json.formatter.lineWidth in typescript/extension/config/biome.json. */
const LINE_WIDTH = 120;

/** One indentation level: two spaces. */
const INDENT = '  ';

interface Database {
  name: string;
  engine: string;
  schemas?: string[];
}

interface Subscription {
  topic: string;
  delivery?: string;
}

interface StorageBucket {
  name: string;
  access?: string;
  public?: boolean;
  retention?: string;
}

interface ScheduledJob {
  name: string;
  schedule: string;
  entrypoint?: string;
}

interface Fragment {
  databases: Database[];
  publishes: string[];
  subscribes: Subscription[];
  storage: StorageBucket[];
  secrets: string[];
  scheduledJobs: ScheduledJob[];
}

/** What a sync did: the path it wrote, or none when nothing declares a resource, and its findings. */
export interface InfraSyncResult {
  path?: string;
  warnings: string[];
}

/**
 * Merge the infra fragments under `<project>/.gen/infra` into the committed
 * `<project>/infra/requirements.json`, in the bytes `putnami build` writes.
 * With no fragment that declares a resource, the committed file is removed.
 * The runtime defaults file (`.gen/infra/runtime.json`) is not a fragment. A
 * fragment that does not parse, and a conflicting value, are warnings: the
 * fragment is skipped and the first value stands, as the CLI reports them.
 */
export function syncGeneratedRequirements(projectRoot: string): InfraSyncResult {
  const warnings: string[] = [];
  const fragments = loadFragments(projectRoot, warnings);
  const merged = mergeFragments(fragments, warnings);
  const path = join(projectRoot, 'infra', 'requirements.json');
  const manifest = committedManifest(merged);
  if (manifest === undefined) {
    rmSync(path, { force: true });
    return { warnings };
  }
  return { path: writeCommitted(path, formatCommitted(manifest)), warnings };
}

function loadFragments(projectRoot: string, warnings: string[]): Fragment[] {
  const dir = join(projectRoot, '.gen', 'infra');
  if (!existsSync(dir)) return [];
  const names = readdirSync(dir, { withFileTypes: true })
    .filter((entry) => entry.isFile() && entry.name.endsWith('.json') && entry.name !== 'runtime.json')
    .map((entry) => entry.name)
    .sort(compareBytes);
  const fragments: Fragment[] = [];
  for (const name of names) {
    const path = join(dir, name);
    try {
      fragments.push(parseFragment(JSON.parse(readFileSync(path, 'utf8'))));
    } catch (error) {
      warnings.push(`${path}: ${(error as Error).message}`);
    }
  }
  return fragments;
}

function parseFragment(doc: unknown): Fragment {
  const object = asObject(doc, 'the fragment');
  const version = object['protocolVersion'];
  if (version !== INFRA_PROTOCOL_VERSION && version !== LEGACY_GENERATED_PROTOCOL_VERSION) {
    throw new Error(`protocolVersion ${JSON.stringify(version)} is not ${INFRA_PROTOCOL_VERSION}`);
  }
  const events = object['events'] === undefined ? {} : asObject(object['events'], 'events');
  return {
    databases: list(object['databases'], 'databases').map((value, i) => {
      const db = asObject(value, `databases[${i}]`);
      return {
        name: text(db['name'], `databases[${i}].name`),
        engine: text(db['engine'], `databases[${i}].engine`),
        schemas: list(db['schemas'], `databases[${i}].schemas`).map((s, j) => text(s, `databases[${i}].schemas[${j}]`)),
      };
    }),
    publishes: list(events['publishes'], 'events.publishes').map((s, i) => text(s, `events.publishes[${i}]`)),
    subscribes: list(events['subscribes'], 'events.subscribes').map((value, i) => {
      if (typeof value === 'string') return { topic: value };
      const sub = asObject(value, `events.subscribes[${i}]`);
      const delivery = sub['delivery'] === undefined ? '' : text(sub['delivery'], `events.subscribes[${i}].delivery`);
      return { topic: text(sub['topic'], `events.subscribes[${i}].topic`), delivery: canonicalDelivery(delivery) };
    }),
    storage: list(object['storage'], 'storage').map((value, i) => {
      const bucket = asObject(value, `storage[${i}]`);
      return {
        name: text(bucket['name'], `storage[${i}].name`),
        access: optionalText(bucket['access'], `storage[${i}].access`),
        public: bucket['public'] === true,
        retention: optionalText(bucket['retention'], `storage[${i}].retention`),
      };
    }),
    secrets: list(object['secrets'], 'secrets').map((s, i) => text(s, `secrets[${i}]`)),
    scheduledJobs: list(object['scheduledJobs'], 'scheduledJobs').map((value, i) => {
      const job = asObject(value, `scheduledJobs[${i}]`);
      return {
        name: text(job['name'], `scheduledJobs[${i}].name`),
        schedule: text(job['schedule'], `scheduledJobs[${i}].schedule`),
        entrypoint: optionalText(job['entrypoint'], `scheduledJobs[${i}].entrypoint`),
      };
    }),
  };
}

/** The merge of protocols/infra/merge.go, for fragments of one precedence. */
function mergeFragments(fragments: Fragment[], warnings: string[]): Fragment {
  const databases = new Map<string, Database>();
  const publishes = new Set<string>();
  const subscribes = new Map<string, Subscription>();
  const storage = new Map<string, StorageBucket>();
  const secrets = new Set<string>();
  const jobs = new Map<string, ScheduledJob>();
  for (const fragment of fragments) {
    for (const db of fragment.databases) {
      const key = `${db.name}\u0000${db.engine}`;
      const existing = databases.get(key);
      const schemas = new Set([...(existing?.schemas ?? []), ...(db.schemas ?? [])]);
      databases.set(key, { name: db.name, engine: db.engine, schemas: [...schemas].sort(compareBytes) });
    }
    for (const name of fragment.publishes) publishes.add(name);
    for (const sub of fragment.subscribes) {
      const existing = subscribes.get(sub.topic);
      subscribes.set(sub.topic, {
        topic: sub.topic,
        delivery: mergeDelivery(existing?.delivery ?? '', sub.delivery ?? ''),
      });
    }
    for (const bucket of fragment.storage) {
      const existing = storage.get(bucket.name);
      if (!existing) {
        storage.set(bucket.name, { ...bucket });
        continue;
      }
      existing.access = unionAccess(existing.access ?? '', bucket.access ?? '');
      existing.public = existing.public || bucket.public;
      if (bucket.retention && existing.retention && bucket.retention !== existing.retention) {
        warnings.push(
          `storage["${bucket.name}"].retention: bucket "${bucket.name}" retention "${bucket.retention}" conflicts with prior "${existing.retention}"`,
        );
        continue;
      }
      existing.retention ||= bucket.retention;
    }
    for (const name of fragment.secrets) secrets.add(name);
    for (const job of fragment.scheduledJobs) {
      const existing = jobs.get(job.name);
      if (!existing) {
        jobs.set(job.name, { ...job });
        continue;
      }
      if (job.schedule !== existing.schedule) {
        warnings.push(
          `scheduledJobs["${job.name}"].schedule: job "${job.name}" schedule "${job.schedule}" conflicts with prior "${existing.schedule}"`,
        );
        continue;
      }
      if (job.entrypoint && existing.entrypoint && job.entrypoint !== existing.entrypoint) {
        warnings.push(
          `scheduledJobs["${job.name}"].entrypoint: job "${job.name}" entrypoint "${job.entrypoint}" conflicts with prior "${existing.entrypoint}"`,
        );
        continue;
      }
      existing.entrypoint ||= job.entrypoint;
    }
  }
  const byName = <T extends { name: string }>(a: T, b: T) => compareBytes(a.name, b.name);
  return {
    databases: [...databases.values()].sort((a, b) => compareBytes(a.name, b.name) || compareBytes(a.engine, b.engine)),
    publishes: [...publishes].sort(compareBytes),
    subscribes: [...subscribes.values()].sort((a, b) => compareBytes(a.topic, b.topic)),
    storage: [...storage.values()].sort(byName),
    secrets: [...secrets].sort(compareBytes),
    scheduledJobs: [...jobs.values()].sort(byName),
  };
}

/** The committed document, its members in the order the Go struct declares them, or undefined when it declares nothing. */
function committedManifest(m: Fragment): Record<string, unknown> | undefined {
  const out: Record<string, unknown> = { $schema: INFRA_SCHEMA_URL, protocolVersion: INFRA_PROTOCOL_VERSION };
  let resources = false;
  if (m.databases.length > 0) {
    out['databases'] = m.databases.map((db) =>
      withoutEmpty({ name: db.name, engine: db.engine, schemas: db.schemas?.length ? db.schemas : undefined }),
    );
    resources = true;
  }
  if (m.publishes.length > 0 || m.subscribes.length > 0) {
    out['events'] = withoutEmpty({
      publishes: m.publishes.length ? m.publishes : undefined,
      subscribes: m.subscribes.length
        ? m.subscribes.map((s) => (s.delivery ? { topic: s.topic, delivery: s.delivery } : s.topic))
        : undefined,
    });
    resources = true;
  }
  if (m.storage.length > 0) {
    out['storage'] = m.storage.map((b) =>
      withoutEmpty({
        name: b.name,
        access: b.access || undefined,
        public: b.public || undefined,
        retention: b.retention || undefined,
      }),
    );
    resources = true;
  }
  if (m.secrets.length > 0) {
    out['secrets'] = m.secrets;
    resources = true;
  }
  if (m.scheduledJobs.length > 0) {
    out['scheduledJobs'] = m.scheduledJobs.map((j) =>
      withoutEmpty({ name: j.name, schedule: j.schedule, entrypoint: j.entrypoint || undefined }),
    );
    resources = true;
  }
  return resources ? out : undefined;
}

/**
 * Render `value` as Biome's JSON formatter leaves it (expand "auto"): objects
 * and arrays holding objects expanded one member per line, a scalar-only array
 * on one line when that line fits the print width.
 */
export function formatCommitted(value: unknown): string {
  return `${formatValue(value, '', 0, false)}\n`;
}

function formatValue(value: unknown, indent: string, startCol: number, trailingComma: boolean): string {
  if (Array.isArray(value)) return formatArray(value, indent, startCol, trailingComma);
  if (value !== null && typeof value === 'object') return formatObject(value as Record<string, unknown>, indent);
  return JSON.stringify(value);
}

function formatObject(object: Record<string, unknown>, indent: string): string {
  const keys = Object.keys(object);
  if (keys.length === 0) return '{}';
  const child = indent + INDENT;
  const lines = keys.map((key, i) => {
    const last = i === keys.length - 1;
    const prefix = `${JSON.stringify(key)}: `;
    return `${child}${prefix}${formatValue(object[key], child, child.length + prefix.length, !last)}${last ? '' : ','}`;
  });
  return `{\n${lines.join('\n')}\n${indent}}`;
}

function formatArray(items: unknown[], indent: string, startCol: number, trailingComma: boolean): string {
  if (items.length === 0) return '[]';
  if (items.every((item) => item === null || typeof item !== 'object')) {
    const collapsed = `[${items.map((item) => JSON.stringify(item)).join(', ')}]`;
    if (startCol + collapsed.length + (trailingComma ? 1 : 0) <= LINE_WIDTH) return collapsed;
  }
  const child = indent + INDENT;
  const lines = items.map(
    (item, i) =>
      `${child}${formatValue(item, child, child.length, i !== items.length - 1)}${i === items.length - 1 ? '' : ','}`,
  );
  return `[\n${lines.join('\n')}\n${indent}]`;
}

/** Write `text` at `path` atomically, and only when its bytes change. */
function writeCommitted(path: string, text: string): string {
  try {
    if (readFileSync(path, 'utf8') === text) return path;
  } catch {
    // absent: write it
  }
  mkdirSync(dirname(path), { recursive: true });
  const staged = join(dirname(path), `.${basename(path)}.${randomBytes(6).toString('hex')}.tmp`);
  writeFileSync(staged, text, { mode: 0o644 });
  try {
    robustRenameSync(staged, path);
  } catch (error) {
    rmSync(staged, { force: true });
    throw error;
  }
  return path;
}

function withoutEmpty(object: Record<string, unknown>): Record<string, unknown> {
  return Object.fromEntries(Object.entries(object).filter(([, value]) => value !== undefined));
}

function canonicalDelivery(delivery: string): string {
  return delivery === 'pull' ? '' : delivery;
}

function deliveryRank(delivery: string): number {
  if (delivery === 'push') return 3;
  if (delivery === 'stream') return 2;
  return 0;
}

function mergeDelivery(a: string, b: string): string {
  const winner = deliveryRank(b) > deliveryRank(a) ? b : a;
  return deliveryRank(winner) === 0 ? '' : winner;
}

function unionAccess(a: string, b: string): string {
  const read = [a, b].some((x) => x === 'read' || x === 'readwrite');
  const write = [a, b].some((x) => x === 'write' || x === 'readwrite');
  if (read && write) return 'readwrite';
  if (read) return 'read';
  if (write) return 'write';
  return '';
}

/** Go's string order: by UTF-16 code unit, which equals byte order for the ASCII names infra allows. */
function compareBytes(a: string, b: string): number {
  return a < b ? -1 : a > b ? 1 : 0;
}

function asObject(value: unknown, field: string): Record<string, unknown> {
  if (value === null || typeof value !== 'object' || Array.isArray(value)) throw new Error(`${field} is not an object`);
  return value as Record<string, unknown>;
}

function list(value: unknown, field: string): unknown[] {
  if (value === undefined || value === null) return [];
  if (!Array.isArray(value)) throw new Error(`${field} is not an array`);
  return value;
}

function text(value: unknown, field: string): string {
  if (typeof value !== 'string' || value === '') throw new Error(`${field} is not a non-empty string`);
  return value;
}

function optionalText(value: unknown, field: string): string | undefined {
  return value === undefined ? undefined : text(value, field);
}
