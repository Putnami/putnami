import { CsrfInput, Form, page, useActionData, useLoaderData } from '@putnami/web';
import type { Item } from '../items/items.table';
import type { AddItemFailure } from './action';

export default page().render(function ItemsPage() {
  const { items } = useLoaderData<{ items: Item[] }>();
  const result = useActionData<unknown, AddItemFailure>();
  const failed = result && !result.ok ? result : undefined;

  return (
    <>
      <h1>Items</h1>
      {items.length === 0 ? (
        <p>No item yet.</p>
      ) : (
        <ul>
          {items.map((item) => (
            <li key={item.id}>{item.title}</li>
          ))}
        </ul>
      )}
      <Form method='post'>
        <CsrfInput />
        <label htmlFor='title'>Title</label>
        <input id='title' name='title' defaultValue={failed?.title} />
        <button type='submit'>Add</button>
        {failed ? <p role='alert'>{failed.error}</p> : null}
      </Form>
    </>
  );
});
