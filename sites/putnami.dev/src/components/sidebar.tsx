import { Box } from '@putnami/ui';
import styles from './sidebar.module.css';
import type { ComponentProps } from 'react';
import { type NavItem, navLabel, toUrlPath } from '../lib/docs/navigation';
import { pageCountLabel, toolList } from '../lib/tools';
import { ToolGlyph } from './tool-glyph';

interface SidebarProps extends ComponentProps<typeof Box> {
  navItems: NavItem[];
  /**
   * The active doc path used to highlight the current link. Passed explicitly
   * (rather than read from a router) so the sidebar is router-free: the static
   * docs layout bakes it from the build-time location, and the mobile-menu
   * island supplies `window.location.pathname` after hydration.
   */
  currentPath?: string;
}

interface NavScope {
  id: string;
  name: string;
  href: string;
  subtitle: string;
  toolId?: string;
  rootItem?: NavItem;
  items: NavItem[];
}

const START_SCOPE_NAMES = new Set(['Getting Started', 'Concepts', 'How To', 'Principles']);
const DEFAULT_OPEN_GROUPS = new Set([
  'How To / Guides',
  'Extension',
  'Framework / Capabilities',
  'Lifecycle / Capabilities',
  'Workspace Model',
  'Extension Capabilities',
  'Frameworks',
]);

const GUIDE_NAMES_BY_SCOPE: Record<string, string[]> = {
  start: [
    'Build A Web App',
    'Build An Api Service',
    'Share Code Between Projects',
    'Configure Your App',
    'Add Persistence',
    'Add Authentication',
    'Add Background Jobs',
    'Develop With Ai',
    'Structure Business Logic With Di',
    'Upgrade Putnami',
  ],
  tooling: ['Share Code Between Projects', 'Develop With Ai', 'Upgrade Putnami'],
  ts: [
    'Build A Web App',
    'Build An Api Service',
    'Share Code Between Projects',
    'Configure Your App',
    'Structure Business Logic With Di',
    'Add Persistence',
    'Add Authentication',
  ],
  go: [
    'Build An Api Service',
    'Configure Your App',
    'Structure Business Logic With Di',
    'Add Persistence',
    'Develop With Ai',
  ],
  py: ['Build An Api Service', 'Share Code Between Projects', 'Develop With Ai', 'Upgrade Putnami'],
};

function normalizePath(path: string): string {
  if (!path || path === '#') return '#';

  let decoded = path;
  try {
    decoded = decodeURIComponent(path);
  } catch {
    // If the browser hands us a malformed path, compare the raw value.
  }

  return decoded.replace(/\/+$/, '') || '/';
}

function isOnOrUnderPath(itemPath: string, currentPath: string): boolean {
  const item = normalizePath(itemPath);
  const current = normalizePath(currentPath);
  return item !== '#' && (current === item || current.startsWith(`${item}/`));
}

/** Whether the active path lives anywhere inside this item's subtree. */
function subtreeHasActive(item: NavItem, currentPath: string): boolean {
  if (isOnOrUnderPath(toUrlPath(item.contentPath), currentPath)) return true;
  return (item.children ?? []).some((child) => subtreeHasActive(child, currentPath));
}

/** Count the navigable leaf pages under an item — shown as a quantity cue. */
function countPages(item: NavItem): number {
  const children = item.children ?? [];
  if (children.length === 0) return 1;
  return children.reduce((sum, child) => sum + countPages(child), 0);
}

function findRoot(navItems: NavItem[], name: string): NavItem | undefined {
  return navItems.find((item) => item.name === name);
}

function childNamed(item: NavItem | undefined, name: string): NavItem | undefined {
  const wanted = name.toLowerCase();
  return item?.children?.find((child) => child.name.toLowerCase() === wanted);
}

function childrenNamed(item: NavItem | undefined, names: string[]): NavItem[] {
  return names.flatMap((name) => {
    const child = childNamed(item, name);
    return child ? [child] : [];
  });
}

function itemsForScope(rootItem: NavItem): NavItem[] {
  return rootItem.children?.length ? rootItem.children : [rootItem];
}

/** The pages a scope's sidebar lists: the count and the list come from one source. */
function countScopePages(scope: NavScope, navItems: NavItem[]): number {
  return itemsForSidebarScope(scope, navItems).reduce((sum, item) => sum + countPages(item), 0);
}

function scopeHasActive(scope: NavScope, currentPath: string): boolean {
  if (isOnOrUnderPath(scope.href, currentPath)) return true;
  if (scope.rootItem && subtreeHasActive(scope.rootItem, currentPath)) return true;
  return scope.items.some((item) => subtreeHasActive(item, currentPath));
}

function navGroup(name: string, order: number, children: NavItem[], contentPath?: string): NavItem {
  return { name, order, contentPath, children };
}

function navLeaf(name: string, order: number, contentPath: string | undefined): NavItem | undefined {
  if (!contentPath) return undefined;
  return { name, order, contentPath };
}

function guideGroup(navItems: NavItem[], scopeId: string): NavItem | undefined {
  const howTo = findRoot(navItems, 'How To');
  if (!howTo) return undefined;

  const guideNames = GUIDE_NAMES_BY_SCOPE[scopeId] ?? GUIDE_NAMES_BY_SCOPE['start'];
  const children = childrenNamed(howTo, guideNames);
  // The group opens the how-to index, so it shows that page's title.
  return {
    ...navGroup('How To / Guides', 1, children.length > 0 ? children : (howTo.children ?? []), howTo.contentPath),
    title: navLabel(howTo),
  };
}

function compact<T>(items: Array<T | undefined>): T[] {
  return items.filter((item): item is T => Boolean(item));
}

// A scope lists its own pages only. The CLI, TypeScript, Go and Python pages
// each have their own scope in the switcher, so no other scope repeats them.
function buildStartItems(navItems: NavItem[]): NavItem[] {
  return compact([
    findRoot(navItems, 'Getting Started'),
    guideGroup(navItems, 'start'),
    findRoot(navItems, 'Concepts'),
    findRoot(navItems, 'Principles'),
  ]);
}

function buildToolingItems(scope: NavScope, navItems: NavItem[]): NavItem[] {
  const root = scope.rootItem;
  const toolingChildren = root?.children ?? [];

  return compact([
    navLeaf('Overview', 0, root?.contentPath),
    guideGroup(navItems, 'tooling'),
    navGroup('Workspace Model', 2, childrenNamed(root, ['Workspace', 'Cli', 'Jobs & Caching'])),
    navGroup('Extension Capabilities', 3, childrenNamed(root, ['Extensions', 'Templates', 'Error Handling'])),
    ...toolingChildren.filter(
      (item) =>
        !['Workspace', 'Cli', 'Jobs & Caching', 'Extensions', 'Templates', 'Error Handling'].includes(item.name),
    ),
  ]);
}

function frameworkCapabilities(scope: NavScope): NavItem | undefined {
  const root = scope.rootItem;
  if (!root) return undefined;

  if (scope.id === 'ts') {
    return navGroup(
      'Framework / Capabilities',
      4,
      compact([
        childNamed(root, 'Overview'),
        navGroup(
          'Web Experience',
          1,
          childrenNamed(root, ['Web', 'React Routing', 'Forms And Actions', 'Static Files']),
        ),
        navGroup(
          'APIs & Runtime',
          2,
          childrenNamed(root, [
            'Api',
            'Errors And Responses',
            'Http And Middleware',
            'Websockets',
            'Plugins And Lifecycle',
          ]),
        ),
        navGroup(
          'Application Services',
          3,
          childrenNamed(root, ['Configuration', 'Logging', 'Dependency Injection', 'Sessions', 'Auth']),
        ),
        navGroup(
          'Data & Messaging',
          4,
          childrenNamed(root, ['Persistence', 'Document', 'Events', 'Storage', 'Caching']),
        ),
        navGroup(
          'Operations & Contracts',
          5,
          childrenNamed(root, [
            'Testing',
            'Health Checks',
            'Telemetry',
            'Proto Grpc',
            'Smart Client',
            'Schema',
            'Platform Endpoints',
          ]),
        ),
      ]),
      root.contentPath,
    );
  }

  if (scope.id === 'go') {
    return navGroup(
      'Framework / Capabilities',
      4,
      compact([
        childNamed(root, 'Overview'),
        navGroup(
          'Runtime',
          1,
          childrenNamed(root, ['Http', 'Plugins And Lifecycle', 'Grpc', 'Service Clients', 'Platform Endpoints']),
        ),
        navGroup(
          'Application Services',
          2,
          childrenNamed(root, ['Dependency Injection', 'Configuration', 'Security', 'Logging']),
        ),
        navGroup('Data & Messaging', 3, childrenNamed(root, ['Persistence', 'Events', 'Storage', 'Caching'])),
        navGroup(
          'Operations & Contracts',
          4,
          childrenNamed(root, ['Errors', 'Telemetry', 'Validation', 'Openapi', 'Testing']),
        ),
      ]),
      root.contentPath,
    );
  }

  return navGroup('Lifecycle / Capabilities', 4, [], root.contentPath);
}

function buildFrameworkItems(scope: NavScope, navItems: NavItem[]): NavItem[] {
  const root = scope.rootItem;
  const tooling = findRoot(navItems, 'Tooling & Workspace');
  const extension = childNamed(root, 'Extension');
  const capabilities = frameworkCapabilities(scope);

  if (scope.id === 'py') {
    const lifecycle = capabilities
      ? {
          ...capabilities,
          children: compact([
            navLeaf('Templates', 1, childNamed(tooling, 'Templates')?.contentPath),
            navLeaf('Jobs & Caching', 2, childNamed(tooling, 'Jobs & Caching')?.contentPath),
          ]),
        }
      : undefined;

    return compact([childNamed(root, 'Getting Started'), guideGroup(navItems, 'py'), extension, lifecycle]);
  }

  return compact([childNamed(root, 'Getting Started'), guideGroup(navItems, scope.id), extension, capabilities]);
}

function itemsForSidebarScope(scope: NavScope, navItems: NavItem[]): NavItem[] {
  if (scope.id === 'start') return buildStartItems(navItems);
  if (scope.id === 'tooling') return buildToolingItems(scope, navItems);
  if (scope.id === 'ts' || scope.id === 'go' || scope.id === 'py') return buildFrameworkItems(scope, navItems);
  return scope.items;
}

function buildDocScopes(navItems: NavItem[]): NavScope[] {
  const scopes: NavScope[] = [];

  const startItems = navItems.filter((item) => START_SCOPE_NAMES.has(item.name));
  if (startItems.length > 0) {
    scopes.push({
      id: 'start',
      name: 'Start & guides',
      href: toUrlPath(startItems[0]?.contentPath),
      subtitle: 'orientation',
      items: startItems,
    });
  }

  const tooling = findRoot(navItems, 'Tooling & Workspace');
  const frameworks = findRoot(navItems, 'Frameworks');
  const platform = findRoot(navItems, 'Platform');

  for (const tool of toolList()) {
    if (tool.id === 'tooling') {
      if (!tooling) continue;
      scopes.push({
        id: tool.id,
        name: tool.short,
        href: tool.href,
        subtitle: tool.subtitle,
        toolId: tool.id,
        rootItem: tooling,
        items: itemsForScope(tooling),
      });
      continue;
    }

    if (tool.id === 'cloud') {
      if (!platform) continue;
      scopes.push({
        id: tool.id,
        name: tool.short,
        href: tool.href,
        subtitle: tool.subtitle,
        toolId: tool.id,
        rootItem: platform,
        items: itemsForScope(platform),
      });
      continue;
    }

    const framework = childNamed(frameworks, tool.short);
    if (!framework) continue;
    scopes.push({
      id: tool.id,
      name: tool.short,
      href: tool.href,
      subtitle: tool.subtitle,
      toolId: tool.id,
      rootItem: framework,
      items: itemsForScope(framework),
    });
  }

  // Labs comes last: what is not stable yet stays out of the scopes above, so
  // the main navigation lists only supported surfaces.
  const labs = findRoot(navItems, 'Labs');
  if (labs) {
    scopes.push({
      id: 'labs',
      name: 'Labs',
      href: toUrlPath(labs.contentPath),
      subtitle: 'not stable yet',
      rootItem: labs,
      items: itemsForScope(labs),
    });
  }

  return scopes;
}

/**
 * The scoped docs sidebar — the "un-blob".
 *
 * Rather than presenting the entire docs catalog as one flat tree, the sidebar
 * scopes to the section the reader is in: a switcher jumps between top-level
 * sections, and the active section's tree is shown with the larger groups
 * collapsed by default (progressive disclosure). Falls back to listing every
 * section when the path matches none (e.g. an unknown URL).
 */
export function Sidebar({ navItems, currentPath = '', ...props }: SidebarProps) {
  const scopes = buildDocScopes(navItems);
  const activeScope = scopes.find((scope) => scopeHasActive(scope, currentPath));
  const scopeItems = activeScope ? itemsForSidebarScope(activeScope, navItems) : [];
  const totalPages = activeScope
    ? countScopePages(activeScope, navItems)
    : scopes.reduce((sum, scope) => sum + countScopePages(scope, navItems), 0);

  return (
    <Box as='aside' width='260px' flexShrink={0} {...props}>
      {/* Scope switcher: which section am I in, and how do I jump elsewhere */}
      <details className={styles.switcher}>
        <summary>
          {activeScope?.toolId ? <ToolGlyph tool={activeScope.toolId} size={28} /> : <SectionGlyph />}
          <span className={styles.scopeTitles}>
            <span className={styles.scopeName}>{activeScope ? activeScope.name : 'Documentation'}</span>
            <span className={styles.scopeSub}>{activeScope ? activeScope.subtitle : 'browse all'}</span>
          </span>
          <ChevronDown />
        </summary>
        <div className={styles.switchMenu} role='menu'>
          {scopes.map((scope) => (
            <a
              key={scope.id}
              href={scope.href}
              role='menuitem'
              data-active={activeScope === scope}
              className={styles.switchRow}
            >
              <span>{scope.name}</span>
              <span className={styles.switchCount}>{countScopePages(scope, navItems)}</span>
            </a>
          ))}
        </div>
      </details>

      <div className={styles.pageCount}>{pageCountLabel(totalPages)}</div>

      <Box as='nav' aria-label={activeScope ? `${activeScope.name} navigation` : 'Documentation navigation'}>
        {activeScope
          ? scopeItems.map((item) => (
              <NavNode
                key={`${item.name}-${item.contentPath ?? item.order}`}
                item={item}
                currentPath={currentPath}
                depth={0}
              />
            ))
          : scopes.map((scope) => (
              <a
                key={scope.id}
                href={scope.href}
                className={styles.leafLink}
                data-active={false}
                style={{ paddingLeft: 10 }}
              >
                {scope.name}
              </a>
            ))}
      </Box>
    </Box>
  );
}

function NavNode({ item, currentPath, depth }: { item: NavItem; currentPath: string; depth: number }) {
  const itemPath = toUrlPath(item.contentPath);
  const isActive = itemPath !== '#' && currentPath === itemPath;
  const children = item.children ?? [];

  if (children.length === 0) {
    return (
      <a
        href={itemPath}
        className={styles.leafLink}
        data-active={isActive}
        style={{ paddingLeft: `${10 + depth * 12}px` }}
      >
        {navLabel(item)}
      </a>
    );
  }

  // Progressive disclosure: open groups that hold the active page, plus small
  // groups; collapse the large ones (the bulk of reference) by default.
  const pages = countPages(item);
  const open =
    subtreeHasActive(item, currentPath) || DEFAULT_OPEN_GROUPS.has(item.name) || pages <= (depth === 0 ? 6 : 4);

  return (
    <details className={styles.group} open={open} style={{ paddingLeft: depth > 0 ? '8px' : undefined }}>
      <summary>
        <ChevronRight className={styles.groupChevron} />
        {itemPath === '#' ? (
          <span className={styles.groupLabel}>{navLabel(item)}</span>
        ) : (
          <a href={itemPath} className={styles.groupLink} data-active={isActive} onClick={(e) => e.stopPropagation()}>
            {navLabel(item)}
          </a>
        )}
        <span className={styles.groupCount}>{pages}</span>
      </summary>
      <div className={styles.groupChildren}>
        {children.map((child) => (
          <NavNode
            key={`${child.name}-${child.contentPath ?? child.order}`}
            item={child}
            currentPath={currentPath}
            depth={depth + 1}
          />
        ))}
      </div>
    </details>
  );
}

function SectionGlyph() {
  return (
    <span
      aria-hidden='true'
      style={{
        width: 28,
        height: 28,
        flex: '0 0 28px',
        display: 'inline-flex',
        alignItems: 'center',
        justifyContent: 'center',
        borderRadius: 'var(--radius-md)',
        background: 'var(--color-surface)',
        border: '1px solid var(--color-border)',
        color: 'var(--color-text-muted)',
      }}
    >
      <svg
        width='15'
        height='15'
        viewBox='0 0 24 24'
        fill='none'
        stroke='currentColor'
        strokeWidth='2'
        strokeLinecap='round'
        strokeLinejoin='round'
        aria-hidden='true'
      >
        <rect width='7' height='7' x='3' y='3' rx='1' />
        <rect width='7' height='7' x='14' y='3' rx='1' />
        <rect width='7' height='7' x='14' y='14' rx='1' />
        <rect width='7' height='7' x='3' y='14' rx='1' />
      </svg>
    </span>
  );
}

function ChevronDown() {
  return (
    <svg
      className={styles.scopeChevron}
      width='15'
      height='15'
      viewBox='0 0 24 24'
      fill='none'
      stroke='currentColor'
      strokeWidth='2'
      strokeLinecap='round'
      strokeLinejoin='round'
      aria-hidden='true'
    >
      <path d='m6 9 6 6 6-6' />
    </svg>
  );
}

function ChevronRight({ className }: { className?: string }) {
  return (
    <svg
      className={className}
      width='14'
      height='14'
      viewBox='0 0 24 24'
      fill='none'
      stroke='currentColor'
      strokeWidth='2'
      strokeLinecap='round'
      strokeLinejoin='round'
      aria-hidden='true'
    >
      <path d='m9 18 6-6-6-6' />
    </svg>
  );
}
