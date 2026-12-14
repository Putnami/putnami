import type { ComponentPropsWithoutRef, CSSProperties, ReactNode } from 'react';
import { forwardRef } from 'react';
import { cx } from '../class-names';
import styles from './avatar.module.css';

type AvatarSize = 'xs' | 'sm' | 'md' | 'lg' | 'xl' | '2xl';

/** Props for the Avatar component, a circular user representation showing an image, initials, or fallback icon. */
export interface AvatarProps extends ComponentPropsWithoutRef<'div'> {
  src?: string;
  name?: string;
  size?: AvatarSize;
  icon?: ReactNode;
}

const getInitials = (name: string): string => {
  const parts = name.trim().split(/\s+/);
  if (parts.length === 1) {
    return parts[0].charAt(0).toUpperCase();
  }
  return (parts[0].charAt(0) + parts[parts.length - 1].charAt(0)).toUpperCase();
};

const getColorFromName = (name: string): string => {
  const colors = [
    '#6366f1', // indigo
    '#8b5cf6', // violet
    '#a855f7', // purple
    '#d946ef', // fuchsia
    '#ec4899', // pink
    '#f43f5e', // rose
    '#ef4444', // red
    '#f97316', // orange
    '#f59e0b', // amber
    '#eab308', // yellow
    '#84cc16', // lime
    '#22c55e', // green
    '#10b981', // emerald
    '#14b8a6', // teal
    '#06b6d4', // cyan
    '#0ea5e9', // sky
    '#3b82f6', // blue
  ];

  let hash = 0;
  for (let i = 0; i < name.length; i++) {
    hash = name.charCodeAt(i) + ((hash << 5) - hash);
  }
  return colors[Math.abs(hash) % colors.length];
};

const defaultIcon = (
  <svg viewBox='0 0 24 24' fill='currentColor' aria-hidden='true'>
    <title>Avatar</title>
    <path d='M12 12c2.21 0 4-1.79 4-4s-1.79-4-4-4-4 1.79-4 4 1.79 4 4 4zm0 2c-2.67 0-8 1.34-8 4v2h16v-2c0-2.66-5.33-4-8-4z' />
  </svg>
);

/** Renders a circular avatar displaying an image, name initials, or a fallback icon. */
export const Avatar = forwardRef<HTMLDivElement, AvatarProps>(function Avatar(
  { src, name, size = 'md', icon, className, style, ...rest },
  ref,
) {
  // A name picks one fixed identity color, the same in every mode, on purpose; without one the
  // stylesheet's surface color applies.
  const identity = name ? { background: getColorFromName(name), color: 'white' } : undefined;

  return (
    <div
      ref={ref}
      role='img'
      aria-label={name}
      {...rest}
      className={cx(styles['pui-avatar'], className)}
      data-size={size}
      style={identity || style ? { ...identity, ...style } : undefined}
    >
      {src ? (
        <img className={styles['pui-avatar-image']} src={src} alt={name || 'Avatar'} />
      ) : name ? (
        getInitials(name)
      ) : (
        <span className={styles['pui-avatar-icon']}>{icon || defaultIcon}</span>
      )}
    </div>
  );
});

// Avatar Group
/** Props for the AvatarGroup component, which displays a stack of avatars with an optional overflow count. */
export interface AvatarGroupProps extends ComponentPropsWithoutRef<'div'> {
  max?: number;
  size?: AvatarSize;
  spacing?: string;
  children: ReactNode;
}

/** Renders a group of overlapping avatars with an optional "+N" excess indicator. */
export const AvatarGroup = forwardRef<HTMLDivElement, AvatarGroupProps>(function AvatarGroup(
  { max, size = 'md', spacing = '-8px', children, className, style, ...rest },
  ref,
) {
  const childArray = Array.isArray(children) ? children : [children];
  const excess = max && childArray.length > max ? childArray.length - max : 0;
  const visibleChildren = max ? childArray.slice(0, max) : childArray;

  return (
    <div
      ref={ref}
      {...rest}
      className={cx(styles['pui-avatar-group'], className)}
      style={{ '--ui-avatar-overlap': spacing, ...style } as CSSProperties}
    >
      {excess > 0 && (
        <div className={styles['pui-avatar-excess']} data-size={size}>
          +{excess}
        </div>
      )}
      {[...visibleChildren].reverse()}
    </div>
  );
});
