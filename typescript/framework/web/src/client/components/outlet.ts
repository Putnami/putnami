import type { ReactElement } from 'react';
import { Outlet as RouterOutlet } from 'react-router';

/** Renders the child route of a layout. */
export const Outlet = RouterOutlet as () => ReactElement | null;
