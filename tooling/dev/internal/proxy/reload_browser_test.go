package proxy

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"go.putnami.dev/sdk/extension/chromium"
)

// tabState is what a tab's document shows.
type tabState struct {
	Ready      string `json:"ready"`
	Answer     string `json:"answer"`
	Navigation string `json:"navigation"`
	Visibility string `json:"visibility"`
}

// readTab reads what the tab's document shows. It fails while the tab loads
// a document.
func readTab(tab *chromium.Tab) (tabState, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	const expression = `JSON.stringify({ready: document.readyState, answer: document.getElementById('answer')?.textContent ?? '', ` +
		`navigation: performance.getEntriesByType('navigation')[0]?.type ?? '', visibility: document.visibilityState})`
	var evaluated struct {
		Result struct {
			Value string `json:"value"`
		} `json:"result"`
		ExceptionDetails json.RawMessage `json:"exceptionDetails"`
	}
	params := struct {
		Expression    string `json:"expression"`
		ReturnByValue bool   `json:"returnByValue"`
	}{expression, true}
	if err := tab.Call(ctx, "Runtime.evaluate", params, &evaluated); err != nil {
		return tabState{}, err
	}
	if len(evaluated.ExceptionDetails) > 0 {
		return tabState{}, errors.New(string(evaluated.ExceptionDetails))
	}
	var state tabState
	err := json.Unmarshal([]byte(evaluated.Result.Value), &state)
	return state, err
}

// awaitTab reads the tab until want accepts what it shows, for at most
// reloadWait, and returns the last state it read.
func awaitTab(tab *chromium.Tab, want func(tabState) bool) (tabState, bool) {
	var last tabState
	deadline := time.Now().Add(reloadWait)
	for time.Now().Before(deadline) {
		if state, err := readTab(tab); err == nil {
			if want(state) {
				return state, true
			}
			last = state
		}
		time.Sleep(50 * time.Millisecond)
	}
	return last, false
}

// launchChromium starts a headless Chromium for the test, or skips it on a
// host without one: the headless tests above prove the address on every host.
// A test launches it after its servers, so the browser closes first and no
// open channel holds a server's close.
func launchChromium(t *testing.T) *chromium.Browser {
	t.Helper()
	browserPath, err := chromium.Find("", os.Getenv, exec.LookPath)
	if errors.Is(err, chromium.ErrNotFound) {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	browser, err := chromium.Launch(context.Background(), browserPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = browser.Close() })
	return browser
}

// openTab opens a new tab of browser on url.
func openTab(browser *chromium.Browser, url string) (*chromium.Tab, error) {
	ctx, cancel := context.WithTimeout(context.Background(), reloadWait)
	defer cancel()
	tab, err := browser.NewTab(ctx)
	if err != nil {
		return nil, err
	}
	return tab, tab.Call(ctx, "Page.navigate", struct {
		URL string `json:"url"`
	}{url}, nil)
}

// pageLoaded accepts a tab that finished loading the backend's page.
func pageLoaded(state tabState) bool { return state.Ready == "complete" && state.Answer != "" }

// pageBackend answers each request with a page that shows how many it
// answered.
func pageBackend(t *testing.T) *httptest.Server {
	t.Helper()
	var answers atomic.Int64
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, `<!doctype html><title>page</title><p id="answer">`+strconv.FormatInt(answers.Add(1), 10)+`</p>`)
	}))
	t.Cleanup(backend.Close)
	return backend
}

// Over HTTP/1.1 a browser opens at most six connections to a host, and an
// open events channel holds one. Eight tabs open on one reloading address all
// load, since a hidden tab holds no channel, and a hidden tab reloads once it
// shows again after the member served again.
func TestEightTabsOnOneAddressLoadAndAHiddenOneReloadsWhenShown(t *testing.T) {
	member := reloadingMember(t)
	member.SetBackend(backendPort(t, pageBackend(t)))
	member.Serving()
	browser := launchChromium(t)

	tabs := make([]*chromium.Tab, 8)
	first := make([]string, len(tabs))
	for i := range tabs {
		tab, err := openTab(browser, member.Address()+"/")
		if err != nil {
			t.Fatalf("open tab %d: %v", i, err)
		}
		state, ok := awaitTab(tab, pageLoaded)
		if !ok {
			t.Fatalf("tab %d shows %+v, want its page loaded: the other tabs hold the host's connections", i, state)
		}
		tabs[i], first[i] = tab, state.Answer
	}
	if state, err := readTab(tabs[0]); err != nil || state.Visibility != "hidden" {
		t.Fatalf("the first tab reads %+v (%v), want it hidden behind the last", state, err)
	}

	// The member serves again: the shown tab reloads at once, a hidden one once
	// it shows.
	member.Serving()
	last := len(tabs) - 1
	if state, ok := awaitTab(tabs[last], func(state tabState) bool { return pageLoaded(state) && state.Answer != first[last] }); !ok || state.Navigation != "reload" {
		t.Fatalf("the shown tab reads %+v, want a reload past answer %s", state, first[last])
	}
	ctx, cancel := context.WithTimeout(context.Background(), reloadWait)
	err := browser.Call(ctx, "", "Target.activateTarget", struct {
		TargetID string `json:"targetId"`
	}{tabs[0].TargetID}, nil)
	cancel()
	if err != nil {
		t.Fatal(err)
	}
	if state, ok := awaitTab(tabs[0], func(state tabState) bool { return pageLoaded(state) && state.Answer != first[0] }); !ok || state.Navigation != "reload" {
		t.Fatalf("the first tab, shown again, reads %+v, want a reload past answer %s", state, first[0])
	}
}

// A browser closes an events channel for good when its answer is not the
// stream, as when the front proxy answers 503 while no putnami serve runs. The
// script opens it again, so the page still reloads once the member serves
// again.
func TestAPageWhoseChannelWasRefusedReloadsOnceTheMemberServesAgain(t *testing.T) {
	member := reloadingMember(t)
	member.SetBackend(backendPort(t, pageBackend(t)))
	member.Serving()
	target, err := url.Parse(member.Address())
	if err != nil {
		t.Fatal(err)
	}
	forward := &httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) { r.SetURL(target) }}
	var refused, opened atomic.Int64
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == ReloadEventsPath {
			if refused.Load() == 0 {
				refused.Add(1)
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = io.WriteString(w, `{"error":"no putnami serve runs"}`)
				return
			}
			opened.Add(1)
		}
		forward.ServeHTTP(w, r)
	}))
	t.Cleanup(front.Close)
	browser := launchChromium(t)

	tab, err := openTab(browser, front.URL+"/")
	if err != nil {
		t.Fatal(err)
	}
	state, ok := awaitTab(tab, pageLoaded)
	if !ok {
		t.Fatalf("the tab shows %+v, want its page loaded", state)
	}
	deadline := time.Now().Add(reloadWait)
	for refused.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if refused.Load() == 0 {
		t.Fatal("the page opened no events channel")
	}

	member.Serving()
	if reloaded, ok := awaitTab(tab, func(s tabState) bool { return pageLoaded(s) && s.Answer != state.Answer }); !ok || reloaded.Navigation != "reload" {
		t.Fatalf("the tab reads %+v after %d refused and %d opened channels, want a reload past answer %s",
			reloaded, refused.Load(), opened.Load(), state.Answer)
	}
}
