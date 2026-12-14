import { Box } from '@putnami/ui';
import { Link, page, useLoaderData } from '@putnami/web';
import { PageMeta } from '../../components/page-meta';
import { StatusDot, ToolGlyph } from '../../components/tool-glyph';
import { toolList } from '../../lib/tools';
import type { DocsHubData } from './loader';
import styles from './hub.module.css';
import HubSearchIsland from './search-trigger.island';

// The cross-cutting model pages, in reading order: the bet, the layers, the
// contracts that make the layers checkable, and what all of it enables.
// They are not product surfaces — no glyph, no page count, no support subject —
// so they get their own row above the surface grid rather than a card inside it.
const MODEL_CARDS = [
  {
    href: '/docs/why',
    icon: <TargetIcon />,
    title: 'Why Putnami',
    desc: 'The bet, what it costs, and who it is not for.',
  },
  {
    href: '/docs/concepts',
    icon: <CompassIcon />,
    title: 'Concepts & principles',
    desc: 'The workspace model and the constraints Putnami refuses to break.',
  },
  {
    href: '/docs/protocols',
    icon: <LayersIcon />,
    title: 'Protocols',
    desc: 'The wire contracts every pillar reads, and how conformance is proven.',
  },
  {
    href: '/docs/agents',
    icon: <BotIcon />,
    title: 'Agents',
    desc: 'Orientation, blast radius, and the contract that bounds what an agent can do.',
  },
];

// The docs front door. A new visitor sees one way in, Getting started; the
// model row and the surface grid below it hold the rest. Each surface card
// takes its name from lib/tools.ts, like the site header and the sidebar, so
// the three name a section the same way.
export default page()
  .static({ revalidate: { seconds: 3600, tags: ['docs'] } })
  .render(() => {
    const { toolStatus } = useLoaderData<DocsHubData>();
    return (
      <Box as='main'>
        <PageMeta
          title='Documentation — Putnami'
          description='Start with Getting started: install the CLI, create an app and run it. Then read the docs of the CLI, TypeScript, Go, experimental Python or Cloud.'
          url='/docs'
        />

        <div className={styles.hub}>
          <header className={styles.hubHero}>
            <span className={styles.kicker}>Documentation</span>
            <h1>Start here. Then pick your surface.</h1>
            <p className={styles.lede}>
              Getting started takes you from the install to a running app. The sections below hold the rest: the CLI,
              TypeScript, Go, experimental Python and Cloud.
            </p>
            <HubSearchIsland />
          </header>

          {/* The one way in. */}
          <section aria-label='Start here'>
            <Link to='/docs/getting-started' className={styles.startCard}>
              <span className={styles.startKicker}>New to Putnami? Start here.</span>
              <span className={styles.startName}>Getting started</span>
              <span className={styles.startDesc}>
                Install the CLI, create a web app, run it, and see it answer in your browser.
              </span>
              <span className={styles.startGo}>Open getting started →</span>
            </Link>
          </section>

          {/* The cross-cutting model: read once, applies to every surface below. */}
          <section aria-label='The system model'>
            <div className={styles.sectionRow}>
              <h2>Understand the system</h2>
              <span className={styles.sectionHint}>read once; applies everywhere</span>
            </div>
            <div className={styles.modelGrid}>
              {MODEL_CARDS.map((card) => (
                <Link key={card.href} to={card.href} className={styles.modelCard}>
                  <span className={styles.conceptsGlyph}>{card.icon}</span>
                  <span className={styles.mcName}>{card.title}</span>
                  <span className={styles.mcDesc}>{card.desc}</span>
                </Link>
              ))}
            </div>
          </section>

          {/* The product surfaces, in the sidebar's order and with its names. */}
          <section aria-label='Product surfaces'>
            <div className={styles.sectionRow}>
              <h2>Choose your surface</h2>
              <span className={styles.sectionHint}>
                the badge is the reviewed <Link to='/docs/support'>support status</Link>
              </span>
            </div>
            <div className={styles.toolGrid}>
              {toolList().map((tool) => (
                <Link key={tool.id} to={tool.href} className={styles.toolCard}>
                  <div className={styles.tcHead}>
                    <ToolGlyph tool={tool} size={42} />
                    <div className={styles.tcTitles}>
                      <div className={styles.tcName}>{tool.name}</div>
                      <div className={styles.tcStatus}>
                        <StatusDot status={toolStatus[tool.id]} />
                      </div>
                    </div>
                    <ArrowUpRight />
                  </div>
                  <p className={styles.tcBlurb}>{tool.blurb}</p>
                </Link>
              ))}
            </div>
          </section>

          {/* Labs: everything not stable yet, out of the path above. */}
          <section className={styles.labsNote} aria-label='Labs'>
            <div className={styles.sectionRow}>
              <h2>Labs</h2>
              <span className={styles.sectionHint}>not stable yet</span>
            </div>
            <p>
              Spec-driven development, agent workflows, <code>putnami observe</code>, other languages and monorepo tools
              work today, but can change between releases. <Link to='/docs/labs'>Labs</Link> lists each one with its
              support status.
            </p>
          </section>
        </div>
      </Box>
    );
  });

function CompassIcon() {
  return (
    <svg
      width='20'
      height='20'
      viewBox='0 0 24 24'
      fill='none'
      stroke='currentColor'
      strokeWidth='2'
      strokeLinecap='round'
      strokeLinejoin='round'
      aria-hidden='true'
    >
      <circle cx='12' cy='12' r='10' />
      <polygon points='16.24 7.76 14.12 14.12 7.76 16.24 9.88 9.88 16.24 7.76' />
    </svg>
  );
}

function TargetIcon() {
  return (
    <svg
      width='20'
      height='20'
      viewBox='0 0 24 24'
      fill='none'
      stroke='currentColor'
      strokeWidth='2'
      strokeLinecap='round'
      strokeLinejoin='round'
      aria-hidden='true'
    >
      <circle cx='12' cy='12' r='9' />
      <circle cx='12' cy='12' r='4.5' />
      <circle cx='12' cy='12' r='0.8' fill='currentColor' />
    </svg>
  );
}

function LayersIcon() {
  return (
    <svg
      width='20'
      height='20'
      viewBox='0 0 24 24'
      fill='none'
      stroke='currentColor'
      strokeWidth='2'
      strokeLinecap='round'
      strokeLinejoin='round'
      aria-hidden='true'
    >
      <polygon points='12 2 22 8.5 12 15 2 8.5 12 2' />
      <polyline points='2 15.5 12 22 22 15.5' />
    </svg>
  );
}

function ArrowUpRight() {
  return (
    <svg
      className={styles.tcArrow}
      width='17'
      height='17'
      viewBox='0 0 24 24'
      fill='none'
      stroke='currentColor'
      strokeWidth='2'
      strokeLinecap='round'
      strokeLinejoin='round'
      aria-hidden='true'
    >
      <path d='M7 7h10v10' />
      <path d='M7 17 17 7' />
    </svg>
  );
}

function BotIcon() {
  return (
    <svg
      width='17'
      height='17'
      viewBox='0 0 24 24'
      fill='none'
      stroke='var(--color-primary)'
      strokeWidth='2'
      strokeLinecap='round'
      strokeLinejoin='round'
      aria-hidden='true'
    >
      <path d='M12 8V4H8' />
      <rect width='16' height='12' x='4' y='8' rx='2' />
      <path d='M2 14h2' />
      <path d='M20 14h2' />
      <path d='M15 13v2' />
      <path d='M9 13v2' />
    </svg>
  );
}
