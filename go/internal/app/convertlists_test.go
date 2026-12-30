package app

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"slices"
	"strings"
	"testing"

	"nestbox/internal/changes"
	"nestbox/internal/core/change"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/layout"
	"nestbox/internal/switchlog"
)

func toldOf(t *testing.T, lay layout.Layout, j *switchlog.Journal) (out []string) {
	t.Helper()
	lines, err := switchlog.ReadRecord(lay, j.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range switchlog.Told(lines) {
		out = append(out, l.What+" "+l.Entry+" "+strings.ReplaceAll(l.Text, lay.Data, ""))
	}
	slices.Sort(out)
	return out
}

// Whichever file is the last one that a conversion writes before the power goes, run
// again it leaves the settings, and tells the user, as one that was not cut.
//
//gate:slow its cases each convert the data of a release
func TestAConversionThatIsCutAtAnyWriteGoesOnAndTellsAllOnce(t *testing.T) {
	t.Parallel()
	once, first := convertedRelease(t)
	want, told := settingsFilesOf(t, once), toldOf(t, once, first)
	if len(told) < 5 {
		t.Fatalf("told %q", told)
	}
	const writes = 10 // of an uncut conversion of this data
	for n := 1; n <= writes; n++ {
		t.Run(fmt.Sprintf("write %d", n), func(t *testing.T) {
			t.Parallel()
			lay := releaseLocation(t, "0.4.1")
			s := newSwitching(lay)
			j := save(t, s)
			atStage(t, lay, j, switchlog.StageConvert)
			i, gone := 0, errors.New("the power goes")
			s.write = func(path string, data []byte, mode fs.FileMode) error {
				if i++; i >= n {
					return gone
				}
				return writeFast(path, data, mode)
			}
			if err := s.run(ctx, switchlog.StageConvert, lay.SwitchJournal()); err == nil {
				t.Fatalf("only %d writes", n-1)
			}
			if err := newSwitching(lay).run(ctx, switchlog.StageConvert, lay.SwitchJournal()); err != nil {
				t.Fatal(err)
			}
			if got := settingsFilesOf(t, lay); !maps.Equal(got, want) {
				t.Errorf("cut at write %d the settings are\n%v\nwant\n%v", n, got, want)
			}
			if got := toldOf(t, lay, j); !slices.Equal(got, told) {
				t.Errorf("cut at write %d the user is told\n%s\nwant\n%s", n, strings.Join(got, "\n"), strings.Join(told, "\n"))
			}
		})
	}
}

// A file with a list that the version before did not take was not in force: it is kept
// aside, and what was in force takes its place. One case has the whole data of the
// release, since a host without a database is converted another way.
func TestAListThatWasNotInForceGivesWayToTheCopy(t *testing.T) {
	t.Parallel()
	for list, why := range map[string]string{
		`["direct", "mesages"]`:            "mesages is not one of direct, messages, events",
		`[{from = "docs", to = "me"}]`:     `no field "to"`,
		`[{when = "18:00"}]`:               `when "18:00" is not one of`,
		`[{from = "docs", at = "25:00"}]`:  "at ",
		`["messages", {kind = "results"}]`: `kind "results" is not one of`,
	} {
		t.Run(list, func(t *testing.T) {
			t.Parallel()
			lay := settingsAlone(t)
			if list == `["direct", "mesages"]` {
				lay = releaseLocation(t, "0.4.1")
			}
			text := editHost(t, lay, `subscribe = ["direct", "messages", "events", { from = "docs", kind = "message", label = "build" }]`, "subscribe = "+list)
			j := convertData(t, newSwitching(lay))
			files := filesOf(t, lay)
			if files[hostInData] != files["state/confirmed/host.toml"] {
				t.Errorf("%s: host.toml is\n%s", list, files[hostInData])
			}
			if kept := "config/rejected/20270302T141007Z-0.4.1-unreadable-host.toml"; files[kept] != text {
				t.Errorf("%s: kept aside is %q", list, files[kept])
			}
			if !slices.ContainsFunc(toldOf(t, lay, j), func(s string) bool {
				return strings.Contains(s, "defaults.subscribe: item ") && strings.Contains(s, why)
			}) {
				t.Errorf("%s: told %q", list, toldOf(t, lay, j))
			}
		})
	}
}

// A change of a list that waited sets what it said after the conversion, in a folder
// whose sessions had items of their own too; one of a setting that is gone says so.
func TestAWaitingChangeOfAListOrOfASettingThatIsGone(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		change storedChange
		want   string // in folders.toml; "" where it is refused
		told   string
	}{
		"a list": {storedChange{kind: changes.KindSetting, lock: "setting:folders.toml:web:subscribe",
			content: `{"key":"folder.subscribe","value":"[{from = \"api\", at = \"18:00\"}, \"events\"]","folder":"web"}`, details: "{}",
			old: `["direct", { do = "deliver", when = "turn" }]`, new: `[{ at = "18:00", from = "api" }, "events"]`},
			`deliver = [{ from = "docs", kind = "message", session = "web/1", way = "ask_first" }, { from = "api", way = "ask_first" }, { way = "ask_first" }]`, "folder.deliver: the time 18:00 no longer counts, and messages no longer wait for it. Only the way scheduled has a time now"},
		"a setting that is gone alone": {storedChange{kind: changes.KindMany, lock: "settings",
			content: `{"keys":[{"key":"inbox.waiting_notice_after","value":"\"off\"","old":"\"12h\""}]}`,
			details: `{"keys":[{"path":"inbox.waiting_notice_after","name":"inbox.waiting_notice_after","old":"\"12h\"","new":"\"off\""}],"rows":[]}`}, "", ""},
	}
	from := releaseLocation(t, "0.4.1")
	execRaw(t, from, `DELETE FROM changes WHERE state = 'pending'`)
	id := func(name string) string { return "chg-" + strings.ReplaceAll(name, " ", "-") }
	for name, c := range cases {
		c.change.id, c.change.state = id(name), "pending"
		execRaw(t, from, c.change.insert())
	}
	j := convertData(t, newSwitching(from))
	host := saveLocation(t, from)
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			lay := host.copy(t)
			if c.told != "" && !slices.ContainsFunc(toldOf(t, lay, j), func(s string) bool { return strings.Contains(s, c.told) }) {
				t.Errorf("told %q", toldOf(t, lay, j))
			}
			putFile(t, lay.FolderSettings(), filesOf(t, lay)["state/confirmed/folders.toml"])
			w := startCoreAt(t, lay, soonAfter)
			w.RunPending()
			r := asked(t, w, coredecl.OpConfirm, change.ConfirmArgs{ID: id(name)})
			quiet(t, w)
			rec := recordOf(t, w, id(name))
			if c.want != "" {
				if got := filesOf(t, lay)["config/folders.toml"]; !r.OK || !strings.Contains(got, c.want) {
					t.Errorf("%+v, %s %s; the file is\n%s", r.Error, rec.State, rec.Reason, got)
				}
				return
			}
			if said := rec.Reason + jsonText(t, r); rec.State == "applied" || !strings.Contains(said, "no longer a setting") {
				t.Errorf("%s: %s", rec.State, said)
			}
		})
	}
}
