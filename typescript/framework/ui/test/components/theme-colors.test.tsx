import { describe, expect, test } from 'bun:test';
import { readdirSync, readFileSync } from 'node:fs';
import { join } from 'node:path';
import { specTest } from '@putnami/runtime/spectest';
import type { ReactElement } from 'react';
import {
  Alert,
  Avatar,
  Badge,
  Breadcrumb,
  BreadcrumbItem,
  BreadcrumbLink,
  Button,
  ButtonLink,
  Card,
  CardBody,
  CardFooter,
  CardHeader,
  CodeBlock,
  CopyButton,
  Divider,
  Drawer,
  DrawerBody,
  Dropdown,
  DropdownItem,
  DropdownMenu,
  DropdownTrigger,
  EmptyState,
  Heading,
  HStack,
  Input,
  Link,
  MarkdownContent,
  MarkdownToc,
  Modal,
  ModalBody,
  Pagination,
  Popover,
  PopoverBody,
  Progress,
  Skeleton,
  SkeletonText,
  Spinner,
  Tab,
  Table,
  TabList,
  TabPanel,
  TabPanels,
  Tabs,
  Tbody,
  Td,
  Text,
  Th,
  Thead,
  ThemeToggle,
  ToastProvider,
  Tooltip,
  Tr,
  VisuallyHidden,
  VStack,
} from '../../src/components';
import { Box, Container, Flex, Grid, Page } from '../../src/layout';
import { createTheme } from '../../src/theme/default';
import { semanticColorVars } from '../../src/theme/global-style';
import { TONE_MIX, TONE_STATE_MIX, TONES, toneColorVars } from '../../src/theme/tones';
import type { ResolvedColorMode } from '../../src/theme/theme';
import { render } from './render';

const FEATURE = 'typescript/ui-system';

/**
 * Renders `ui` under a `ThemeProvider` of one mode. The classes are static, so the same
 * markup in both modes means the same styles too.
 */
const renderInMode = (ui: ReactElement, mode: ResolvedColorMode): string => render(ui, mode);

const SOURCE_DIRS = ['components', 'layout'].map((dir) => join(import.meta.dir, '../../src', dir));

/** The component sources, scripts and CSS Modules, by file name. */
function componentSources(): Array<[string, string]> {
  return SOURCE_DIRS.flatMap((dir) =>
    readdirSync(dir)
      .filter((file) => (/\.tsx?$/.test(file) && file !== 'index.ts') || file.endsWith('.module.css'))
      .map((file): [string, string] => [file, readFileSync(join(dir, file), 'utf8')]),
  );
}

/** Drops comments, so a color a comment names is not mistaken for a style. */
function stripComments(source: string): string {
  return source.replace(/\/\*[\s\S]*?\*\//g, '').replace(/^\s*\/\/.*$/gm, '');
}

/** Drops the fallback of every `var(--name, fallback)`: it only applies when the theme does not set the property. */
function stripVarFallbacks(css: string): string {
  let out = '';
  let index = 0;
  const pattern = /var\(--[\w-]+,/g;
  for (let match = pattern.exec(css); match; match = pattern.exec(css)) {
    out += css.slice(index, match.index) + match[0].slice(0, -1);
    let depth = 1;
    let cursor = match.index + match[0].length;
    while (cursor < css.length && depth > 0) {
      if (css[cursor] === '(') depth++;
      if (css[cursor] === ')') depth--;
      cursor++;
    }
    out += ')';
    index = cursor;
    pattern.lastIndex = cursor;
  }
  return out + css.slice(index);
}

const COLOR_LITERAL = /#[0-9a-f]{3,8}\b|\b(?:rgba?|hsla?|hwb|lab|lch|oklab|oklch)\(|:\s*(?:white|black)\b/i;

const noop = () => {};

/**
 * One case per component, in every variant and tone that changes its colors.
 * Avatar is the exception: a name picks one of its fixed identity colors on
 * purpose, the same in every mode, so it renders here without a name.
 */
const CASES: Record<string, ReactElement> = {
  alert: (
    <VStack>
      {(['info', 'success', 'warning', 'error'] as const).flatMap((status) =>
        (['subtle', 'solid', 'left-accent', 'top-accent'] as const).map((variant) => (
          <Alert key={status + variant} status={status} variant={variant} title='Title' onClose={noop} actions='Retry'>
            Body
          </Alert>
        )),
      )}
    </VStack>
  ),
  avatar: <Avatar />,
  badge: (
    <HStack>
      {(['gray', 'primary', 'secondary', 'error', 'success', 'warning', 'info'] as const).flatMap((tone) =>
        (['solid', 'subtle', 'outline'] as const).map((variant) => (
          <Badge key={tone + variant} colorScheme={tone} variant={variant} size='sm'>
            {tone}
          </Badge>
        )),
      )}
    </HStack>
  ),
  breadcrumb: (
    <Breadcrumb>
      <BreadcrumbItem>
        <BreadcrumbLink href='/'>Home</BreadcrumbLink>
      </BreadcrumbItem>
      <BreadcrumbItem>
        <BreadcrumbLink isCurrentPage>Page</BreadcrumbLink>
      </BreadcrumbItem>
    </Breadcrumb>
  ),
  button: (
    <HStack>
      {(['primary', 'secondary', 'error', 'success', 'warning', 'info'] as const).flatMap((tone) =>
        (['solid', 'outline', 'ghost', 'link'] as const).map((variant) => (
          <Button key={tone + variant} colorScheme={tone} variant={variant} size='lg' loading={tone === 'info'}>
            {tone}
          </Button>
        )),
      )}
      <ButtonLink to='/next' variant='outline' fullWidth>
        Next
      </ButtonLink>
    </HStack>
  ),
  card: (
    <VStack>
      {(['elevated', 'outline', 'filled'] as const).map((variant) => (
        <Card key={variant} variant={variant}>
          <CardHeader>Header</CardHeader>
          <CardBody>Body</CardBody>
          <CardFooter>Footer</CardFooter>
        </Card>
      ))}
    </VStack>
  ),
  codeBlock: <CodeBlock code='putnami build' language='bash' showCopy />,
  copyButton: <CopyButton text='value' />,
  divider: <Divider variant='dashed' />,
  drawer: (
    <Drawer isOpen onClose={noop}>
      <DrawerBody>Content</DrawerBody>
    </Drawer>
  ),
  dropdown: (
    <Dropdown>
      <DropdownTrigger>
        <button type='button'>Open</button>
      </DropdownTrigger>
      <DropdownMenu>
        <DropdownItem>Item</DropdownItem>
      </DropdownMenu>
    </Dropdown>
  ),
  emptyState: <EmptyState title='Nothing yet' description='Items appear here.' actions={<a href='/new'>Create</a>} />,
  heading: <Heading level={2}>Heading</Heading>,
  input: <Input isInvalid placeholder='Value' />,
  layout: (
    <Page>
      <Container>
        <Flex>
          <Grid>
            <Box>Box</Box>
          </Grid>
        </Flex>
      </Container>
    </Page>
  ),
  link: <Link to='/'>Link</Link>,
  markdown: (
    <MarkdownContent>
      <h2>Title</h2>
      <p>
        Text with <code>code</code> and <a href='/'>the home page</a>.
      </p>
      <blockquote>Quote</blockquote>
    </MarkdownContent>
  ),
  markdownToc: <MarkdownToc items={[{ id: 'a', text: 'A', level: 2 }]} />,
  modal: (
    <Modal isOpen onClose={noop}>
      <ModalBody>Content</ModalBody>
    </Modal>
  ),
  pagination: <Pagination page={2} totalPages={5} />,
  popover: (
    <Popover isOpen content={<PopoverBody>Details</PopoverBody>}>
      <button type='button'>Trigger</button>
    </Popover>
  ),
  progress: (
    <VStack>
      {(['primary', 'secondary', 'success', 'warning', 'error', 'info'] as const).map((tone) => (
        <Progress key={tone} colorScheme={tone} value={40} hasStripe isAnimated size='lg' />
      ))}
      <Progress isIndeterminate />
    </VStack>
  ),
  skeleton: (
    <VStack>
      <Skeleton width={120} height='1rem' />
      <SkeletonText lines={3} />
    </VStack>
  ),
  spinner: <Spinner />,
  table: (
    <Table variant='striped'>
      <Thead>
        <Tr>
          <Th>Name</Th>
        </Tr>
      </Thead>
      <Tbody>
        <Tr isSelected>
          <Td>Row</Td>
        </Tr>
      </Tbody>
    </Table>
  ),
  tabs: (
    <VStack>
      {(['line', 'enclosed', 'soft-rounded'] as const).flatMap((variant) =>
        (['primary', 'secondary', 'gray'] as const).map((tone) => (
          <Tabs key={variant + tone} variant={variant} colorScheme={tone}>
            <TabList>
              <Tab>One</Tab>
              <Tab isDisabled>Two</Tab>
            </TabList>
            <TabPanels>
              <TabPanel>Panel</TabPanel>
              <TabPanel>Other</TabPanel>
            </TabPanels>
          </Tabs>
        )),
      )}
    </VStack>
  ),
  text: (
    <VStack>
      {(['primary', 'secondary', 'disabled', 'error', 'success', 'warning', 'info'] as const).map((color) => (
        <Text key={color} color={color}>
          {color}
        </Text>
      ))}
    </VStack>
  ),
  themeToggle: <ThemeToggle />,
  toast: (
    <ToastProvider>
      <div>App</div>
    </ToastProvider>
  ),
  tooltip: (
    <Tooltip label='Hint'>
      <button type='button'>Trigger</button>
    </Tooltip>
  ),
  visuallyHidden: <VisuallyHidden>Spoken words</VisuallyHidden>,
};

describe('component colors', () => {
  specTest(
    'renders every component with the same markup in both modes',
    {
      feature: FEATURE,
      requirement: 'mode-reactive-colors',
      check: 'every-component-renders-the-same-markup-in-both-modes',
    },
    () => {
      for (const [name, ui] of Object.entries(CASES)) {
        // The toggle names the current mode, in its label and its icon, on purpose.
        if (name === 'themeToggle') continue;
        expect({ name, html: renderInMode(ui, 'dark') }).toEqual({ name, html: renderInMode(ui, 'light') });
      }
    },
  );

  test('styles the theme toggle the same in both modes', () => {
    const classes = (html: string) => [...html.matchAll(/class="([^"]+)"/g)].map((match) => match[1]);
    expect(classes(renderInMode(CASES['themeToggle'] as ReactElement, 'dark'))).toEqual(
      classes(renderInMode(CASES['themeToggle'] as ReactElement, 'light')),
    );
  });

  specTest(
    'takes no color from a literal or from the JavaScript theme in any component',
    { feature: FEATURE, requirement: 'mode-reactive-colors', check: 'no-component-emits-a-color-literal' },
    () => {
      const sources = componentSources();
      expect(sources.length).toBeGreaterThan(30);
      expect(sources.filter(([file]) => file.endsWith('.module.css')).length).toBeGreaterThan(10);
      for (const [file, source] of sources) {
        const code = stripVarFallbacks(stripComments(source));
        // Avatar picks one of its fixed identity colors from a name, the same in every mode, on purpose.
        const literal = file === 'avatar.tsx' ? undefined : code.match(COLOR_LITERAL)?.[0];
        expect({ file, literal }).toEqual({ file, literal: undefined });
        expect({ file, themeColors: /theme\.colors\b/.test(code) }).toEqual({ file, themeColors: false });
      }
    },
  );

  test('a fallback inside a theme variable is not mistaken for a literal', () => {
    const css = 'box-shadow: var(--shadow-md, 0 4px 6px rgba(0, 0, 0, 0.1)); color: var(--color-text);';
    expect(stripVarFallbacks(css)).toBe('box-shadow: var(--shadow-md); color: var(--color-text);');
    expect(stripVarFallbacks('color: #fff;')).toMatch(COLOR_LITERAL);
  });
});

/** Parses a `#rrggbb` color into its channels. */
function hex(value: string): [number, number, number] {
  const digits = value.replace('#', '');
  return [0, 2, 4].map((offset) => Number.parseInt(digits.slice(offset, offset + 2), 16)) as [number, number, number];
}

/** What `color-mix(in srgb, a p%, b)` resolves to. */
function mix(a: [number, number, number], b: [number, number, number], percent: number): [number, number, number] {
  return a.map((channel, i) => (channel * percent + (b[i] ?? 0) * (100 - percent)) / 100) as [number, number, number];
}

function luminance(rgb: [number, number, number]): number {
  const [r, g, b] = rgb.map((channel) => {
    const c = channel / 255;
    return c <= 0.039_28 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4;
  }) as [number, number, number];
  return 0.2126 * r + 0.7152 * g + 0.0722 * b;
}

function contrast(a: [number, number, number], b: [number, number, number]): number {
  const [dark, light] = [luminance(a), luminance(b)].sort((x, y) => x - y) as [number, number];
  return (light + 0.05) / (dark + 0.05);
}

/** The share of the tone and the color it mixes with, of the `--color-<tone>-<state>` declaration of `css`. */
function stateMix(css: string, tone: string, state: 'hover' | 'active'): { percent: number; target: string } {
  const declaration = new RegExp(
    `--color-${tone}-${state}: color-mix\\(in srgb, var\\(--color-${tone}\\) (\\d+)%, (#[0-9a-f]{6})\\);`,
  ).exec(css);
  expect({ tone, state, declared: Boolean(declaration) }).toEqual({ tone, state, declared: true });
  return { percent: Number(declaration?.[1]), target: declaration?.[2] ?? '' };
}

describe('solid tones', () => {
  specTest(
    'keeps the text on each tone at a 4.5:1 contrast in both default palettes, at rest, on hover and when pressed',
    { feature: FEATURE, requirement: 'mode-reactive-colors', check: 'every-tone-keeps-its-contrast' },
    () => {
      const button = readFileSync(join(import.meta.dir, '../../src/components/button.module.css'), 'utf8');
      expect(button).toMatch(/\[data-variant='solid'\]:hover[^{]*\{\s*background: var\(--ui-tone-hover\);/);
      expect(button).toMatch(/\[data-variant='solid'\]:active[^{]*\{\s*background: var\(--ui-tone-active\);/);
      for (const mode of ['light', 'dark'] as const) {
        const { colors } = createTheme(mode);
        const css = semanticColorVars(colors);
        for (const tone of TONES) {
          const base = hex(colors[tone].main);
          const text = hex(colors[tone].contrastText);
          const hover = stateMix(css, tone, 'hover');
          const active = stateMix(css, tone, 'active');
          expect([hover.percent, active.percent]).toEqual([TONE_STATE_MIX.hover, TONE_STATE_MIX.active]);
          const states = {
            rest: base,
            hover: mix(base, hex(hover.target), hover.percent),
            active: mix(base, hex(active.target), active.percent),
          };
          for (const [state, background] of Object.entries(states)) {
            const ratio = contrast(text, background);
            expect({ mode, tone, state, ok: ratio >= 4.5 }).toEqual({ mode, tone, state, ok: true });
          }
        }
      }
    },
  );
});

describe('tone tints', () => {
  specTest(
    'derives each tone tint from the tone and the page background and text properties',
    {
      feature: FEATURE,
      requirement: 'mode-reactive-colors',
      check: 'status-tints-derive-from-the-status-and-background-variables',
    },
    () => {
      const css = toneColorVars();
      for (const tone of TONES) {
        expect(css).toContain(
          `--color-${tone}-soft: color-mix(in srgb, var(--color-${tone}) ${TONE_MIX.soft}%, var(--color-bg));`,
        );
        expect(css).toContain(
          `--color-${tone}-line: color-mix(in srgb, var(--color-${tone}) ${TONE_MIX.line}%, var(--color-bg));`,
        );
        expect(css).toContain(
          `--color-${tone}-text: color-mix(in srgb, var(--color-${tone}) ${TONE_MIX.text}%, var(--color-text));`,
        );
      }
      expect(css).not.toMatch(COLOR_LITERAL);
    },
  );

  specTest(
    'binds the local tone properties of every tone to its theme properties, in one static rule each',
    {
      feature: FEATURE,
      requirement: 'mode-reactive-colors',
      check: 'every-tone-binds-the-local-tone-properties',
    },
    () => {
      const css = readFileSync(join(import.meta.dir, '../../src/components/tone.module.css'), 'utf8');
      const rule = (tone: string) => {
        const start = css.indexOf(`.pui-tone[data-tone='${tone}'] {`);
        expect({ tone, declared: start > -1 }).toEqual({ tone, declared: true });
        return css.slice(start, css.indexOf('}', start));
      };
      for (const tone of TONES) {
        const body = rule(tone);
        expect(body).toContain(`--ui-tone: var(--color-${tone});`);
        expect(body).toContain(`--ui-tone-contrast: var(--color-on-${tone});`);
        for (const tint of ['soft', 'line', 'text', 'hover', 'active'])
          expect(body).toContain(`--ui-tone-${tint}: var(--color-${tone}-${tint});`);
      }
      expect(rule('gray')).toContain('--ui-tone: var(--color-text-muted);');
      expect(css.match(/\[data-tone='/g)?.length).toBe(TONES.length + 1);
    },
  );

  test('tone text on its soft background keeps a 4.5:1 contrast in both default palettes', () => {
    for (const mode of ['light', 'dark'] as const) {
      const { colors } = createTheme(mode);
      for (const tone of TONES) {
        const base = hex(colors[tone].main);
        const soft = mix(base, hex(colors.background), TONE_MIX.soft);
        const text = mix(base, hex(colors.text.primary), TONE_MIX.text);
        expect({ mode, tone, ok: contrast(text, soft) >= 4.5 }).toEqual({ mode, tone, ok: true });
      }
    }
  });
});

describe('surfaces that rebind the page colors', () => {
  specTest(
    'derives the tints again inside the terminal surface, from its own colors',
    {
      feature: FEATURE,
      requirement: 'mode-reactive-colors',
      check: 'a-surface-that-rebinds-the-page-colors-rebinds-the-tints',
    },
    () => {
      const source = readFileSync(join(import.meta.dir, '../../src/theme/global-style.tsx'), 'utf8');
      const rule = source.slice(source.indexOf('.surface-terminal {'));
      const body = rule.slice(0, rule.indexOf('\n        }'));
      expect(body).toContain('--color-bg: var(--term-bg);');
      expect(body).toContain('--color-text: var(--term-fg);');
      expect(body).toContain('${toneColorVars()}');

      // On the terminal's own colors, text on a soft tint keeps its contrast.
      const { terminal, colors } = createTheme('light');
      for (const tone of TONES) {
        const base = hex(colors[tone].main);
        const soft = mix(base, hex(terminal.bg), TONE_MIX.soft);
        const text = mix(base, hex(terminal.fg), TONE_MIX.text);
        expect({ tone, ok: contrast(text, soft) >= 4.5 }).toEqual({ tone, ok: true });
      }
    },
  );
});
