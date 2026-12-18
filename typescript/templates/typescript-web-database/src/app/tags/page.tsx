import { CsrfInput, Form, page, useActionData, useLoaderData } from '@putnami/web';
import type { Tag } from '../../tags/tags.table';
import type { AddTagFailure } from './action';

export default page().render(function TagsPage() {
  const { tags } = useLoaderData<{ tags: Tag[] }>();
  const result = useActionData<unknown, AddTagFailure>();
  const failed = result && !result.ok ? result : undefined;

  return (
    <>
      <h1>Tags</h1>
      {tags.length === 0 ? (
        <p>No tag yet.</p>
      ) : (
        <ul>
          {tags.map((tag) => (
            <li key={tag.id}>{tag.name}</li>
          ))}
        </ul>
      )}
      <Form method='post'>
        <CsrfInput />
        <label htmlFor='name'>Name</label>
        <input id='name' name='name' defaultValue={failed?.name} />
        <button type='submit'>Add</button>
        {failed ? <p role='alert'>{failed.error}</p> : null}
      </Form>
    </>
  );
});
