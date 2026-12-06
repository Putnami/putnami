import { readdirSync } from 'node:fs';
import { type HttpPlugin, precompressedFile, PutnamiConfig } from '@putnami/application';
import { useConfig, useLogger } from '@putnami/runtime';
import { fileExists, getProjectRoot, joinPath } from '@putnami/utils';
import type { AnalyticsConfigValues } from '../analytics.config';

const MISSING_BUNDLE_WARNING =
  'analytics: tracker bundle not found; run `putnami build` — collecting server-side page views only';

/**
 * Registers the immutable tracker bundle the pre-build hook writes gzipped under
 * `.gen/<publicFolder>/analytics/`: as it is to a request whose Accept-Encoding
 * accepts gzip, decompressed to any other, as `@putnami/web` serves its client
 * scripts. The warning is logged once at warmup, never per request.
 *
 * @param httpPlugin - The HTTP plugin the route is registered on.
 * @param _config - The resolved analytics configuration (reserved for the plugin seam).
 * @returns The public route of the tracker, or `undefined` when no bundle exists.
 */
export function registerTrackerAsset(httpPlugin: HttpPlugin, _config: AnalyticsConfigValues): string | undefined {
  const putnami = useConfig(PutnamiConfig);
  const outdir = putnami.assetsDir ?? joinPath(getProjectRoot(), '.gen', putnami.publicFolder);
  const dir = joinPath(outdir, 'analytics');
  if (!fileExists(dir)) {
    useLogger('@putnami/analytics').warn(MISSING_BUNDLE_WARNING);
    return undefined;
  }
  const gz = readdirSync(dir)
    .filter((f) => /^analytics\.[A-Za-z0-9]+\.js\.gz$/.test(f))
    .sort()[0];
  if (!gz) {
    useLogger('@putnami/analytics').warn(MISSING_BUNDLE_WARNING);
    return undefined;
  }
  const plain = gz.replace(/\.gz$/, '');
  const route = `/analytics/${plain}`;
  const headers: Record<string, string> = {
    'Cache-Control': 'public, max-age=31536000, immutable',
    'Content-Type': 'application/javascript',
    'Content-Disposition': `filename="${route.substring(1)}"`,
  };
  httpPlugin.get(route, precompressedFile(joinPath(dir, gz), headers));
  return route;
}
