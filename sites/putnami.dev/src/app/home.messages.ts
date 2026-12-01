import { messages } from '@putnami/web';

/**
 * The home page copy. Every sentence stays under 20 words, and a command or a
 * snippet comes before the paragraph that explains it.
 */
export default messages('home', {
  metaTitle: 'Putnami — Build systems, not apps',
  description:
    'Keep every service in one repository, in Go, TypeScript, Python, Java, Rust and more. One CLI builds, tests and runs them all.',

  heroKicker: 'source available · go · typescript',
  heroTitle: 'Build systems,',
  heroTitleAccent: 'not apps.',
  heroLede:
    'Keep every service in one repository, in Go, TypeScript, Python, Java, Rust and more. One CLI builds, tests and runs them all. Putnami generates the typed clients between Go and TypeScript.',
  getStarted: 'Get started →',
  copyInstall: 'Copy the install command',
  copied: 'Copied',
  copyFailed: 'Copy failed: select the command and copy it',
  serveNote: 'On a new machine, install, init and serve take about 40 seconds.',

  proofsKicker: 'two proofs',
  proofsTitle: 'Run it, change it.',
  proofServeKicker: '01 / one command',
  proofServeTitle: 'One command serves it.',
  proofServeText: 'generates what the project needs, then serves it at a local URL.',
  proofTypesKicker: '02 / typed across languages',
  proofTypesTitle: 'Change Go, and TypeScript knows.',
  proofTypesText: 'Rename a field in a Go service. The TypeScript caller stops compiling.',

  doorsKicker: 'pick your door',
  doorsTitle: 'Start from what you write.',
  doorTypescript: 'Web pages and API routes in one Bun project, typed end to end.',
  doorGo: 'HTTP services on net/http. Your TypeScript code calls them through typed clients.',
  doorCli: 'One CLI for every language in your repository. It builds and tests only what your change affects.',
  exploreTypescript: 'Explore TypeScript →',
  exploreGo: 'Explore Go →',
  exploreCli: 'Explore the CLI →',

  anywhereKicker: 'runs anywhere',
  anywhereTitle: 'One image, one file of needs.',
  anywhereLede:
    'Each service leaves your machine as a standard container image. One file lists what it needs. A host that implements the Putnami infra protocol reads both and runs your system.',
  buildKicker: '01 / build',
  buildTitle: 'A standard image per service.',
  buildText: 'An OCI image: the open container format that every container host runs.',
  declareKicker: '02 / declare',
  declareTitle: 'What it needs, in one file.',
  declareText:
    'Databases, buckets and secrets. A host that implements the protocol grants them from the file, not by hand.',
  runKicker: '03 / run',
  runTitle: 'The host injects. The service answers.',
  runText: 'Go and TypeScript read the same variables. With the platform plugin, both answer the same probes.',
  varDatabases: 'databases',
  varTelemetry: 'telemetry',
  varProbes: 'probes',

  ctaTitle: 'Running in five minutes.',
  ctaLede: 'macOS or Linux. No Bun to install first: Putnami brings what it needs.',
  ctaButton: 'Read Get started →',
});
