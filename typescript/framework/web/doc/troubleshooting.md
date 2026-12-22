# Troubleshooting

Common issues and solutions when building React applications with `@putnami/web`.

## Hydration Mismatches

### Issue: "Hydration failed because the initial UI does not match"

**Cause:** Server and client render different HTML.

**Solutions:**

1. **Avoid browser-only APIs during render:**
   ```tsx
   // ❌ Bad
   export default function Page() {
     const width = window.innerWidth;
     return <div>{width}</div>;
   }

   // ✅ Good
   export default function Page() {
     const [width, setWidth] = useState(0);
     useEffect(() => {
       setWidth(window.innerWidth);
     }, []);
     return <div>{width || 0}</div>;
   }
   ```

2. **Use consistent random values:**
   ```tsx
   // ❌ Bad
   export default function Page() {
     return <div>{Math.random()}</div>;
   }

   // ✅ Good
   export default function Page() {
     const [value] = useState(() => Math.random());
     return <div>{value}</div>;
   }
   ```

3. **Handle dates consistently:**
   ```tsx
   // ❌ Bad
   export default function Page() {
     return <div>{new Date().toLocaleString()}</div>;
   }

   // ✅ Good
   export default function Page() {
     const [time, setTime] = useState('');
     useEffect(() => {
       setTime(new Date().toLocaleString());
     }, []);
     return <div>{time || 'Loading...'}</div>;
   }
   ```

## Routes Not Found

### Issue: Routes return 404

**Causes and Solutions:**

1. **Check file naming:**
   - Files must be named `page.tsx` (not `Page.tsx` or `index.tsx`)
   - Layouts must be `layout.tsx`
   - Loaders must be `loader.ts`

2. **Verify the scanned folder:**
   The generate step and the server look for the pages in `src/app`, or in
   the folder `scanPath` (or `scanRoots`) names under `putnami.react:` in a
   configuration file such as `conf/.env.yaml`. `react()` does not take it,
   and the same key in `putnami.json` or `package.json#putnami` has no effect
   and logs a warning.

3. **Check file location:**
   ```
   src/
   └── app/          ← Plugin scans here
       └── page.tsx
   ```

4. **Restart development server:**
   Routes are generated on startup. Restart after adding new routes.

## Loader Errors

### Issue: Loader returns undefined or errors

**Solutions:**

1. **Always return data:**
   ```typescript
   import { loader } from '@putnami/web';

   // ❌ Bad
   export default loader(async (ctx) => {
     await fetchData(); // No return
   });

   // ✅ Good
   export default loader(async (ctx) => {
     const data = await fetchData();
     return { data };
   });
   ```

2. **Handle errors properly:**
   ```typescript
   import { loader } from '@putnami/web';
   import { HttpException } from '@putnami/runtime';

   export default loader(async (ctx) => {
     try {
       const data = await fetchData();
       return { data };
     } catch (error) {
       throw new HttpException('Failed to load data', 500);
     }
   });
   ```

3. **Check return type:**
   Loaders must return serializable data (JSON-compatible).

## Action Not Working

### Issue: Form submission doesn't trigger action

**Solutions:**

1. **Check form method:**
   ```tsx
   // ✅ Correct
   <Form method="post">
     <button type="submit">Submit</button>
   </Form>
   ```

2. **Verify action file exists:**
   ```
   src/app/contact/
   ├── page.tsx
   └── action.ts  ← Must exist
   ```

3. **Check action export:**
   ```typescript
   import { action } from '@putnami/web';

   // ✅ Correct
   export default action(async (ctx) => {
     // ...
   });
   ```

4. **Verify route matches:**
   Action must be in the same route folder as the page.

## TypeScript Errors

### Issue: Type errors with route parameters

**Solution:**

`ctx.params` is a `Record<string, string>`, always defined. Read a parameter with the bracket form, or declare it with `.params()` to type it:

```typescript
// Route: /posts/[id]
import { loader } from '@putnami/web';

export default loader(async (ctx) => {
  const id = ctx.params['id'];
  // ...
});
```

If you get type errors, read the parameter with the bracket form (`ctx.params['id']`), or declare it with `.params({ id: Uuid })` so that `ctx.params.id` is typed.

### Issue: useLoaderData type errors

**Solution:**

Always provide a type parameter:

```typescript
// ✅ Good
interface PageData {
  user: User;
}

export default function Page() {
  const { user } = useLoaderData<PageData>();
  // ...
}
```

## Build Errors

### Issue: Client bundle fails to build

**Solutions:**

1. **Check for TypeScript errors:**
   ```bash
   putnami build .
   ```

2. **Verify imports:**
   Ensure all imports are correct and dependencies are installed.

3. **Check conditional exports:**
   Browser-only code should use conditional exports:
   ```typescript
   if (typeof window !== 'undefined') {
     // Browser-only code
   }
   ```

### Issue: "The client build failed: a page imports server-only code"

The client build prints the page and the chain of imports from it down to the Node.js builtin
(`src/app/tasks/page.tsx -> src/tasks/tasks.table.ts -> @putnami/database -> @putnami/runtime -> async_hooks`),
or, when a package has no browser build of a name a module imports, down to that import
(`src/app/tasks/page.tsx -> src/tasks/tasks.table.ts -> @putnami/database (imports "Config", ...)`). A page is bundled for the
browser, so what it imports must not reach the database or any other server code.

**Solutions:**

1. Use `import type` for types: type-only imports are erased from the bundle.
2. Move the pure helpers the page imports to a module that imports no server code, such as
   `src/lib/`, and import them from there in the page and in the server module.
3. Read data in the page's `loader.ts` and return it: the page gets it with `useLoaderData()`.

A bare import named after a Node.js builtin, such as `import { toUnicode } from 'punycode'`,
resolves to the installed npm package of that name when the project installs one, and to Bun's
browser polyfill of the builtin otherwise; `node:punycode` always names the builtin.

### Issue: Routes not generated

**Solutions:**

1. **Verify the pages folder:**
   ```yaml
   # conf/.env.yaml
   putnami:
     react:
       scanPath: src/app # the default; the generate step and the server both read it
   ```

2. **Check file structure:**
   Ensure files follow naming conventions.

## Performance Issues

### Issue: Slow page loads

**Solutions:**

1. **Optimize loaders:**
   ```typescript
   import { loader } from '@putnami/web';

   // Use parallel loading
   export default loader(async (ctx) => {
     const [user, posts, stats] = await Promise.all([
       getUser(),
       getPosts(),
       getStats(),
     ]);
     return { user, posts, stats };
   });
   ```

2. **Prefetch the route's code:** a prefetch downloads the route's modules
   ahead of the click, but requests no data, so a slow loader still runs on
   the click; cache its result with `loader().cache({ ttl })` instead.
   ```tsx
   <Link to="/dashboard" prefetch="intent">Dashboard</Link>
   ```

### Issue: SSR timeout

**Solutions:**

1. **Increase timeout:**
   ```typescript
   react({
     ssrTimeout: 5000, // 5 seconds
   })
   ```

2. **Optimize slow operations:**
   - Move heavy work to background jobs
   - Cache expensive computations
   - Use streaming for large data

## Development Issues

### Issue: Changes not reflected

**Solutions:**

1. **Restart development server:**
   Routes are generated on startup.

2. **Clear generated files:**
   ```bash
   rm -rf .gen
   ```

3. **Check file watcher:**
   Ensure file changes are detected.

### Issue: Hot reload not working

**Solutions:**

1. **Check file structure:**
   Ensure files are in the correct location.

2. **Verify imports:**
   Circular imports can break hot reload.

3. **Restart server:**
   Sometimes a full restart is needed.

## Deployment Issues

### Issue: Production build fails

**Solutions:**

1. **Reproduce the production build:**
   ```bash
   putnami build . --compile
   ```

2. **Check configuration:**
   ```typescript
   react({
     isDevelopment: false,
   })
   ```

3. **Verify all dependencies:**
   Ensure production dependencies are installed.

### Issue: Build fails with "is not an export of react"

A client bundle imports by name something React does not export, often a name
React 19 removed, such as `findDOMNode`, from a dependency built for an older
React. With React in its own file, the default, the build names the import and
fails rather than binding `undefined`. Update the dependency, import the
module as a namespace (`import * as ReactDOM from 'react-dom'`), or set
`options["@putnami/web:generate"].react.vendorChunk` to `false`. See
[`vendorChunk`](./configuration.md#vendorchunk).

### Issue: Routes return 404 in production

**Solutions:**

1. **Check build output:**
   Ensure routes are generated in `.gen/`.

2. **Verify public folder:**
   Client bundles should be in `.gen/public/`. Each `generate` run replaces
   the bundle folders `react/`, `react-islands/` and `react-vendor/` under the
   public folder.
   The planner never runs two `generate` steps of one project at the same
   time, such as those of `putnami build` and `putnami test`, so one run
   never deletes the bundles another run is writing.

3. **Check server configuration:**
   Ensure server serves static files correctly.

## Common Patterns

### Debugging Loaders

```typescript
import { loader } from '@putnami/web';

export default loader(async (ctx) => {
  console.log('Loader called:', ctx.req.url);
  console.log('Params:', ctx.params);

  try {
    const data = await fetchData();
    console.log('Data loaded:', data);
    return { data };
  } catch (error) {
    console.error('Loader error:', error);
    throw error;
  }
});
```

### Debugging Actions

```typescript
import { action } from '@putnami/web';

export default action(async (ctx) => {
  const form = await ctx.body();
  console.log('Form data:', form);

  try {
    const result = await processForm(form);
    console.log('Action result:', result);
    return { result, ok: true, status: 200 };
  } catch (error) {
    console.error('Action error:', error);
    throw error;
  }
});
```

### Checking Route Generation

The build writes every route it generates, pages and actions included, to the
project's committed route inventory. Read it after a build:

```bash
putnami build --projects <project>
cat <project>/schema/http-routes.json
```

## Getting Help

If you're still experiencing issues:

1. **Check the documentation:**
   - [Getting Started](getting-started.md)
   - [File-based Routing](file-based-routing.md)
   - [Data Loading](data-loading.md)

2. **Review examples:**
   - Check `samples/react/` for working examples

3. **Debug step by step:**
   - Start with a minimal example
   - Add complexity gradually
   - Check console/terminal for errors

4. **Common mistakes:**
   - Forgetting to return data from loaders
   - Using browser APIs during SSR
   - Incorrect file naming
   - Missing exports

## Next Steps

- Review [Getting Started](getting-started.md) for setup
- Check [Configuration](configuration.md) for settings
- Explore [Advanced Patterns](advanced-patterns.md) for solutions
