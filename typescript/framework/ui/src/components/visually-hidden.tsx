import type { ComponentPropsWithoutRef } from 'react';
import { forwardRef } from 'react';
import { styled } from '../emotion';

/** Props for VisuallyHidden: the props of a span. */
export type VisuallyHiddenProps = ComponentPropsWithoutRef<'span'>;

const Hidden = styled.span`
  position: absolute;
  width: 1px;
  height: 1px;
  margin: -1px;
  padding: 0;
  border: 0;
  overflow: hidden;
  clip: rect(0 0 0 0);
  clip-path: inset(50%);
  white-space: nowrap;
`;

/**
 * Text that assistive technology reads and the screen does not show, such as the
 * words an icon or a color stands for. It stays in the accessibility tree, unlike
 * `display: none` or `aria-hidden`.
 */
export const VisuallyHidden = forwardRef<HTMLSpanElement, VisuallyHiddenProps>(function VisuallyHidden(props, ref) {
  return <Hidden ref={ref} {...props} />;
});
