import { runRouteAnnouncement } from './navigation';

// The route-announcement fixture in a Chromium page. The report lands on
// `window.__routeAnnouncement` for the test that drives the browser to read.

const done = (value: unknown) => {
  (window as unknown as { __routeAnnouncement?: string }).__routeAnnouncement = JSON.stringify(value);
};
runRouteAnnouncement().then(done, (error: unknown) =>
  done({ failed: error instanceof Error ? (error.stack ?? error.message) : String(error) }),
);
