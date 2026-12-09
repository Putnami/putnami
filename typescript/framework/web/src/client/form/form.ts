export type { FormEvent } from 'react';
export type { FormProps } from '../../shared/router.types';
/**
 * A form the router submits: a `get` navigates with the form's query, any
 * other method posts to the route's action and runs the page's loaders again
 * unless it says `defaultShouldRevalidate={false}`.
 */
export { Form } from '../bindings/form';
