package cli

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"nestbox/internal/cli/console"
	"nestbox/internal/coretest"
	"nestbox/internal/extension"
	"nestbox/internal/ipc"
)

// paged is an installed extension of interface 2 with a page, whose service says where it is.
func paged(t *testing.T) (console.Env, *[]string) {
	t.Helper()
	env := demo(t, nil)
	writeExtension(t, env.Layout.Home, "dash", `{"interface": 2, "name": "dash", "version": "1.0.0", "brief": "a page",
		"service": {"run": ["sh"], "channel": "stdio"}, "page": {}}`, nil)
	if err := coretest.SaveExtension(env.Layout, "dash", extension.Record{Source: extension.Source{Kind: extension.FromFolder, Address: filepath.Join(env.Layout.Home, "dash")}, ServiceAsked: true}); err != nil {
		t.Fatal(err)
	}
	opened := &[]string{}
	env.Browse = func(url string) error { *opened = append(*opened, url); return nil }
	return env, opened
}

func TestOpenOpensThePageThatTheServiceNames(t *testing.T) {
	env, opened := paged(t)
	run := func(args ...string) (int, string, string) {
		return runDemo(env, append([]string{"dash", "open"}, args...)...)
	}
	stand(env.Layout, "dash", extension.Stand{Service: extension.ServiceNote{State: ipc.StateBackoff}})
	if code, out, errOut := run(); code != 1 || out != "" || errOut != "error: dash has no page now: its background service is not running (backoff)\n" {
		t.Errorf("while it does not run: %d %q %q", code, out, errOut)
	}
	runs := extension.Stand{Service: extension.ServiceNote{State: ipc.StateRunning}}
	stand(env.Layout, "dash", runs)
	if code, _, errOut := run(); code != 1 || !strings.Contains(errOut, "has not said where it is; try again in a moment") {
		t.Errorf("before it said where: %d %q", code, errOut)
	}
	runs.Page = "http://127.0.0.1:8420/"
	stand(env.Layout, "dash", runs)
	if code, out, errOut := run(); code != 0 || out != "http://127.0.0.1:8420/\n" || errOut != "" || len(*opened) != 1 || (*opened)[0] != "http://127.0.0.1:8420/" {
		t.Errorf("%d %q %q, opened %q", code, out, errOut, *opened)
	}
	if code, out, _ := run("--json"); code != 0 || !strings.Contains(out, `"opened": true`) || !strings.Contains(out, `"url": "http://127.0.0.1:8420/"`) {
		t.Errorf("as JSON: %d %s", code, out)
	}
	if code, _, _ := run("now"); code != 2 {
		t.Errorf("with a word more: %d", code)
	}
	*opened = nil
	runs.Page = "https://example.com/"
	stand(env.Layout, "dash", runs)
	if code, out, errOut := run(); code != 0 || out != "https://example.com/\n" || errOut != "This page is not on this computer, so it is not opened.\n" || len(*opened) != 0 {
		t.Errorf("elsewhere: %d %q %q, opened %q", code, out, errOut, *opened)
	}
	runs.Page = "http://127.0.0.1:8420/"
	stand(env.Layout, "dash", runs)
	env.Browse = func(string) error { return errors.New("there is no desktop") }
	if code, out, errOut := run(); code != 0 || out != "http://127.0.0.1:8420/\n" || errOut != "No browser could be opened here: there is no desktop.\n" {
		t.Errorf("without a browser: %d %q %q", code, out, errOut)
	}
	env.FromClaude = func() bool { return true }
	if code, out, _ := run(); code != 3 || out != "" {
		t.Errorf("from a session: %d %q", code, out)
	}
}

func TestOnlyAnExtensionWithAPageHasOpen(t *testing.T) {
	env, _ := paged(t)
	if code, out, _ := runDemo(env, "help", "dash"); code != 0 || !strings.Contains(out, "  dash open  open its page") || !strings.Contains(out, "open its page in the browser") {
		t.Errorf("its help: %d\n%s", code, out)
	}
	if code, _, _ := runDemo(env, "demo", "open"); code != 2 {
		t.Errorf("one without: %d", code)
	}
}
