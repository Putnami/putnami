import type { TemplateSource } from './templates.macro';
import { readTemplateSource, readText } from './templates.macro' with { type: 'macro' };

export type { TemplateSource } from './templates.macro';

/** The templates `bun create @putnami` offers, by the short name its --template flag takes. */
export const TEMPLATES = {
  server: readTemplateSource('../../templates/typescript-server'),
  web: readTemplateSource('../../templates/typescript-web'),
} satisfies Record<string, TemplateSource>;

/**
 * The tsconfig.json of a created project: the TypeScript extension's config,
 * whose compiler options a workspace's root tsconfig holds. A template's tsconfig extends the
 * workspace root, which a project outside a workspace does not have, so a
 * create writes this one in its place.
 */
export const STANDALONE_TSCONFIG: string = readText('../../extension/config/tsconfig.json');

/** A short template name. */
export type TemplateName = keyof typeof TEMPLATES;

/** The template a create renders when it names none. */
export const DEFAULT_TEMPLATE: TemplateName = 'web';

/**
 * Returns the template a name selects: its short name (`web`) or the name its
 * manifest declares (`typescript-web`), or undefined.
 */
export function findTemplate(name: string): TemplateSource | undefined {
  for (const [short, template] of Object.entries(TEMPLATES)) {
    if (name === short || name === template.name) {
      return template;
    }
  }
  return undefined;
}
