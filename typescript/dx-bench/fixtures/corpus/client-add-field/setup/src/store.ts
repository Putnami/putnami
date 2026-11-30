/** An item the provider stores. */
export interface StoredItem {
  id: string;
  name: string;
  category: string;
}

/** The provider's items, by id. */
export const items: ReadonlyMap<string, StoredItem> = new Map([
  ['1', { id: '1', name: 'Lamp', category: 'lighting' }],
  ['2', { id: '2', name: 'Chair', category: 'seating' }],
]);
