package chromium

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestTheClientFramesCallsAndDispatchesAnswersAndEvents runs the client
// against a peer that answers each call out of order and sends an event in
// between.
func TestTheClientFramesCallsAndDispatchesAnswersAndEvents(t *testing.T) {
	t.Parallel()
	toPeerR, toPeerW := io.Pipe()
	fromPeerR, fromPeerW := io.Pipe()
	c := newClient(fromPeerR, toPeerW)
	events := make(chan Event, 4)
	remove := c.listen(func(ev Event) bool { events <- ev; return false })
	defer remove()

	go func() {
		reader := newFrameReader(toPeerR)
		var calls []message
		for len(calls) < 2 {
			data, err := reader()
			if err != nil {
				return
			}
			var msg message
			_ = json.Unmarshal(data, &msg)
			calls = append(calls, msg)
		}
		write := func(v any) {
			data, _ := json.Marshal(v)
			_, _ = fromPeerW.Write(append(data, 0))
		}
		write(map[string]any{"method": "Page.lifecycleEvent", "sessionId": "s", "params": map[string]string{"name": "load"}})
		for i := len(calls) - 1; i >= 0; i-- {
			if calls[i].Method == "Broken.call" {
				write(map[string]any{"id": calls[i].ID, "error": map[string]any{"code": -32601, "message": "not found"}})
				continue
			}
			write(map[string]any{"id": calls[i].ID, "sessionId": calls[i].SessionID, "result": map[string]string{"echo": calls[i].Method}})
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	wg.Add(2)
	var got struct {
		Echo string `json:"echo"`
	}
	var okErr, brokenErr error
	go func() { defer wg.Done(); okErr = c.call(ctx, "s", "Page.enable", nil, &got) }()
	go func() { defer wg.Done(); brokenErr = c.call(ctx, "", "Broken.call", map[string]int{"a": 1}, nil) }()
	wg.Wait()
	if okErr != nil || got.Echo != "Page.enable" {
		t.Fatalf("Page.enable = %q, %v", got.Echo, okErr)
	}
	if brokenErr == nil || !strings.Contains(brokenErr.Error(), "not found (-32601)") {
		t.Fatalf("Broken.call error = %v, want the browser's error", brokenErr)
	}
	var callErr *CallError
	if !errors.As(brokenErr, &callErr) || callErr.Code != -32601 {
		t.Fatalf("Broken.call error = %#v, want a *CallError", brokenErr)
	}
	select {
	case ev := <-events:
		if ev.Method != "Page.lifecycleEvent" || ev.SessionID != "s" {
			t.Fatalf("event = %+v", ev)
		}
	case <-ctx.Done():
		t.Fatal("no event dispatched")
	}
	_ = fromPeerW.Close()
	<-c.done
	if err := c.call(ctx, "", "Browser.close", nil, nil); err == nil || !strings.Contains(err.Error(), "closed its DevTools pipe") {
		t.Fatalf("call after the pipe closed = %v", err)
	}
}

// newFrameReader reads NUL-terminated frames from r.
func newFrameReader(r io.Reader) func() ([]byte, error) {
	var buf bytes.Buffer
	chunk := make([]byte, 4096)
	return func() ([]byte, error) {
		for {
			if i := bytes.IndexByte(buf.Bytes(), 0); i >= 0 {
				frame := append([]byte(nil), buf.Bytes()[:i]...)
				buf.Next(i + 1)
				return frame, nil
			}
			n, err := r.Read(chunk)
			buf.Write(chunk[:n])
			if err != nil {
				return nil, err
			}
		}
	}
}

// TestFindPrefersTheExplicitPathThenTheEnvironmentThenPath walks the browser
// lookup order.
func TestFindPrefersTheExplicitPathThenTheEnvironmentThenPath(t *testing.T) {
	t.Parallel()
	env := func(value string) func(string) string {
		return func(name string) string {
			if name == EnvBrowser {
				return value
			}
			return ""
		}
	}
	none := func(string) (string, error) { return "", exec.ErrNotFound }
	if got, _ := Find("/x/chrome", env("/y/chrome"), none); got != "/x/chrome" {
		t.Fatalf("flag: %q", got)
	}
	if got, _ := Find("", env("/y/chrome"), none); got != "/y/chrome" {
		t.Fatalf("environment: %q", got)
	}
	// A Chromium installed at a well-known place wins over PATH: walk PATH only without one.
	if installed := installedBrowser(); installed != "" {
		t.Logf("PATH lookup not walked: %s is installed", installed)
	} else {
		onPath := func(name string) (string, error) {
			if name == "google-chrome" {
				return "/usr/bin/google-chrome", nil
			}
			return "", exec.ErrNotFound
		}
		if got, _ := Find("", env(""), onPath); got != "/usr/bin/google-chrome" {
			t.Fatalf("path: %q", got)
		}
		if _, err := Find("", env(""), none); !errors.Is(err, ErrNotFound) || !strings.Contains(err.Error(), EnvBrowser) {
			t.Fatalf("none: %v", err)
		}
	}
}
