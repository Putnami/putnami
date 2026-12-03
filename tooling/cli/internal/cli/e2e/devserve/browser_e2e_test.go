//go:build unix

package devserve

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"go.putnami.dev/sdk/extension/chromium"
	"go.putnami.dev/tooling/cli/internal/fixtureproc"
	"go.putnami.dev/tooling/cli/internal/repotest"
)

// TestServeReloadsThePageABrowserHoldsOpenAfterAnEdit opens /app's page in a
// headless Chromium through the front proxy, changes /app's files, and waits
// for the page to show the new serve step's pid: the page reloads by itself,
// and the test never navigates again (ADR 0006 of @putnami/dev). A host
// without a Chromium skips it; the headless tests of @putnami/dev's member
// address and serve-up prove the reload on every host.
func TestServeReloadsThePageABrowserHoldsOpenAfterAnEdit(t *testing.T) {
	repotest.Require(t)
	requireFixtureTools(t)
	browserPath, err := chromium.Find("", os.Getenv, exec.LookPath)
	if errors.Is(err, chromium.ErrNotFound) {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	cli := fixtureproc.CLI(t)
	root := newFixture(t, runtimeFor(t))
	home, starts := t.TempDir(), t.TempDir()

	s := serve(t, cli, root, home, starts, "app")
	first := strconv.Itoa(awaitPID(t, s.start.address("/devserve/app"), 0, s))
	front := strings.TrimSuffix(s.start.Data.Front, "/")
	if front == "" {
		t.Fatalf("the start document names no front proxy:\n%s", s.stdout.String())
	}
	url := "http://app.localhost:" + front[strings.LastIndex(front, ":")+1:] + "/"

	browser, err := chromium.Launch(context.Background(), browserPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = browser.Close() })
	tab, err := openTab(browser, url)
	if err != nil {
		t.Fatal(err)
	}
	if shown, ok := awaitPage(tab, time.Minute, s, func(p shownPage) bool { return p.PID == first }); !ok {
		t.Fatalf("%s shows %+v, want the pid %s\nstderr:\n%s", url, shown, first, s.stderr.String())
	}

	// A change to /app's files restarts its serve step; the open page shows
	// the new one once it reloads.
	var shown shownPage
	for attempt := 0; ; attempt++ {
		if attempt == 6 {
			t.Fatalf("the page open on %s still shows %+v after 6 changes to app/src, want a pid other than %s\nstderr:\n%s",
				url, shown, first, s.stderr.String())
		}
		writeFixtureFile(t, root, "devserve/app/src/change-"+strconv.Itoa(attempt)+".txt", "change\n")
		var ok bool
		if shown, ok = awaitPage(tab, 20*time.Second, s, func(p shownPage) bool { return p.PID != "" && p.PID != first }); ok {
			break
		}
	}
	if shown.Navigation != "reload" {
		t.Errorf("the page shows the pid %s after a %q navigation, want a reload", shown.PID, shown.Navigation)
	}
}

// openTab opens a tab on url.
func openTab(browser *chromium.Browser, url string) (*chromium.Tab, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	tab, err := browser.NewTab(ctx)
	if err != nil {
		return nil, err
	}
	var navigated struct {
		ErrorText string `json:"errorText"`
	}
	if err := tab.Call(ctx, "Page.navigate", struct {
		URL string `json:"url"`
	}{url}, &navigated); err != nil {
		return nil, err
	}
	if navigated.ErrorText != "" {
		return nil, errors.New("navigate to " + url + ": " + navigated.ErrorText)
	}
	return tab, nil
}

// shownPage is what the tab's document shows: the pid of the serve step that
// answered it, and the type of the navigation that loaded it.
type shownPage struct {
	PID        string `json:"pid"`
	Navigation string `json:"navigation"`
}

// readPage reads what the tab's document shows. It fails while the tab loads
// a document.
func readPage(tab *chromium.Tab) (shownPage, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var evaluated struct {
		Result struct {
			Value string `json:"value"`
		} `json:"result"`
		ExceptionDetails json.RawMessage `json:"exceptionDetails"`
	}
	const expression = `JSON.stringify({pid: document.getElementById('pid')?.textContent ?? '', ` +
		`navigation: performance.getEntriesByType('navigation')[0]?.type ?? ''})`
	params := struct {
		Expression    string `json:"expression"`
		ReturnByValue bool   `json:"returnByValue"`
	}{expression, true}
	if err := tab.Call(ctx, "Runtime.evaluate", params, &evaluated); err != nil {
		return shownPage{}, err
	}
	if len(evaluated.ExceptionDetails) > 0 {
		return shownPage{}, errors.New(string(evaluated.ExceptionDetails))
	}
	var page shownPage
	err := json.Unmarshal([]byte(evaluated.Result.Value), &page)
	return page, err
}

// awaitPage reads the tab until want accepts what it shows, within limit or
// until the system exits. It returns the last page it read.
func awaitPage(tab *chromium.Tab, limit time.Duration, s *system, want func(shownPage) bool) (shownPage, bool) {
	var last shownPage
	deadline := time.Now().Add(limit)
	for time.Now().Before(deadline) && len(s.done) == 0 {
		if page, err := readPage(tab); err == nil {
			if want(page) {
				return page, true
			}
			last = page
		}
		time.Sleep(100 * time.Millisecond)
	}
	return last, false
}
