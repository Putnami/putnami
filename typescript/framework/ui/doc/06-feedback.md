# Feedback

Components for communicating status, progress, and notifications to users.

## Alert

Status messages with icon, title, description, optional next steps, and optional close button.

```typescript nocheck
import { Alert } from '@putnami/ui';

<Alert status="success" title="Saved">Your changes have been saved.</Alert>
<Alert status="error" variant="solid">Something went wrong.</Alert>
<Alert status="warning" variant="left-accent" onClose={() => dismiss()}>
  Your session expires in 5 minutes.
</Alert>
<Alert status="error" title="Deploy failed" actions={<a href="/runs/42">Open the run</a>}>
  The build step exited with code 1.
</Alert>
```

### Props

| Prop | Type | Default | Description |
|------|------|---------|-------------|
| `status` | `'info' \| 'success' \| 'warning' \| 'error'` | `'info'` | Alert type (determines color and default icon) |
| `variant` | `'subtle' \| 'solid' \| 'left-accent' \| 'top-accent'` | `'subtle'` | Visual style |
| `title` | `ReactNode` | — | Bold title text |
| `icon` | `ReactNode` | Auto from status | Custom icon (set to `null` to hide) |
| `actions` | `ReactNode` | — | Next steps under the message, such as links or buttons |
| `onClose` | `() => void` | — | Show close button and call on click |

Every variant takes its colors from the theme's custom properties: the subtle background is `--color-<status>-soft`, the border `--color-<status>-line`, the title `--color-<status>-text`, and the body text `--color-text`. The tints follow dark mode and any palette that redefines those properties on the root element, and the status and variant are `data-tone` and `data-variant` attributes on one static class. Every variant has a 1px border (`--color-<status>-line`; transparent on `solid`), so all variants share one box size.

**Component contract**: `Alert` forwards `ref` and any extra DOM props (`id`, `style`, `data-*`, event handlers, …) to its root `<div>`. The `title` prop is widened to `ReactNode`, overriding the native `title` attribute.

## Skeleton & SkeletonText

Placeholders shaped like the content that is loading, so the layout does not jump when it arrives.

```typescript nocheck
import { Skeleton, SkeletonText } from '@putnami/ui';

<section aria-busy="true" aria-label="Recent deployments">
  <Skeleton circle width={32} />
  <Skeleton width="40%" height="1.25rem" />
  <SkeletonText lines={3} />
</section>
```

| Prop | Type | Default | Description |
|------|------|---------|-------------|
| `width` | `string \| number` | `'100%'` | CSS length; a number is pixels |
| `height` | `string \| number` | `'1rem'` | CSS length; a number is pixels |
| `circle` | `boolean` | `false` | Round placeholder; its height defaults to its width |

`SkeletonText` takes `lines` (default `3`); the last line is shorter. Both forward `ref` and DOM props.

Placeholders are `aria-hidden`: announce the loading state once, on the region that loads, with `aria-busy`. The shimmer runs only under `prefers-reduced-motion: no-preference`. The size travels as the inline `--ui-skeleton-width` and `--ui-skeleton-height` properties, so every skeleton shares one static class.

## EmptyState

What a view shows while it has nothing to show: what will fill it and how to get there.

```typescript nocheck
import { ButtonLink, EmptyState } from '@putnami/ui';

<EmptyState
  title="No deployments yet"
  description="Push a commit to deploy it."
  actions={<ButtonLink to="/docs/deploy" variant="outline">Read the guide</ButtonLink>}
/>
```

| Prop | Type | Default | Description |
|------|------|---------|-------------|
| `title` | `ReactNode` | — | What will fill the view (required) |
| `description` | `ReactNode` | — | How to get there |
| `icon` | `ReactNode` | — | Decorative glyph above the title, hidden from assistive technology |
| `actions` | `ReactNode` | — | Next steps, such as links or buttons |
| `headingLevel` | `2 \| 3 \| 4 \| 5 \| 6` | `2` | Level of the title's heading, to fit the page outline |

`children` render between the description and the actions. Everything renders from server markup, so link actions work without a script. Wrap it in `Card variant="outline"` for a bordered panel.

## Toast

Temporary notification system with positioning and auto-dismiss.

### Setup

Wrap your app with `ToastProvider`:

```typescript nocheck
import { ToastProvider } from '@putnami/ui';

<ThemeProvider>
  <ToastProvider defaultPosition="top-right">
    <App />
  </ToastProvider>
</ThemeProvider>
```

### Usage

```typescript
import { useToast } from '@putnami/ui';

function SaveButton() {
  const { toast, closeAll } = useToast();

  const handleSave = () => {
    toast({
      title: 'Saved',
      description: 'Your changes have been saved.',
      status: 'success',
      duration: 5000,
    });
  };
}
```

### ToastProvider Props

| Prop | Type | Default | Description |
|------|------|---------|-------------|
| `defaultPosition` | `ToastPosition` | `'top-right'` | Default position for toasts |

### `useToast()` Return Value

| Method | Type | Description |
|--------|------|-------------|
| `toast` | `(options: ToastOptions) => string` | Show a toast, returns its ID |
| `closeToast` | `(id: string) => void` | Dismiss a specific toast |
| `closeAll` | `() => void` | Dismiss all toasts |

### ToastOptions

| Option | Type | Default | Description |
|--------|------|---------|-------------|
| `title` | `string` | — | Toast title |
| `description` | `string` | — | Toast description |
| `status` | `'info' \| 'success' \| 'warning' \| 'error'` | `'info'` | Toast type |
| `duration` | `number` | `5000` | Auto-dismiss in ms (0 = no auto-dismiss) |
| `isClosable` | `boolean` | `true` | Show close button |
| `position` | `ToastPosition` | Provider default | `'top'`, `'top-right'`, `'top-left'`, `'bottom'`, `'bottom-right'`, `'bottom-left'` |

## Progress

Horizontal progress bar with determinate and indeterminate modes.

```typescript nocheck
import { Progress } from '@putnami/ui';

<Progress value={65} />
<Progress value={80} colorScheme="success" size="lg" hasStripe isAnimated />
<Progress isIndeterminate colorScheme="info" />
```

### Props

| Prop | Type | Default | Description |
|------|------|---------|-------------|
| `value` | `number` | `0` | Current value |
| `max` | `number` | `100` | Maximum value |
| `size` | `'sm' \| 'md' \| 'lg'` | `'md'` | Bar height (4/8/12px) |
| `colorScheme` | `'primary' \| 'secondary' \| 'success' \| 'warning' \| 'error' \| 'info'` | `'primary'` | Bar color |
| `isIndeterminate` | `boolean` | `false` | Animated indeterminate state |
| `hasStripe` | `boolean` | `false` | Striped pattern |
| `isAnimated` | `boolean` | `false` | Animate stripes (only with `hasStripe`) |
| `aria-label` | `string` | — | Accessible label |

## Spinner

Animated loading indicator.

```typescript nocheck
import { Spinner } from '@putnami/ui';

<Spinner />
<Spinner size="lg" color="var(--color-primary)" />
```

### Props

| Prop | Type | Default | Description |
|------|------|---------|-------------|
| `size` | `'sm' \| 'md' \| 'lg'` | `'md'` | Spinner size (14/18/24px) |
| `color` | `string` | `currentColor` | Spinner color |
