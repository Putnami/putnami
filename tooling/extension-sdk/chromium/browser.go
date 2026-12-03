// Package chromium drives a headless Chromium over the DevTools pipe. The
// browser reads DevTools calls on its descriptor 3 and writes their answers
// and its events on its descriptor 4, each message one JSON document followed
// by a NUL byte: no network port, no WebSocket and no library.
//
// Find locates the executable, Launch starts it with a fresh profile, and
// Browser.Call, Browser.Listen and Browser.NewTab speak the protocol. Connect
// speaks it over a pipe pair the caller holds, such as a scripted peer in a
// test.
package chromium

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"go.putnami.dev/sdk/extension/scratch"
)

// EnvBrowser names the Chromium executable Find returns when no explicit path
// is given.
const EnvBrowser = "PUTNAMI_BROWSER"

// ErrNotFound is the error Find wraps when this machine has no Chromium.
var ErrNotFound = errors.New("no Chromium found")

// Find returns the Chromium executable: explicit when it is not empty, then
// the value of EnvBrowser, then the Chromium a Playwright installation ships
// at /opt/pw-browsers/chromium or, on macOS, an installed Google Chrome or
// Chromium application, then a Chromium or Chrome on PATH.
func Find(explicit string, getenv func(string) string, lookPath func(string) (string, error)) (string, error) {
	if explicit != "" {
		return explicit, nil
	}
	if env := getenv(EnvBrowser); env != "" {
		return env, nil
	}
	if installed := installedBrowser(); installed != "" {
		return installed, nil
	}
	for _, name := range []string{"chromium", "chromium-browser", "google-chrome", "google-chrome-stable", "chrome"} {
		if path, err := lookPath(name); err == nil {
			return path, nil
		}
	}
	return "", fmt.Errorf("%w: set %s to its path", ErrNotFound, EnvBrowser)
}

// installedBrowser is the first Chromium installed at a well-known place of
// this system, or "" when there is none.
func installedBrowser() string {
	candidates := []string{"/opt/pw-browsers/chromium"}
	if runtime.GOOS == "darwin" {
		candidates = append(candidates, "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
			"/Applications/Chromium.app/Contents/MacOS/Chromium")
	}
	for _, candidate := range candidates {
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate
		}
	}
	return ""
}

// Browser is one Chromium driven over the DevTools pipe.
type Browser struct {
	client *client
	// cmd, profile, stderr and exited are set for a browser Launch started.
	cmd     *exec.Cmd
	profile *scratch.Dir
	stderr  *boundedBuffer
	exited  chan struct{}
}

// Launch starts the Chromium at path, headless, with a fresh profile that
// Close removes, and returns once it answers on its DevTools pipe.
func Launch(ctx context.Context, path string) (*Browser, error) {
	profile, err := scratch.New("putnami-chromium-")
	if err != nil {
		return nil, err
	}
	toBrowserR, toBrowserW, err := os.Pipe()
	if err != nil {
		_ = profile.Remove()
		return nil, err
	}
	fromBrowserR, fromBrowserW, err := os.Pipe()
	if err != nil {
		_ = toBrowserR.Close()
		_ = toBrowserW.Close()
		_ = profile.Remove()
		return nil, err
	}
	// The scratch directory holds its owner lock: the profile is a
	// subdirectory of its own.
	args := []string{"--headless=new", "--remote-debugging-pipe", "--user-data-dir=" + filepath.Join(profile.Path(), "profile"),
		"--no-first-run", "--no-default-browser-check", "--disable-gpu", "--hide-scrollbars", "--mute-audio",
		"--disable-extensions", "--disable-background-networking", "--disable-sync", "--disable-dev-shm-usage",
		"--force-color-profile=srgb", "--font-render-hinting=none"}
	if os.Geteuid() == 0 {
		// Chromium refuses to start its sandbox as root, as in a container.
		args = append(args, "--no-sandbox")
	}
	cmd := exec.Command(path, args...)
	// The browser reads its DevTools input on descriptor 3 and writes its
	// output on descriptor 4.
	cmd.ExtraFiles = []*os.File{toBrowserR, fromBrowserW}
	stderr := &boundedBuffer{limit: 8 << 10}
	cmd.Stderr = stderr
	// Wait returns at most this long after the browser exits, even when a
	// helper process it started still holds its standard error.
	cmd.WaitDelay = 5 * time.Second
	if err := cmd.Start(); err != nil {
		for _, f := range []*os.File{toBrowserR, toBrowserW, fromBrowserR, fromBrowserW} {
			_ = f.Close()
		}
		_ = profile.Remove()
		return nil, fmt.Errorf("start the browser %s: %w", path, err)
	}
	_ = toBrowserR.Close()
	_ = fromBrowserW.Close()
	b := &Browser{client: newClient(fromBrowserR, toBrowserW), cmd: cmd, profile: profile, stderr: stderr, exited: make(chan struct{})}
	go func() {
		_ = cmd.Wait()
		_ = toBrowserW.Close()
		_ = fromBrowserR.Close()
		close(b.exited)
	}()
	start, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := b.Call(start, "", "Browser.getVersion", nil, nil); err != nil {
		_ = b.Close()
		return nil, fmt.Errorf("the browser %s did not answer on its DevTools pipe: %w%s", path, err, b.stderrTail())
	}
	return b, nil
}

// Connect drives the browser at the other end of a DevTools pipe pair the
// caller holds: it reads the browser's output from r and writes calls to w.
// Close sends Browser.close and leaves the pipes to the caller.
func Connect(r io.Reader, w io.Writer) *Browser {
	return &Browser{client: newClient(r, w)}
}

// Call sends method with params in session ("" for the browser target) and
// decodes the answer into result when result is not nil. A browser's error
// answer wraps a *CallError.
func (b *Browser) Call(ctx context.Context, session, method string, params, result any) error {
	return b.client.call(ctx, session, method, params, result)
}

// Listen registers fn for every later event, of every session, until fn
// returns true or remove is called. fn runs on the goroutine that reads the
// pipe: it must return without calling the browser.
func (b *Browser) Listen(fn func(Event) bool) (remove func()) {
	return b.client.listen(fn)
}

// Tab is one page target, attached in flat mode: its calls carry its session.
type Tab struct {
	browser *Browser
	// TargetID is the target the tab is.
	TargetID string
	// SessionID is the session its calls and events carry.
	SessionID string
}

// NewTab opens a blank page target and attaches to it.
func (b *Browser) NewTab(ctx context.Context) (*Tab, error) {
	var target struct {
		TargetID string `json:"targetId"`
	}
	if err := b.Call(ctx, "", "Target.createTarget", map[string]any{"url": "about:blank"}, &target); err != nil {
		return nil, err
	}
	tab := &Tab{browser: b, TargetID: target.TargetID}
	var attached struct {
		SessionID string `json:"sessionId"`
	}
	if err := b.Call(ctx, "", "Target.attachToTarget", map[string]any{"targetId": target.TargetID, "flatten": true}, &attached); err != nil {
		_ = tab.Close()
		return nil, err
	}
	tab.SessionID = attached.SessionID
	return tab, nil
}

// Call sends method with params in the tab's session; see Browser.Call.
func (t *Tab) Call(ctx context.Context, method string, params, result any) error {
	return t.browser.Call(ctx, t.SessionID, method, params, result)
}

// Close closes the tab's target, waiting at most five seconds for the answer.
func (t *Tab) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return t.browser.Call(ctx, "", "Target.closeTarget", map[string]any{"targetId": t.TargetID}, nil)
}

func (b *Browser) stderrTail() string {
	if b.stderr == nil {
		return ""
	}
	text := strings.TrimSpace(b.stderr.String())
	if text == "" {
		return ""
	}
	return "; the browser wrote: " + text
}

// Close asks the browser to close. A browser Launch started is killed when it
// has not exited five seconds later, and its profile is removed.
func (b *Browser) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	_ = b.Call(ctx, "", "Browser.close", nil, nil)
	cancel()
	if b.cmd == nil {
		return nil
	}
	select {
	case <-b.exited:
	case <-time.After(5 * time.Second):
		_ = b.cmd.Process.Kill()
		<-b.exited
	}
	return b.profile.Remove()
}

// boundedBuffer keeps the first limit bytes written to it.
type boundedBuffer struct {
	mu    sync.Mutex
	limit int
	buf   bytes.Buffer
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if room := b.limit - b.buf.Len(); room > 0 {
		if len(p) > room {
			b.buf.Write(p[:room])
		} else {
			b.buf.Write(p)
		}
	}
	return len(p), nil
}

func (b *boundedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}
