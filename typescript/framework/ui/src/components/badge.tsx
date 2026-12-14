import type { ComponentPropsWithoutRef, ReactNode } from 'react';
import { forwardRef } from 'react';
import { styled } from '../emotion';
import { toneProperties } from './tone';

type BadgeVariant = 'solid' | 'subtle' | 'outline';
type BadgeSize = 'sm' | 'md' | 'lg';
type BadgeColorScheme = 'gray' | 'primary' | 'secondary' | 'error' | 'success' | 'warning' | 'info';

/** Props for the Badge component, a small label for status or category with color scheme and variant support. */
export interface BadgeProps extends ComponentPropsWithoutRef<'span'> {
  variant?: BadgeVariant;
  size?: BadgeSize;
  colorScheme?: BadgeColorScheme;
  children?: ReactNode;
}

const StyledBadge = styled.span`
  ${toneProperties}
  display: inline-flex;
  align-items: center;
  justify-content: center;
  font-family: var(--font-sans);
  font-weight: 600;
  text-transform: uppercase;
  letter-spacing: 0.02em;
  white-space: nowrap;
  vertical-align: middle;
  font-size: 0.75rem;
  padding: 2px 8px;
  border-radius: var(--radius-sm);

  &[data-size='sm'] {
    font-size: 0.65rem;
    padding: 2px 6px;
  }

  &[data-size='lg'] {
    font-size: 0.85rem;
    padding: 4px 10px;
    border-radius: var(--radius-md);
  }

  &[data-variant='solid'] {
    background: var(--ui-tone);
    color: var(--ui-tone-contrast);
  }

  &[data-variant='subtle'] {
    background: var(--ui-tone-soft);
    color: var(--ui-tone-text);
  }

  &[data-variant='outline'] {
    background: transparent;
    color: var(--ui-tone-text);
    box-shadow: inset 0 0 0 1px var(--ui-tone-line);
  }
`;

/** Renders a small inline label with solid, subtle, or outline styling. */
export const Badge = forwardRef<HTMLSpanElement, BadgeProps>(function Badge(
  { variant = 'subtle', size = 'md', colorScheme = 'gray', children, ...rest },
  ref,
) {
  return (
    <StyledBadge ref={ref} {...rest} data-tone={colorScheme} data-variant={variant} data-size={size}>
      {children}
    </StyledBadge>
  );
});
