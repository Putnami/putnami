import type { RouteOptions } from './route.type';

/** Result of a route lookup, containing the matched handler, extracted parameters, and content-negotiation metadata. */
export interface HandlerResult<T> {
  route: string;
  handler: T;
  accept: Set<string>;
  statusCode: number;
  params?: Record<string, string>;
  score: number;
  headMeta?: RouteOptions['headMeta'];
  csrfExempt?: boolean;
  minimal?: boolean;
  securityHeaders?: false;
  firstPartyErrors?: boolean;
  maxBodySizeBytes?: number;
}

type Handler<T> = {
  /**
   * The route this handler was registered under. A trie node can end several
   * routes, a catch-all `/docs/*` and the `/docs/` route it hangs from among
   * them, so a match names the handler's own route, never the node's.
   */
  route: string;
  /**
   * The names of the route's params, in the order of their segments. A trie
   * node holds one param segment for every route that reaches it, whatever
   * each names it: the walk reads the values by position, and a match names
   * them after its own route.
   */
  paramNames: readonly string[];
  /**
   * Whether this is the plain handler a catch-all route also leaves at its `*`
   * node: when that node is another route's param, the walk through it reads
   * one value more than the route names: it carries that segment, as written,
   * as `params['*']`, and the route's own match through its `*` ranks first.
   */
  atStar?: boolean;
  /** The route's path specificity, from {@link specificityOf}: it ranks matches before their Accept score. */
  specificity: number;
  handler: T;
  accept: Set<string>;
  statusCode: number;
  headMeta?: RouteOptions['headMeta'];
  csrfExempt?: boolean;
  minimal?: boolean;
  securityHeaders?: false;
  firstPartyErrors?: boolean;
  maxBodySizeBytes?: number;
};

type Node<T> = {
  route?: string;
  children?: Record<number, Node<T>>;
  handlers?: Handler<T>[];
  /** The param name of the first route registered through this node; any route reaching it marks a param segment. */
  paramName?: string;
  /** Where a param goes on with a literal suffix in its own segment, such as `[id].json`. */
  paramNode?: Node<T>;
  /**
   * Where a param goes on past the `/` that ends its segment. It stays apart
   * from the node's static `/` child, which goes on from the node's own
   * prefix: a walk through the param never enters a route that holds that
   * segment static, so each value it reads sits at a param of every route
   * past this node.
   */
  paramNext?: Node<T>;
  wildcard?: Handler<T>[];
};

/**
 * Precomputed entry in the static-route fast-path index. Holds the handlers
 * registered at an exact, parameter-free path plus the slash count used to
 * reproduce the trie's match score without walking the tree.
 */
type StaticEntry<T> = {
  route: string;
  handlers: Handler<T>[];
  slashes: number;
  /**
   * Whether no dynamic route also matches this exact path, so the entry alone
   * is the complete match set. Worked out on the first lookup of the path and
   * forgotten whenever a route is added.
   */
  exclusive?: boolean;
  /**
   * The match list of the last lookup and the parsed Accept list it was
   * built for. Callers share parsed Accept lists by header value, so a path
   * served again with the same Accept reuses the list instead of rebuilding it.
   * Never mutated by callers.
   */
  lastAccept?: readonly string[];
  lastResults?: HandlerResult<T>[];
};

type NodeMatch<T> = {
  route: string;
  handler: Handler<T>;
  params?: Record<string, string>;
  score: number;
  /** Whether the handler answers only through its own declared `*​/*`: it ranks after every other match. */
  fallback: boolean;
};

type Context<T> = {
  path: string;
  n: Node<T>;
  i: number;
  matches: NodeMatch<T>[];
  slashesCounter?: number;
  /** The decoded param values read so far, in the order of their segments. */
  values?: readonly string[] | undefined;
  requestAccept: readonly string[];
};

const CODE_SLASH = 47; // '/'.charCodeAt(0);
const CODE_STAR = 42; // '*'.charCodeAt(0);
const CODE_OPEN_BRACKER = 91; // '['.charCodeAt(0);
const CODE_CLOSE_BRACKET = 93; // ']'.charCodeAt(0);
const CODE_OPEN_PARENT = 40; // '('.charCodeAt(0);
const CODE_CLOSE_PARENT = 41; // ')'.charCodeAt(0);
const CODE_QUESTION = 63; // '?'.charCodeAt(0);

/** Radix-tree based URL router that supports path parameters, wildcards, and content-type negotiation. */
export class Router<T = undefined> {
  readonly tree: Node<T> = {};

  /**
   * O(1) index of exact, parameter-free routes (no `[param]`, `*`, optional
   * `(…)` segment, or trailing slash). Populated alongside the trie in
   * {@link add}. Consulted by {@link find} only when {@link dynamicCount} is 0 —
   * i.e. when this router holds no dynamic routes, so an exact-path lookup is
   * provably the complete match set and the trie walk + scoring can be skipped.
   */
  private readonly staticRoutes = new Map<string, StaticEntry<T>>();

  /**
   * Count of registered routes that are NOT eligible for the static fast path
   * (parameterised, wildcard, optional-segment, or trailing-slash routes). While
   * this is non-zero a request path could match both a static and a dynamic
   * route, so {@link find} must walk the trie to preserve cross-route fallthrough.
   */
  private dynamicCount = 0;

  /** Prints the routing tree structure using the provided logger for debugging purposes. */
  print(looger: { info: (...s: (unknown | unknown)[]) => void }) {
    const printVisitor = (n: Node<T>, path = '') => {
      if (!n) {
        return;
      }
      if (n.wildcard) {
        looger?.info(path, n?.route, n.wildcard);
      } else if (n.handlers?.length) {
        looger?.info(path, n?.route, n.paramName);
      }
      if (n.children) {
        for (const [k, next] of Object.entries(n.children)) {
          // Object.entries returns string keys; charCode trie stores numeric keys as strings
          printVisitor(next, path + String.fromCharCode(k as unknown as number));
        }
      }
      if (n.paramNext) {
        printVisitor(n.paramNext, `${path}[${n.paramName}]/`);
      }
    };

    printVisitor(this.tree);
  }

  /** Creates a new router by merging this router's routes with another router's routes. */
  merge(other: Router<T>) {
    const next = new Router<T>();

    const visit = (target: Node<T>, toVisit: Node<T>) => {
      target.route ||= toVisit.route;
      if (toVisit.wildcard) {
        target.wildcard = target.wildcard ? [...target.wildcard, ...toVisit.wildcard] : [...toVisit.wildcard];
      }
      target.paramName ||= toVisit.paramName;
      if (toVisit.paramNode) {
        target.paramNode ||= {};
        visit(target.paramNode, toVisit.paramNode);
      }
      if (toVisit.paramNext) {
        target.paramNext ||= {};
        visit(target.paramNext, toVisit.paramNext);
      }
      if (toVisit.handlers) {
        target.handlers ||= [];
        for (const h of toVisit.handlers) {
          target.handlers.push(h);
        }
      }
      if (toVisit.children) {
        for (const [cCode, cNode] of Object.entries(toVisit.children)) {
          target.children ||= {};
          // Object.entries yields string keys; trie children are indexed by numeric char codes
          target.children[cCode as unknown as number] ||= {};
          visit(target.children[cCode as unknown as number], cNode);
        }
      }
    };
    visit(next.tree, this.tree);
    visit(next.tree, other.tree);

    // Rebuild the static fast-path index from both sources. Handler objects are
    // shared with the merged trie (same references), and dynamicCount carries
    // over so a merge that pulls in any dynamic route disables the fast path.
    for (const src of [this, other]) {
      next.dynamicCount += src.dynamicCount;
      for (const [path, entry] of src.staticRoutes) {
        let merged = next.staticRoutes.get(path);
        if (!merged) {
          merged = { route: entry.route, handlers: [], slashes: entry.slashes };
          next.staticRoutes.set(path, merged);
        }
        for (const h of entry.handlers) {
          merged.handlers.push(h);
        }
      }
    }

    return next;
  }

  /** Registers a handler for the given route pattern, supporting path parameters (`[name]`) and wildcards (`*`). */
  add(_route: string, handler: T, option: RouteOptions = {}): Router<T> {
    let route = _route;
    if (typeof route !== 'string') {
      throw new TypeError('Route path must be a string');
    }

    if (route === '') {
      route = '/';
    } else if (route[0] !== '/') {
      route = `/${route}`;
    }
    route = route.trim();

    let n = this.tree;
    const nextChild = (l: number) => {
      if (!n?.children?.[l]) {
        n.children ||= {};
        n.children[l] ||= {};
      }

      return n.children?.[l];
    };

    let prevChar = -1;
    let atStar = false;
    const paramNames: string[] = [];
    const specificity = specificityOf(route);
    // Whether this route qualifies for the static fast-path index. Cleared the
    // moment a dynamic construct (wildcard, optional segment, or `[param]`) is
    // seen, and re-checked for a trailing slash after the walk.
    let mapEligible = true;

    for (let i = 0; i < route.length; i++) {
      const c = route.charCodeAt(i);

      if (c === CODE_STAR) {
        mapEligible = false;
        n.wildcard ||= [];
        n.wildcard.push({
          route,
          paramNames,
          specificity,
          handler,
          statusCode: option.statusCode || 200,
          accept: new Set(option.accept || []),
          headMeta: option.headMeta,
          csrfExempt: option.csrfExempt,
          minimal: option.minimal,
          securityHeaders: option.securityHeaders,
          firstPartyErrors: option.firstPartyErrors,
          maxBodySizeBytes: option.maxBodySizeBytes,
        });
        atStar = true;
        break;
      }
      if (c === CODE_OPEN_PARENT) {
        mapEligible = false;
        let j = i + 1;
        do {
          j++;
        } while (route.charCodeAt(j) !== CODE_CLOSE_PARENT && j < route.length);

        if (route.charCodeAt(j) !== CODE_CLOSE_PARENT) {
          throw new Error(`Route parsing failed: no closing ')' detected in route "${route}"`);
        }
        i = j;
        continue;
      }
      if (c === CODE_OPEN_BRACKER) {
        mapEligible = false;
        const paramBuf = [];
        let j = i + 1;
        do {
          const p = route.charCodeAt(j);
          paramBuf.push(p);
          j++;
        } while (route.charCodeAt(j) !== CODE_CLOSE_BRACKET && j < route.length);

        if (route.charCodeAt(j) !== CODE_CLOSE_BRACKET) {
          throw new Error(`Route parsing failed: no closing ']' detected in route "${route}"`);
        }
        const paramName = String.fromCharCode(...paramBuf);
        n.paramName ||= paramName;
        paramNames.push(paramName);
        i = j;

        // Continue processing any characters after the parameter
        if (i + 1 < route.length) {
          const nextChar = route.charCodeAt(i + 1);
          if (nextChar === CODE_SLASH) {
            // Slash after param - the param's own continuation, apart from the static `/` child
            n.paramNext ||= {};
            n = n.paramNext;
            i += 1;
            prevChar = CODE_SLASH;
          } else {
            // Non-slash suffix (e.g., .json) - use paramNode
            n.paramNode ||= {};
            n = n.paramNode;
            n = nextChild(nextChar);
            i += 1;
            prevChar = nextChar;
          }
        }
        continue;
      }

      if (prevChar === CODE_SLASH && c === CODE_SLASH) {
        continue;
      }

      n = nextChild(c);
      prevChar = c;
    }
    n.route = route;
    const entryHandler: Handler<T> = {
      route,
      paramNames,
      atStar,
      specificity,
      handler,
      accept: new Set(option?.accept || []),
      statusCode: option?.statusCode || 200,
      headMeta: option?.headMeta,
      csrfExempt: option?.csrfExempt,
      minimal: option?.minimal,
      securityHeaders: option?.securityHeaders,
      firstPartyErrors: option?.firstPartyErrors,
      maxBodySizeBytes: option?.maxBodySizeBytes,
    };
    n.handlers ||= [];
    n.handlers.push(entryHandler);

    // A trailing slash makes the route unreachable through the trie (request
    // paths are normalised with the trailing slash stripped), so exclude it
    // from the fast path to keep the index faithful to trie semantics.
    if (route.length > 1 && route.charCodeAt(route.length - 1) === CODE_SLASH) {
      mapEligible = false;
    }

    if (mapEligible) {
      this.indexStatic(route, entryHandler);
    } else {
      this.dynamicCount++;
    }
    // A new route can match a path an indexed static route answered alone.
    for (const entry of this.staticRoutes.values()) {
      entry.exclusive = undefined;
      entry.lastAccept = undefined;
      entry.lastResults = undefined;
    }

    return this;
  }

  /**
   * Whether the static entry at `path` is every route that matches it: the trie
   * walk, with no Accept filter, finds no match of another route.
   */
  private isExclusive(entry: StaticEntry<T>, path: string): boolean {
    if (entry.exclusive === undefined) {
      const matches: NodeMatch<T>[] = [];
      visitNode({ path, n: this.tree, i: 0, matches, requestAccept: [] });
      // By handler identity: a catch-all, group or optional route can end on
      // the same trie node as the static route.
      entry.exclusive =
        matches.length === entry.handlers.length && matches.every((m) => entry.handlers.includes(m.handler));
    }
    return entry.exclusive;
  }

  /** Adds a handler to the static fast-path index, sharing the trie's handler object. */
  private indexStatic(route: string, entryHandler: Handler<T>): void {
    let entry = this.staticRoutes.get(route);
    if (!entry) {
      entry = { route, handlers: [], slashes: countSlashes(route) };
      this.staticRoutes.set(route, entry);
    }
    entry.handlers.push(entryHandler);
  }

  /** Finds all handlers matching the given path, sorted by score (best match first). */
  find(_path: string, accept: readonly string[] = []): HandlerResult<T>[] {
    const path = normalizePath(_path);

    // Static fast path: with no dynamic routes registered, an exact-path lookup
    // is provably the complete match set (no `[param]`/`*` route can also match),
    // so we skip the trie traversal, per-node scoring, and the final sort.
    const entry = this.staticRoutes.get(path);
    if (this.dynamicCount === 0) {
      return entry ? matchStaticEntry(entry, accept) : [];
    }
    // With dynamic routes registered, a static path no dynamic route matches
    // takes the same fast path: the trie walk proves it once per path.
    if (entry !== undefined && this.isExclusive(entry, path)) {
      return matchStaticEntry(entry, accept);
    }

    const matches: NodeMatch<T>[] = [];

    visitNode({ path, n: this.tree, i: 0, matches, requestAccept: accept });

    if (matches.length < 1) {
      return [];
    }

    // Fast path: skip sort for the common single-match case
    if (matches.length === 1) {
      const m = matches[0];
      return [
        {
          handler: m.handler.handler,
          route: m.route,
          score: m.score,
          accept: m.handler.accept,
          statusCode: m.handler.statusCode,
          params: m.params,
          headMeta: m.handler.headMeta,
          csrfExempt: m.handler.csrfExempt,
          minimal: m.handler.minimal,
          securityHeaders: m.handler.securityHeaders,
          firstPartyErrors: m.handler.firstPartyErrors,
          maxBodySizeBytes: m.handler.maxBodySizeBytes,
        },
      ];
    }

    matches.sort(compareMatches);

    return matches.map((m) => ({
      handler: m.handler.handler,
      route: m.route,
      score: m.score,
      accept: m.handler.accept,
      statusCode: m.handler.statusCode,
      params: m.params,
      headMeta: m.handler.headMeta,
      csrfExempt: m.handler.csrfExempt,
      minimal: m.handler.minimal,
      securityHeaders: m.handler.securityHeaders,
      firstPartyErrors: m.handler.firstPartyErrors,
      maxBodySizeBytes: m.handler.maxBodySizeBytes,
    }));
  }
}

/**
 * Best match first: a match that answers through the request's Accept before
 * one that answers only through its own declared `*​/*`, then the more specific
 * path, then the higher score. Content negotiation thus breaks ties only
 * between routes of the same specificity.
 */
function compareMatches<T>(a: NodeMatch<T>, b: NodeMatch<T>): number {
  if (a.fallback !== b.fallback) return a.fallback ? 1 : -1;
  return b.handler.specificity - a.handler.specificity || b.score - a.score;
}

/** Specificity digits of a route segment, by kind; a higher digit is more specific. */
const SEGMENT_LITERAL = 5;
const SEGMENT_PARAM_WITH_LITERAL = 4;
const SEGMENT_PARAM = 3;
const SEGMENT_CATCH_ALL = 2;
/** Past a route's last segment when it has no catch-all: it ends where the path does, ahead of a catch-all that matches nothing. */
const SEGMENT_END = 6;
const SPECIFICITY_BASE = 7;
/** Segments that rank a route; deeper ones tie, and the score breaks the tie. 7^17 stays a safe integer. */
const SPECIFICITY_DEPTH = 17;

/**
 * The path specificity of a route, comparing segment by segment from the
 * root: a literal segment outranks a param with a literal part (`[id].json`),
 * which outranks a param, which outranks the catch-all. Two routes that match
 * one path compare at the first segment where they differ, so `/files/*`
 * outranks `/*` and `/[a]/[b]/[c]`, and `/files/[id]` outranks `/files/*`.
 * Group segments, `(name)`, match no path and count for nothing.
 */
export function specificityOf(route: string): number {
  let value = 0;
  let depth = 0;
  const push = (digit: number) => {
    if (depth < SPECIFICITY_DEPTH) value += digit * SPECIFICITY_BASE ** (SPECIFICITY_DEPTH - 1 - depth);
    depth++;
  };
  for (const raw of route.split('/')) {
    const segment = raw.replace(/\([^)]*\)/g, '');
    if (segment === '') continue;
    if (segment.includes('*')) {
      push(SEGMENT_CATCH_ALL);
      return value;
    }
    const open = segment.indexOf('[');
    if (open === -1) push(SEGMENT_LITERAL);
    else push(open === 0 && segment.indexOf(']') === segment.length - 1 ? SEGMENT_PARAM : SEGMENT_PARAM_WITH_LITERAL);
  }
  push(SEGMENT_END);
  return value;
}

/** Counts `/` characters in a route — the slash count the trie reaches at the match node. */
function countSlashes(route: string): number {
  let count = 0;
  for (let i = 0; i < route.length; i++) {
    if (route.charCodeAt(i) === CODE_SLASH) {
      count++;
    }
  }
  return count;
}

/**
 * Score coefficient of the plain handler a catch-all route leaves at its `*`
 * node, when that node is another route's param: below the 0.1 of the
 * route's match through its `*` at the same node and slash count, so that
 * match answers first and the plain one stays for fallthrough.
 */
const AT_STAR_COEF = 0.05;

/**
 * Accept score of a handler that matches only through its own `*​/*`: low
 * enough that the match ranks after every other match of the request, of any
 * specificity (the lowest other score is 1 slash x 0.05 x 0.5), yet above zero.
 */
const DECLARED_WILDCARD_SCORE = 1e-6;

/**
 * Content-negotiation score for a handler, shared by the trie's `pushMatch`
 * and the static fast path: 1 on an exact Accept match, 0.5 when the handler
 * is unconstrained or the request accepts anything (`*​/*` or no Accept),
 * {@link DECLARED_WILDCARD_SCORE} when only the handler's declared `*​/*`
 * matches, 0 (filtered out) otherwise. A handler that declares `*​/*` thus
 * answers any Accept, and only when no other route matches the request first.
 */
function scoreAccept<T>(handler: Handler<T>, requestAccept: readonly string[]): number {
  return acceptScore(handler.accept, requestAccept);
}

/** The content-negotiation score of a handler accepting `accept` for a request accepting `requestAccept`; 0 refuses. */
export function acceptScore(accept: ReadonlySet<string>, requestAccept: readonly string[]): number {
  if (requestAccept.some((item) => accept.has(item))) return 1;
  if (accept.size === 0 || requestAccept.length === 0 || requestAccept.includes('*/*')) return 0.5;
  return accept.has('*/*') ? DECLARED_WILDCARD_SCORE : 0;
}

/**
 * Builds the {@link HandlerResult} list for a static index hit, reproducing the
 * score (`slashes * 10 * acceptScore`) and best-first ordering the trie would
 * have produced for the same exact path.
 */
function matchStaticEntry<T>(entry: StaticEntry<T>, requestAccept: readonly string[]): HandlerResult<T>[] {
  if (entry.lastAccept === requestAccept && entry.lastResults !== undefined) {
    return entry.lastResults;
  }
  const results: HandlerResult<T>[] = [];
  for (const handler of entry.handlers) {
    const acceptScore = scoreAccept(handler, requestAccept);
    if (acceptScore === 0) {
      continue;
    }
    results.push({
      handler: handler.handler,
      route: handler.route,
      score: entry.slashes * 10 * acceptScore,
      accept: handler.accept,
      statusCode: handler.statusCode,
      params: undefined,
      headMeta: handler.headMeta,
      csrfExempt: handler.csrfExempt,
      minimal: handler.minimal,
      securityHeaders: handler.securityHeaders,
      firstPartyErrors: handler.firstPartyErrors,
      maxBodySizeBytes: handler.maxBodySizeBytes,
    });
  }
  if (results.length > 1) {
    results.sort((a, b) => b.score - a.score);
  }
  entry.lastAccept = requestAccept;
  entry.lastResults = results;
  return results;
}

const normalizePath = (_path: string): string => {
  // A path that starts with a slash and does not end with one is already normal.
  const length = _path.length;
  if (
    length > 0 &&
    _path.charCodeAt(0) === CODE_SLASH &&
    (length === 1 || _path.charCodeAt(length - 1) !== CODE_SLASH)
  ) {
    return _path;
  }
  let path = _path;
  if (path === '') {
    path = '/';
  } else if (path[0] !== '/') {
    path = `/${path}`;
  }

  while (path.length > 1 && path.endsWith('/')) {
    path = path.substring(0, path.length - 1);
  }

  return path;
};

/**
 * Finds the start position of a suffix pattern (e.g., .json) in the path
 * for a parameter node that has a paramNode with children.
 *
 * @param paramNode - The parameter node that may have a suffix pattern
 * @param path - The path being matched
 * @param startIndex - The starting index in the path
 * @returns The index where the suffix starts, or -1 if not found
 */
function findSuffixStart<T>(paramNode: Node<T>, path: string, startIndex: number): number {
  if (!paramNode.children) {
    return -1;
  }

  for (let j = startIndex; j < path.length; j++) {
    const c = path.charCodeAt(j);
    if (c === CODE_SLASH) {
      break;
    }
    const first = paramNode.children?.[c];
    if (!first) {
      continue;
    }

    // Traverse the suffix pattern to see if it matches
    let node: Node<T> | undefined = first;
    let k = j + 1;
    while (node && k < path.length && path.charCodeAt(k) !== CODE_SLASH) {
      const next: Node<T> | undefined = node.children?.[path.charCodeAt(k)];
      if (!next) {
        node = undefined;
        break;
      }
      node = next;
      k++;
    }

    if (!node) {
      continue;
    }

    // Check if we're at a boundary (end of path or slash)
    const atBoundary = k === path.length || path.charCodeAt(k) === CODE_SLASH;
    if (!atBoundary) {
      continue;
    }

    // Check if this node has handlers or can continue with a slash, its own
    // or, when the suffix ends at another param, that param's
    if (node.handlers || node.children?.[CODE_SLASH] || node.paramNext) {
      return j;
    }
  }

  return -1;
}

/**
 * Extracts the parameter value from the path, handling both regular parameters
 * and parameters with suffix patterns (e.g., /users/[id].json).
 *
 * @param node - The node containing the parameter
 * @param path - The path being matched
 * @param startIndex - The starting index in the path
 * @returns An object containing the parameter buffer and the new index
 */
function extractParameterValue<T>(
  node: Node<T>,
  path: string,
  startIndex: number,
): { value: string; newIndex: number } {
  const hasSuffix = !!node.paramNode;
  let suffixStart = -1;

  if (hasSuffix && node.paramNode?.children) {
    suffixStart = findSuffixStart(node.paramNode, path, startIndex);
  }

  if (suffixStart >= startIndex) {
    return { value: path.slice(startIndex, suffixStart), newIndex: suffixStart };
  }

  // Extract until slash
  let i = startIndex;
  while (i < path.length && path.charCodeAt(i) !== CODE_SLASH) {
    i++;
  }

  return { value: path.slice(startIndex, i), newIndex: i };
}

/**
 * Score a content-negotiated match for `handler` and push it into `ctx.matches`.
 * The accept scoring lives in {@link scoreAccept} (shared with the static fast
 * path `matchStaticEntry`) so the trie walk and the static index cannot diverge.
 */
function pushMatch<T>(
  ctx: Context<T>,
  coef: number,
  slashesCounter: number,
  handler: Handler<T>,
  values: readonly string[] | undefined,
  rest?: string,
  atParam = false,
): void {
  if (slashesCounter === 0) {
    return;
  }
  // Every route past a node shares its path from the root: its static
  // characters and its params, whose continuations (`paramNode`, `paramNext`)
  // stay apart from the static children. So a walk that reaches a handler
  // read its values at that route's params, in order, and the count check only
  // tells a walk that read a value at the handler's own node apart from one
  // that did not: a static route that ends on another route's param node, or
  // the plain handler a catch-all route leaves at its `*` node, which reads
  // one value more when that node is another route's param.
  const extra = atParam && handler.atStar ? 1 : 0;
  if ((values?.length ?? 0) !== handler.paramNames.length + extra) {
    return;
  }
  const acceptScore = scoreAccept(handler, ctx.requestAccept);
  if (acceptScore === 0) {
    return;
  }
  const match: NodeMatch<T> = {
    route: handler.route,
    handler,
    score: slashesCounter * coef * acceptScore,
    fallback: acceptScore === DECLARED_WILDCARD_SCORE,
  };
  const params = paramsOf(handler.paramNames, values, rest);
  if (params) {
    match.params = params;
  }
  ctx.matches.push(match);
}

/**
 * The params of a match: the values read by position, named after the
 * matched route's own params, and the `*` rest of a catch-all route;
 * `undefined` for none. A name a route repeats takes its last value.
 */
function paramsOf(
  names: readonly string[],
  values: readonly string[] | undefined,
  rest: string | undefined,
): Record<string, string> | undefined {
  if (values === undefined && rest === undefined) {
    return undefined;
  }
  const params: Record<string, string> = {};
  if (values !== undefined) {
    // A catch-all route at another route's param reads one value more than it names.
    for (let k = 0; k < names.length; k++) {
      params[names[k] as string] = values[k] as string;
    }
  }
  if (rest !== undefined) {
    params['*'] = rest;
  }
  return params;
}

/** Capture the remaining path as the `*` parameter for catch-all routes. */
function visitWildcard<T>(ctx: Context<T>, slashesCounter: number): void {
  const { n, path, i, values } = ctx;
  if (!n.wildcard) {
    return;
  }
  const remainingPath = path.slice(i);
  const rest = remainingPath ? (remainingPath.startsWith('/') ? remainingPath.slice(1) : remainingPath) : undefined;
  for (const handler of n.wildcard) {
    pushMatch(ctx, 0.1, slashesCounter, handler, values, rest);
  }
}

/**
 * A named param as a handler receives it: percent-decoded, as Bun's router
 * and the browser's router decode it. A value that does not decode (a stray
 * `%`, an escape that is not UTF-8) stays as written. The `*` catch-all stays
 * as written: it is a path, and decoding would merge `%2F` with `/`.
 */
export function decodeParam(value: string): string {
  if (value.indexOf('%') === -1) return value;
  try {
    return decodeURIComponent(value);
  } catch {
    return value;
  }
}

/**
 * Descend a parameter node: extract the segment value, try a suffix match
 * through `paramNode`, record a leaf handler, then continue past the next slash.
 */
function visitParamNode<T>(ctx: Context<T>, startIndex: number, slashesCounter: number): void {
  const { n, path, values, matches, requestAccept } = ctx;
  if (!n.paramName) {
    return;
  }

  const paramResult = extractParameterValue(n, path, startIndex);
  const i = paramResult.newIndex;
  const value = decodeParam(paramResult.value);
  const currentValues = values === undefined ? [value] : [...values, value];

  // Check for suffix match through paramNode
  if (n.paramNode && i < path.length && path.charCodeAt(i) !== CODE_SLASH) {
    const suffixNext = n.paramNode.children?.[path.charCodeAt(i)];
    if (suffixNext) {
      visitNode({ path, n: suffixNext, i: i + 1, matches, slashesCounter, values: currentValues, requestAccept });
    }
  }

  if (n.handlers && i === path.length) {
    for (const handler of n.handlers) {
      // The plain handler of a catch-all route at this node ranks below the
      // match through its `*`, which the walk found here with the same value,
      // and carries that value, as written, as its `*` too: a dispatch that
      // falls through to it still reads the rest of the path.
      if (handler.atStar) {
        const rest = path.slice(startIndex, i);
        pushMatch(ctx, AT_STAR_COEF, slashesCounter, handler, currentValues, rest, true);
      } else {
        pushMatch(ctx, 0.3, slashesCounter, handler, currentValues, undefined, true);
      }
    }
  }

  // Past the `/` that ends the segment, the param holds the whole segment,
  // never a value cut at a suffix the path does not end the segment with.
  const next = n.paramNext;
  if (next) {
    let end = i;
    while (end < path.length && path.charCodeAt(end) !== CODE_SLASH) {
      end++;
    }
    const nextValues =
      end === i
        ? currentValues
        : values === undefined
          ? [decodeParam(path.slice(startIndex, end))]
          : [...values, decodeParam(path.slice(startIndex, end))];
    visitNode({ path, n: next, i: end + 1, matches, slashesCounter, values: nextValues, requestAccept });
  }
}

function visitNode<T>(context: Context<T>): void {
  const { path, matches, requestAccept, values } = context;
  let n = context.n;
  let i = context.i;
  let slashesCounter = context.slashesCounter ?? 0;

  // Descend a run of plain static nodes in place: only a branch (a node that
  // also holds a parameter) recurses, so a path walk allocates no context per
  // character.
  for (;;) {
    if (n.wildcard) {
      visitWildcard(
        n === context.n ? context : { path, n, i, matches, slashesCounter, values, requestAccept },
        slashesCounter,
      );
    }

    if (i >= path.length) {
      if (n.handlers && !n.paramName) {
        for (const handler of n.handlers) {
          pushMatch(context, 10, slashesCounter, handler, values);
        }
      }
      return;
    }

    const c = path.charCodeAt(i);
    if (c === CODE_SLASH) {
      slashesCounter++;
    }
    if (c === CODE_QUESTION) {
      return;
    }

    const staticChild = n.children?.[c];
    if (n.paramName) {
      if (staticChild) {
        visitNode({ path, n: staticChild, i: i + 1, matches, slashesCounter, values, requestAccept });
      }
      visitParamNode(
        n === context.n ? context : { path, n, i, matches, slashesCounter, values, requestAccept },
        i,
        slashesCounter,
      );
      return;
    }
    if (!staticChild) {
      return;
    }
    n = staticChild;
    i++;
  }
}
