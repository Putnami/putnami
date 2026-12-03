package chromium

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestATabCarriesItsSessionOverAConnectedPipe drives a scripted peer through
// Connect: a tab attaches in flat mode, its calls carry its session, its
// close closes its target, and Close sends Browser.close.
func TestATabCarriesItsSessionOverAConnectedPipe(t *testing.T) {
	t.Parallel()
	toPeerR, toPeerW := io.Pipe()
	fromPeerR, fromPeerW := io.Pipe()
	defer func() { _ = toPeerW.Close(); _ = fromPeerW.Close() }()
	var mu sync.Mutex
	var calls []message
	go func() {
		reader := newFrameReader(toPeerR)
		for {
			data, err := reader()
			if err != nil {
				return
			}
			var call message
			_ = json.Unmarshal(data, &call)
			mu.Lock()
			calls = append(calls, call)
			mu.Unlock()
			result := map[string]string{}
			switch call.Method {
			case "Target.createTarget":
				result["targetId"] = "target-1"
			case "Target.attachToTarget":
				result["sessionId"] = "session-1"
			}
			answer, _ := json.Marshal(map[string]any{"id": call.ID, "sessionId": call.SessionID, "result": result})
			_, _ = fromPeerW.Write(append(answer, 0))
		}
	}()

	b := Connect(fromPeerR, toPeerW)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	tab, err := b.NewTab(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if tab.TargetID != "target-1" || tab.SessionID != "session-1" {
		t.Fatalf("tab = %+v", tab)
	}
	if err := tab.Call(ctx, "Page.enable", nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := tab.Close(); err != nil {
		t.Fatal(err)
	}
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	var got []string
	for _, call := range calls {
		got = append(got, call.SessionID+" "+call.Method+" "+string(call.Params))
	}
	want := []string{
		` Target.createTarget {"url":"about:blank"}`,
		` Target.attachToTarget {"flatten":true,"targetId":"target-1"}`,
		`session-1 Page.enable `,
		` Target.closeTarget {"targetId":"target-1"}`,
		` Browser.close `,
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("calls:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// TestLaunchDrivesAHeadlessChromium opens a page in the Chromium this machine
// has and reads it back. A machine without a Chromium cannot run it.
func TestLaunchDrivesAHeadlessChromium(t *testing.T) {
	t.Parallel()
	path, err := Find("", os.Getenv, exec.LookPath)
	if err != nil {
		t.Skipf("no Chromium on this machine: %v", err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, "<!doctype html><title>driven</title><p>page</p>")
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	b, err := Launch(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	profile := b.profile.Path()
	tab, err := b.NewTab(ctx)
	if err != nil {
		t.Fatal(err)
	}
	loaded := make(chan struct{}, 1)
	remove := b.Listen(func(ev Event) bool {
		if ev.SessionID == tab.SessionID && ev.Method == "Page.loadEventFired" {
			loaded <- struct{}{}
			return true
		}
		return false
	})
	defer remove()
	if err := tab.Call(ctx, "Page.enable", nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := tab.Call(ctx, "Page.navigate", map[string]any{"url": server.URL}, nil); err != nil {
		t.Fatal(err)
	}
	select {
	case <-loaded:
	case <-ctx.Done():
		t.Fatal("no load event")
	}
	var title struct {
		Result struct {
			Value string `json:"value"`
		} `json:"result"`
	}
	if err := tab.Call(ctx, "Runtime.evaluate", map[string]any{"expression": "document.title", "returnByValue": true}, &title); err != nil {
		t.Fatal(err)
	}
	if title.Result.Value != "driven" {
		t.Fatalf("title = %q", title.Result.Value)
	}
	if err := tab.Close(); err != nil {
		t.Fatal(err)
	}
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(profile); !os.IsNotExist(err) {
		t.Fatalf("the profile %s outlives Close: %v", profile, err)
	}
}
