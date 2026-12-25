package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/cli/console"
	"nestbox/internal/clocktest"
	"nestbox/internal/decl"
)

// updateClient answers update with the nestbox part's state.
type updateClient string

func (c updateClient) Call(api.Request) (api.Response, error) {
	if c == "" {
		return api.Response{}, &api.Error{Code: "warden_down", Exit: api.ExitWardenDown}
	}
	return api.Response{OK: true, Data: json.RawMessage(`{"parts":[{"module":"selfupdate","key":"nestbox","state":` + string(c) + `}]}`)}, nil
}

func versionDecls() []*decl.Decl {
	d := decl.New("app")
	d.Command(decl.Command{Name: "version", Brief: "show nestbox's version", Synopsis: "nestbox version [--json]",
		Kind: decl.CommandQuery, NoFields: true})
	return []*decl.Decl{d}
}

func TestVersionTellsOfASwitchToANewerVersionOnly(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, state, own, want string
	}{
		{"on trial", `{"switching_to":"0.2.3","switching_done_at":"2026-12-19T14:20:00Z"}`, "0.2.2", "nestbox 0.2.2 (0.2.3 switching, done about 14:20)\n"},
		{"waiting", `{"switching_to":"0.2.3","switching_done_at":""}`, "0.2.2", "nestbox 0.2.2 (0.2.3 switching, waiting for idle folders)\n"},
		{"none", `{"switching_to":"","switching_done_at":""}`, "0.2.2", "nestbox 0.2.2\n"},
		{"an older warden", `{"mode":"auto"}`, "0.2.2", "nestbox 0.2.2\n"},
		{"the new version itself", `{"switching_to":"0.2.3","switching_done_at":""}`, "0.2.3", "nestbox 0.2.3\n"},
		{"a newer one", `{"switching_to":"0.2.3","switching_done_at":""}`, "0.2.4", "nestbox 0.2.4\n"},
		{"another version still runs", `{"version":"0.2.3","switching_to":"","switching_done_at":"","other_version_in":["entry","web"]}`, "0.2.3",
			"nestbox 0.2.3 (another version still runs in entry, web)\n"},
		{"the command is not of the version that runs", `{"version":"0.2.4","switching_to":"","switching_done_at":"","other_version_in":["web"]}`,
			"0.2.3", "nestbox 0.2.3\n"},
		{"while switching", `{"switching_to":"0.2.3","switching_done_at":"","other_version_in":["web"]}`, "0.2.2",
			"nestbox 0.2.2 (0.2.3 switching, waiting for idle folders)\n"},
		{"no warden", "", "0.2.2", "nestbox 0.2.2\n"},
	} {
		var out, errb bytes.Buffer
		code := Run(console.Env{Decls: versionDecls(), Client: updateClient(c.state), Stdout: &out, Stderr: &errb, Zone: time.UTC,
			Version: c.own}, []string{"version"})
		if code != 0 || out.String() != c.want || errb.Len() != 0 {
			t.Errorf("%s: exit %d, %q, %q; want %q", c.name, code, out.String(), errb.String(), c.want)
		}
	}
}

// A nestbox that would switch to this one runs its version --json first and
// reads words by that name, and the release's check reads the first two.
func TestVersionInJSONKeepsWhatAnEarlierVersionReads(t *testing.T) {
	t.Parallel()
	d := decl.New("app")
	d.Command(decl.Command{Name: "version", Synopsis: "nestbox version [--json]", Kind: decl.CommandQuery, JSON: VersionForm{}},
		decl.Command{Name: "folders", Kind: decl.CommandInternal})
	const whole = `{"version":"0.2.3","test":false,"words":[%s],"switching_to":"","switching_done_at":"","other_version_in":[],"schema":1}`
	for args, want := range map[string]string{
		"version --json":                  whole,
		"version --json --verbose":        whole,
		"version --json --fields version": `{"version":"0.2.3","schema":1}`,
	} {
		words := ownWords(console.NewTable([]*decl.Decl{d}))
		all, _ := json.Marshal(words)
		want = strings.ReplaceAll(want, "%s", strings.Trim(string(all), "[]"))
		var out, errb bytes.Buffer
		if code := Run(console.Env{Decls: []*decl.Decl{d}, Client: updateClient(""), Stdout: &out, Stderr: &errb, Version: "0.2.3"},
			strings.Fields(args)); code != 0 || strings.TrimSpace(out.String()) != want {
			t.Errorf("%s: exit %d, %q\n%s\nwant\n%s", args, code, errb.String(), out.String(), want)
		}
		if len(words) == 0 {
			t.Error("no words")
		}
	}
}

// silentClient never answers.
type silentClient struct{}

func (silentClient) Call(api.Request) (api.Response, error) { select {} }

func TestVersionDoesNotWaitForAWardenThatDoesNotAnswer(t *testing.T) {
	t.Parallel()
	clk := clocktest.New(time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC))
	var out bytes.Buffer
	done := make(chan int, 1)
	go func() {
		done <- Run(console.Env{Decls: versionDecls(), Client: silentClient{}, Stdout: &out, Stderr: &bytes.Buffer{}, Clock: clk,
			Version: "0.2.2"}, []string{"version"})
	}()
	clk.BlockUntil(1)
	clk.Advance(versionAskTimeout)
	if code := <-done; code != 0 || out.String() != "nestbox 0.2.2\n" {
		t.Fatalf("exit %d, %q", code, out.String())
	}
}

// lateClient answers once the command has begun to print, after it stopped
// waiting.
type lateClient struct{ release, answered chan struct{} }

func (c lateClient) Call(api.Request) (api.Response, error) {
	<-c.release
	defer close(c.answered)
	return api.Response{OK: true, Host: "late"}, nil
}

type releasing struct {
	bytes.Buffer
	c lateClient
}

func (w *releasing) Write(p []byte) (int, error) {
	close(w.c.release)
	<-w.c.answered
	return w.Buffer.Write(p)
}

// The race detector fails this test when the late answer writes where the
// command reads.
func TestAnAnswerAfterVersionStoppedWaitingChangesNothing(t *testing.T) {
	t.Parallel()
	clk := clocktest.New(time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC))
	d := decl.New("app")
	d.Command(decl.Command{Name: "version", Synopsis: "nestbox version", Kind: decl.CommandQuery, JSON: VersionForm{}})
	out := &releasing{c: lateClient{make(chan struct{}), make(chan struct{})}}
	done := make(chan int, 1)
	go func() {
		done <- Run(console.Env{Decls: []*decl.Decl{d}, Client: out.c, Stdout: out, Stderr: &bytes.Buffer{}, Clock: clk, Version: "0.2.2"},
			[]string{"version", "--json", "--fields", "version"})
	}()
	clk.BlockUntil(1)
	clk.Advance(versionAskTimeout)
	if code := <-done; code != 0 || out.String() != `{"version":"0.2.2","schema":1}`+"\n" {
		t.Fatalf("exit %d, %q", code, out.String())
	}
}
