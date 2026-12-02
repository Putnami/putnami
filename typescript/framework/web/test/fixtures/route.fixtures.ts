import type { ReactPluginConfig } from '../../src/ssr/react-plugin';
import type { PutnamiReactConfigExtras } from '../../src/ssr/react-ssr.config';

export const createMockReactConfig = (
  overrides: Partial<ReactPluginConfig & PutnamiReactConfigExtras> = {},
): ReactPluginConfig & PutnamiReactConfigExtras =>
  // An override may name a required option as undefined to test its fallback.
  ({
    port: 3000,
    publicFolder: 'public',
    skipLoading: false,
    scanFolder: 'app',
    autoScan: true,
    ssrTimeout: 3000,
    isDevelopment: true,
    ...overrides,
  }) as ReactPluginConfig & PutnamiReactConfigExtras;
