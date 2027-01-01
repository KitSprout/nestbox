package program

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"nestbox/internal/clocktest"
	"nestbox/internal/layout"
	"nestbox/internal/switchlog"
)

// Where the file system has no hard links, the program that is kept is copied.
func TestAProgramIsKeptWithoutHardLinksToo(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	from, to := filepath.Join(dir, "nestbox"), filepath.Join(dir, "nestbox"+beforeMark+"sw-1")
	if err := os.WriteFile(from, []byte("a program"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := linkOrCopy(from, to, 0o755, func(string, string) error { return errors.New("operation not permitted") }); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(to)
	if b, _ := os.ReadFile(to); err != nil || string(b) != "a program" || fi.Mode().Perm() != 0o755 {
		t.Errorf("kept as %q, %v", b, err)
	}
}

// Another build of a version whose install left no end behind, as one in a session does, is
// judged by the log of the switches once the journal is another switch's: the program that
// it took the place of comes back only where that build did not stay.
func TestAnotherBuildIsJudgedByItsOwnSwitchOnceTheJournalIsAnothers(t *testing.T) {
	t.Parallel()
	const id = "sw-20261212T080000Z-1.0.0"
	at := clocktest.New(time.Date(2026, 12, 12, 8, 0, 0, 0, time.UTC))
	for name, c := range map[string]struct {
		outcome, stage string // of its switch; "" where the log does not have it
		from           string // of the switch since
		stays          bool
	}{
		"it ended well":                          {switchlog.OutcomeDone, switchlog.StageDone, "1.0.0", true},
		"it stayed though it did not start":      {switchlog.OutcomeFailed, switchlog.StageStart, "1.0.0", true},
		"it did not stay":                        {switchlog.OutcomeReturned, switchlog.StageStart, "1.0.0", false},
		"it failed, and the next is of another":  {switchlog.OutcomeFailed, switchlog.StageStart, "0.9.0", false},
		"nothing is known of it, as when killed": {"", "", "1.0.0", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			lay := layout.Layout{Data: t.TempDir()}
			p := &Program{Layout: lay, Version: "1.0.0", Self: filepath.Join(t.TempDir(), "nestbox")}
			put := func(path, text string) {
				t.Helper()
				if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte(text), 0o755)); err != nil {
					t.Fatal(err)
				}
			}
			put(lay.SwitchJournal(), "")
			put(p.Self, "the new build")
			put(lay.NestboxExe("1.0.0"), "the build before")
			if err := errors.Join(p.KeepBefore(id), os.Remove(lay.NestboxExe("1.0.0"))); err != nil {
				t.Fatal(err)
			}
			put(lay.NestboxExe("1.0.0"), "the new build")
			if c.outcome != "" {
				j := &switchlog.Journal{ID: id, Caller: switchlog.CallerInstall, Kind: switchlog.KindRolling, From: "1.0.0", To: "1.0.0"}
				j.Begin(c.stage, at.Now())
				j.End(c.outcome, "", "", at.Now())
				if err := switchlog.NoteEnd(lay, at, j); err != nil {
					t.Fatal(err)
				}
			}
			since := &switchlog.Journal{ID: "sw-20261213T080000Z-1.1.0", Caller: switchlog.CallerUpdate, Kind: switchlog.KindRolling, From: c.from, To: "1.1.0"}
			since.Begin(switchlog.StageDone, at.Now())
			since.End(switchlog.OutcomeDone, "", "", at.Now())
			if err := switchlog.Write(lay.SwitchJournal(), since); err != nil {
				t.Fatal(err)
			}
			p.Settle(func(*switchlog.Journal) bool { return false }) // bin/nestbox names 1.1.0
			want := map[bool]string{true: "the new build", false: "the build before"}[c.stays]
			if b, err := os.ReadFile(lay.NestboxExe("1.0.0")); err != nil || string(b) != want || len(p.KeptOf("1.0.0")) != 0 {
				t.Errorf("in place is %q, %v; kept are %q", b, err, p.KeptOf("1.0.0"))
			}
		})
	}
}
