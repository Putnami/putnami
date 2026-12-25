/**
 * The image putnami-build stages a Dockerfile for: the image `putnami package
 * --docker` assembles. The corpus is the one the TypeScript extension's Go
 * packager replays (internal/pkg/docker_image_parity_test.go).
 */
import {
  chmodSync,
  mkdirSync,
  mkdtempSync,
  readdirSync,
  readFileSync,
  renameSync,
  rmSync,
  statSync,
  writeFileSync,
} from 'node:fs';
import { tmpdir } from 'node:os';
import { join, relative } from 'node:path';
import { afterEach, beforeEach, describe, expect, it } from 'bun:test';
import { specTest } from '@putnami/runtime/spectest';
import {
  assertImageOutdir,
  dockerfile,
  IMAGE_BASE,
  IMAGE_CACHE_FOLDER,
  imagePort,
  stagePublicFiles,
  writeImageContext,
} from '../../src/build/image';

const SPEC = { feature: 'typescript/application-lifecycle', requirement: 'build-runner' } as const;

interface ImageCase {
  name: string;
  projectName: string;
  binary: string;
  port: number;
  platform: string;
  hasAssets: boolean;
  expect: {
    layers: Layer[];
    env: string[];
    entrypoint: string[];
    workingDir: string;
    exposedPorts: string[];
  };
}

/** A layer: its image path, its mode and, for an empty directory the image's user owns, its uid:gid owner. */
interface Layer {
  path: string;
  mode: string;
  owner?: string;
}

const corpus = JSON.parse(readFileSync(join(import.meta.dir, '../fixtures/image-parity.json'), 'utf8')) as {
  base: string;
  cases: ImageCase[];
};

/** The image a Dockerfile of COPY, ENV, WORKDIR, EXPOSE and ENTRYPOINT lines describes. */
function describeImage(text: string) {
  const image = { from: '', platform: '', layers: [] as Layer[], env: [] as string[] } as {
    from: string;
    platform: string;
    layers: Layer[];
    env: string[];
    entrypoint?: string[];
    workingDir?: string;
    exposedPorts?: string[];
  };
  for (const line of text.split('\n')) {
    if (line === '' || line.startsWith('#')) continue;
    const [instruction, ...args] = line.split(' ');
    switch (instruction) {
      case 'FROM':
        image.platform = args[0].replace('--platform=', '');
        image.from = args[1];
        break;
      case 'COPY': {
        // A file COPY names its mode. The asset directory COPY names none: a
        // --chmod would set its directories' mode too, so the staged context
        // carries the modes (0755 directories, 0644 files; see the staging test).
        // The cache folder COPY also names its owner: the image's user writes it.
        const flags: Record<string, string> = {};
        while (args[0]?.startsWith('--')) {
          const [name, value] = (args.shift() as string).slice(2).split('=');
          flags[name] = value;
        }
        const { chmod, chown } = flags;
        const [source, target] = args;
        if (chown !== undefined) {
          if (source !== IMAGE_CACHE_FOLDER || chmod === undefined)
            throw new Error(`a --chown COPY that is not the cache folder with its mode: ${line}`);
          image.layers.push({ path: `${target}/`, mode: chmod, owner: chown });
        } else if (source === '.gen/public') {
          if (chmod !== undefined)
            throw new Error(`a --chmod on the asset directory COPY sets its directories' mode: ${line}`);
          image.layers.push({ path: `${target}/`, mode: '0644' });
        } else {
          if (chmod === undefined) throw new Error(`COPY of a file without --chmod: ${line}`);
          image.layers.push({ path: target, mode: chmod });
        }
        break;
      }
      case 'ENV':
        image.env.push(...args);
        break;
      case 'WORKDIR':
        image.workingDir = args[0];
        break;
      case 'EXPOSE':
        image.exposedPorts = args;
        break;
      case 'ENTRYPOINT':
        image.entrypoint = JSON.parse(args.join(' '));
        break;
      default:
        throw new Error(`unexpected instruction ${instruction}`);
    }
  }
  return image;
}

describe('image', () => {
  let root: string;

  beforeEach(() => {
    root = mkdtempSync(join(tmpdir(), 'putnami-image-'));
  });

  afterEach(() => {
    rmSync(root, { recursive: true, force: true });
  });

  specTest(
    'describes the image the CLI assembles, for every corpus case',
    { ...SPEC, check: 'the-dockerfile-builds-the-cli-image' },
    () => {
      expect(IMAGE_BASE).toBe(corpus.base);
      for (const c of corpus.cases) {
        const image = describeImage(
          dockerfile({
            binary: c.binary,
            projectName: c.projectName,
            port: c.port,
            platform: c.platform,
            hasAssets: c.hasAssets,
          }),
        );
        expect(image).toEqual({ from: corpus.base, platform: c.platform, ...c.expect });
      }
    },
  );

  it('stages the executable, the client assets, the stamp and the Dockerfile', () => {
    const project = join(root, 'app');
    const outdir = join(project, 'dist');
    mkdirSync(join(project, '.gen', 'public', 'react'), { recursive: true });
    writeFileSync(join(project, '.gen', 'public', 'react', 'main.js'), 'main');
    mkdirSync(join(outdir, '.gen', 'stale'), { recursive: true });
    writeFileSync(join(outdir, 'serve.bundled-linux-x64'), 'binary');
    const context = {
      projectRoot: project,
      binary: join(outdir, 'serve.bundled-linux-x64'),
      outdir,
      projectName: '@example/app',
      platform: 'linux/amd64',
    };
    const path = writeImageContext(context);
    expect(path).toBe(join(outdir, 'Dockerfile'));
    expect(readFileSync(join(outdir, '.gen', 'public', 'react', 'main.js'), 'utf8')).toBe('main');
    const image = describeImage(readFileSync(path, 'utf8'));
    expect(image.layers.map((layer) => layer.path)).toEqual([
      '/app/@example/app',
      '/app/.gen/public/',
      '/app/.putnami/',
      '/app/.gen/version.json',
    ]);
    // The cache folder is empty in the context, so the image's folder is empty too.
    expect(readdirSync(join(outdir, IMAGE_CACHE_FOLDER))).toEqual([]);
    expect(image.exposedPorts).toEqual(['3000/tcp']);
    const stamp = JSON.parse(readFileSync(join(outdir, 'putnami-buildinfo.json'), 'utf8'));
    expect(stamp.name).toBe('@example/app');
    expect(stamp.contentHash).toMatch(/^[0-9a-f]{12}$/);

    // The same content stamps the same hash; other content another.
    writeImageContext(context);
    expect(JSON.parse(readFileSync(join(outdir, 'putnami-buildinfo.json'), 'utf8')).contentHash).toBe(
      stamp.contentHash,
    );
    writeFileSync(join(project, '.gen', 'public', 'react', 'main.js'), 'changed');
    writeImageContext(context);
    expect(JSON.parse(readFileSync(join(outdir, 'putnami-buildinfo.json'), 'utf8')).contentHash).not.toBe(
      stamp.contentHash,
    );
  });

  it('copies the client files beside an executable, and leaves those of an output directory that is the project', () => {
    const project = join(root, 'app');
    const outdir = join(project, 'dist');
    const source = join(project, '.gen', 'public');
    expect(stagePublicFiles(project, outdir)).toBeUndefined();
    mkdirSync(source, { recursive: true });
    writeFileSync(join(source, 'a.js'), 'a');
    expect(stagePublicFiles(project, outdir)).toBe(join(outdir, '.gen', 'public'));
    // The next build's files replace the copy, whole.
    renameSync(join(source, 'a.js'), join(source, 'b.js'));
    stagePublicFiles(project, outdir);
    expect(readdirSync(join(outdir, '.gen', 'public'))).toEqual(['b.js']);
    expect(stagePublicFiles(project, project)).toBe(source);
    expect(readdirSync(source)).toEqual(['b.js']);
  });

  it('stages assets with the modes of the CLI image, whatever the umask: 0755 directories, 0644 files', () => {
    const project = join(root, 'app');
    const outdir = join(project, 'dist');
    const previous = process.umask(0o002);
    try {
      // The client bundles live in a subdirectory, which the image's non-root user must traverse.
      mkdirSync(join(project, '.gen', 'public', 'react', 'nested'), { recursive: true });
      writeFileSync(join(project, '.gen', 'public', 'react', 'nested', 'chunk.js'), 'chunk');
      writeFileSync(join(project, '.gen', 'public', 'top.js'), 'top');
      chmodSync(join(project, '.gen', 'public', 'top.js'), 0o664);
      chmodSync(join(project, '.gen', 'public', 'react'), 0o775);
      mkdirSync(outdir, { recursive: true });
      writeFileSync(join(outdir, 'serve.bundled-linux-x64'), 'binary');
      writeImageContext({
        projectRoot: project,
        binary: join(outdir, 'serve.bundled-linux-x64'),
        outdir,
        projectName: 'app',
        platform: 'linux/amd64',
      });
    } finally {
      process.umask(previous);
    }
    const modes: Record<string, string> = {};
    const walk = (dir: string): void => {
      for (const entry of readdirSync(dir, { withFileTypes: true })) {
        const path = join(dir, entry.name);
        modes[relative(outdir, path)] = (statSync(path).mode & 0o777).toString(8);
        if (entry.isDirectory()) walk(path);
      }
    };
    walk(join(outdir, '.gen', 'public'));
    modes['.gen/public'] = (statSync(join(outdir, '.gen', 'public')).mode & 0o777).toString(8);
    expect(modes).toEqual({
      '.gen/public': '755',
      '.gen/public/react': '755',
      '.gen/public/react/nested': '755',
      '.gen/public/react/nested/chunk.js': '644',
      '.gen/public/top.js': '644',
    });
  });

  it('refuses an output directory that would stage over the project .gen', () => {
    const project = join(root, 'app');
    mkdirSync(join(project, '.gen', 'public'), { recursive: true });
    writeFileSync(join(project, '.gen', 'public', 'main.js'), 'main');
    writeFileSync(join(project, 'serve.bundled-linux-x64'), 'binary');
    for (const outdir of [project, join(project, '.gen'), join(project, '.gen', 'out')]) {
      expect(() => assertImageOutdir(project, outdir)).toThrow("would stage over the project's .gen");
    }
    expect(() =>
      writeImageContext({
        projectRoot: project,
        binary: join(project, 'serve.bundled-linux-x64'),
        outdir: project,
        projectName: 'app',
        platform: 'linux/amd64',
      }),
    ).toThrow("would stage over the project's .gen");
    expect(readFileSync(join(project, '.gen', 'public', 'main.js'), 'utf8')).toBe('main');
    expect(() => assertImageOutdir(project, join(project, 'dist'))).not.toThrow();
    expect(() => assertImageOutdir(project, join(project, '.generated'))).not.toThrow();
  });

  it('serves on the port the CLI image serves on', () => {
    const project = join(root, 'app');
    mkdirSync(join(project, 'conf'), { recursive: true });
    expect(imagePort(project)).toBe(3000);
    writeFileSync(join(project, 'putnami.json'), JSON.stringify({ options: { serve: { port: '3901' } } }));
    expect(imagePort(project)).toBe(3901);
    writeFileSync(join(project, 'conf', '.env.yaml'), 'putnami:\n  port: 4000\n');
    expect(imagePort(project)).toBe(4000);
    writeFileSync(join(project, 'conf', '.env.production.yaml'), 'putnami:\n  port: 8080\n');
    expect(imagePort(project)).toBe(8080);
    expect(imagePort(project, 9000)).toBe(9000);
    writeFileSync(join(project, 'conf', '.env.production.yaml'), 'putnami: [unclosed\n');
    writeFileSync(join(project, 'conf', '.env.yaml'), 'putnami:\n  port: 70000\n');
    expect(imagePort(project)).toBe(3901);
    writeFileSync(join(project, 'putnami.json'), '{ broken');
    expect(imagePort(project)).toBe(3000);
  });
});
