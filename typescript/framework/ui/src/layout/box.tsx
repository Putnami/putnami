import { forwardRef } from 'react';
import { type BoxElementProps, useBoxElement } from './box-element';

/** Style props for the Box component supporting responsive values for margin, padding, sizing, positioning, and colors. */
export type BoxProps = {
  m?: string | number | (string | number)[];
  mt?: string | number | (string | number)[];
  mr?: string | number | (string | number)[];
  mb?: string | number | (string | number)[];
  ml?: string | number | (string | number)[];
  mx?: string | number | (string | number)[];
  my?: string | number | (string | number)[];
  p?: string | number | (string | number)[];
  pt?: string | number | (string | number)[];
  pr?: string | number | (string | number)[];
  pb?: string | number | (string | number)[];
  pl?: string | number | (string | number)[];
  px?: string | number | (string | number)[];
  py?: string | number | (string | number)[];
  width?: string | number | (string | number)[];
  height?: string | number | (string | number)[];
  maxWidth?: string | number | (string | number)[];
  minWidth?: string | number | (string | number)[];
  bg?: string;
  color?: string;
  display?: string | string[];
  textAlign?: string | string[];
  fontSize?: string | number | (string | number)[];
  overflow?: string | string[];
  position?: string | string[];
  top?: string | number | (string | number)[];
  right?: string | number | (string | number)[];
  bottom?: string | number | (string | number)[];
  left?: string | number | (string | number)[];
  zIndex?: number | string;
  border?: string;
  borderRadius?: string | number;
  flex?: string | number;
  flexGrow?: string | number;
  flexShrink?: string | number;
  viewBox?: string;
  fill?: string;
  type?: string;
  alignItems?: string | string[];
  justifyContent?: string | string[];
};

/**
 * Base layout primitive: an element, a `div` unless `as` names another, whose style
 * props map to CSS, with responsive arrays and theme-aware spacing, colors and radii. A
 * number given to a length (`width`, `height`, `maxWidth`, `minWidth`, `top`, `right`,
 * `bottom`, `left`, `fontSize`, `borderRadius`) is in pixels. On an element its `width`
 * and `height` attributes size, such as an `img` or an `svg`, a single `width` or `height`
 * is also written as the attribute.
 */
export const Box = forwardRef<HTMLDivElement, BoxElementProps>(function Box(props, ref) {
  return useBoxElement(props, ref);
});
