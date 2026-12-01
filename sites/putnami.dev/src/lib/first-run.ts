/** The install command: the first line a reader pastes. */
export const INSTALL = 'curl -fsSL https://putnami.dev/install.sh | bash';

/**
 * The commands of the getting-started page, in its order. The home shows
 * them, and the docs-sources test keeps them equal to the first bash block of
 * the getting-started page and of the root README.
 */
export const FIRST_RUN: readonly string[] = [
  INSTALL,
  'export PATH="$HOME/.putnami/bin:$PATH"',
  'putnami init webapp',
  'putnami serve webapp',
];
