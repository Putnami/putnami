# Getting Started

To start from a running app created with `bun create @putnami`, follow
[TypeScript getting started](/docs/frameworks/typescript/getting-started). This
guide builds the same pieces by hand, to explain each one.

This guide will help you set up your first React application with `@putnami/web` and understand the core concepts.

## Prerequisites

- [Bun](https://bun.sh/) v1.4.0 or higher
- Basic knowledge of React and TypeScript
- Familiarity with React Router concepts (helpful but not required)

## Installation

```bash
putnami deps add @putnami/web @putnami/application
```

## Project Setup

### 1. Create Your Application Entry Point

Create `src/main.ts`:

```typescript
import { application } from '@putnami/application';
import { react } from '@putnami/web';

export const app = () => application().use(react());
```

### 2. Create Your First Page

Create `src/app/page.tsx`:

```tsx
export default function HomePage() {
  return (
    <div>
      <h1>Welcome to @putnami/web</h1>
      <p>Your first SSR React app!</p>
    </div>
  );
}
```

### 3. Create a Root Layout

Create `src/app/layout.tsx`:

```tsx
import { Lang, layout, Outlet, Title } from '@putnami/web';

export default layout().render(function RootLayout() {
  return (
    <>
      <Lang>en</Lang>
      <Title>My App</Title>
      <Outlet />
    </>
  );
});
```

### 4. Run Your Application

```bash
putnami serve .
```

`src/main.ts` only exports the application factory: `putnami serve` generates
the routes, then starts the `./serve` export of `package.json`
(`src/serve.ts`), which boots that factory.

Open the browser URL `putnami serve` prints for the project, such as
`http://my-app.localhost:3000/`, to see your app! The same line names its
address on `127.0.0.1`, such as `http://127.0.0.1:25796`: give that one to a
test runner, since Node does not resolve names under `.localhost`.
`http://localhost:3000/` is an index of the members, not your app; `putnami
serve . --port 3000` answers the app on `http://localhost:3000`.

## Understanding the File Structure

The React plugin automatically scans your `src/app/` directory (configurable) and generates routes based on file conventions:

```
src/
├── main.ts              # Application entry point
└── app/
    ├── layout.tsx       # Root layout (wraps all pages)
    ├── page.tsx         # Home page (/)
    ├── loader.ts        # Optional: data loader for home page
    └── about/
        ├── page.tsx     # About page (/about)
        └── loader.ts    # Optional: data loader for about page
```

## Adding Data Loading

Loaders fetch data on the server before rendering. Create `src/app/loader.ts`:

```typescript
import { loader } from '@putnami/web';

export default loader(async (ctx) => {
  // Fetch data from API, database, etc.
  const data = await fetch('https://api.example.com/data').then(r => r.json());

  return {
    message: 'Hello from the server!',
    data,
  };
});
```

Use the data in your page:

```tsx
import { useLoaderData } from '@putnami/web';

interface PageData {
  message: string;
  data: any;
}

export default function HomePage() {
  const { message, data } = useLoaderData<PageData>();

  return (
    <div>
      <h1>{message}</h1>
      <pre>{JSON.stringify(data, null, 2)}</pre>
    </div>
  );
}
```

## Adding Forms and Actions

Create a form page with an action:

```tsx
// src/app/contact/page.tsx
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
      <h1>Contact Us</h1>
      {result?.ok && <p style={{ color: 'green' }}>{result.message}</p>}
      <Form method="post">
        <input name="email" type="email" placeholder="Your email" required />
        <textarea name="message" placeholder="Your message" required />
        <button type="submit">Send</button>
      </Form>
    </div>
  );
}
```

Create the action handler:

```typescript
// src/app/contact/action.ts
import { action } from '@putnami/web';
import { json } from '@putnami/application';

export default action(async (ctx) => {
  const { email, message } = (await ctx.body<{ email?: string; message?: string }>()) ?? {};

  // Validate and process the form
  if (!email || !message) {
    return json(
      { message: 'Email and message are required' },
      { status: 400 }
    );
  }

  // Send email, save to database, etc.
  await sendContactEmail(email, message);

  return {
    message: 'Thank you for your message!',
    ok: true,
    status: 200,
  };
});
```

## Development vs Production

### Development Mode

In development, `putnami serve`:
- Generates the routes from `src/app/` before it starts the server
- Generates them again and restarts the server after each change, so a new route file answers without a manual restart
- Provides detailed error messages

### Production Mode

For production, you should:

1. **Build your application** into a standalone executable, or package it as
   a Docker image that runs the same `./serve` export:
   ```bash
   putnami build . --compile
   putnami package . --docker --docker-tag my-app:local --docker-load
   ```

2. **Run it:** the image runs with `NODE_ENV=production` and listens on the
   `PORT` it sets, `3000` unless the project configures another port:
   ```bash
   docker run -p 3000:3000 my-app:local
   ```

3. **Configure production settings:**
   ```typescript
   // src/main.ts
   import { react } from '@putnami/web';

   export const app = () => application().use(
     react({
       isDevelopment: false,
     })
   );
   ```

## Project Structure Recommendations

Here's a recommended structure for a production app:

```
src/
├── main.ts                 # Application entry
├── app/                    # Routes (scanned by plugin)
│   ├── layout.tsx
│   ├── page.tsx
│   ├── loader.ts
│   ├── error.tsx           # Error boundary
│   ├── not-found.tsx       # 404 page
│   ├── dashboard/
│   │   ├── layout.tsx
│   │   ├── page.tsx
│   │   └── settings/
│   │       ├── page.tsx
│   │       ├── loader.ts
│   │       └── action.ts
│   └── api/                # API routes (if using @putnami/application API plugin)
│       └── users/
│           └── get.ts
├── components/             # Reusable components
│   ├── Button.tsx
│   └── Card.tsx
├── lib/                    # Utilities and helpers
│   ├── db.ts
│   └── api.ts
└── types/                  # TypeScript types
    └── index.ts
```

## Next Steps

- Learn about [File-based Routing](file-based-routing.md) for advanced routing patterns
- Explore [Data Loading](data-loading.md) for complex data fetching scenarios
- Read about [Forms & Actions](forms-and-actions.md) for form handling best practices
- Check out [Configuration](configuration.md) for customization options
- Moving a Next.js app? Follow [Coming from Next.js](https://putnami.dev/docs/how-to/coming-from-nextjs), which maps each Next.js concept to its Putnami counterpart

## Common Questions

**Q: Do I need to configure routing manually?**
A: No! The plugin automatically generates routes from your file structure. You can also use manual configuration if needed.

**Q: How do I add middleware?**
A: Use `@putnami/application` middleware system. See the application package documentation.

**Q: Can I use client-side only components?**
A: Yes! Components work on both server and client. Use conditional exports if you need browser-only code.

**Q: How do I handle authentication?**
A: Use loaders to check authentication and redirect if needed. See [Advanced Patterns](advanced-patterns.md#authentication--route-guards).
