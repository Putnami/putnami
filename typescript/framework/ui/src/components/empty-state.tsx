import type { ComponentPropsWithoutRef, ReactNode } from 'react';
import { forwardRef } from 'react';
import { styled } from '../emotion';

type HeadingLevel = 2 | 3 | 4 | 5 | 6;

/** Props for EmptyState, what a view shows while it has nothing to show. */
export interface EmptyStateProps extends Omit<ComponentPropsWithoutRef<'div'>, 'title'> {
  /** What will fill the view. */
  title: ReactNode;
  /** How to get there, in a sentence. */
  description?: ReactNode;
  /** A decorative glyph above the title; it is hidden from assistive technology. */
  icon?: ReactNode;
  /** The next steps, such as links or buttons. */
  actions?: ReactNode;
  /** The heading level of the title, to fit the page's outline. Defaults to 2. */
  headingLevel?: HeadingLevel;
}

const Root = styled.div`
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: var(--space-sm);
  padding: var(--space-2xl) var(--space-xl);
  text-align: center;
  color: var(--color-text);
  font-family: var(--font-sans);
`;

const Icon = styled.div`
  display: flex;
  color: var(--color-text-dim);
  margin-bottom: var(--space-xs);
`;

const Title = styled.h2`
  margin: 0;
  font-size: var(--fs-lg);
  font-weight: var(--fw-semibold);
  line-height: var(--lh-tight);
  color: var(--color-text);
`;

const Description = styled.p`
  margin: 0;
  max-width: 46ch;
  font-size: var(--fs-sm);
  line-height: var(--lh-relaxed);
  color: var(--color-text-muted);
`;

const Actions = styled.div`
  display: flex;
  flex-wrap: wrap;
  justify-content: center;
  align-items: center;
  gap: var(--space-sm);
  margin-top: var(--space-md);
`;

/**
 * What a view shows while it has nothing to show: what will fill it and how to get
 * there, never a blank page. Everything renders from server markup, so the actions
 * work without a script when they are links.
 */
export const EmptyState = forwardRef<HTMLDivElement, EmptyStateProps>(function EmptyState(
  { title, description, icon, actions, headingLevel = 2, children, ...rest },
  ref,
) {
  return (
    <Root ref={ref} {...rest}>
      {!!icon && <Icon aria-hidden='true'>{icon}</Icon>}
      <Title as={`h${headingLevel}`}>{title}</Title>
      {!!description && <Description>{description}</Description>}
      {children}
      {!!actions && <Actions>{actions}</Actions>}
    </Root>
  );
});
