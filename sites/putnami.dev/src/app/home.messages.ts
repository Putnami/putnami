import { messages } from '@putnami/web';

/**
 * The home page copy. Every sentence stays under 20 words, and a command or a
 * snippet comes before the paragraph that explains it.
 */
export default messages('home', {
  metaTitle: 'Putnami — Build systems, not apps',
  description:
    'Keep every service in one repository, in Go, TypeScript, Python, Java, Rust and more. One CLI builds, tests and runs them all.',

  heroTitle: 'Build systems, not apps.',
  heroLede:
    'Keep every service in one repository, in Go, TypeScript, Python, Java, Rust and more. One CLI builds, tests and runs them all. Putnami generates the typed clients between Go and TypeScript.',
  getStarted: 'Get started',
  whyPutnami: 'Why Putnami →',
  serveCaption: 'serves the project at a local URL. On a new machine, install, init and serve take about 40 seconds.',

  snippetLabel: 'Go to TypeScript',
  snippetTitle: 'Call a Go service from TypeScript, with types.',
  snippetGo: 'The Go service declares its route',
  snippetTs: 'The generated client calls it',
  snippetCaption: 'Putnami generates the client from the Go route. Change the route, and the TypeScript build fails.',

  doorsLabel: 'Start where you work',
  doorsTitle: 'Three ways in.',
  doorTypescript: 'Web pages and API routes in one Bun project, typed end to end.',
  doorTypescriptBenchmark: 'See the benchmark →',
  doorGo: 'HTTP services on net/http. Your TypeScript code calls them through typed clients.',
  doorCli: 'One CLI for every language in your repository. It builds and tests only what your change affects.',
  openDoor: 'Read the docs →',

  ctaTitle: 'Run it on your machine.',
  ctaLede: 'Everything on this page runs locally, without an account.',
  viewOnGithub: 'View on GitHub',
});
