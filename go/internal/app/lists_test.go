package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/cli"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
)

// growing are the lists that keep growing, with the options that make them the
// long list; one without is always long. What is open, active, pending or listed
// is never cut.
var growing = map[string][]string{
	"blocked": nil, "folders history": nil, "folders states": nil, "sessions history": nil, "usage history": nil,
	"changes": {"all"}, "events": {"all"}, "inbox": {"all"},
	"sessions": {"all", "since", "until", "title", "state"},
}

// manyRows answers with a reply of n rows, cut as an operation cuts that is given
// the limit itself.
type manyRows struct {
	list  *decl.List
	reply map[string]json.RawMessage
	n     int
}

func (m manyRows) Call(req api.Request) (api.Response, error) {
	var args struct{ Limit int }
	_ = json.Unmarshal(req.Args, &args)
	var rows []json.RawMessage
	if err := json.Unmarshal(m.reply[m.list.Rows], &rows); err != nil {
		return api.Response{}, err
	}
	n := m.n
	if m.list.LimitArg && args.Limit > 0 {
		n = min(n, args.Limit)
	}
	out := map[string]any{}
	for k, v := range m.reply {
		out[k] = v
	}
	out[m.list.Rows], out["total"], out["truncated"] = slices.Repeat(rows[:1], n), m.n, n < m.n
	return api.Reply(out)
}

func TestEveryListThatGrowsIsCutAtTheOneNumberAndSaysWhatIsLeft(t *testing.T) {
	t.Parallel()
	cut := map[string]bool{}
	for _, d := range programDecls() {
		for _, c := range d.Commands() {
			if c.List == nil || c.List.Limit == 0 {
				continue
			}
			cut[c.Name] = true
			with, ok := growing[c.Name]
			if !ok || !slices.Equal(c.List.CutWith, with) {
				t.Errorf("%s: cut with %q, want %q (a list that grows: %v)", c.Name, c.List.CutWith, with, ok)
				continue
			}
			b, err := os.ReadFile(filepath.Join(answersDir, strings.ReplaceAll(c.Name, " ", "-")+".reply.json"))
			if err != nil {
				t.Fatal(err)
			}
			many := manyRows{list: c.List}
			if err := json.Unmarshal(b, &many.reply); err != nil {
				t.Fatal(err)
			}
			most := coredecl.ListRows
			for _, n := range []int{most - 1, most, most + 1} {
				many.n = n
				check := func(want int, more string, args ...string) {
					t.Helper()
					var out, errOut strings.Builder
					args = append(strings.Fields(c.Name), args...)
					code := cli.Run(cli.Env{Decls: programDecls(), Client: coretest.Wire(programDecls(), many), Stdout: &out, Stderr: &errOut, Zone: time.UTC}, args)
					if got := strings.Count(out.String(), "\n"); code != 0 || got != want || errOut.String() != more {
						t.Errorf("%q of %d rows: exit %d, %d rows, %q; want %d, %q", args, n, code, got, errOut.String(), want, more)
					}
				}
				more := ""
				if n > most {
					more = "... 1 more (--limit 0 for all)\n"
				}
				if len(with) == 0 {
					check(min(n, most), more, "-q")
				} else {
					check(n, "", "-q")
					check(min(n, most), more, "-q", "--all")
				}
				check(n, "", "-q", "--limit", "0")
			}
		}
	}
	for name := range growing {
		if !cut[name] {
			t.Errorf("%s is never cut", name)
		}
	}
}

func TestTheTextsOfAListNameTheNumberItIsCutAt(t *testing.T) {
	number := regexp.MustCompile(`lists (\d+)|(\d+) (?:rows )?unless --limit`)
	named := 0
	for _, d := range programDecls() {
		check := func(command, text string) {
			c, ok := decl.CommandNamed(programDecls(), command)
			for _, m := range number.FindAllStringSubmatch(text, -1) {
				named++
				if got := m[1] + m[2]; !ok || c.List == nil || got != strconv.Itoa(c.List.Limit) {
					t.Errorf("%s: a text says %q", command, m[0])
				}
			}
		}
		for _, c := range d.Commands() {
			check(c.Name, c.Help+c.Details)
		}
		for _, x := range d.Tools() {
			check(x.Command, x.Description+string(x.Schema))
		}
	}
	if named < 8 {
		t.Errorf("only %d texts name a number", named)
	}
}

// atWarden hands the requests of a command line to a warden under test.
type atWarden struct{ h *coretest.Harness }

func (a atWarden) Call(req api.Request) (api.Response, error) {
	resp := a.h.Call(coretest.Terminal(), true, req.Op, req.Args)
	return a.h.W.Public(req, resp), nil
}

// Every command takes a time in the same forms; what a time to come means is the
// command's: a list has nothing from then on, a report cannot begin there.
func TestEveryCommandReadsATimeInTheSameForms(t *testing.T) {
	t.Parallel()
	h := coretest.New(t, coretest.Options{Folders: []string{"web"}, Start: time.Date(2026, 12, 31, 18, 0, 0, 0, time.UTC)}, offlineModules()...)
	run := func(args ...string) (int, string) {
		var out, errOut strings.Builder
		code := cli.Run(cli.Env{Decls: programDecls(), Client: atWarden{h}, Stdout: &out, Stderr: &errOut, Clock: h.Clock, Layout: h.Layout,
			Zone: time.UTC, Stdin: strings.NewReader("")}, args)
		return code, errOut.String()
	}
	// A request of an extension says whose it is once its times are read.
	nobody := func(errOut string) bool { return strings.Contains(errOut, "--extension is missing") }
	found := map[string]bool{}
	for _, d := range programDecls() {
		for _, c := range d.Commands() {
			for _, f := range c.Flags {
				if f.Name != "since" && f.Name != "until" || c.Kind != decl.CommandQuery {
					continue
				}
				found[c.Name] = true
				args := append(strings.Fields(c.Name), "--"+f.Name)
				for _, text := range []string{"90m", "3h", "7d", "1w", "1d12h", "2026-12-01", "2026-12-30 18:00", "2026-12-30T18:00", "2026-12-30 18:00:30",
					"2026-12-30T18:00:30", "2026-12-30T18:00:30Z", "2026-12-30T18:00:30.25+08:00"} {
					if code, errOut := run(append(args, text)...); code != 0 && !nobody(errOut) {
						t.Errorf("%q %s: exit %d, %s", args, text, code, errOut)
					}
				}
				for _, text := range []string{"-3h", "yesterday", "18:00", "2026-13-01"} {
					want := strconv.Quote(text) + " is not a time (2026-12-31 18:00) or a duration (3h, 7d, 1w)"
					if code, errOut := run(append(args, text)...); code != api.ExitUsage || !strings.Contains(errOut, want) {
						t.Errorf("%q %s: exit %d, %s", args, text, code, errOut)
					}
				}
				code, errOut := run(append(args, "2027-01-31 18:00")...)
				if c.Name == "report" {
					if code != api.ExitUsage || !strings.Contains(errOut, "is not in the past") {
						t.Errorf("%q in the future: exit %d, %s", args, code, errOut)
					}
				} else if code != 0 && !nobody(errOut) {
					t.Errorf("%q in the future: exit %d, %s", args, code, errOut)
				}
			}
		}
	}
	if len(found) != 11 {
		t.Errorf("commands that take a time: %v", found)
	}
}
