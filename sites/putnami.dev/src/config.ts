import { Config, configToken, Default } from '@putnami/runtime';

export const SiteConfig = Config('app', {
  /**
   * Whether search engines may index this deployment. `false` makes the
   * index-policy plugin send `X-Robots-Tag: noindex, nofollow` on every
   * response and serve a `/robots.txt` that disallows every path; the
   * `staging` environment sets it.
   */
  indexable: Default(Boolean, true),
});
export const SiteConfigToken = configToken(SiteConfig);
