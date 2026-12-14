import { describe, expect, test } from 'bun:test';
import { HStack, Stack, VStack } from '../../src/components/stack';
import { Container } from '../../src/layout/container';
import { Flex } from '../../src/layout/flex';
import { Grid } from '../../src/layout/grid';
import { Page } from '../../src/layout/page';
import { render } from '../components/render';

const styleOf = (html: string): string => html.match(/style="([^"]*)"/)?.[1] ?? '';

describe('Flex', () => {
  test('is a flex container unless display says otherwise', () => {
    expect(styleOf(render(<Flex>x</Flex>))).toBe('display:flex');
    expect(styleOf(render(<Flex display='inline-flex'>x</Flex>))).toBe('display:inline-flex');
  });

  test('maps its props, the long form winning over the short one', () => {
    const html = render(
      <Flex gap='md' direction='row' flexDirection='column' align='start' alignItems='center' justify='end' wrap='wrap'>
        x
      </Flex>,
    );
    expect(styleOf(html)).toBe(
      'display:flex;align-items:center;justify-content:end;gap:1rem;flex-direction:column;flex-wrap:wrap',
    );
  });

  test('takes responsive arrays for its own props', () => {
    const html = render(<Flex direction={['column', 'row']}>x</Flex>);
    expect(html).toContain('data-ui-flex-direction="" data-ui-flex-direction-sm=""');
    expect(styleOf(html)).toBe('display:flex;--ui-flex-direction:column;--ui-flex-direction-sm:row');
  });
});

describe('Grid', () => {
  test('is always a grid, with number columns as equal tracks', () => {
    const html = render(
      <Grid display='block' columns={[1, 3]} gap={2} rows='auto' areas='"a b"' autoFlow='row'>
        x
      </Grid>,
    );
    expect(styleOf(html)).toBe(
      'display:grid;gap:0.5rem;--ui-grid-template-columns:repeat(1, minmax(0, 1fr));--ui-grid-template-columns-sm:repeat(3, minmax(0, 1fr));grid-template-rows:auto;grid-template-areas:&quot;a b&quot;;grid-auto-flow:row',
    );
  });

  test('keeps a string column template as written', () => {
    expect(styleOf(render(<Grid columns='1fr 260px'>x</Grid>))).toBe('display:grid;grid-template-columns:1fr 260px');
  });
});

describe('Stack', () => {
  test('is a flex column with the theme spacing as gap by default', () => {
    expect(styleOf(render(<Stack>x</Stack>))).toBe('display:flex;flex-direction:column;gap:1rem');
  });

  test('maps its alignment, spacing and wrap, and wins over the Box display and alignment', () => {
    const html = render(
      <HStack spacing={[2, 'lg']} justify='between' wrap display='none' alignItems='end'>
        x
      </HStack>,
    );
    expect(styleOf(html)).toBe(
      'display:flex;align-items:center;justify-content:space-between;flex-direction:row;--ui-gap:0.5rem;--ui-gap-sm:1.5rem;flex-wrap:wrap',
    );
  });

  test('keeps its divider prop off the DOM', () => {
    expect(render(<VStack divider={<hr />}>x</VStack>)).not.toContain('<hr');
  });
});

describe('Container and Page', () => {
  test('carry their class beside the caller class', () => {
    expect(render(<Container className='mine'>x</Container>)).toStartWith('<div class="pui-box pui-container mine"');
    expect(render(<Page className='mine'>x</Page>)).toBe('<div class="pui-page mine">x</div>');
    expect(render(<Page as='main'>x</Page>)).toBe('<main class="pui-page">x</main>');
  });
});
