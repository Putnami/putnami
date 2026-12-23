// The files the template of the Putnami project wrote and nobody edited, which
// the app's own replace.
import { existsSync, readdirSync, readFileSync } from 'node:fs';
import { join } from 'node:path';

/** Where the CLI installs the templates of a workspace, workspace-relative. */
export const TEMPLATES_DIR = '.putnami/bin/templates';

/** Whether a file of a project of the workspace is, byte for byte, the one an
 * installed template writes at that path. */
export function writtenByTemplate(root: string, path: string): boolean {
  const at = path.indexOf('/src/');
  const templates = join(root, TEMPLATES_DIR);
  if (at < 0 || !existsSync(templates) || !existsSync(join(root, path))) return false;
  const text = readFileSync(join(root, path), 'utf8');
  return readdirSync(templates).some((template) => {
    const file = join(templates, template, path.slice(at + 1));
    return existsSync(file) && readFileSync(file, 'utf8') === text;
  });
}
