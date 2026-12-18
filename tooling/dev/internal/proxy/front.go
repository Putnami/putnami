package proxy

import (
	"context"
	"encoding/json"
	"html/template"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// Member states the index shows.
const (
	StateStarting = "starting"
	StateReady    = "ready"
	StateDown     = "down"
	StateExcluded = "excluded"
)

// localhostSuffix ends every name the front proxy routes.
const localhostSuffix = ".localhost"

// Entry is one member the front proxy knows.
type Entry struct {
	ProjectID string `json:"projectId"`
	Path      string `json:"path"`
	Names     Names  `json:"names"`
	// Address is the member's stable address, http://127.0.0.1:<member port>.
	Address string `json:"address"`
	// State is one of the State constants.
	State string `json:"state"`
	// Command starts an excluded project on its address.
	Command string `json:"command,omitempty"`
}

// indexEntry is one row of the index: an Entry and its front URLs.
type indexEntry struct {
	Entry
	URLs []string `json:"urls,omitempty"`
}

// Index is what the front proxy answers at its root and for an unknown name.
type Index struct {
	// Unknown is the name that matched no member, empty at the root.
	Unknown string       `json:"unknown,omitempty"`
	Members []indexEntry `json:"members"`
}

// Front is a worktree's front proxy: one listener on 127.0.0.1 that routes by
// Host to the members' addresses.
type Front struct {
	server  *server
	reverse *httputil.ReverseProxy

	mu      sync.RWMutex
	entries []Entry
	routes  map[string]int
}

// ListenFront opens the front proxy on 127.0.0.1:port (0 picks an ephemeral
// port), and on [::1]:port where the machine has an IPv6 loopback, with
// entries.
func ListenFront(port int, entries []Entry) (*Front, error) {
	f := &Front{}
	f.reverse = &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			target, _ := r.In.Context().Value(backendKey{}).(*url.URL)
			r.SetURL(target)
			r.Out.Host = r.In.Host
		},
		ErrorHandler: unreachable,
	}
	f.SetEntries(entries)
	srv, err := listen("front", port, f)
	if err != nil {
		return nil, err
	}
	f.server = srv
	return f, nil
}

// Port is the front port.
func (f *Front) Port() int { return f.server.port }

// URL is the index's URL.
func (f *Front) URL() string { return localhostURL(f.server.port) }

// SetEntries replaces the members the front proxy knows.
func (f *Front) SetEntries(entries []Entry) {
	entries = slices.Clone(entries)
	slices.SortFunc(entries, func(a, b Entry) int { return strings.Compare(a.ProjectID, b.ProjectID) })
	routes := map[string]int{}
	for i, entry := range entries {
		for _, name := range []string{entry.Names.Full, entry.Names.Short} {
			if name != "" {
				routes[name] = i
			}
		}
	}
	f.mu.Lock()
	f.entries = entries
	f.routes = routes
	f.mu.Unlock()
}

// SetState changes the state of one member; an unknown project is ignored.
func (f *Front) SetState(projectID, state string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.entries {
		if f.entries[i].ProjectID == projectID {
			f.entries[i].State = state
		}
	}
}

// Index is the index the front proxy answers now.
func (f *Front) Index() Index {
	f.mu.RLock()
	defer f.mu.RUnlock()
	index := Index{Members: make([]indexEntry, 0, len(f.entries))}
	for _, entry := range f.entries {
		index.Members = append(index.Members, indexEntry{Entry: entry, URLs: entry.Names.URLs(f.port())})
	}
	return index
}

func (f *Front) port() int {
	if f.server == nil {
		return 0
	}
	return f.server.port
}

// Close stops accepting, lets in-flight requests finish briefly, then cuts
// the rest.
func (f *Front) Close(ctx context.Context) error { return f.server.close(ctx) }

func (f *Front) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	host := requestHost(r.Host)
	if host == "localhost" || host == "127.0.0.1" || host == "::1" {
		if r.URL.Path == "/" {
			f.writeIndex(w, r, http.StatusOK, "")
			return
		}
		f.writeIndex(w, r, http.StatusNotFound, "")
		return
	}
	name, ok := strings.CutSuffix(host, localhostSuffix)
	if !ok || name == "" {
		// A host outside localhost reads nothing: a page of another origin
		// that rebinds its name to the loopback learns no project.
		http.Error(w, "unknown host", http.StatusMisdirectedRequest)
		return
	}
	f.mu.RLock()
	i, found := f.routes[name]
	var address string
	if found {
		address = f.entries[i].Address
	}
	f.mu.RUnlock()
	if !found {
		f.writeIndex(w, r, http.StatusNotFound, name)
		return
	}
	target, err := url.Parse(address)
	if err != nil || address == "" {
		writeUnavailable(w, BackendUnreachableBody)
		return
	}
	f.reverse.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), backendKey{}, target)))
}

// requestHost is the lowercased host of a Host header, without its port or a
// trailing dot.
func requestHost(hostport string) string {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	return strings.TrimSuffix(strings.ToLower(host), ".")
}

func (f *Front) writeIndex(w http.ResponseWriter, r *http.Request, status int, unknown string) {
	index := f.Index()
	index.Unknown = unknown
	w.Header().Set("Cache-Control", "no-store")
	if strings.Contains(r.Header.Get("Accept"), "application/json") {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(index)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_ = indexPage.Execute(w, index)
}

func localhostURL(port int) string {
	return "http://localhost:" + strconv.Itoa(port) + "/"
}

func nameURL(name string, port int) string {
	return "http://" + name + localhostSuffix + ":" + strconv.Itoa(port) + "/"
}

var indexPage = template.Must(template.New("index").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><title>putnami serve</title></head>
<body>
<h1>putnami serve</h1>
{{if .Unknown}}<p>No member is named <code>{{.Unknown}}</code>.</p>{{end}}
<table>
<thead><tr><th>Project</th><th>Names</th><th>Address</th><th>State</th><th>Notes</th></tr></thead>
<tbody>
{{range .Members}}<tr>
<td>{{.ProjectID}}<br><code>{{.Path}}</code></td>
<td>{{range .URLs}}<a href="{{.}}">{{.}}</a><br>{{end}}</td>
<td><code>{{.Address}}</code></td>
<td>{{.State}}</td>
<td>{{with .Names.FullWithheld}}No full name: {{.}}.<br>{{end}}{{with .Names.ShortSharedWith}}No short name: shared with {{range $i, $p := .}}{{if $i}}, {{end}}{{$p}}{{end}}.<br>{{end}}{{with .Command}}Start it with <code>{{.}}</code>{{end}}</td>
</tr>
{{end}}</tbody>
</table>
</body></html>
`))
