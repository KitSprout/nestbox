package claudever

import (
	"errors"
	"os"
	"testing"

	"nestbox/internal/core"
	"nestbox/internal/decl"
	"nestbox/internal/layout"
)

// drafts records what each folder's launch spec was given, after the module
// had its part.
type drafts struct {
	last map[string]core.SpecDraft
	seen func(core.SpecDraft)
}

func (*drafts) Name() string       { return "drafts" }
func (*drafts) Declare(*decl.Decl) {}
func (d *drafts) Start(c core.Core) error {
	c.Contribute(core.SpecPart(func(folder string, s *core.SpecDraft) {
		d.last[folder] = *s
		if d.seen != nil {
			d.seen(*s)
		}
	}))
	return nil
}

const keepText = "# --keep-environment\n"

// What a version can do is known when its first service is to start on it: a
// switch whose spec has to wait for it would be lost.
func TestWhatANewVersionCanDoIsKnownBeforeItsFirstSwitch(t *testing.T) {
	t.Parallel()
	d := &drafts{last: map[string]core.SpecDraft{}}
	e := newEnv(t, setup{folders: []string{}, after: d})
	if k := d.last[core.EntryFolder].KeepsEnvironment; k == nil || *k {
		t.Fatalf("the version in use, without the option: %v", k)
	}
	e.site.AddVersion(e.T, newV, platform, append(content(newV), keepText...))
	e.site.SetChannel("latest", newV)
	unknown := 0
	d.seen = func(s core.SpecDraft) {
		if s.Exe == e.Layout.ClaudeExe(newV) && s.KeepsEnvironment == nil {
			unknown++
		}
	}
	e.updateNow()
	if k := d.last[core.EntryFolder].KeepsEnvironment; e.exeOf(core.EntryFolder) != e.Layout.ClaudeExe(newV) || k == nil || !*k || unknown != 0 {
		t.Fatalf("exe %q, keeps %v, asked %d times before it was known", e.exeOf(core.EntryFolder), k, unknown)
	}
	if r := e.Logs.Find("claudecli", "claude.verify", "", ""); len(r) != 1 {
		t.Fatalf("the log tells %d times that the version was verified", len(r))
	}
}

func TestAProgramFileThatCannotBeReadCountsAsOneWithoutTheOption(t *testing.T) {
	t.Parallel()
	d := &drafts{last: map[string]core.SpecDraft{}}
	newEnv(t, setup{after: d, before: func(l layout.Layout) {
		if err := os.Remove(l.ClaudeExe(oldV)); err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
	}})
	if k := d.last[core.EntryFolder].KeepsEnvironment; k == nil || *k {
		t.Fatalf("%v", k)
	}
}

// A program file that was missing and is put back is read again.
func TestARepairedProgramFileIsReadAgain(t *testing.T) {
	t.Parallel()
	d := &drafts{last: map[string]core.SpecDraft{}}
	e := newEnv(t, setup{after: d, before: func(l layout.Layout) { _ = os.Remove(l.ClaudeExe(oldV)) }})
	plant(t, e.Layout, oldV, append(content(oldV), keepText...))
	e.m.rereadKeeps(oldV)
	e.Settle()
	if k := d.last[core.EntryFolder].KeepsEnvironment; k == nil || !*k {
		t.Fatalf("%v", k)
	}
}
