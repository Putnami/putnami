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
	root *trieNode
	// static holds the node of every pattern without a parameter or a
	// trailing slash, by pattern: a path equal to such a pattern reaches that
	// node through the trie too, since the trie tries static segments first.
	static map[string]*trieNode
	// handlers holds the handlers of each route, by its node's route number
	// minus one.
	handlers [][]T
}

// NewRouter creates a new empty router.
func NewRouter[T any]() *Router[T] {
	return &Router[T]{
		root:   &trieNode{},
		static: make(map[string]*trieNode),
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
					node.catchAllChild = &trieNode{paramName: paramName}
				} else if node.catchAllChild.paramName != paramName {
					panic(fmt.Sprintf("http.Router: conflicting catch-all param names %q and %q at the same position", node.catchAllChild.paramName, paramName))
				}
				node = node.catchAllChild
				continue
			}
			if node.paramChild == nil {
				node.paramChild = &trieNode{paramName: paramName}
			}
			node = node.paramChild
			continue
		}

		// A static segment is one child, keyed by the whole segment: "/health"
		// (one segment) and "/hea/lth" (two) never share a node.
		child, ok := node.children[part]
		if !ok {
			if node.children == nil {
				node.children = make(map[string]*trieNode)
			}
			child = &trieNode{}
			node.children[part] = child
		}
		node = child
	}

	if node.route != 0 {
		panic(fmt.Sprintf("http.Router: duplicate route registration for pattern %q", pattern))
	}
	r.handlers = append(r.handlers, []T{handler})
	node.route = len(r.handlers)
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

// find matches path like lookup, and returns the match by value, its first
// parameters held in the match itself.
func (r *Router[T]) find(path string) (routeMatch[T], bool) {
	if node, ok := r.static[path]; ok {
		return routeMatch[T]{Handlers: r.handlers[node.route-1], Pattern: node.pattern}, true
	}
	// "//" is the root with a trailing slash: an empty first segment stands
	// for the root itself, so the root's own handlers answer it first.
	if path == "//" && r.root.route != 0 {
		return routeMatch[T]{Handlers: r.handlers[r.root.route-1], Pattern: r.root.pattern}, true
	}
	var segments [8]string
	var m routeMatch[T]
	node := matchNode(r.root, appendSegments(segments[:0], path), &m.captured)
	if node == nil {
		return routeMatch[T]{}, false
	}
	m.Handlers = r.handlers[node.route-1]
	m.Pattern = node.pattern
	return m, true
}

// Routes returns all registered route patterns.
func (r *Router[T]) Routes() []string {
	var routes []string
	r.root.collectRoutes(&routes)
	return routes
}

// wrapAll applies a transformation function to all registered handlers in-place.
func (r *Router[T]) wrapAll(fn func(T) T) {
	for _, handlers := range r.handlers {
		for i, h := range handlers {
			handlers[i] = fn(h)
		}
	}
}

// routeMatch holds the result of a successful route match.
type routeMatch[T any] struct {
	Handlers []T
	Pattern  string
	captured paramStack
}

// params returns the parameters the match captured.
func (m *routeMatch[T]) params() []routeParam {
	return m.captured.params()
}

// param returns the value the match captured for the parameter name, or ""
// when it captured none.
func (m *routeMatch[T]) param(name string) string {
	return paramValue(m.params(), name)
}

// paramStack holds the parameters a match captures, in pattern order: the
// first ones in the stack itself, all of them on the heap once they do not
// fit. A match that backs off truncates it.
type paramStack struct {
	inline [2]routeParam
	more   []routeParam
	n      int
}

// push adds a parameter after the n the stack holds.
func (s *paramStack) push(name, value string) {
	if s.more == nil && s.n < len(s.inline) {
		s.inline[s.n] = routeParam{name: name, value: value}
		s.n++
		return
	}
	if s.more == nil {
		s.more = append(make([]routeParam, 0, 2*len(s.inline)), s.inline[:s.n]...)
	}
	s.more = append(s.more[:s.n], routeParam{name: name, value: value})
	s.n++
}

// setValue sets the value of the parameter at index i.
func (s *paramStack) setValue(i int, value string) {
	if s.more != nil {
		s.more[i].value = value
		return
	}
	s.inline[i].value = value
}

// params returns the parameters the stack holds.
func (s *paramStack) params() []routeParam {
	if s.more != nil {
		return s.more[:s.n]
	}
	return s.inline[:s.n]
}

// routeParam is a path parameter a match captured: its name in the pattern and
// its value in the path.
type routeParam struct {
	name  string
	value string
}

// paramValue returns the value of the last parameter named name in params, or
// "" when params has none by that name: a pattern that names a parameter twice
// answers the value it captured last.
func paramValue(params []routeParam, name string) string {
	for i := len(params) - 1; i >= 0; i-- {
		if params[i].name == name {
			return params[i].value
		}
	}
	return ""
}

// --- trie implementation ---

// trieNode is a node of the route trie. Its route numbers the handlers of the
// pattern that ends at it in Router.handlers, from 1; 0 means no pattern ends
// at it.
type trieNode struct {
	// children holds the static segments that follow this node, by segment.
	children      map[string]*trieNode
	paramChild    *trieNode
	catchAllChild *trieNode
	route         int
	pattern       string
	paramName     string
}

func (n *trieNode) collectRoutes(routes *[]string) {
	if n.pattern != "" && n.route != 0 {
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

// matchNode matches parts from node and returns the node a pattern ends at,
// or nil. It pushes the parameters it captures on params, and leaves params as
// it found them when it returns nil.
func matchNode(node *trieNode, parts []string, params *paramStack) *trieNode {
	if len(parts) == 0 {
		if node.route != 0 {
			return node
		}
		return nil
	}

	part := parts[0]
	remaining := parts[1:]

	// Try exact static match first
	if child, ok := node.children[part]; ok {
		if result := matchRemaining(child, remaining, params); result != nil {
			return result
		}
	}

	// Try parameter match
	if node.paramChild != nil {
		at := params.n
		params.push(node.paramChild.paramName, part)
		if result := matchRemaining(node.paramChild, remaining, params); result != nil {
			return result
		}
		params.n = at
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
		at := params.n
		params.push(node.catchAllChild.paramName, "")
		// full == strings.Join(all[:take], "/") for take == len(all).
		full := strings.Join(all, "/")
		if node.catchAllChild.hasSuffix() {
			joined := full
			for take := len(all) - 1; take >= 1; take-- {
				// Drop the last segment (and its leading "/") to derive this
				// take's capture from the previous one.
				joined = joined[:len(joined)-len(all[take])-1]
				params.setValue(at, joined)
				// The catch-all consumed all[:take]; match the fixed suffix
				// all[take:] from the catch-all's own children.
				if result := matchNode(node.catchAllChild, all[take:], params); result != nil {
					return result
				}
			}
		}
		params.setValue(at, full)
		if result := matchNode(node.catchAllChild, nil, params); result != nil {
			return result
		}
		params.n = at
	}

	return nil
}

// matchRemaining continues from the node reached at the end of the current
// segment (end). Static children are keyed by whole segments, so a path with
// a different segmentation but identical bytes (e.g. "/hea/lth") cannot reach
// a handler registered for another segmentation ("/health").
func matchRemaining(end *trieNode, remaining []string, params *paramStack) *trieNode {
	if len(remaining) == 0 {
		return matchNode(end, remaining, params)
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
		if result := matchNode(end, remaining[1:], params); result != nil {
			return result
		}
	}
	return matchNode(end, remaining, params)
}

// hasSuffix reports whether a route continues past n, so a catch-all at n
// must try the splits that leave a suffix for it.
func (n *trieNode) hasSuffix() bool {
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
