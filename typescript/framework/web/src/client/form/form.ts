import type * as React from 'react';
import { Form as RouterForm } from 'react-router';
import type { FormProps } from '../../shared/router.types';

export type { FormEvent } from 'react';
export type { FormProps } from '../../shared/router.types';

/**
 * A form the router submits: a `get` navigates with the form's query, any
 * other method posts to the route's action and runs the page's loaders again
 * unless it says `defaultShouldRevalidate={false}`.
 */
export const Form = RouterForm as React.ForwardRefExoticComponent<FormProps & React.RefAttributes<HTMLFormElement>>;
