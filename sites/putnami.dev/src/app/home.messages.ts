import { messages } from '@putnami/web';

/** Copy for the benchmark-led public home. Product names, commands and code stay untranslated. */
export default messages('home', {
  metaTitle: 'Putnami — Same React. A tenth of the CPU.',
  description:
    'Putnami renders dynamic React on Bun with less server CPU, then grows from one typed project into a Go and TypeScript system.',

  heroKicker: 'measured dynamic React SSR · canary 0.6',
  heroTitle: 'Same React.',
  heroTitleAccent: 'A tenth of the CPU.',
  heroLede:
    'Putnami on Bun used about 90% less CPU per request than Next.js 16 App Router on Node.js across five dynamic React pages rendered without caching.',
  runtimeCondition: 'Putnami Web canary 0.6 · Bun 1.4.5',
  baselineCondition: 'Next.js 16.4.6 App Router force-dynamic · Node.js 24',
  methodCondition: 'uncached dynamic rendering · one CPU per service · medians of three rounds',
  claimScope: 'CPU time per server request.',
  copyStart: 'Copy the start command',
  copied: 'Copied',
  copyFailed: 'Copy failed: select the command and copy it',
  getStarted: 'Get started →',
  methodologyLink: 'See the methodology ↓',

  benchmarkKicker: '01 / measured CPU',
  benchmarkTitle: 'Five pages. The same visible React content.',
  benchmarkLede: 'Next.js used 6.7× to 11.8× the CPU per request. The median ratio across the five pages was 10.1×.',
  comparisonCaption: 'Server CPU per request in microseconds, lower is better.',
  pageColumn: 'Dynamic page',
  putnamiColumn: 'Putnami',
  nextColumn: 'Next.js',
  ratioColumn: 'Ratio',
  pageMinimal: 'Minimal',
  pageTable100: 'Table 100',
  pageTable1000: 'Table 1,000',
  pageNested: 'Nested',
  pageStream: 'Stream',

  methodologyKicker: 'methodology',
  methodologyTitle: 'How we measured CPU per request.',
  methodologyBody:
    'Both services rendered five pages with the same visible content dynamically, without caching, on one CPU.',
  methodologyRounds:
    'The table reports medians from three rotated rounds. CPU time was measured per successful request.',
  methodologyCoverage:
    'The study covered nine configurations; this home compares only Putnami Web canary 0.6 with Next.js App Router.',

  fullstackKicker: '02 / one Bun project',
  fullstackTitle: 'Pages and APIs share the same typed service.',
  fullstackLede: 'A page loader and an API route can inject ProjectService from the same project.',
  pageLoader: 'page loader',
  apiRoute: 'API route',
  sharedService: 'Both use ProjectService.',

  systemKicker: '03 / a polyglot system',
  systemTitle: 'Add Go. Keep the contract typed.',
  systemLede: 'When a Go service renames a field, its generated client makes the TypeScript caller fail at build time.',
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

  deployKicker: 'deployment path',
  deployTitle: 'Package each service as a standard container.',
  deployLede:
    'Declare databases, buckets and secrets once. A compatible host can provision them and run the same Go and TypeScript services.',

  ctaTitle: 'Start with one Bun project.',
  ctaLede: 'Add services and languages when the system needs them. Keep one typed path between them.',
  ctaButton: 'Read Get started →',
});
