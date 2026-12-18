import { Config, configToken, Default } from '@putnami/runtime';

export const SiteConfig = Config('app', {
  /**
   * Whether search engines may index this deployment. `false` makes the
   * index-policy plugin send `X-Robots-Tag: noindex, nofollow` on every
   * response and serve a `/robots.txt` that disallows every path; the
   * `staging` environment sets it.
   */
  indexable: Default(Boolean, true),
  /**
   * Whether the journal shows its scheduled posts, those dated after today:
   * listed on /blog, in the feed and at their address. `false`, the default
   * and what `prod` runs, keeps each post hidden until its day; the `dev` and
   * `staging` environments set it, to preview what comes next.
   */
  showScheduledPosts: Default(Boolean, false),
});
export const SiteConfigToken = configToken(SiteConfig);
