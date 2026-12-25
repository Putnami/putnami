# Forms & Actions

Forms in `@putnami/web` use progressive enhancement - they work without JavaScript, but provide a better experience with it. This guide covers form submission patterns, validation, and best practices.

## Overview

```mermaid
sequenceDiagram
    participant User
    participant Form
    participant Action
    participant Database

    User->>Form: Submit Form
    Form->>Action: POST Request
    Action->>Action: Validate Data
    Action->>Database: Save Data
    Database-->>Action: Success
    Action-->>Form: Return Result
    Form->>User: Show Feedback
```

## Basic Form

### Creating a Form

```tsx
// src/app/contact/page.tsx
import { Form } from '@putnami/web';

export default function ContactPage() {
  return (
    <Form method="post">
      <label>
        Name:
        <input name="name" type="text" required />
      </label>
      <label>
        Email:
        <input name="email" type="email" required />
      </label>
      <label>
        Message:
        <textarea name="message" required />
      </label>
      <button type="submit">Send</button>
    </Form>
  );
}
```

### Creating an Action

```typescript
// src/app/contact/action.ts
import { action } from '@putnami/web';

export default action(async (ctx) => {
  // ctx.body() parses the form (or a JSON body) into a record of its fields.
  const { name, email, message } = (await ctx.body<{ name: string; email: string; message: string }>()) ?? {};

  // Process the form (send email, save to database, etc.)
  await sendContactEmail({ name, email, message });

  return {
    message: 'Thank you for your message!',
    ok: true,
    status: 200,
  };
});
```

`ctx.body()` reads an urlencoded or multipart form, or a JSON body, and an
action declared with `action().body({ ... })` validates it. `ctx.req` stays the
raw request: its `formData()`, `text()`, `json()`, `arrayBuffer()` and `body`
stream read the same body under the same bound. Every read is held to the
server's `maxBodySizeBytes`, 1 MiB by default: a body over it answers 413,
before the action runs when its `Content-Length` announces it.

A form that repeats a name, such as one `<input name="tag">` per tag, keeps
every value. Without a schema, `ctx.body<FormBody>()`, with `FormBody` from
`@putnami/application`, reads a name sent once as its value and a repeated one
as the list of its values, in order: `{ tag: ['a', 'b'] }`. With
`action().body({ tag: ArrayOf(String) })`, `tag` is always a list, `['a']` for
one input. A field declared with a single-value schema, such as `String`,
answers 400 when the form repeats it: a hidden input beside a checkbox of the
same name now needs `ArrayOf`, or the checkbox alone, declared
`Optional(Boolean)` since an unchecked box sends nothing.

### Displaying Action Results

```tsx
import { Form, useActionData } from '@putnami/web';

interface ActionResult {
  message: string;
  ok: boolean;
  status: number;
}

export default function ContactPage() {
  const result = useActionData<ActionResult>();

  return (
    <div>
      {result?.ok && (
        <div style={{ color: 'green' }}>
          {result.message}
        </div>
      )}

      <Form method="post">
        {/* Form fields */}
      </Form>
    </div>
  );
}
```

## With and Without JavaScript

The same form and the same action serve both:

- **With JavaScript** — `<Form>` submits through the router: the action answers
  its data, `useActionData()` returns it and the page updates in place.
- **Without JavaScript** — the browser posts the form itself and asks for a
  page. When the action returns data, a plain object, `json(...)` or
  `invalid(...)`, the action
  route answers the page's HTML: the action runs once, its loaders run after it,
  `useActionData()` returns the data in the server render and after hydration,
  and the document takes the action's status (`422` for `json(data, { status:
  422 })`, else `200`). Other headers of a `json(...)` response, such as a
  cookie, stay on the page.

A redirect answers the redirect in both cases (see
[Form with Redirect](#form-with-redirect)). A client that does not ask for HTML,
such as `fetch` with `Accept: application/json`, receives the data as JSON.

## CSRF Protection

Action POST endpoints are CSRF-validated by default. Page GETs issue a `_csrf`
double-submit cookie, and every action POST must echo the token back or it is
rejected with `403`:

- **With JavaScript** — nothing to do: the client action handler automatically
  sends the cookie token in the `X-CSRF-Token` header.
- **Without JavaScript** — add `<CsrfInput />` inside the form so the token is
  submitted as a hidden `_csrf` field:

```tsx
import { CsrfInput, Form } from '@putnami/web';

export default function ContactPage() {
  return (
    <Form method="post">
      <CsrfInput />
      <input name="name" type="text" required />
      <button type="submit">Send</button>
    </Form>
  );
}
```

The value `<CsrfInput />` renders is the token masked anew for each response:
`base64url(pad || token XOR pad)` with a random pad, 171 characters for the
default token, from the page cache too. Two responses never carry the same
value, so a compressed page reveals nothing of the token (BREACH). The CSRF
middleware accepts the masked value and the raw cookie token alike; once the
page hydrates, the input holds the raw token the browser reads from the cookie.
`useCsrfToken()` returns the masked value during SSR and the raw one in the
browser.

> **Statically rendered pages:** on a prerendered page (`static:` — SSG/ISR) the
> per-request token is not known at build time, so `<CsrfInput />` renders
> nothing and a **no-JavaScript** form submit is rejected with `403`. For a
> no-JS form action, serve the page dynamically (drop `static:`) so the token is
> baked into the response, or rely on client JavaScript — the action handler
> reads the live `_csrf` cookie and sends the `X-CSRF-Token` header, which works
> regardless of how the page was rendered.

To opt out (e.g. when a reverse proxy or your own `CsrfMiddleware` handles
CSRF), disable it on the plugin:

```typescript
app.use(react({ csrf: false }));
```

If `http({ csrf: true })` or `http({ csrf: { ...options } })` is already
configured, React automatically reuses that one CSRF middleware and preserves
its options. Keep React CSRF enabled in that composition: setting
`react({ csrf: false })` makes the React routes exempt from the root middleware
as well.

When customising `fieldName`, pass the same name to
`<CsrfInput name="..." />`.

## Form Validation

### Server-Side Validation

Always validate on the server. An action fails with `invalid(data, { status })`:
the data is what the page shows again, such as the values the user typed and
the messages next to them, and the status is `422` unless you name another
4xx or 5xx.

```typescript
// src/app/signup/action.ts
import { action, invalid } from '@putnami/web';
import { redirect } from '@putnami/application';

export interface SignupFailure {
  email: string;
  errors: { email?: string; password?: string };
}

export default action(async (ctx) => {
  const form = await ctx.body<{ email?: string; password?: string }>();
  const email = String(form?.email ?? '');
  const password = String(form?.password ?? '');

  const errors: SignupFailure['errors'] = {};
  if (!isValidEmail(email)) {
    errors.email = 'Invalid email address';
  }
  if (password.length < 8) {
    errors.password = 'Password must be at least 8 characters';
  }

  if (errors.email || errors.password) {
    // Never send the password back: the page asks for it again.
    return invalid<SignupFailure>({ email, errors });
  }

  await createUser({ email, password });
  return redirect('/welcome', 303);
});
```

### Displaying Validation Errors

`useActionData<Success, Failure>()` types both branches of the result: after
`result.ok` narrows it, the failure branch holds the data `invalid()` sent, with
its `status`. Without a second parameter, the failure branch keeps its default
shape, `{ error?: string; errors?: Record<string, string[]> }`.

```tsx
// src/app/signup/page.tsx
import { CsrfInput, Form, useActionData } from '@putnami/web';
import type { SignupFailure } from './action';

export default function SignupPage() {
  const result = useActionData<unknown, SignupFailure>();
  const failed = result && !result.ok ? result : undefined;

  return (
    <Form method="post">
      <CsrfInput />
      <label>
        Email:
        <input name="email" type="email" defaultValue={failed?.email} required />
        {failed?.errors.email && <span role="alert">{failed.errors.email}</span>}
      </label>

      <label>
        Password:
        <input name="password" type="password" required />
        {failed?.errors.password && <span role="alert">{failed.errors.password}</span>}
      </label>

      <button type="submit">Sign Up</button>
    </Form>
  );
}
```

The same page works with JavaScript and without it (see
[With and Without JavaScript](#with-and-without-javascript)): with
JavaScript, `<Form>` receives the failure and the page updates in place;
without, the browser posts the form and the action route answers the page,
rendered with the failure, the typed email in its field and the `422` status.

### Client-Side Validation (Progressive Enhancement)

Add client-side validation for better UX, but keep server-side validation:

```tsx
'use client'; // If you need client-only code

import { Form, useActionData } from '@putnami/web';
import { useState } from 'react';
import type { SignupFailure } from './action';

export default function SignupPage() {
  const result = useActionData<unknown, SignupFailure>();
  const [errors, setErrors] = useState<SignupFailure['errors']>({});

  const handleSubmit = (e: React.FormEvent<HTMLFormElement>) => {
    const formData = new FormData(e.currentTarget);
    const email = formData.get('email') as string;
    const password = formData.get('password') as string;

    const newErrors: SignupFailure['errors'] = {};

    if (!isValidEmail(email)) {
      newErrors.email = 'Invalid email';
    }

    if (password.length < 8) {
      newErrors.password = 'Password too short';
    }

    if (Object.keys(newErrors).length > 0) {
      e.preventDefault();
      setErrors(newErrors);
      return;
    }

    setErrors({});
  };

  const displayErrors = result && !result.ok ? result.errors : errors;

  return (
    <Form method="post" onSubmit={handleSubmit}>
      {/* Form fields with error display */}
    </Form>
  );
}
```

## Form States

### Loading State

```tsx
import { Form, useNavigation } from '@putnami/web';

export default function ContactPage() {
  const navigation = useNavigation();
  const isSubmitting = navigation.state === 'submitting';

  return (
    <Form method="post">
      {/* Form fields */}
      <button type="submit" disabled={isSubmitting}>
        {isSubmitting ? 'Sending...' : 'Send'}
      </button>
    </Form>
  );
}
```

### Success State

```tsx
export default function ContactPage() {
  const result = useActionData<ActionResult>();
  const navigation = useNavigation();

  if (result?.ok && navigation.state === 'idle') {
    return (
      <div>
        <h2>Message Sent!</h2>
        <p>{result.message}</p>
      </div>
    );
  }

  return (
    <Form method="post">
      {/* Form fields */}
    </Form>
  );
}
```

## Advanced Patterns

### File Uploads

```tsx
// src/app/upload/page.tsx
import { Form } from '@putnami/web';

export default function UploadPage() {
  return (
    <Form method="post" encType="multipart/form-data">
      <input name="file" type="file" required />
      <button type="submit">Upload</button>
    </Form>
  );
}
```

```typescript
// src/app/upload/action.ts
import { action, invalid } from '@putnami/web';

export default action(async (ctx) => {
  const file = (await ctx.body<{ file?: File }>())?.file;

  if (!file) {
    return invalid({ error: 'No file provided' }, { status: 400 });
  }

  // Save file
  const path = await saveFile(file);

  return { path, ok: true, status: 200 };
});
```

The whole upload counts toward the server's `maxBodySizeBytes` (1 MiB by
default): raise it with `http({ maxBodySizeBytes })` for larger files. An API
route takes its own limit with `endpoint().maxBodySize(bytes)`.

### Multi-Step Forms

```tsx
// src/app/signup/page.tsx
import { Form, useSearchParams } from '@putnami/web';

export default function SignupPage() {
  const [searchParams] = useSearchParams();
  const step = searchParams.get('step') || '1';

  return (
    <div>
      <h2>Step {step} of 3</h2>

      {step === '1' && (
        <Form method="post" action="?step=2">
          <input name="email" type="email" required />
          <button type="submit">Next</button>
        </Form>
      )}

      {step === '2' && (
        <Form method="post" action="?step=3">
          <input name="password" type="password" required />
          <button type="submit">Next</button>
        </Form>
      )}

      {step === '3' && (
        <Form method="post">
          <input name="name" type="text" required />
          <button type="submit">Complete</button>
        </Form>
      )}
    </div>
  );
}
```

### Optimistic Updates

Use `useFetcher` for optimistic updates without navigation:

```tsx
import { useFetcher } from '@putnami/web';

export default function LikeButton({ postId }: { postId: string }) {
  const fetcher = useFetcher();
  const isLiking = fetcher.state === 'submitting';

  return (
    <fetcher.Form method="post" action={`/posts/${postId}/like`}>
      <button type="submit" disabled={isLiking}>
        {isLiking ? 'Liking...' : 'Like'}
      </button>
    </fetcher.Form>
  );
}
```

### Form with Redirect

```typescript
import { action } from '@putnami/web';
import { redirect } from '@putnami/application';

export default action(async (ctx) => {
  const post = await createPost(await ctx.body<{ title: string; content: string }>());

  // Redirect after successful creation
  return redirect(`/posts/${post.id}`);
});
```

`redirect()` throws: the action stops where it is called, with or without
`return`, and nothing after it runs. Prepare a redirect before a branch with
`HttpResponse.redirect()`, which returns it.

A `<Form>` follows the redirect in the app: the router renders the target page,
or loads it as a new document when it is on another origin or outside the app's
basename. When the target is the page the form is on, such as a comment form
under an article, the form resets to its default values once the page shows the
new data, as the reloaded page would without JavaScript; it keeps its fields when
the action answers data. A field React controls keeps its state: clear it yourself. A plain HTML form POST, without JavaScript, receives the redirect
itself. A redirect that a route middleware answers is followed the same way.

### Sign In: Set a Cookie and Redirect

`redirect()` throws a redirect with no other header. To set a cookie on the
way, return or throw the redirect with the cookie on it, as an `HttpResponse`
or as a web `Response`:

```typescript
// src/app/login/action.ts
import { action } from '@putnami/web';
import { HttpResponse, redirect } from '@putnami/application';

export default action(async (ctx) => {
  const session = await signIn(await ctx.body<{ email: string; password: string }>());
  if (!session) redirect('/login?failed=1', 303);
  const cookie = `session=${session.token}; Path=/; HttpOnly; Secure; SameSite=Lax`;

  return HttpResponse.redirect('/', 303).pushHeader('Set-Cookie', cookie);
  // or, alike: return new Response(null, { status: 303, headers: { Location: '/', 'Set-Cookie': cookie } });
});
```

A returned or thrown web `Response` answers as an `HttpResponse`: the router
follows a redirect with every header it carries, `Set-Cookie` included, and a
plain HTML form POST receives the redirect and its cookies. A JSON web
`Response` is action data, as `json()` is; any other web `Response` is sent as
is, its body untouched.

### Delete with Confirmation

```tsx
import { Form } from '@putnami/web';

export default function DeleteButton({ postId }: { postId: string }) {
  return (
    <Form method="post" action={`/posts/${postId}/delete`}>
      <button
        type="submit"
        onClick={(e) => {
          if (!confirm('Are you sure?')) {
            e.preventDefault();
          }
        }}
      >
        Delete
      </button>
    </Form>
  );
}
```

## Form Best Practices

### 1. Always Validate on Server

Client-side validation is for UX, server-side validation is for security:

```typescript nocheck
import { action, invalid } from '@putnami/web';

export default action(async (ctx) => {
  const form = await ctx.body();

  // Server-side validation (required)
  if (!isValid(form)) {
    return invalid({ errors: {...} });
  }

  // Process
});
```

### 2. Provide Clear Error Messages

```tsx
{result?.errors?.field && (
  <div className="error">
    {result.errors.field}
  </div>
)}
```

### 3. Show Loading States

```tsx
const navigation = useNavigation();
const isSubmitting = navigation.state === 'submitting';
```

### 4. Use Proper Form Methods

- `GET` for search/filter forms (data in URL)
- `POST` for mutations (data in body)

### 5. Handle Success States

```tsx
if (result?.ok) {
  return <SuccessMessage />;
}
```

### 6. Preserve Form Data on Error

Send the typed values back with `invalid()`, and read them on the failure
branch, typed with the second parameter of `useActionData`:

```tsx
const result = useActionData<unknown, SignupFailure>();
const failed = result && !result.ok ? result : undefined;

<input
  name="email"
  defaultValue={failed?.email ?? ''}
/>
```

### 7. Use Semantic HTML

```tsx
<Form method="post">
  <label htmlFor="email">Email:</label>
  <input id="email" name="email" type="email" required />

  <fieldset>
    <legend>Preferences</legend>
    <label>
      <input type="checkbox" name="newsletter" />
      Subscribe to newsletter
    </label>
  </fieldset>
</Form>
```

## Common Patterns

### Login Form

```tsx
// src/app/login/page.tsx
import { Form, useActionData, useNavigation } from '@putnami/web';
import type { LoginFailure } from './action';

export default function LoginPage() {
  const result = useActionData<unknown, LoginFailure>();
  const failed = result && !result.ok ? result : undefined;
  const navigation = useNavigation();
  const isSubmitting = navigation.state === 'submitting';

  return (
    <Form method="post">
      <div>
        <label>
          Email:
          <input name="email" type="email" defaultValue={failed?.email} required />
        </label>
        {failed && <span className="error">{failed.error}</span>}
      </div>

      <div>
        <label>
          Password:
          <input name="password" type="password" required />
        </label>
      </div>

      <button type="submit" disabled={isSubmitting}>
        {isSubmitting ? 'Logging in...' : 'Login'}
      </button>
    </Form>
  );
}
```

```typescript
// src/app/login/action.ts
import { action, invalid } from '@putnami/web';
import { redirect } from '@putnami/application';

export interface LoginFailure {
  email: string;
  error: string;
}

export default action(async (ctx) => {
  const form = await ctx.body<{ email?: string; password?: string }>();
  const email = String(form?.email ?? '');
  const password = String(form?.password ?? '');

  const user = await authenticateUser(email, password);

  if (!user) {
    return invalid<LoginFailure>({ email, error: 'Invalid credentials' }, { status: 401 });
  }

  // Store the user in the session
  setSession('userId', user.id);

  return redirect('/dashboard');
});
```

### Search Form

```tsx
// src/app/search/page.tsx
import { Form, useLoaderData, useSearchParams } from '@putnami/web';

export default function SearchPage() {
  const [searchParams] = useSearchParams();
  const query = searchParams.get('q') || '';
  const { results } = useLoaderData<{ results: Result[] }>();

  return (
    <div>
      <Form method="get">
        <input
          name="q"
          type="search"
          defaultValue={query}
          placeholder="Search..."
        />
        <button type="submit">Search</button>
      </Form>

      {results && (
        <ul>
          {results.map(result => (
            <li key={result.id}>{result.title}</li>
          ))}
        </ul>
      )}
    </div>
  );
}
```

## Next Steps

- Learn about [Data Loading](data-loading.md) for more on actions
- Explore [Client-side Features](client-side-features.md) for advanced form patterns
- Check [Troubleshooting](troubleshooting.md) for common form issues
