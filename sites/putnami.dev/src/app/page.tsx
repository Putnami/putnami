import { Box, Button, Flex, Grid, Heading, Link, styled, Text } from '@putnami/ui';
import { page, useT } from '@putnami/web';
import { PageMeta } from '../components/page-meta';
import HeroTerminalIsland from './hero-terminal.island';
import home from './home.messages';

type HomeKey = keyof (typeof home)['definitions'];

/**
 * The three doors of the home page. Rename or repoint a door here: its name,
 * its page, its snippet and its extra link live in this one entry. A door
 * name is a product name, so it is not translated.
 */
const DOORS: {
  name: string;
  href: string;
  snippet: string;
  desc: HomeKey;
  extra?: { href: string; label: HomeKey };
}[] = [
  {
    name: 'TypeScript',
    href: '/docs/frameworks/typescript',
    snippet: 'export default page().render(() => <h1>Hello</h1>);',
    desc: 'doorTypescript',
    extra: { href: '/docs/frameworks/typescript/benchmark', label: 'doorTypescriptBenchmark' },
  },
  {
    name: 'Go',
    href: '/docs/frameworks/go',
    snippet: 'putnami init --project api --extension go',
    desc: 'doorGo',
  },
  {
    name: 'CLI',
    href: '/docs/tooling-%26-workspace',
    snippet: 'putnami lint,test,build --impacted',
    desc: 'doorCli',
  },
];

/**
 * A Go route and the TypeScript call of its generated client, from
 * `go/samples/service-to-service`. Code is not translated.
 */
const GO_ROUTE = `api.Endpoint("GET", "/items/{id}").
  Params(api.Type[GetItemParams]()).
  Returns(api.Type[Item]()).
  MayThrow(errors.CodeNotFound).
  Handle(getItem)`;

const TS_CALL = `const items = app.context.get(ItemsClient);

const item = await items.getItems_Id({
  path: { id: '1' },
});
item.name; // string, from the Go type`;

// Pre-rendered at build (SSG) and revalidated on the cloud runtime — by TTL and
// when the `docs` tag is revalidated (the shared navbar reflects the docs tree).
// The page ships zero base JS; only the hero terminal hydrates (when visible).
export default page()
  .static({ revalidate: { seconds: 3600, tags: ['docs'] } })
  .render(() => {
    const t = useT(home);
    const text = (key: HomeKey) => (t[key] as () => string)();
    return (
      <Box as='main' pt='var(--space-2xl)' pb='var(--space-3xl)'>
        <PageMeta
          title={t.metaTitle()}
          description={t.description()}
          url='/'
          jsonLd={{
            '@context': 'https://schema.org',
            '@type': 'WebSite',
            name: 'Putnami',
            url: 'https://putnami.dev',
            description: t.description(),
            publisher: {
              '@type': 'Organization',
              name: 'Putnami',
              url: 'https://putnami.dev',
              logo: {
                '@type': 'ImageObject',
                url: 'https://putnami.dev/assets/putnami-logo.png',
              },
            },
          }}
        />

        {/* Hero: the promise, then the commands that keep it */}
        <Box as='section' textAlign='center' mb='var(--space-xl)' px='var(--space-md)'>
          <Heading level={1} size={['2xl', '3xl', '4xl']} mb='md' style={{ letterSpacing: '-0.02em' }}>
            {t.heroTitle()}
          </Heading>
          <Text as='p' size='lg' color='secondary' mx='auto' mb='lg' maxWidth='640px' style={{ lineHeight: 1.6 }}>
            {t.heroLede()}
          </Text>
          <Flex justify='center' align='center' wrap='wrap' gap='lg'>
            <Link to='/docs/getting-started'>
              <Button size='lg'>{t.getStarted()}</Button>
            </Link>
            <SecondaryLink to='/docs/why'>{t.whyPutnami()}</SecondaryLink>
          </Flex>
        </Box>

        <Box as='section' mb='var(--space-3xl)' maxWidth='760px' mx='auto' px='var(--space-md)'>
          <HeroTerminalIsland />
          <Caption as='p' mt='sm' textAlign='center'>
            <code>putnami serve webapp</code> {t.serveCaption()}
          </Caption>
        </Box>

        {/* Go to TypeScript */}
        <Box as='section' mb='var(--space-3xl)' maxWidth='1000px' mx='auto' px='var(--space-md)'>
          <SectionLabel>{t.snippetLabel()}</SectionLabel>
          <SectionHeading level={2} mb='md'>
            {t.snippetTitle()}
          </SectionHeading>
          <Grid columns={[1, 2]} gap='md'>
            <CodePane title={t.snippetGo()} lang='go' code={GO_ROUTE} />
            <CodePane title={t.snippetTs()} lang='ts' code={TS_CALL} />
          </Grid>
          <Caption as='p' mt='md'>
            {t.snippetCaption()}
          </Caption>
        </Box>

        {/* Three doors */}
        <Box as='section' mb='var(--space-3xl)' maxWidth='1000px' mx='auto' px='var(--space-md)'>
          <SectionLabel>{t.doorsLabel()}</SectionLabel>
          <SectionHeading level={2} mb='md'>
            {t.doorsTitle()}
          </SectionHeading>
          <Grid columns={[1, 3]} gap='md'>
            {DOORS.map((door) => (
              <Card key={door.name} data-door={door.name}>
                <Heading level={3} size='md' mb='sm'>
                  <DoorLink to={door.href}>{door.name}</DoorLink>
                </Heading>
                <Snippet>{door.snippet}</Snippet>
                <Text as='p' color='secondary' size='sm' mb='sm' style={{ lineHeight: 1.6 }}>
                  {text(door.desc)}
                </Text>
                <Flex direction='column' gap='xs'>
                  <SecondaryLink to={door.href}>{t.openDoor()}</SecondaryLink>
                  {door.extra ? <SecondaryLink to={door.extra.href}>{text(door.extra.label)}</SecondaryLink> : null}
                </Flex>
              </Card>
            ))}
          </Grid>
        </Box>

        {/* Final CTA */}
        <Box as='section' textAlign='center' maxWidth='760px' mx='auto' px='var(--space-md)' pt='var(--space-xl)'>
          <Heading level={2} mb='sm'>
            {t.ctaTitle()}
          </Heading>
          <Text as='p' color='secondary' mb='md'>
            {t.ctaLede()}
          </Text>
          <Flex justify='center' align='center' wrap='wrap' gap='lg'>
            <Link to='/docs/getting-started'>
              <Button size='lg'>{t.getStarted()}</Button>
            </Link>
            <SecondaryLink to='https://github.com/putnami/putnami'>{t.viewOnGithub()}</SecondaryLink>
          </Flex>
        </Box>
      </Box>
    );
  });

const SectionLabel = styled(Text)`
  font-size: var(--fs-sm);
  font-weight: 500;
  color: var(--color-primary);
  text-transform: uppercase;
  letter-spacing: 0.05em;
  margin-bottom: var(--space-sm);
`;

const SecondaryLink = styled(Link)`
  color: var(--color-text);
  text-decoration: underline;
  text-decoration-color: var(--color-border);
  text-underline-offset: 3px;
  font-weight: 500;
  transition: text-decoration-color var(--transition-fast);

  &:hover {
    text-decoration-color: var(--color-text);
  }
`;

const SectionHeading = styled(Heading)`
  margin-top: 0;
  margin-bottom: 1em;
`;

const Caption = styled(Text)`
  font-size: var(--fs-sm);
  color: var(--color-text-muted);
  line-height: 1.6;
`;

const Card = styled(Box)`
  background: var(--color-surface);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-md);
  padding: var(--space-md);
`;

const DoorLink = styled(Link)`
  color: var(--color-text);
  text-decoration: none;

  &:hover {
    color: var(--color-primary);
  }
`;

const Snippet = styled.code`
  display: block;
  margin-bottom: var(--space-sm);
  padding: var(--space-xs) var(--space-sm);
  background: var(--color-surface-hover);
  border-radius: var(--radius-sm);
  font-family: var(--font-mono);
  font-size: 0.78rem;
  color: var(--color-text);
  overflow-x: auto;
  white-space: pre;
`;

const Pane = styled.figure`
  margin: 0;
  min-width: 0;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-md);
  overflow: hidden;
  background: var(--color-surface);

  figcaption {
    padding: var(--space-xs) var(--space-md);
    border-bottom: 1px solid var(--color-border);
    background: var(--color-surface-hover);
    font-size: 0.72rem;
    letter-spacing: 0.05em;
    text-transform: uppercase;
    color: var(--color-text-muted);
    font-weight: 600;
  }

  pre {
    margin: 0;
    padding: var(--space-md);
    overflow-x: auto;
    font-family: var(--font-mono);
    font-size: 0.82rem;
    line-height: 1.6;
    color: var(--color-text);
  }
`;

function CodePane({ title, lang, code }: { title: string; lang: string; code: string }) {
  return (
    <Pane>
      <figcaption>{title}</figcaption>
      <pre>
        <code className={`language-${lang}`}>{code}</code>
      </pre>
    </Pane>
  );
}
