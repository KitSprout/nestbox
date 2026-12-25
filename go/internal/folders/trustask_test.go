package folders_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nestbox/internal/claudecli"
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
	said := claudecli.Trust{}
	w := newWorldAsking(t, func(_ context.Context, exe string, _ []string, dir string) (claudecli.Trust, error) {
		asked = append(asked, exe+" "+dir)
		return said, nil
	})
	docs := w.dir("web", "docs") // no .git anywhere: nestbox's own rule would name docs
	said.Root = filepath.Dir(docs)
	p, r := w.propose(folders.OpAdd, folders.AddArgs{Path: docs})
	if !r.OK || !strings.Contains(p.Statement, "This trusts the whole git repository at "+said.Root+", except") {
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

func TestAFolderClaudeCodeTrustsAlreadyIsNotWritten(t *testing.T) {
	w := newWorldAsking(t, func(_ context.Context, _ string, _ []string, dir string) (claudecli.Trust, error) {
		return claudecli.Trust{Trusted: true, Root: dir}, nil // by a folder above it
	})
	p, _ := w.propose(folders.OpAdd, folders.AddArgs{Path: w.dir("plain", "sub")})
	if !strings.Contains(p.Statement, "Claude Code trusts the folder and everything under it already; it keeps that when the folder is removed.") {
		t.Fatalf("%s", p.Statement)
	}
	w.confirm(p)
	if w.state(p.ID) != "applied" || strings.Contains(w.readGlobal(), "hasTrustDialogAccepted") {
		t.Fatalf("%s, written: %s", w.state(p.ID), w.readGlobal())
	}
}

func TestWithoutAUsableAnswerTheDocumentedRuleDecidesAndTheLogSaysSo(t *testing.T) {
	for name, ask := range map[string]folders.TrustQuery{
		"an older version": func(context.Context, string, []string, string) (claudecli.Trust, error) {
			return claudecli.Trust{}, errors.New("unknown option '--json'")
		},
		"a folder beside it": func(context.Context, string, []string, string) (claudecli.Trust, error) {
			return claudecli.Trust{Root: "/somewhere/else"}, nil
		},
	} {
		w := newWorldAsking(t, ask)
		web := w.dir("web")
		if err := os.Mkdir(filepath.Join(web, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
		p, r := w.propose(folders.OpAdd, folders.AddArgs{Path: w.dir("web", "docs")})
		if !r.OK || !strings.Contains(p.Statement, "the whole git repository at "+web+",") {
			t.Errorf("%s: %+v\n%s", name, r.Error, p.Statement)
		}
		if len(w.h.Logs.Find("folders", "folders.trust", "", "")) != 1 {
			t.Errorf("%s: not logged", name)
		}
	}
}

// A service that was refused its trust: the place is asked for again.
func TestARefusedTrustIsWrittenWhereClaudeCodeSaysNow(t *testing.T) {
	root := ""
	w := newWorldAsking(t, func(_ context.Context, _ string, _ []string, dir string) (claudecli.Trust, error) {
		if root == "" {
			return claudecli.Trust{Root: dir}, nil
		}
		return claudecli.Trust{Root: root}, nil
	})
	docs := w.dir("web", "docs")
	short := w.add(docs, "")
	root = filepath.Dir(docs)
	w.c.Notify(core.NotifyTrustRefused, short)
	w.h.Settle()
	if g := w.readGlobal(); !strings.Contains(g, `"`+root+`"`) {
		t.Fatalf("written: %s", g)
	}
}

func TestAnAddWithYesSaysSoAndIsRecordedAsConfirmedByIt(t *testing.T) {
	w := newWorld(t)
	p, r := w.propose(folders.OpAdd, folders.AddArgs{Path: w.dir("web"), Yes: true})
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
		if r := w.h.Call(c.by, c.tty, folders.OpAdd, folders.AddArgs{Path: w.dir("other"), Yes: true}); r.OK {
			t.Fatalf("added by %v, terminal %v", c.by.Class, c.tty)
		}
	}
}
