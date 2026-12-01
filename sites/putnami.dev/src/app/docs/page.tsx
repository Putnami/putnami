import { Box, styled } from '@putnami/ui';
import { Link, page, useLoaderData } from '@putnami/web';
import { PageMeta } from '../../components/page-meta';
import { StatusDot, ToolGlyph } from '../../components/tool-glyph';
import { toolList } from '../../lib/tools';
import type { DocsHubData } from './loader';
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

        <Hub>
          <header className='hub-hero'>
            <span className='kicker'>Documentation</span>
            <h1>Start here. Then pick your surface.</h1>
            <p className='lede'>
              Getting started takes you from the install to a running app. The sections below hold the rest: the CLI,
              TypeScript, Go, experimental Python and Cloud.
            </p>
            <HubSearchIsland />
          </header>

          {/* The one way in. */}
          <section aria-label='Start here'>
            <Link to='/docs/getting-started' className='start-card'>
              <span className='start-kicker'>New to Putnami? Start here.</span>
              <span className='start-name'>Getting started</span>
              <span className='start-desc'>
                Install the CLI, create a web app, run it, and see it answer in your browser.
              </span>
              <span className='start-go'>Open getting started →</span>
            </Link>
          </section>

          {/* The cross-cutting model: read once, applies to every surface below. */}
          <section aria-label='The system model'>
            <div className='section-row'>
              <h2>Understand the system</h2>
              <span className='section-hint'>read once; applies everywhere</span>
            </div>
            <div className='model-grid'>
              {MODEL_CARDS.map((card) => (
                <Link key={card.href} to={card.href} className='model-card'>
                  <span className='concepts-glyph'>{card.icon}</span>
                  <span className='mc-name'>{card.title}</span>
                  <span className='mc-desc'>{card.desc}</span>
                </Link>
              ))}
            </div>
          </section>

          {/* The product surfaces, in the sidebar's order and with its names. */}
          <section aria-label='Product surfaces'>
            <div className='section-row'>
              <h2>Choose your surface</h2>
              <span className='section-hint'>
                the badge is the reviewed <Link to='/docs/support'>support status</Link>
              </span>
            </div>
            <div className='tool-grid'>
              {toolList().map((tool) => (
                <Link key={tool.id} to={tool.href} className='tool-card'>
                  <div className='tc-head'>
                    <ToolGlyph tool={tool} size={42} />
                    <div className='tc-titles'>
                      <div className='tc-name'>{tool.name}</div>
                      <div className='tc-status'>
                        <StatusDot status={toolStatus[tool.id]} />
                      </div>
                    </div>
                    <ArrowUpRight />
                  </div>
                  <p className='tc-blurb'>{tool.blurb}</p>
                </Link>
              ))}
            </div>
          </section>

          {/* Labs: everything not stable yet, out of the path above. */}
          <section className='labs-note' aria-label='Labs'>
            <div className='section-row'>
              <h2>Labs</h2>
              <span className='section-hint'>not stable yet</span>
            </div>
            <p>
              Spec-driven development, agent workflows, <code>putnami observe</code>, other languages and monorepo tools
              work today, but can change between releases. <Link to='/docs/labs'>Labs</Link> lists each one with its
              support status.
            </p>
          </section>
        </Hub>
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
      className='tc-arrow'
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

const Hub = styled.div`
  .hub-hero {
    margin-bottom: var(--space-2xl);
  }

  .kicker {
    display: block;
    font-size: var(--fs-sm);
    font-weight: 500;
    color: var(--color-primary);
    text-transform: uppercase;
    letter-spacing: 0.06em;
    margin-bottom: 10px;
  }

  .hub-hero h1 {
    font-size: var(--fs-4xl);
    letter-spacing: -0.02em;
    margin: 0 0 12px;
    max-width: 680px;
  }

  .lede {
    font-size: var(--fs-lg);
    color: var(--color-text-muted);
    max-width: 600px;
    line-height: 1.6;
    margin-bottom: var(--space-lg);
  }

  /* The one way in */
  .start-card {
    display: flex;
    flex-direction: column;
    gap: 8px;
    padding: var(--space-lg);
    border: 1px solid var(--color-primary);
    background: color-mix(in srgb, var(--color-primary) 8%, var(--color-surface));
    color: inherit;
    text-decoration: none;
    transition: background var(--transition-fast);
  }

  .start-card:hover {
    background: color-mix(in srgb, var(--color-primary) 14%, var(--color-surface));
  }

  .start-kicker {
    font-size: 0.82rem;
    color: var(--color-text-muted);
  }

  .start-name {
    font-size: var(--fs-2xl);
    font-weight: 700;
    color: var(--color-text);
  }

  .start-desc {
    font-size: 0.95rem;
    line-height: 1.55;
    color: var(--color-text-muted);
    max-width: 600px;
  }

  .start-go {
    margin-top: 4px;
    font-size: 0.9rem;
    font-weight: 600;
    color: var(--color-primary);
  }

  section {
    margin-top: var(--space-2xl);
  }

  .section-row {
    display: flex;
    align-items: baseline;
    justify-content: space-between;
    gap: var(--space-md);
    margin-bottom: var(--space-md);
  }

  .section-row h2 {
    font-size: var(--fs-xl);
    margin: 0;
  }

  .section-hint {
    font-size: 0.8rem;
    color: var(--color-text-dim);
  }

  .section-hint a {
    color: var(--color-primary);
  }

  .tool-grid {
    display: grid;
    grid-template-columns: repeat(3, 1fr);
    gap: var(--space-md);
  }

  .model-grid {
    display: grid;
    grid-template-columns: repeat(4, 1fr);
    gap: var(--space-sm);
  }

  .model-card {
    display: flex;
    flex-direction: column;
    gap: 10px;
    padding: var(--space-md);
    background: var(--color-surface);
    border: 1px solid var(--color-border);
    border-radius: var(--radius-md);
    text-decoration: none;
    transition: all var(--transition-fast);
  }

  .model-card:hover {
    border-color: var(--color-text-dim);
    box-shadow: var(--shadow-sm);
  }

  .mc-name {
    font-size: 0.92rem;
    font-weight: 600;
    color: var(--color-text);
  }

  .mc-desc {
    font-size: 0.82rem;
    line-height: 1.5;
    color: var(--color-text-muted);
  }

  .tool-card {
    display: flex;
    flex-direction: column;
    gap: 12px;
    padding: 18px;
    background: var(--color-surface);
    border: 1px solid var(--color-border);
    border-radius: var(--radius-lg);
    text-decoration: none;
    transition: all var(--transition-fast);
  }

  .tool-card:hover {
    border-color: var(--color-text-dim);
    box-shadow: var(--shadow-sm);
  }

  .tool-card:hover .tc-arrow {
    color: var(--color-primary);
    transform: translate(2px, -2px);
  }

  .tc-head {
    display: flex;
    align-items: center;
    gap: 12px;
  }

  .tc-titles {
    flex: 1;
    min-width: 0;
  }

  .tc-name {
    font-size: 0.95rem;
    font-weight: 600;
    color: var(--color-text);
    line-height: 1.2;
  }

  .tc-status {
    margin-top: 4px;
  }

  .concepts-glyph {
    width: 42px;
    height: 42px;
    flex: 0 0 42px;
    display: inline-flex;
    align-items: center;
    justify-content: center;
    border-radius: var(--radius-md);
    background: var(--color-surface);
    border: 1px solid var(--color-border);
    color: var(--color-text-muted);
  }

  .tc-arrow {
    color: var(--color-text-dim);
    transition: all var(--transition-fast);
  }

  .tc-blurb {
    font-size: 0.82rem;
    color: var(--color-text-muted);
    line-height: 1.55;
    margin: 0;
    flex: 1;
  }

  .labs-note p {
    margin: 0;
    font-size: 0.82rem;
    color: var(--color-text-muted);
    line-height: 1.55;
  }

  .labs-note a {
    color: var(--color-primary);
  }

  @media (max-width: 1024px) {
    .model-grid {
      grid-template-columns: repeat(2, 1fr);
    }
  }

  @media (max-width: 640px) {
    .hub-hero h1 {
      font-size: var(--fs-3xl);
    }

    /* Heading and hint fight for one line on phones; stack them. */
    .section-row {
      flex-direction: column;
      align-items: flex-start;
      gap: 2px;
    }
  }

  @media (max-width: 768px) {
    .tool-grid {
      grid-template-columns: 1fr;
    }
    .model-grid {
      grid-template-columns: 1fr;
    }
  }
`;
