---
name: putnami-add-form-action
description: Add a form to a Putnami web page, with the action that validates its POST on the server and the errors the page shows
---

# Add a form with its action

The code is in `<project-dir>/node_modules/@putnami/web/doc/build-a-web-app.md`, the
sections named below; read them, then:

1. Write `action.ts` beside the `page.tsx`: `.body({ title: String })` validates the
   fields, `invalid(data)` answers 422 with what the page shows again, and
   `redirect(path, 303)` of `@putnami/application` ends a success.
2. In the page, put a `<Form method='post'>` with `<CsrfInput />` inside, and
   read a failure with `useActionData()`, narrowed by `result.ok`.
   `useNavigation().state === 'submitting'` disables a button while it posts.
3. Several forms on one page share its one action: name each form's intent on
   its submit button and branch on it in the action.
4. Type-check with `putnami build --projects <project>`; a test posts the form
   with `testApp.submitForm(path, fields)` and expects 303 or 422.

## Reference

- `<project-dir>/node_modules/@putnami/web/doc/build-a-web-app.md#handle-the-form`
- `<project-dir>/node_modules/@putnami/web/doc/build-a-web-app.md#render-the-table-and-the-form`
- `<project-dir>/node_modules/@putnami/web/doc/build-a-web-app.md#run-several-actions-on-one-page`
- `<project-dir>/node_modules/@putnami/web/doc/build-a-web-app.md#test`
- `<project-dir>/node_modules/@putnami/web/doc/forms-and-actions.md`
