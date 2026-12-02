---
name: putnami-add-form-action
description: Add a form to a Putnami web page, with the action that validates its POST on the server and the errors the page shows
---

# Add a form with its action

`action.ts` beside a `page.tsx` answers the POST of a `<Form method='post'>`
on that page. The same page works with JavaScript and without it.

## The action

`.body()` parses and type-checks the fields; `invalid()` sends back what the
page shows again, with a 422; `redirect()` ends a success:

```ts
// src/app/items/new/action.ts
import { action, invalid } from '@putnami/web';
import { redirect } from '@putnami/application';
import { ItemRepository } from '../../../db/items';

export interface NewItemFailure {
  name: string;
  errors: { name?: string };
}

export default action()
  .body({ name: String })
  .handle(async (ctx) => {
    const { name } = await ctx.body();
    if (name.trim() === '') {
      return invalid<NewItemFailure>({ name, errors: { name: 'Name is required' } });
    }
    const item = await new ItemRepository().save({ id: crypto.randomUUID(), name: name.trim() });
    return redirect(`/items/${item.id}`, 303);
  });
```

A field the schema does not accept fails the request before the handler runs.
Return an object instead of a redirect to stay on the page; the page reads it
with `useActionData()`.

## The page

```tsx
// src/app/items/new/page.tsx
import { CsrfInput, Form, page, useActionData, useNavigation } from '@putnami/web';
import type { NewItemFailure } from './action';

export default page().render(function NewItemPage() {
  const result = useActionData<unknown, NewItemFailure>();
  const failed = result && !result.ok ? result : undefined;
  const submitting = useNavigation().state === 'submitting';
  return (
    <Form method='post'>
      <CsrfInput />
      <input name='name' defaultValue={failed?.name} required />
      {failed?.errors.name && <span role='alert'>{failed.errors.name}</span>}
      <button type='submit' disabled={submitting}>Create</button>
    </Form>
  );
});
```

The action checks a CSRF token on every POST: keep `<CsrfInput />` inside the
form so a post without JavaScript carries it.

## Check it

1. `putnami build --projects <project>` type-checks.
2. A test posts the form: fetch the page first for its `_csrf` cookie and
   field, then POST `application/x-www-form-urlencoded` with both and
   `redirect: 'manual'`, and expect a 303 on success and a 422 on an empty
   name.

## Reference

- `node_modules/@putnami/web/doc/build-a-web-app.md`, sections "Handle the form"
  and "Render the table and the form": the same step inside a whole app
- `node_modules/@putnami/web/doc/forms-and-actions.md`
- `node_modules/@putnami/web/doc/data-loading.md`, section Actions
