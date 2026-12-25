import { useConfig } from '@putnami/runtime';
import { fileExists, getDirectoryName, getProjectRoot, joinPath } from '@putnami/utils';
import { PutnamiConfig } from '../application/putnami.config';

/** What names the folder static files are served from. */
interface PublicFolderSettings {
  readonly publicFolder: string;
  readonly assetsDir?: string;
}

/**
 * The copy of the client files `putnami build --compile` and `putnami-build` write beside the
 * executable, or undefined when `process.execPath` has none, as under `bun`.
 */
export function stagedPublicFolder(name: string): string | undefined {
  const folder = joinPath(getDirectoryName(process.execPath), '.gen', name);
  return fileExists(folder) ? folder : undefined;
}

/**
 * The folder static files are served from: `assetsDir`; else the copy beside the executable,
 * the files it was built with, which a later build, test or generate of the project leaves
 * alone; else `.gen/<publicFolder>` under the project root.
 * @internal `@putnami/web` serves its client files from it.
 */
export function resolvePublicFolder(settings: PublicFolderSettings): string {
  return (
    settings.assetsDir ??
    stagedPublicFolder(settings.publicFolder) ??
    joinPath(getProjectRoot(), '.gen', settings.publicFolder)
  );
}

let _publicFolder: undefined | string;
/**
 * The folder this application serves its static files from, see {@link resolvePublicFolder}.
 * Reading it creates nothing: an executable started outside its project
 * directory must not leave an empty `.gen/public` where it started, and the
 * StaticPlugin reports the folder it did not find.
 */
export function publicFolder(): string {
  _publicFolder ??= resolvePublicFolder(useConfig(PutnamiConfig));
  return _publicFolder;
}
