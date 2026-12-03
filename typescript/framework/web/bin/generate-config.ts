import { PutnamiConfig } from '@putnami/application';
import type { InferConfig } from '@putnami/runtime';
import {
  configurationFileWarning,
  PAGES_FOLDER_KEYS,
  pagesFolderWarning,
  PutnamiReactConfig,
  RETIRED_REACT_OPTIONS,
  retiredOptionWarning,
} from '../src/ssr/react-ssr.config';

type ReactGenerationConfig = Partial<InferConfig<typeof PutnamiReactConfig>>;

interface ResolvedGenerationConfig {
  react: ReactGenerationConfig;
  /** One warning per key the blocks give that nothing applies. */
  warnings: string[];
}

/** The `putnami:` settings, which only the configuration files set. */
const configurationFileKeys = Object.keys(PutnamiConfig.schema).sort();
const configurationFileKeySet = new Set(configurationFileKeys);
const pagesFolderKeySet = new Set<string>(PAGES_FOLDER_KEYS);
/** The React settings a block may set: the pages folder comes from the configuration files alone. */
const reactOnlyKeys = Object.keys(PutnamiReactConfig.schema)
  .filter((key) => !configurationFileKeySet.has(key) && !pagesFolderKeySet.has(key))
  .sort();

const retiredKeys = Object.keys(RETIRED_REACT_OPTIONS) as (keyof typeof RETIRED_REACT_OPTIONS)[];

function ignoredKeyWarnings(block: Record<string, unknown>, place: string): string[] {
  return [
    ...retiredKeys
      .filter((key) => Object.hasOwn(block, key))
      .map((key) => retiredOptionWarning(`${place}.${key}`, key)),
    ...configurationFileKeys
      .filter((key) => Object.hasOwn(block, key))
      .map((key) => configurationFileWarning(`${place}.${key}`, key)),
    ...PAGES_FOLDER_KEYS.filter((key) => Object.hasOwn(block, key)).map((key) =>
      pagesFolderWarning(`${place}.${key}`, key),
    ),
  ];
}

function asBlock(value: unknown): Record<string, unknown> {
  return value !== null && typeof value === 'object' && !Array.isArray(value) ? (value as Record<string, unknown>) : {};
}

function selectKeys(block: Record<string, unknown>, keys: Iterable<string>): Record<string, unknown> {
  const selected: Record<string, unknown> = {};
  for (const key of keys) {
    if (Object.hasOwn(block, key)) {
      selected[key] = block[key];
    }
  }
  return selected;
}

/**
 * Resolves the build-hook React configuration. Project putnami.json uses the
 * explicit nested React shape; package.json#putnami retains its historical
 * flat React compatibility. Neither block sets a `putnami:` setting such as
 * publicFolder, nor the pages folder (scanPath, scanRoots): the generate step
 * reads those from the configuration files, as the client build and the
 * server do, and warns about each one a block gives.
 */
export function resolveGenerationConfig(
  legacyPackageBlock: unknown,
  configuredProjectBlock: unknown,
): ResolvedGenerationConfig {
  const legacy = asBlock(legacyPackageBlock);
  const configured = asBlock(configuredProjectBlock);

  const misplacedKey = reactOnlyKeys.find((key) => Object.hasOwn(configured, key));
  if (misplacedKey) {
    const currentPath = `options["@putnami/web:generate"].${misplacedKey}`;
    const correctedPath = `options["@putnami/web:generate"].react.${misplacedKey}`;
    throw new Error(
      `Invalid @putnami/web generation configuration: ${currentPath} is React-only; use ${correctedPath}`,
    );
  }

  const { react: legacyReact } = legacy;
  const { react: configuredReact } = configured;

  const warnings = [
    ...ignoredKeyWarnings(legacy, 'package.json#putnami'),
    ...ignoredKeyWarnings(asBlock(legacyReact), 'package.json#putnami.react'),
    ...ignoredKeyWarnings(configured, 'putnami.json#options["@putnami/web:generate"]'),
    ...ignoredKeyWarnings(asBlock(configuredReact), 'putnami.json#options["@putnami/web:generate"].react'),
  ];

  return {
    warnings,
    react: {
      ...selectKeys(legacy, reactOnlyKeys),
      ...selectKeys(asBlock(legacyReact), reactOnlyKeys),
      ...selectKeys(asBlock(configuredReact), reactOnlyKeys),
    } as ReactGenerationConfig,
  };
}
