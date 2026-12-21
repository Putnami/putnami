/** The compile step putnami-build runs: the arguments and environment of `putnami build --compile`. */
import { join } from 'node:path';
import { describe, expect, it } from 'bun:test';
import {
  COMPILE_SCRIPT,
  compileArgs,
  compileEnv,
  compileOutputFile,
  compilesReproducibleBytecode,
  hostCompileTarget,
  imageCompileTarget,
  targetSuffix,
} from '../../src/build/compile';

describe('compile', () => {
  it('compiles with NODE_ENV=production whatever the shell exports', () => {
    expect(compileEnv({ NODE_ENV: 'development', HOME: '/home/me', UNSET: undefined })).toEqual({
      NODE_ENV: 'production',
      HOME: '/home/me',
    });
    expect(compileEnv({})['NODE_ENV']).toBe('production');
  });

  it('passes the CLI compile arguments', () => {
    expect(
      compileArgs(
        '/s/bun-compile.ts',
        undefined,
        '/p/.gen/src/serve.bundled.ts',
        '/o/serve.bundled-linux-x64',
        'bun-linux-x64',
        false,
      ),
    ).toEqual([
      '--no-install',
      '/s/bun-compile.ts',
      '/p/.gen/src/serve.bundled.ts',
      '--outfile',
      '/o/serve.bundled-linux-x64',
      '--target',
      'bun-linux-x64',
    ]);
    expect(compileArgs('/s/bun-compile.ts', '/p/bunfig.toml', 'e.ts', 'o', 't', true)).toEqual([
      '--no-install',
      '/s/bun-compile.ts',
      'e.ts',
      '--outfile',
      'o',
      '--target',
      't',
      '--bytecode',
      '--config=/p/bunfig.toml',
    ]);
    expect(compileArgs('/s/bun-compile.ts', undefined, 'e.ts', 'o', 't', true, true)).toEqual([
      '--no-install',
      '/s/bun-compile.ts',
      'e.ts',
      '--outfile',
      'o',
      '--target',
      't',
      '--bytecode',
      '--splitting',
    ]);
  });

  it('runs the compile script beside this module', () => {
    expect(COMPILE_SCRIPT).toBe(join(import.meta.dir, '../../src/build/bun-compile.ts'));
  });

  it('names targets and executables as the CLI does', () => {
    expect(imageCompileTarget()).toBe('bun-linux-x64');
    expect(imageCompileTarget('linux/aarch64')).toBe('bun-linux-arm64');
    expect(imageCompileTarget('darwin/x86_64')).toBe('bun-darwin-x64');
    expect(() => imageCompileTarget('linux')).toThrow('invalid platform format');
    expect(targetSuffix('bun-linux-x64')).toBe('-linux-x64');
    expect(targetSuffix('bun-windows-x64')).toBe('-windows-x64.exe');
    expect(compileOutputFile('/o', '.gen/src/serve.bundled.ts', 'bun-linux-arm64')).toBe(
      '/o/serve.bundled-linux-arm64',
    );
    expect(hostCompileTarget()).toMatch(/^bun-[a-z0-9]+-[a-z0-9]+$/);
  });

  it('compiles bytecode from Bun 1.4.5 on', () => {
    expect(compilesReproducibleBytecode('1.4.5\n')).toBe(true);
    expect(compilesReproducibleBytecode('1.5.0-canary.1')).toBe(true);
    expect(compilesReproducibleBytecode('1.4.4')).toBe(false);
    expect(compilesReproducibleBytecode('0.9.9')).toBe(false);
    expect(() => compilesReproducibleBytecode('1.4')).toThrow('unreadable');
    expect(() => compilesReproducibleBytecode('a.b.c')).toThrow('unreadable');
  });
});
