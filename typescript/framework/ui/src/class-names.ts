/** Joins the class names that are set, in order. Internal to the package. */
export function cx(...names: Array<string | false | null | undefined>): string {
  return names.filter(Boolean).join(' ');
}
