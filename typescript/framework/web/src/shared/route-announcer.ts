/**
 * The id of the live region that announces a client navigation. The server
 * writes it empty after the root, out of the layout; hydration shows it to
 * assistive technology only, before the first navigation, then writes its text.
 */
export const ROUTE_ANNOUNCER_ID = 'putnami-route-announcer';
