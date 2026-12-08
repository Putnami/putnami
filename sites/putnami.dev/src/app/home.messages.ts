import { messages } from '@putnami/web';

/** Copy for the public home. Product names, commands, code and versions stay untranslated. */
export default messages('home', {
  metaTitle: {
    text: 'Putnami — Server-rendered React with {median}× less CPU',
    context: 'median is a whole number, such as 10',
  },
  description: {
    text: 'Putnami renders dynamic React with about {median}× less server CPU per request than Next.js, then grows into a typed system of TypeScript and Go services.',
    context: 'median is a whole number, such as 10',
  },

  heroKicker: 'React SSR · measured against Next.js',
  heroTitle: 'Server-rendered React.',
  heroTitleAccent: { text: '{median}× less CPU.', context: 'median is a whole number, such as 10' },
  heroLede: {
    text: 'Putnami renders the same dynamic React pages as Next.js with {min} to {max}× less CPU per request. Less CPU per request means more traffic per server and a smaller bill.',
    context: 'min and max are ratios formatted for the locale, such as 6.7 and 11.8',
  },
  heroConditions: {
    text: '{subject} on {subjectRuntime} · {baseline} {baselineRouter} on {baselineRuntime} · dynamic, uncached, one CPU each',
    context: 'Product names, versions and runtimes are passed untranslated',
  },
  methodologyLink: 'How we measured ↗',
  installLabel: 'Install the Putnami CLI',
  installNote: 'macOS and Linux · no sudo · brings its own Bun',
  copyInstall: 'Copy the install command',
  copied: 'Copied',
  copyFailed: 'Copy failed: select the command and copy it',
  getStarted: 'Build your first web app →',

  benchmarkKicker: '01 / measured',
  benchmarkTitle: { text: '{min} to {max}× less CPU on every page we measured.', context: 'min and max are ratios' },
  benchmarkLede:
    'Five dynamic pages render the same visible React content on both frameworks. Each bar is the server CPU time of one request: shorter is better.',
  medianLabel: 'median',
  rangeLabel: 'range',
  pagesLabel: 'dynamic pages',
  statsLabel: 'How much less CPU Putnami used per request',
  timesLess: { text: '{ratio}× less', context: 'ratio is formatted for the locale, such as 11.8' },
  microseconds: { text: '{value} µs', context: 'A CPU time; value is formatted for the locale' },
  comparisonCaption: 'Server CPU time per request, in microseconds. Lower is better.',
  pageColumn: 'Dynamic page',
  ratioColumn: 'Ratio',
  pageMinimal: 'Minimal page',
  pageTable100: 'Table of 100 rows',
  pageTable1000: 'Table of 1,000 rows',
  pageNested: 'Nested layouts',
  pageStream: 'Streamed page',

  methodologyTitle: 'How we measured',
  methodologyBody:
    'Both services rendered the five pages dynamically, without any cache, each pinned to one CPU and in its minimal profile: no compression, request log or security headers. CPU time is counted per successful request, and each figure is the median of five rotated rounds.',
  methodologyCoverage: {
    text: 'The campaign measured {configurations} servers on these pages, React alone included; this page compares one pair of them.',
    context: 'configurations is a count, such as 9',
  },
  methodologyVersions: {
    text: '{subject} {subjectVersion} on {subjectRuntime}, against {baseline} {baselineVersion} {baselineRouter} with force-dynamic on {baselineRuntime}.',
    context: 'Product names, versions and runtimes are passed untranslated',
  },
  methodologySource: 'Every figure, the other frameworks and the method are in Putnami/bench ↗',

  systemKicker: '02 / more than pages',
  systemTitle: 'Fast pages are where it starts.',
  systemLede:
    'Putnami also runs the system behind the pages: APIs, services in TypeScript and Go, and the contracts between them.',
  pointApiTitle: { text: 'APIs close to {baseline}', context: 'baseline is a product name' },
  pointApiBody: {
    text: 'On {routes} of the {totalRoutes} routes of a tasks API, with request logs and telemetry off on both sides, an indicative run measured {min} to {max}× {baseline}’s CPU per request.',
    context: 'min and max are ratios formatted for the locale; baseline is a product name',
  },
  pointContractTitle: 'Services that stay in step',
  pointContractBody:
    'A Go service and a TypeScript app talk through generated clients: a contract change breaks the build, not production.',
  pointShipTitle: 'One architecture, every service',
  pointShipBody:
    'Each service builds, tests and ships as a standard container, and declares the databases, buckets and secrets it needs.',

  fullstackTitle: 'A page and an API share one typed service.',
  pageLoader: 'page loader',
  apiRoute: 'API route',
  sharedService: 'Both inject ProjectService.',

  contractTitle: 'Rename a Go field. The TypeScript build fails.',
  goService: 'Go service',
  typescriptCaller: 'TypeScript caller',

  doorsKicker: 'keep going',
  doorsTitle: 'One system, the surfaces you need.',
  doorTypescript: 'Web pages and API routes in one Bun project, typed end to end.',
  doorGo: 'HTTP services on net/http. TypeScript calls them through generated clients.',
  doorCli: 'One CLI builds and tests the projects that your change affects.',
  exploreTypescript: 'Explore TypeScript →',
  exploreGo: 'Explore Go →',
  exploreCli: 'Explore the CLI →',

  ctaTitle: 'Try it in two minutes.',
  ctaLede: 'Install the CLI, create a web app, and open it in your browser.',
});
