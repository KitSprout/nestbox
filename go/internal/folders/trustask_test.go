package folders_test

import (
	"context"
	"errors"
	"fmt"
	"nestbox/internal/claudecheck"
	"nestbox/internal/claudecli"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"nestbox/internal/claudetext"
	"nestbox/internal/core"
	"nestbox/internal/core/change"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/coretest"
	"nestbox/internal/folders"
)

// Where the trust goes is Claude Code's own affair: it is asked, and the
// statement names what it says.
func TestTheTrustGoesWhereClaudeCodeSays(t *testing.T) {
	var asked []string
	said := claudetext.Trust{}
	w := newWorldAsking(t, func(_ context.Context, exe string, _ []string, dir string) (claudetext.Trust, error) {
		asked = append(asked, exe+" "+dir)
		return said, nil
	})
	docs := w.dir("web", "docs") // no .git anywhere: nestbox's own rule would name docs
	said.Root = filepath.Dir(docs)
	p, r := w.propose(folders.KindAdd, folders.AddContent{Path: docs})
	if !r.OK || !strings.Contains(p.Statement, " and trust the whole git repository at "+said.Root+".\n\nTrust: the whole git repository at "+said.Root+", except") {
		t.Fatalf("%+v\n%s", r.Error, p.Statement)
	}
	if len(asked) != 1 || asked[0] != "/c/claude "+docs {
		t.Fatalf("asked %v", asked)
	}
	w.confirm(p)
	if g := w.readGlobal(); !strings.Contains(g, `"`+said.Root+`"`) || strings.Contains(g, `"`+docs+`"`) {
		t.Fatalf("written: %s", g)
	}
}

func TestWhatClaudeCodeTrustsAlreadyIsStatedSo(t *testing.T) {
	w := newWorld(t)
	web := w.dir("web")
	w.writeGlobal(`{"projects":{"` + web + `":{"hasTrustDialogAccepted":true}}}`)
	p, _ := w.propose(folders.KindAdd, folders.AddContent{Path: web})
	if !strings.Contains(p.Statement, "; Claude Code already trusts everything under it.\n\nTrust: there already, of the folder and everything under it, except") {
		t.Fatalf("%s", p.Statement)
	}
	// What the file says when the add is applied counts, not what it said then.
	w.writeGlobal("{}")
	w.confirm(p)
	if !trustedIn(w.readGlobal(), web) {
		t.Fatalf("written: %s", w.readGlobal())
	}
}

// The repository of a linked worktree lies elsewhere; that of a bare one is
// found only by asking.
func TestAWorktreesTrustGoesToItsRepositoryAsClaudeCodeSays(t *testing.T) {
	bare := ""
	w := newWorldAsking(t, func(context.Context, string, []string, string) (claudetext.Trust, error) {
		return claudetext.Trust{Root: bare}, nil
	})
	bare = w.dir("repos.git")
	w.dir("repos.git", "worktrees", "wt")
	wt := w.dir("wt")
	if err := os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: "+filepath.Join(bare, "worktrees", "wt")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	p, r := w.propose(folders.KindAdd, folders.AddContent{Path: wt})
	if !r.OK || !strings.Contains(p.Statement, "the whole git repository at "+bare+",") {
		t.Fatalf("%+v\n%s", r.Error, p.Statement)
	}
	w.confirm(p)
	if !trustedIn(w.readGlobal(), bare) || len(w.h.Logs.Find("folders", "folders.trust", "", "")) != 0 {
		t.Fatalf("written: %s", w.readGlobal())
	}
}

func TestWithoutAUsableAnswerTheDocumentedRuleDecidesAndTheLogSaysSo(t *testing.T) {
	for name, ask := range map[string]folders.TrustQuery{
		"an older version": func(context.Context, string, []string, string) (claudetext.Trust, error) {
			return claudetext.Trust{}, errors.New("unknown option '--json'")
		},
		"a folder beside it": func(context.Context, string, []string, string) (claudetext.Trust, error) {
			return claudetext.Trust{Root: "/somewhere/else"}, nil
		},
	} {
		w := newWorldAsking(t, ask)
		web := w.dir("web")
		if err := os.Mkdir(filepath.Join(web, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
		p, r := w.propose(folders.KindAdd, folders.AddContent{Path: w.dir("web", "docs")})
		if !r.OK || !strings.Contains(p.Statement, "the whole git repository at "+web+",") {
			t.Errorf("%s: %+v\n%s", name, r.Error, p.Statement)
		}
		if len(w.h.Logs.Find("folders", "folders.trust", "", "")) != 1 {
			t.Errorf("%s: not logged", name)
		}
	}
}

// The trust nestbox wrote is refused again: Claude Code is asked where it goes
// now. A place inside the one the user agreed to takes its stead, and removal
// takes that back; one that takes in more needs a person.
func TestATrustRefusedTwiceIsMovedOnlyInsideWhatTheUserAgreedTo(t *testing.T) {
	for name, c := range map[string]struct {
		now   func(web, docs string) string
		moved bool
	}{
		"inside": {func(_, docs string) string { return docs }, true},
		"wider":  {func(web, _ string) string { return filepath.Dir(web) }, false},
		"same":   {func(web, _ string) string { return web }, false},
	} {
		root := ""
		w := newWorldAsking(t, func(context.Context, string, []string, string) (claudetext.Trust, error) {
			return claudetext.Trust{Root: root}, nil
		})
		docs := w.dir("web", "docs")
		web := filepath.Dir(docs)
		root = web
		short := w.add(docs, "")
		root = c.now(web, docs)
		w.c.Notify(core.NotifyTrustRefused, short)
		w.h.Settle()
		if len(w.h.EventsOf("folder_needs_action")) != 0 || !trustedIn(w.readGlobal(), web) {
			t.Fatalf("%s: after one refusal: %s", name, w.readGlobal())
		}
		w.c.Notify(core.NotifyTrustRefused, short)
		w.h.Settle()
		_, _, holds := w.h.Keeper.State()
		if n := len(w.h.EventsOf("folder_needs_action")); (n == 0) != c.moved || (len(holds) == 0) != c.moved {
			t.Fatalf("%s: %d events, holds %v", name, n, holds)
		}
		if !c.moved {
			if g := w.readGlobal(); root != web && trustedIn(g, root) {
				t.Fatalf("%s: trusted without a word: %s", name, g)
			}
			continue
		}
		if g := w.readGlobal(); !trustedIn(g, docs) || trustedIn(g, web) {
			t.Fatalf("%s: %s", name, g)
		}
		w.do(folders.KindRemove, folders.RemoveContent{Folder: short, Now: true})
		w.h.Settle()
		if trustedIn(w.readGlobal(), docs) {
			t.Fatalf("%s: the trust outlives the folder: %s", name, w.readGlobal())
		}
	}
}

func TestAnAddWithYesSaysSoAndIsRecordedAsConfirmedByIt(t *testing.T) {
	w := newWorld(t)
	p, r := w.propose(folders.KindAdd, folders.AddContent{Path: w.dir("web"), Yes: true})
	if !r.OK || !p.Yes || p.State != "pending" {
		t.Fatalf("%+v %+v", r.Error, p)
	}
	r = w.h.Call(coretest.Terminal(), true, coredecl.OpConfirm, change.ConfirmArgs{ID: p.ID, Yes: true})
	var rec change.RecordReply
	w.h.Decode(w.h.Call(coretest.Terminal(), false, coredecl.OpShow, change.IDArgs{ID: p.ID}), &rec)
	if !r.OK || rec.State != "applied" || !strings.HasSuffix(rec.ConfirmedBy, ", by --yes") {
		t.Fatalf("%+v, confirmed by %q", r.Error, rec.ConfirmedBy)
	}
	// It opens no way in: without a terminal, or from a session, it is refused.
	for _, c := range []struct {
		by  core.Caller
		tty bool
	}{{coretest.Terminal(), false}, {coretest.Other(), true}} {
		if r := w.h.Call(c.by, c.tty, folders.KindAdd, folders.AddContent{Path: w.dir("other"), Yes: true}); r.OK {
			t.Fatalf("added by %v, terminal %v", c.by.Class, c.tty)
		}
	}
}

// A version that lost the question is told of, and once that is known it is not
// asked again: the folder goes by the documented rule. An error that says nothing of
// the version tells nothing.
func TestAVersionWithoutTheQuestionIsToldOfAndNotAskedAgain(t *testing.T) {
	asked, fails := 0, errors.New("no answer in time")
	w := newWorldOf(t, "2.1.360", func(context.Context, string, []string, string) (claudetext.Trust, error) {
		asked++
		return claudetext.Trust{}, fails
	})
	var seen []core.CapabilitySeen
	gone := claudecheck.Unknown
	w.c.On(core.OnNotify(core.NotifyCapabilitySeen, core.Report, func(data any) { seen = append(seen, data.(core.CapabilitySeen)) }))
	w.c.Contribute(core.CapabilityReader(func(version, name string) (claudecheck.Finding, bool) {
		return claudecheck.Finding{Capability: name, Result: gone}, true
	}))
	add := func(name string) {
		t.Helper()
		dir := w.dir(name)
		p, r := w.propose(folders.KindAdd, folders.AddContent{Path: dir})
		if !r.OK {
			t.Fatalf("%+v", r.Error)
		}
		w.confirm(p)
		if !trustedIn(w.readGlobal(), dir) {
			t.Errorf("%s: written: %s", name, w.readGlobal())
		}
	}
	add("one")
	if asked != 1 || len(seen) != 0 {
		t.Errorf("no answer: asked %d times, told %+v", asked, seen)
	}
	fails = fmt.Errorf("%w: error: unknown option", claudecli.ErrNoTrustQuery)
	add("two")
	if want := (core.CapabilitySeen{Version: "2.1.360", Capability: "trust_query"}); asked != 2 || !slices.Equal(seen, []core.CapabilitySeen{want}) {
		t.Errorf("gone: asked %d times, told %+v", asked, seen)
	}
	gone = claudecheck.No
	add("three")
	if asked != 2 {
		t.Errorf("asked %d times", asked)
	}
}
