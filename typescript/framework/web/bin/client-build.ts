#!/usr/bin/env bun
/**
 * putnami-web-client-build: the client build the web build hook runs in a Bun
 * process of its own (see `src/ssr/generator/client-build.worker.ts`). The
 * package declares it as a bin so the published package ships it as an entry.
 *
 * Usage: putnami-web-client-build <request.json>
 */
import { clientBuildCommand } from '../src/ssr/generator/client-build.worker';

if (import.meta.main) {
  const code = await clientBuildCommand(process.argv[2]);
  if (code !== 0) process.exit(code);
}
