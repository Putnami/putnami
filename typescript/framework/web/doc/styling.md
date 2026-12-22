# Styling

A page, a layout or a component styles itself by importing CSS: a plain
stylesheet, a CSS Module, or Tailwind. The build compiles every stylesheet
into a hashed static file; the server links the ones a page needs in its
`<head>`, and a request does no styling work.

## A stylesheet

```tsx
// src/app/layout.tsx
import { layout, Outlet } from '@putnami/web';
import './styles.css';

export default layout().render(function RootLayout() {
  return <Outlet />;
});
```

Its rules apply to the whole document once the stylesheet is linked. Import
global rules (resets, fonts, theme variables) from the root layout.

A `url()` that starts with `/`, such as `url(/fonts/inter.woff2)`, names a
file the static folder serves at that path (`public/fonts/inter.woff2`): the
build leaves it as written. A relative `url()`, such as `url(./dot.png)`,
names a file beside the stylesheet, which the build bundles.

## A CSS Module

A file named `*.module.css` scopes its class names to the module:

```css
/* src/app/pricing/pricing.module.css */
.card {
  border: 1px solid #ddd;
  padding: 1rem;
}
```

```tsx
// src/app/pricing/page.tsx
import { page } from '@putnami/web';
import styles from './pricing.module.css';

export default page().render(function PricingPage() {
  return <section className={styles.card}>Pro</section>;
});
```

`styles.card` is a scoped name such as `card_Xk3Pq2`, the same on the server
and in the browser, so hydration matches. `composes` works as in any CSS
Module. `@putnami/web` declares the types of `*.module.css` and `*.css`
imports.

## Tailwind

Tailwind v4 compiles at build time through its Bun plugin. Add both
packages to the project:

```bash
putnami deps add tailwindcss bun-plugin-tailwind --dev --projects <project>
```

`bun-plugin-tailwind` depends on the `bun` npm package, whose install script
downloads a Bun binary the build does not use: the toolchain's Bun runs it.
In a pnpm workspace, the add records `bun: false` under `allowBuilds` in
`pnpm-workspace.yaml`, so pnpm skips that script instead of stopping on it.
pnpm reads `allowBuilds` from 10.26; an earlier pnpm needs `bun` listed in
`ignoredBuiltDependencies` instead.

Import Tailwind from a stylesheet the root layout imports:

```css
/* src/app/styles.css */
@import "tailwindcss";
```

```tsx
<h1 className="text-3xl font-bold">Pricing</h1>
```

The client build loads `bun-plugin-tailwind` whenever the project installs it,
under `putnami build`, `putnami serve` and the Bun-only scripts alike, and
Tailwind scans the project's own sources, under its directory, for the
classes they use, and the modules the client bundle includes, framework
packages among them: a word of their code that names a utility (`sticky`)
compiles that utility. Nothing else is configured. To scan fewer files, name
the sources Tailwind reads:

```css
@import "tailwindcss" source("../");
@source "../components";
```

`source("<dir>")` replaces the automatic scan with that directory, relative to
the stylesheet; `source(none)` turns it off; `@source "<path>"` adds a path.

## What the build does

- The client build bundles each imported stylesheet with the JavaScript that
  imports it. A route whose layout or page imports CSS, directly or through a
  component, gets a stylesheet of its own; a stylesheet a component shares
  appears in the stylesheet of each route that uses it.
- Stylesheets are written under `.gen/<public>/react/` with a content hash in
  their name, gzipped, and served with
  `Cache-Control: public, max-age=31536000, immutable`. A request whose
  `Accept-Encoding` accepts gzip gets the gzip bytes; a request with no header,
  `identity` or `gzip;q=0` gets them decompressed. Both answers carry
  `Vary: Accept-Encoding`. Client scripts are served the same way.
- A full page load links, in `<head>`, the stylesheets of the routes the URL
  matches, root layout first: the page never shows unstyled. CSS an error or
  a not-found page imports gets a stylesheet of its own, which every page
  links first, since those pages can render on any URL.
- Each page also carries, in its hydration script, the stylesheet URLs of
  every route that has one, so client navigation knows what to load. It grows
  with the number of routes that import CSS.
- On client navigation, a route loads its stylesheets before it renders, and
  a stylesheet already linked is never linked again. A route's stylesheet
  stays linked after the user leaves the route: scope route-specific rules
  with a CSS Module.
- An application that imports no CSS ships no stylesheet code: the loader
  and the stylesheet map are generated only when the bundle has a
  stylesheet.
- `bun dev` (`putnami-dev`) and `putnami serve` rebuild the stylesheets when
  a `.css` file changes; `bun run build` (`putnami-build`) and `putnami build`
  compile them into the production build alike.

## Other ways to style

- Inline `<Style>` and `<HeaderLink>` (see [Document Management](document-management.md))
  add a style element or a stylesheet link to the head.
- `@putnami/ui` styles its components with static CSS Modules, so it
  combines with your imported stylesheets: the CSS Module support above
  delivers its stylesheet too (see its styling guide).
