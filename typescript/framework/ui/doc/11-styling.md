# Styling

`@putnami/ui` styles every component with static CSS Modules and the theme's CSS custom properties. No styling code runs at render time: a component renders an element with a class, data attributes and, for per-instance values, an inline style. This page describes the model, how an application styles its own components the same way, how the stylesheet reaches the page, and how to migrate from the Emotion helpers that releases before 0.7 exported.

## The model

- **CSS Modules.** Each component has a `<component>.module.css` file beside it. Its classes carry the `pui-` prefix (`pui-button`, `pui-badge`, `pui-box`), so they never collide with the classes of an application.
- **Theme custom properties.** A rule reads colors, spacing, radii, type and motion from the properties of the [global stylesheet](./02-theming.md#css-custom-properties): `var(--color-surface)`, `var(--space-md)`, `var(--radius-lg)`. No rule holds a color literal, so a component follows the color mode and the palette without rendering again.
- **Data-attribute variants.** A variant is an attribute, not a class: `data-variant`, `data-size` and `data-tone` hold a value, and a flag such as `data-disabled` is present or absent. A rule selects it, as in `.pui-badge[data-variant='solid']`. An application selects the same attributes to adjust a component.
- **Per-instance values.** A value that differs per instance, such as a `Box` padding or the width of a `Progress`, is an inline style declaration or an inline custom property that a static rule reads. A responsive array prop on a layout component sets one custom property and one flag attribute per entry, and `box.module.css` holds the media queries that apply them.
- **Motion.** Animations live in the module as `@keyframes`. The skeleton pulse runs only under `@media (prefers-reduced-motion: no-preference)`, and the progress stripes stop under `reduce`. The other animations, those of the drawer, dropdown, modal, popover, spinner, theme toggle, toast and tooltip, run in every mode: under `prefers-reduced-motion: reduce`, the global stylesheet collapses every animation and transition, of every component and page, to a near-zero duration and one iteration.
- **Your `className` and `style`.** Every component merges the `className` you pass after its own classes and spreads your `style`, so a rule of yours with the same specificity wins by order, and an inline style always wins.

The theme itself is one `<style data-putnami-theme>` in the document head, which `ThemeProvider` delivers: the server render writes it, and the browser keeps it current. It follows the stylesheet links of the page. Every rule of it is in the cascade layer `putnami-base`, and an unlayered rule outranks every layered one whatever its specificity, so a rule of a component or of a page always wins over the reset, the typography and the utility classes, wherever the stylesheet lands. An important declaration goes the other way: the one of a layer outranks every unlayered one, which keeps the reduced-motion rule in force over every animation. When your own stylesheets use cascade layers, declare the order first, so `putnami-base` comes under them: `@layer putnami-base, base, components;`.

When `ThemeProvider`s are nested, or a `GlobalStyles` is rendered inside one, the document gets the stylesheet of the innermost one, on the server and in the browser alike; between two at the same depth, of the one rendered last, in the order the server rendered them. The server's `<style data-putnami-theme>` names the depth of its owner and the owners it rendered, in order, so hydration keeps it: a layout's provider that hydrates before the page's Suspense boundary does not replace the page's stylesheet, and a tie across a boundary resolves as on the server. An owner the server did not render comes after the ones it did.

## Styling your own components

Write a CSS Module beside the component and read the theme through custom properties:

```css
/* sidebar.module.css */
.sidebar {
  position: sticky;
  top: 0;
  height: 100vh;
  padding: var(--space-lg);
  background: var(--color-surface);
  border-right: 1px solid var(--color-border);
}

.sidebar[data-collapsed] {
  width: 3rem;
  padding: var(--space-sm);
}

@media (min-width: 768px) {
  .sidebar {
    padding: var(--space-xl);
  }
}
```

```tsx nocheck
import { Box } from '@putnami/ui';
import styles from './sidebar.module.css';

export function Sidebar({ collapsed, className, children }) {
  return (
    <Box as='aside' className={[styles.sidebar, className].filter(Boolean).join(' ')} data-collapsed={collapsed ? '' : undefined}>
      {children}
    </Box>
  );
}
```

Read mode-dependent colors from the `--color-*` properties, never from `theme.colors.*`: a `var(--color-*)` reference is resolved by the browser, so it flips when `data-color-mode` changes, while a literal read from the theme in JavaScript does not follow the mode. Mode-independent values (`theme.space`, `theme.radii`, `theme.typography`, `theme.breakpoints`) are safe to read with `useTheme()`.

A per-instance value goes in `style`, or in a custom property that the rule reads:

```tsx nocheck
<div className={styles.bar} style={{ '--bar-width': `${percent}%` }} />
```

```css
.bar {
  width: var(--bar-width);
}
```

Animations belong in the module, gated for users who ask for less motion:

```css
@media (prefers-reduced-motion: no-preference) {
  .dot {
    animation: pulse 2s ease-in-out infinite;
  }
}

@keyframes pulse {
  0%,
  100% {
    opacity: 1;
  }
  50% {
    opacity: 0.5;
  }
}
```

### Palettes

Every component takes its colors from the custom properties, so an application restyles all of them by redefining the properties on the root element, where the tints are derived:

```css
html[data-palette='slate'] {
  --color-primary: #475569;
  --color-on-primary: #ffffff;
}

html[data-palette='slate'][data-color-mode='dark'] {
  --color-bg: #0b1220;
  --color-surface: #111a2c;
  --color-text: #e2e8f0;
}
```

Set the attribute on `<html>`. A palette may also set a tint such as `--color-error-soft` directly. See [Theming](./02-theming.md#css-custom-properties) for the list of properties and for a surface that rebinds `--color-bg` on a subtree.

### Global rules

`globalStylesheet(lightTheme, darkTheme)` returns the text of the theme's global stylesheet, and `GlobalStyles`, rendered inside a `ThemeProvider`, delivers the stylesheet of other palettes in place of the provider's. For rules of your own, import a plain `.css` file: `@putnami/web` links it on the pages that need it (see its styling guide).

## How the stylesheet reaches the page

The stylesheet of `@putnami/ui` is the CSS of its modules. It is delivered by the build, not by the components at render time:

- **Published package (npm).** The package's library build compiles each CSS Module into the JavaScript, which holds the class names, and writes the CSS file beside each entry; the entry imports it (`import "./index.css";`). A bundler that builds your application loads that import, and Bun does too. Importing `@putnami/ui` is enough: there is no stylesheet to link by hand.
- **Workspace.** An application that imports the sources of `@putnami/ui` from the workspace gets the CSS through the CSS Module support of `@putnami/web`: its client build bundles the modules, links the stylesheets on the pages that render them, and the server render uses the same class names as the client.

**Limitation on Node.** A published `@putnami/ui` imports its stylesheet, so it loads in Bun and in bundlers (Vite, esbuild, webpack, Bun's bundler), but not unbundled on bare Node, which does not load a `.css` file. Run an application that renders it with Bun, or bundle it first.

## Migrating from Emotion

Release 0.7 removes Emotion from `@putnami/ui`. This is a breaking change. The package no longer depends on `@emotion/react`, `@emotion/styled` or `@emotion/cache`, and no component is an Emotion component.

### Removed exports

| Removed | Replace with |
|---------|--------------|
| `styled` (`styled.div`, `styled(Box)`, `styled(Card)`) | A CSS Module beside the component, applied with `className` (see [Styling your own components](#styling-your-own-components)). |
| `css` (the `css` tagged template and the `css` helper) | The rules of a CSS Module. For a media query written in JavaScript, `up()`, `down()`, `between()` and `responsiveCss()` still return plain strings. |
| `keyframes` | `@keyframes` in the CSS Module, gated by `prefers-reduced-motion`. |
| `Global` | `globalStylesheet(lightTheme, darkTheme)` and `GlobalStyles` for the theme's stylesheet; a plain `.css` file imported by the application for your own global rules. |
| The Emotion `Theme` augmentation (`declare module '@emotion/react'`) | `useTheme<Theme>()`, typed with `Theme` from `@putnami/ui`. |

Remove the `@emotion/*` packages from your own project when nothing else uses them, and drop the `@emotion` babel or `jsxImportSource` settings that served `@putnami/ui` components.

### Component behavior

- **`Box` has no `css` prop.** Move the rules to a CSS Module and pass `className`, or pass a `style` for a per-instance value. The style props (`p`, `m`, `bg`, `color`, ...) still work: a value is an inline declaration, and a responsive array sets custom properties that `box.module.css` applies at the default breakpoints (`sm` 640, `md` 768, `lg` 1024, `xl` 1280, `xxl` 1536; the first entry is the base). A theme with custom breakpoints still exposes them in `theme.breakpoints` and to `up()`, `down()` and `between()`, but responsive arrays follow the default ones.
- **Box style props win over a component's own look.** Under 0.6, the rules of a component built with `styled(Box)` came after the rules of its Box props, so the component's own padding, background, margin or width won: `<CardBody p={2}>`, `<Card bg='surface'>` and `<Container px={4} mx={2} width='100%'>` kept the look of `CardBody`, `Card` and `Container`. A style prop is now an inline declaration, or for a responsive array a rule of higher specificity than the component's class, so it overrides the component's own value. Remove a style prop that you relied on being ignored.
- **A number given to a length is in pixels.** `width`, `height`, `maxWidth`, `minWidth`, `top`, `right`, `bottom`, `left`, `fontSize` and `borderRadius` write `width: 240px` for `240`. Under 0.6 they wrote a declaration without a unit, which the browser ignored, so `<Box maxWidth={480}>` had no maximum width. On an element its `width` and `height` attributes size, such as an `img` or an `svg`, a single `width` or `height` is also written as the attribute, as before.
- **Components are not Emotion styled components.** `Component.withComponent(...)`, `styled(Component)`, the `shouldForwardProp` option and the `.className` selector of a styled component (`${Card} { ... }`) no longer exist. Style a component with a `className` (the `as` prop of `Box`, `Link` and `MarkdownContent` picks the element), or select its attributes: `.card [data-variant='solid']`.
- **No `theme` prop on layout components.** Layout components no longer receive Emotion's `theme` prop, and transient `$` props are still kept off the DOM. Read the theme with `useTheme()`, or `withTheme()` to inject it as a prop.
- **`useTheme()` reads only `ThemeProvider`.** Outside a `ThemeProvider`, it returns an empty theme: it no longer reads the theme of an Emotion `ThemeProvider`. Wrap the tree in `ThemeProvider` from `@putnami/ui`.
- **No Emotion cache, no `data-emotion` styles.** `ThemeProvider` no longer creates a cache, and the server render emits no `<style data-emotion>`. A test or a CSP that matched them matches `<style data-putnami-theme>` and the linked stylesheets instead. `style-src 'unsafe-inline'` is still needed for the theme's `<style>` and the inline styles of components.
- **Class names.** Components render `pui-` classes. A selector that targeted an Emotion class (`css-1abc2de-Button`) must target a `pui-` class, a data attribute, or your own `className`.

### Before and after

```tsx nocheck
// Before: 0.6
import { styled, Box } from '@putnami/ui';

const Sidebar = styled(Box)`
  position: sticky;
  top: 0;
  border-right: 1px solid var(--color-border);
`;
```

```tsx nocheck
// After: 0.7
import { Box } from '@putnami/ui';
import styles from './sidebar.module.css';

const Sidebar = ({ className, ...props }) => <Box className={[styles.sidebar, className].filter(Boolean).join(' ')} {...props} />;
```

```css
/* sidebar.module.css */
.sidebar {
  position: sticky;
  top: 0;
  border-right: 1px solid var(--color-border);
}
```
