import {
  PageMeta as BasePageMeta,
  Meta,
  Script,
  type PageMetaProps as BasePageMetaProps,
  useLocale,
} from '@putnami/web';

export interface PageMetaProps extends Omit<BasePageMetaProps, 'siteName' | 'baseUrl' | 'image'> {
  image?: string;
  /** The text alternative of `image`, declared to link previews with it. */
  imageAlt?: string;
  /** The size of `image` in pixels, declared to link previews with it. */
  imageSize?: { width: number; height: number };
  /** An article's publication day, `YYYY-MM-DD`. */
  publishedTime?: string;
  /** JSON-LD structured data object to inject into the page head */
  jsonLd?: Record<string, unknown>;
}

export const SITE_NAME = 'Putnami';
const DEFAULT_IMAGE = 'https://putnami.dev/assets/putnami-logo.png';
export const BASE_URL = 'https://putnami.dev';

/**
 * Page meta component with Putnami.dev defaults.
 * Wraps @putnami/web PageMeta with site-specific configuration and optional
 * JSON-LD structured data. A page's own image may come with its text
 * alternative and its size; the site's default image comes with neither.
 * The framework writes the canonical link and the
 * alternates of each locale; `url` is the page's path in the default locale.
 */
export function PageMeta({ image, imageAlt, imageSize, publishedTime, jsonLd, url, ...props }: PageMetaProps) {
  const { localize } = useLocale();

  return (
    <>
      <BasePageMeta
        {...props}
        url={url ? localize(url) : undefined}
        siteName={SITE_NAME}
        baseUrl={BASE_URL}
        image={image || DEFAULT_IMAGE}
      />
      {image && imageSize && <Meta property='og:image:width' content={String(imageSize.width)} />}
      {image && imageSize && <Meta property='og:image:height' content={String(imageSize.height)} />}
      {image && imageAlt && <Meta property='og:image:alt' content={imageAlt} />}
      {image && imageAlt && <Meta name='twitter:image:alt' content={imageAlt} />}
      {publishedTime && <Meta property='article:published_time' content={publishedTime} />}
      {jsonLd && <Script type='application/ld+json'>{JSON.stringify(jsonLd)}</Script>}
    </>
  );
}
