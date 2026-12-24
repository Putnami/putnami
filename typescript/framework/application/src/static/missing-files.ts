import { useLogger } from '@putnami/runtime';
import { fileExists, getDirectoryName, getProjectRoot, joinPath } from '@putnami/utils';

/** The folders this process already warned about. */
const warnedFolders = new Set<string>();

/**
 * Logs one warning per folder and process when files a route serves from
 * `folder` are not on disk: an executable started outside its project directory
 * finds none of them, and each answers 404. `fromAssetsDir` says `assetsDir`
 * named the folder, which no working directory changes.
 */
export function warnMissingPublicFiles(missing: string[], folder: string, fromAssetsDir: boolean): void {
  if (missing.length === 0 || warnedFolders.has(folder)) return;
  // Several routes can serve one file, such as a page under its path and its index.html.
  const files = [...new Set(missing)];
  const message = missingStaticFilesWarning(files, folder, fileExists(folder), getProjectRoot(), fromAssetsDir);
  if (!message) return;
  warnedFolders.add(folder);
  useLogger('@putnami/application').warn(message);
}

/** Forgets the folders already warned about, so a test sees each warning. */
export function resetMissingFileWarnings(): void {
  warnedFolders.clear();
}

/**
 * The warning for the `missing` files of `folder`, or undefined when none is
 * missing. It names the folder and where it comes from: the project root, which
 * is the working directory unless `PUTNAMI_PROJECT_ROOT` names one, so the
 * remedy is to start the executable from its project directory; or `assetsDir`;
 * or the copy beside the executable, which a new build writes.
 */
export function missingStaticFilesWarning(
  missing: string[],
  folder: string,
  folderExists: boolean,
  projectRoot: string,
  fromAssetsDir: boolean,
): string | undefined {
  if (missing.length === 0) return undefined;
  const remedy = fromAssetsDir
    ? 'assetsDir names it'
    : folder.startsWith(joinPath(getDirectoryName(process.execPath), '.gen'))
      ? 'the build copied it beside the executable: build it again'
      : `it resolves from the project root ${projectRoot}, the working directory unless PUTNAMI_PROJECT_ROOT names one: start the executable from its project directory`;
  return folderExists
    ? `Static files: ${missing.length === 1 ? '1 file is' : `${missing.length} files are`} missing under ${folder}, such as ${missing[0]}, and answer 404; ${remedy}`
    : `Static files: the public folder ${folder} does not exist, so the files it serves answer 404; ${remedy}`;
}
