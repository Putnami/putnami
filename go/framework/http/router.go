// Package http provides the HTTP server, trie-based router, request context,
// middleware chain, endpoint builder, and response helpers for the Putnami
// Go framework.
package http

import (
	"fmt"
	"strings"
)

// Router is a trie-based HTTP route matcher with support for path parameters,
// named catch-alls, and content negotiation.
type Router[T any] struct {
	root *trieNode[T]
	// static holds the node of every pattern without a parameter or a
	// trailing slash, by pattern: a path equal to such a pattern reaches that
	// node through the trie too, since the trie tries static segments first.
	static map[string]*trieNode[T]
}

// NewRouter creates a new empty router.
func NewRouter[T any]() *Router[T] {
	return &Router[T]{
		root:   &trieNode[T]{},
		static: make(map[string]*trieNode[T]),
	}
}

// Add registers a handler at the given route pattern.
//
// Supported patterns:
//
//	/users                          exact match
//	/users/{id}                     single-segment path parameter (no slashes)
//	/files/{path...}                catch-all parameter (captures one or more
//	                                segments, slashes included). May appear at
//	                                the end of the pattern or before a fixed
//	                                suffix, e.g. /{module...}/-/blobs/upload.
//	                                Fixed-suffix routes win over a bare catch-all
//	                                registered at the same position, so /{m...}
//	                                never shadows /{m...}/@latest.
//
// A bare "*" segment (the removed anonymous wildcard) panics with migration
// guidance: silently storing it as a literal would register a route that never
// matches.
func (r *Router[T]) Add(pattern string, handler T) {
	node := r.root
	parts := splitPath(pattern)

	for _, part := range parts {
		if part == "*" {
			panic("anonymous wildcard removed; use {name...}")
		}

		if len(part) > 2 && part[0] == '{' && part[len(part)-1] == '}' {
			paramName := part[1 : len(part)-1]
			if strings.HasSuffix(paramName, "...") {
				paramName = paramName[:len(paramName)-3]
				if paramName == "" {
					panic(fmt.Sprintf("http.Router: catch-all param requires a name in pattern %q", pattern))
				}
				if node.catchAllChild == nil {
					node.catchAllChild = &trieNode[T]{paramName: paramName}
				} else if node.catchAllChild.paramName != paramName {
					panic(fmt.Sprintf("http.Router: conflicting catch-all param names %q and %q at the same position", node.catchAllChild.paramName, paramName))
				}
				node = node.catchAllChild
				continue
			}
			if node.paramChild == nil {
				node.paramChild = &trieNode[T]{paramName: paramName}
			}
			node = node.paramChild
			continue
		}

		// A static segment is one child, keyed by the whole segment: "/health"
		// (one segment) and "/hea/lth" (two) never share a node.
		child, ok := node.children[part]
		if !ok {
			if node.children == nil {
				node.children = make(map[string]*trieNode[T])
			}
			child = &trieNode[T]{}
			node.children[part] = child
		}
		node = child
	}

	if len(node.handlers) > 0 {
		panic(fmt.Sprintf("http.Router: duplicate route registration for pattern %q", pattern))
	}
	node.handlers = append(node.handlers, handler)
	node.pattern = pattern
	if !strings.Contains(pattern, "{") && !strings.HasSuffix(pattern, "/") {
		r.static[pattern] = node
	}
}

// lookup finds handlers matching the given path, extracting any path parameters.
// Returns nil if no match is found.
func (r *Router[T]) lookup(path string) *routeMatch[T] {
	match, ok := r.find(path)
	if !ok {
		return nil
	}
	return &match
}

// find matches path like lookup, and returns the match by value.
func (r *Router[T]) find(path string) (routeMatch[T], bool) {
	if node, ok := r.static[path]; ok {
		return routeMatch[T]{Handlers: node.handlers, Pattern: node.pattern}, true
	}
	// "//" is the root with a trailing slash: an empty first segment stands
	// for the root itself, so the root's own handlers answer it first.
	if path == "//" && len(r.root.handlers) > 0 {
		return routeMatch[T]{Handlers: r.root.handlers, Pattern: r.root.pattern}, true
	}
	var params map[string]string
	var segments [8]string
	node := r.match(r.root, appendSegments(segments[:0], path), &params)
	if node == nil || len(node.handlers) == 0 {
		return routeMatch[T]{}, false
	}
	return routeMatch[T]{
		Handlers: node.handlers,
		Params:   params,
		Pattern:  node.pattern,
	}, true
}

// Routes returns all registered route patterns.
func (r *Router[T]) Routes() []string {
	var routes []string
	r.root.collectRoutes(&routes)
	return routes
}

// wrapAll applies a transformation function to all registered handlers in-place.
func (r *Router[T]) wrapAll(fn func(T) T) {
	r.root.wrapHandlers(fn)
}

// routeMatch holds the result of a successful route match.
type routeMatch[T any] struct {
	Handlers []T
	Params   map[string]string
	Pattern  string
}

// --- trie implementation ---

type trieNode[T any] struct {
	// children holds the static segments that follow this node, by segment.
	children      map[string]*trieNode[T]
	paramChild    *trieNode[T]
	catchAllChild *trieNode[T]
	handlers      []T
	pattern       string
	paramName     string
}

func (n *trieNode[T]) wrapHandlers(fn func(T) T) {
	for i, h := range n.handlers {
		n.handlers[i] = fn(h)
	}
	for _, child := range n.children {
		child.wrapHandlers(fn)
	}
	if n.paramChild != nil {
		n.paramChild.wrapHandlers(fn)
	}
	if n.catchAllChild != nil {
		n.catchAllChild.wrapHandlers(fn)
	}
}

func (n *trieNode[T]) collectRoutes(routes *[]string) {
	if n.pattern != "" && len(n.handlers) > 0 {
		*routes = append(*routes, n.pattern)
	}
	for _, child := range n.children {
		child.collectRoutes(routes)
	}
	if n.paramChild != nil {
		n.paramChild.collectRoutes(routes)
	}
	if n.catchAllChild != nil {
		n.catchAllChild.collectRoutes(routes)
	}
}

func (r *Router[T]) match(node *trieNode[T], parts []string, params *map[string]string) *trieNode[T] {
	if len(parts) == 0 {
		if len(node.handlers) > 0 {
			return node
		}
		return nil
	}

	part := parts[0]
	remaining := parts[1:]

	// Try exact static match first
	if child, ok := node.children[part]; ok {
		if result := r.matchRemaining(child, remaining, params); result != nil {
			return result
		}
	}

	// Try parameter match
	if node.paramChild != nil {
		if *params == nil {
			*params = make(map[string]string)
		}
		(*params)[node.paramChild.paramName] = part
		if result := r.matchRemaining(node.paramChild, remaining, params); result != nil {
			return result
		}
		delete(*params, node.paramChild.paramName)
	}

	// Try catch-all match. The catch-all greedily consumes one or more segments,
	// then matches the remaining suffix against the catch-all's subtree. Routes
	// with a fixed suffix (/{m...}/@v/list) are more specific than the bare
	// terminal (/{m...}), so every suffix split is tried first — longest capture
	// first, backing off one segment at a time — and only when no suffix route
	// matches may the terminal consume the whole path. Terminal-first ordering
	// would let a registered bare catch-all shadow its sibling suffix routes,
	// making them unreachable.
	//
	// The capture for the longest prefix (take == len(all)) is the full join of
	// all remaining segments; every shorter candidate is a prefix of it that
	// drops one trailing "/segment" chunk. Joining once and trimming the tail by
	// byte length per back-off makes each candidate O(1) (a sub-string re-slice,
	// no new allocation) instead of re-running strings.Join — turning the
	// back-tracking loop from O(n²) into O(n) in the path length while keeping
	// the captured value byte-identical to strings.Join(all[:take], "/").
	if node.catchAllChild != nil {
		all := parts
		paramName := node.catchAllChild.paramName
		if *params == nil {
			*params = make(map[string]string)
		}
		// full == strings.Join(all[:take], "/") for take == len(all).
		full := strings.Join(all, "/")
		if node.catchAllChild.hasSuffix() {
			joined := full
			for take := len(all) - 1; take >= 1; take-- {
				// Drop the last segment (and its leading "/") to derive this
				// take's capture from the previous one.
				joined = joined[:len(joined)-len(all[take])-1]
				(*params)[paramName] = joined
				// The catch-all consumed all[:take]; match the fixed suffix
				// all[take:] from the catch-all's own children.
				if result := r.match(node.catchAllChild, all[take:], params); result != nil {
					return result
				}
			}
		}
		(*params)[paramName] = full
		if result := r.match(node.catchAllChild, nil, params); result != nil {
			return result
		}
		delete(*params, paramName)
	}

	return nil
}

// matchRemaining continues from the node reached at the end of the current
// segment (end). Static children are keyed by whole segments, so a path with
// a different segmentation but identical bytes (e.g. "/hea/lth") cannot reach
// a handler registered for another segmentation ("/health").
func (r *Router[T]) matchRemaining(end *trieNode[T], remaining []string, params *map[string]string) *trieNode[T] {
	if len(remaining) == 0 {
		return r.match(end, remaining, params)
	}
	// A single trailing empty segment means the request path ended in "/"
	// (splitPath("/v2/") == {"v2", ""}). Treat that trailing slash as
	// optional so "/v2/" reaches a handler registered for "/v2" — the
	// conventional trailing-slash tolerance every OCI/Docker client and most
	// HTTP routers assume (the OCI Distribution base endpoint is literally
	// "/v2/"). This does not weaken the segmentation guard against path
	// confusion: that guard only concerns interior segments that carry
	// bytes, never a trailing empty one.
	if len(remaining) == 1 && remaining[0] == "" {
		if result := r.match(end, remaining[1:], params); result != nil {
			return result
		}
	}
	return r.match(end, remaining, params)
}

// hasSuffix reports whether a route continues past n, so a catch-all at n
// must try the splits that leave a suffix for it.
func (n *trieNode[T]) hasSuffix() bool {
	return len(n.children) > 0 || n.paramChild != nil || n.catchAllChild != nil
}

// splitPath splits a URL path into its segments, without its leading "/".
func splitPath(path string) []string {
	return appendSegments(nil, path)
}

// appendSegments appends the "/"-separated segments of path, without its
// leading "/", to dst. A caller that passes a stack array's slice splits a
// path of up to that many segments without allocating.
func appendSegments(dst []string, path string) []string {
	path = strings.TrimPrefix(path, "/")
	if path == "" {
		return dst
	}
	for {
		idx := strings.IndexByte(path, '/')
		if idx < 0 {
			return append(dst, path)
		}
		dst = append(dst, path[:idx])
		path = path[idx+1:]
	}
}
