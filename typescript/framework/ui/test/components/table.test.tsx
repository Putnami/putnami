import { describe, expect, test } from 'bun:test';
import { specTest } from '@putnami/runtime/spectest';
import { Table, Tbody, Td, Tfoot, Th, Thead, Tr } from '../../src/components/table';
import { render } from './render';

describe('Table', () => {
  test('renders table structure', () => {
    const html = render(
      <Table>
        <Thead>
          <Tr>
            <Th>Name</Th>
            <Th isNumeric>Age</Th>
          </Tr>
        </Thead>
        <Tbody>
          <Tr>
            <Td>John</Td>
            <Td isNumeric>30</Td>
          </Tr>
        </Tbody>
        <Tfoot>
          <Tr>
            <Td>Total</Td>
            <Td isNumeric>1</Td>
          </Tr>
        </Tfoot>
      </Table>,
    );

    expect(html).toContain('<table');
    expect(html).toContain('<thead');
    expect(html).toContain('<tbody');
    expect(html).toContain('<tfoot');
    expect(html).toContain('<tr');
    expect(html).toContain('<th');
    expect(html).toContain('<td');

    // Check numeric cell mappings (though it relies on internal styles, the wrapper reflects structure)
    expect(html).toContain('John');
    expect(html).toContain('30');
  });
});

describe('Table parts', () => {
  specTest(
    'forward DOM attributes to their elements',
    {
      feature: 'typescript/ui-system',
      requirement: 'script-free-rendering',
      check: 'table-parts-forward-dom-attributes',
    },
    () => {
      const html = render(
        <Table>
          <Thead data-part='head'>
            <Tr id='header-row'>
              <Th scope='col'>Name</Th>
            </Tr>
          </Thead>
          <Tbody aria-live='polite'>
            <Tr data-row-id='r1' aria-current='true' isSelected>
              <Td>Row</Td>
            </Tr>
          </Tbody>
          <Tfoot title='Totals'>
            <Tr>
              <Td>Total</Td>
            </Tr>
          </Tfoot>
        </Table>,
      );
      expect(html).toMatch(/<thead data-part="head"/);
      expect(html).toMatch(/<tr id="header-row"/);
      expect(html).toMatch(/<tbody aria-live="polite"/);
      expect(html).toMatch(/<tr data-row-id="r1" aria-current="true" data-selected="true"/);
      expect(html).toMatch(/<tfoot title="Totals"/);
    },
  );
});
