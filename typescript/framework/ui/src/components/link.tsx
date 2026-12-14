import { Link as RouterLink } from '@putnami/web';
import { type ComponentPropsWithoutRef, createElement, type ElementType, forwardRef } from 'react';
import { cx } from '../class-names';
import styles from './link.module.css';

/** Props for Link: the router link's props, and `as`, the element or component it renders instead of the router link. */
export type LinkProps = ComponentPropsWithoutRef<typeof RouterLink> & {
  as?: ElementType;
  /** The address of an `<a>` named by `as='a'`; without it, a string `to` becomes the `href`. */
  href?: string;
};

/** The props only the router link reads: an element named by a string `as` gets none of them. */
const ROUTER_PROPS = [
  'to',
  'replace',
  'state',
  'preventScrollReset',
  'reloadDocument',
  'relative',
  'defaultShouldRevalidate',
  'prefetch',
] as const;

/**
 * Styled anchor element using the framework router, with hover color transition. Its
 * colors come from the custom properties of the global stylesheet, so they follow the
 * color mode. `as` renders another element or component in place of the router link,
 * with the link's class: a component gets the same props, and an element named by a
 * string, such as `'span'` or `'a'`, gets them without the router's own (`to`, `state`,
 * `replace`, `prefetch`, …). `as='a'` keeps an address: its `href`, or else a string `to`.
 */
export const Link = forwardRef<HTMLAnchorElement, LinkProps>(function Link({ as, className, ...props }, ref) {
  const forwarded: Record<string, unknown> = { ...props };
  if (typeof as === 'string') {
    for (const name of ROUTER_PROPS) delete forwarded[name];
    if (as === 'a' && forwarded['href'] === undefined && typeof props.to === 'string') forwarded['href'] = props.to;
  }
  return createElement(as ?? RouterLink, { ...forwarded, ref, className: cx(styles['pui-link'], className) });
});
