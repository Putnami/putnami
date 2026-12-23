/**
 * The id of the live region that announces a client navigation. The server
 * writes it empty after the root, so assistive technology knows it before the
 * first navigation; the browser hides it and writes its text.
 */
export const ROUTE_ANNOUNCER_ID = 'putnami-route-announcer';
