package claude

import (
	"os"
	"path/filepath"
	"testing"

	"nestbox/internal/claudecli"
	"nestbox/internal/core"
	"nestbox/internal/coretest"
	"nestbox/internal/versions/items"
)

// specs hears what hearer does, and looks at each folder's launch spec after the
// module had its part.
type specs struct {
	hearer
	last map[string]core.SpecDraft
	// early counts the specs on newV built before it was told what it can do.
	early int
}

func (s *specs) Start(c core.Core) error {
	s.last = map[string]core.SpecDraft{}
	c.Contribute(core.SpecPart(func(folder string, d *core.SpecDraft) {
		s.last[folder] = *d
		if d.ClaudeVersion == newV && len(s.checked) == 0 {
			s.early++
		}
	}))
	return s.hearer.Start(c)
}

// What a version can do is told before the first launch spec on it is built, also
// where the services switch at once: a switch whose spec has to wait would be lost.
func TestWhatANewVersionCanDoIsToldBeforeItsFirstSwitch(t *testing.T) {
	t.Parallel()
	for _, restart := range []string{"idle", "now"} {
		s := &specs{}
		e := newEnv(t, setup{folders: []string{}, after: s, world: func(w *world) { w.update = "restart = \"" + restart + "\"\n" }})
		if d := s.last[core.EntryFolder]; d.ClaudeVersion != oldV || d.Exe != e.Layout.ClaudeExe(oldV) {
			t.Fatalf("%s: before: %q, %s", restart, d.ClaudeVersion, d.Exe)
		}
		e.publish(newV)
		e.updateNow()
		if d := s.last[core.EntryFolder]; e.exeOf(core.EntryFolder) != e.Layout.ClaudeExe(newV) || d.ClaudeVersion != newV || s.early != 0 {
			t.Errorf("%s: the entry runs %q, its spec is of %q; %d specs came too early", restart, e.exeOf(core.EntryFolder), d.ClaudeVersion, s.early)
		}
		if r := e.Logs.Find("claudecli", "claude.verify", "", ""); len(r) != 1 {
			t.Errorf("%s: the log tells %d times that the version was verified", restart, len(r))
		}
	}
}

// A version whose program file cannot be searched after its verification gets no
// verdict: it is not taken, and the next check tries it again.
func TestAVersionWhoseProgramFileCannotBeReadIsTriedAgain(t *testing.T) {
	t.Parallel()
	gone := true
	h := &hearer{}
	e := newEnv(t, setup{after: h, claude: func(_ core.Core, exe string) (claudecli.Claude, error) {
		if gone {
			if err := os.RemoveAll(filepath.Dir(exe)); err != nil {
				t.Error(err)
			}
		}
		return coretest.NewFakeClaude(newV), nil
	}})
	e.publish(newV)
	e.updateNow()
	if s := e.versionState(newV); s != "none" || len(h.checked) != 0 || e.exeOf("a") != e.Layout.ClaudeExe(oldV) {
		t.Fatalf("the version is %s, told %+v, a runs %s", s, h.checked, e.exeOf("a"))
	}
	gone = false
	e.updateNow()
	if s := e.versionState(newV); s == "none" || len(h.checked) != 1 {
		t.Errorf("the version is %s, told %d times: %+v", s, len(h.checked), e.Logs.Find(items.Module, "", "", ""))
	}
}
