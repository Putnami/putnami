import { describe, expect, it } from 'bun:test';
import { PutnamiConfig } from '@putnami/application';
import { useConfig } from '@putnami/runtime';
import { PutnamiReactConfig } from '../../src/ssr/react-ssr.config';

describe('PutnamiConfig (shared)', () => {
  it('has correct default values', () => {
    const config = useConfig(PutnamiConfig);

    expect(config.port).toBe(3000);
    expect(config.publicFolder).toBe('public');
    expect(config.skipLoading).toBe(false);
  });
});

describe('PutnamiReactConfig', () => {
  it('has correct default values', () => {
    const config = useConfig(PutnamiReactConfig);

    expect(config.ssrTimeout).toBe(3000);
    expect(config.clientFetchTimeout).toBe(30_000);
    expect(config.moduleCacheSize).toBe(500);
  });

  it('isDevelopment defaults based on NODE_ENV', () => {
    const config = useConfig(PutnamiReactConfig);

    // In test environment, NODE_ENV is typically 'test' or undefined
    // so isDevelopment should be true
    expect(config.isDevelopment).toBe(process.env.NODE_ENV !== 'production');
  });

  it('has optional scanPath property', () => {
    const config = useConfig(PutnamiReactConfig);
    expect(config.scanPath).toBeUndefined();
  });

  it('has optional scanRoots property', () => {
    const config = useConfig(PutnamiReactConfig);
    expect(config.scanRoots).toBeUndefined();
  });

  it('allows setting custom values via confInit', () => {
    const config = useConfig(PutnamiReactConfig, {
      confInit: {
        scanRoots: [
          { path: 'src/app', routePrefix: undefined },
          { path: 'src/projects/web', routePrefix: '/projects' },
        ],
        ssrTimeout: 5000,
      },
    });

    expect<unknown>(config.scanRoots).toEqual([
      { path: 'src/app' },
      { path: 'src/projects/web', routePrefix: '/projects' },
    ]);
    expect(config.ssrTimeout).toBe(5000);
  });

  it('allows overriding client fetch timeout and module cache size', () => {
    const config = useConfig(PutnamiReactConfig, {
      confInit: {
        clientFetchTimeout: 5000,
        moduleCacheSize: 50,
      },
    });

    expect(config.clientFetchTimeout).toBe(5000);
    expect(config.moduleCacheSize).toBe(50);
  });
});
