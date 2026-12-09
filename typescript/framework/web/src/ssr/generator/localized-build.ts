/**
 * The identifier a client build defines to say whether the application serves
 * locales. Client code that only a localized application runs, such as the
 * locale paths of `Link` and of hydration, reads it inline as
 * `typeof __PUTNAMI_LOCALIZED__ === 'undefined' || __PUTNAMI_LOCALIZED__`:
 * Bun folds the defined value where it is read, so a build of an application
 * without locales drops that code and the modules only it imports. Code that
 * no client build compiles, such as the tests, the server render and the
 * development server's entry, keeps it.
 */
export const LOCALIZED_BUILD_FLAG = '__PUTNAMI_LOCALIZED__';

/**
 * The `define` entries of a client build for an application with or without
 * locales; none when the build does not know, which keeps the locale code.
 */
export function localizedBuildDefine(localized: boolean | undefined): Record<string, string> {
  return localized === undefined ? {} : { [LOCALIZED_BUILD_FLAG]: String(localized) };
}
