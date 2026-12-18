import { useConfig } from '@putnami/runtime';
import { getProjectRoot, joinPath } from '@putnami/utils';
import { PutnamiConfig } from '../application/putnami.config';

let _publicFolder: undefined | string;
/**
 * The folder static files are served from: `assetsDir`, else `.gen/<publicFolder>`
 * under the project root. Reading it creates nothing: an executable started
 * outside its project directory must not leave an empty `.gen/public` where it
 * started, and the StaticPlugin reports the folder it did not find.
 */
export function publicFolder(): string {
  if (!_publicFolder) {
    const config = useConfig(PutnamiConfig);
    _publicFolder = config.assetsDir ?? joinPath(getProjectRoot(), '.gen', config.publicFolder);
  }

  return _publicFolder;
}
