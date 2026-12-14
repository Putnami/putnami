# Form Components

Components for user input and interaction.

## Button

Multi-variant button with loading state, icons, and forwarded ref.

```typescript nocheck
import { Button } from '@putnami/ui';

<Button>Default</Button>
<Button colorScheme="primary" variant="solid">Primary</Button>
<Button variant="outline" colorScheme="error">Delete</Button>
<Button variant="ghost">Ghost</Button>
<Button variant="link" colorScheme="info">Learn more</Button>
<Button loading>Saving...</Button>
<Button leftIcon={<SearchIcon />} size="sm">Search</Button>
<Button fullWidth>Full Width</Button>
```

### Props

| Prop | Type | Default | Description |
|------|------|---------|-------------|
| `variant` | `'solid' \| 'outline' \| 'ghost' \| 'link'` | `'solid'` | Visual style |
| `size` | `'sm' \| 'md' \| 'lg'` | `'md'` | Button size (32/40/48px height) |
| `colorScheme` | `'primary' \| 'secondary' \| 'error' \| 'success' \| 'warning' \| 'info'` | `'primary'` | Color scheme |
| `disabled` | `boolean` | `false` | Disabled state |
| `loading` | `boolean` | `false` | Loading state (shows spinner, disables interaction) |
| `fullWidth` | `boolean` | `false` | Stretch to container width |
| `leftIcon` | `ReactNode` | — | Icon before text |
| `rightIcon` | `ReactNode` | — | Icon after text |
| `type` | `'button' \| 'submit' \| 'reset'` | `'button'` | HTML button type |
| `onClick` | `MouseEventHandler` | — | Click handler |

Also inherits `BoxProps`. Supports `ref` forwarding.

### Variant Behavior

- **solid**: Filled background, contrast text, darkens on hover
- **outline**: Transparent background, colored border, light fill on hover
- **ghost**: No border, transparent background, light fill on hover
- **link**: No padding/height, underlined at rest (its tint alone would not set it apart from the surrounding text), a thicker underline on hover

Colors come from the theme's custom properties: `solid` fills with the scheme's color and its `--color-on-<scheme>` text, `outline` and `ghost` use `--color-<scheme>-text` and fill with `--color-<scheme>-soft` on hover. Size, variant and scheme are `data-size`, `data-variant` and `data-tone` attributes on one static class.

## ButtonLink

A link with the look of a button, for an action that navigates. It renders an anchor through the framework router (`Link` of `@putnami/web`), so it works from server markup without a script.

```typescript nocheck
import { ButtonLink } from '@putnami/ui';

<ButtonLink to="/deployments/new">New deployment</ButtonLink>
<ButtonLink to="/docs" variant="outline" rightIcon={<ArrowIcon />}>Read the docs</ButtonLink>
```

It takes the router link's props (`to`, `prefetch`, …) and `variant`, `size`, `colorScheme`, `fullWidth`, `leftIcon` and `rightIcon` as `Button` does, and forwards its `ref` to the anchor. A navigation has no loading or disabled state: render a `Button` for an action that can be one.

## Input

Text input with variants, validation state, and element slots.

```typescript nocheck
import { Input } from '@putnami/ui';

<Input placeholder="Enter email" />
<Input variant="filled" size="lg" />
<Input isInvalid placeholder="Invalid field" />
<Input leftElement={<SearchIcon />} rightElement={<ClearIcon />} />
<Input variant="flushed" placeholder="Underline only" />
```

### Props

| Prop | Type | Default | Description |
|------|------|---------|-------------|
| `variant` | `'outline' \| 'filled' \| 'flushed'` | `'outline'` | Visual style |
| `size` | `'sm' \| 'md' \| 'lg'` | `'md'` | Input size (32/40/48px height) |
| `isInvalid` | `boolean` | `false` | Error state (red border) |
| `isDisabled` | `boolean` | `false` | Disabled state |
| `isReadOnly` | `boolean` | `false` | Read-only state |
| `fullWidth` | `boolean` | `false` | Stretch to container width |
| `leftElement` | `ReactNode` | — | Element inside the left of the input |
| `rightElement` | `ReactNode` | — | Element inside the right of the input |

Also accepts all native `<input>` HTML attributes. Supports `ref` forwarding.

### Variant Behavior

- **outline**: Border, transparent background, focus ring
- **filled**: Filled background, transparent border, switches to outline on focus
- **flushed**: Bottom border only, no border radius

## CopyButton

Button that copies text to the clipboard with visual feedback.

```typescript nocheck
import { CopyButton } from '@putnami/ui';

<CopyButton text="Text to copy" />
```

### Props

| Prop | Type | Default | Description |
|------|------|---------|-------------|
| `text` | `string` | — | Text to copy to clipboard |
| `className` | `string` | — | Additional CSS class |

Shows a check icon for 2 seconds after successful copy.
