package cli

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/decl"
	"nestbox/internal/textfmt"
)

func TestAListsKeyColumnIsNeverCutAndAColumnWithNoValueStillShows(t *testing.T) {
	l := &decl.List{Key: "name", Columns: []decl.Column{{Head: "STATE", Field: "state"}, {Head: "KEY", Field: "name"},
		{Head: "MEANING", Field: "text"}, {Head: "RESERVED", Field: "reserved"}}}
	var rows []map[string]json.RawMessage
	json.Unmarshal([]byte(`[{"state":"x","name":"usage.something.very_long_key_name","text":"a meaning that is long enough to be cut"}]`), &rows)
	var buf bytes.Buffer
	r := &run{out: textfmt.New(&buf, textfmt.Styled, 80), zone: time.UTC}
	cols := shownColumns(r, l, rows)
	if len(cols) != 4 {
		t.Fatalf("columns %+v", cols)
	}
	header, body := []string{}, [][]string{{}}
	for _, c := range cols {
		header = append(header, c.Head)
		body[0] = append(body[0], r.cell(member(rows[0], c.Field), c))
	}
	if body[0][3] != "" {
		t.Fatalf("the empty value %q", body[0][3])
	}
	r.out.GridKeys(header, body, keyColumns(&decl.List{Key: l.Key, Columns: cols})...)
	if !strings.Contains(buf.String(), "usage.something.very_long_key_name") || !strings.Contains(buf.String(), "RES") || !strings.HasSuffix(buf.String(), "  -\n") {
		t.Fatalf("%s", buf.String())
	}
}

func TestAColumnHeadedAsAnIDIsAKeyColumnWithoutNamingItAsTheKey(t *testing.T) {
	l := &decl.List{Columns: []decl.Column{{Head: "ADDRESS"}, {Head: "TITLE"}, {Head: "ID"}}}
	if got := keyColumns(l); !slices.Equal(got, []int{0, 2}) {
		t.Errorf("key columns %v, want [0 2]", got)
	}
}

func TestAListsFreeTextIsCutInItsColumnAndAValueIsShownAsItsWord(t *testing.T) {
	l := &decl.List{Key: "name", Columns: []decl.Column{{Head: "KEY", Field: "name"},
		{Head: "CONFIRM", Field: "c", Words: map[string]string{"C": "yes"}}, {Head: "MEANING", Field: "text", Text: true}}}
	var rows []map[string]json.RawMessage
	json.Unmarshal([]byte(`[{"name":"usage.something.very_long_key_name","c":"C","text":"a meaning that is long enough to be cut"}]`), &rows)
	var buf bytes.Buffer
	r := &run{out: textfmt.New(&buf, textfmt.Styled, 50), zone: time.UTC}
	r.table(l, rows)
	got := buf.String()
	if !strings.Contains(got, "KEY                                 CONFIRM  MEANING") ||
		!strings.Contains(got, "usage.something.very_long_key_name  yes      a meani...\n") {
		t.Fatalf("%s", got)
	}
}

func TestAColumnDeclaredAsAKeyIsNeverCutAndANoteIsWrittenInItsRow(t *testing.T) {
	l := &decl.List{Columns: []decl.Column{{Head: "STATE", Field: "state"}, {Head: "FROM", Field: "from", Key: true},
		{Head: "MEANING", Field: "text", Note: "reserved", NoteLabel: "Reserved"}}}
	if keys := keyColumns(l); !slices.Contains(keys, 1) {
		t.Errorf("the column declared as a key is not a key column: %v", keys)
	}
	var rows []map[string]json.RawMessage
	json.Unmarshal([]byte(`[{"state":"x","from":"a","text":"The folder.","reserved":"for later"},{"state":"y","from":"b","text":"Other."}]`), &rows)
	r := &run{zone: time.UTC}
	if got := r.noted(rows[0], l.Columns[2]); got != "The folder. Reserved: for later." {
		t.Errorf("the note: %q", got)
	}
	if got := r.noted(rows[1], l.Columns[2]); got != "Other." {
		t.Errorf("a row without the note: %q", got)
	}
	if got := r.cell(json.RawMessage(`10`), decl.Column{Bytes: true}); got != "10 B" {
		t.Errorf("ten bytes are %q", got)
	}
	if got := r.cell(json.RawMessage(`0`), decl.Column{Seconds: true}); got != "0s" {
		t.Errorf("no seconds is %q, not 0s", got)
	}
	// Measured seconds read as a person reads a span, not as raw seconds.
	if got := r.cell(json.RawMessage(`36571`), decl.Column{Seconds: true}); got != "10h 9m" {
		t.Errorf("36571 seconds are %q, not 10h 9m", got)
	}
}

// A setting's default is written as a person types it: a text without its
// quotes, and an unset default as an empty cell.
func TestASettingsDefaultIsWrittenWithoutQuotesAndUnsetIsEmpty(t *testing.T) {
	r := &run{zone: time.UTC}
	col := decl.Column{Setting: true}
	for raw, want := range map[string]string{`"\"1d\""`: "1d", `"unset"`: "", `"[7, 3, 1]"`: "[7, 3, 1]",
		`"required"`: "required", `"10"`: "10"} {
		if got := r.cell(json.RawMessage(raw), col); got != want {
			t.Errorf("%s is %q, want %q", raw, got, want)
		}
	}
}

func TestAPendingChangeShowsWhenItExpiresAndARevertedOneByWhichChange(t *testing.T) {
	var b bytes.Buffer
	out := textfmt.New(&b, textfmt.Plain, 0)
	err := renderRecord([]byte(`{"id":"chg-A","state":"pending","description":"Change chg-A\n","expires_at":"2026-12-17T12:57:00Z"}`), out, time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	hasField(t, b.String(), "State", "pending")
	hasField(t, b.String(), "Expires", "2026-12-17 12:57")
	b.Reset()
	_ = renderRecord([]byte(`{"id":"chg-B","state":"applied","description":"Change chg-B\n","reverted_by":"chg-C"}`), out, time.UTC)
	hasField(t, b.String(), "State", "applied")
	hasField(t, b.String(), "Reverted by", "chg-C")
}

func TestUpdateRunAnswersInOneLineAndNamesWhereTheOutcomeShows(t *testing.T) {
	var out, hints bytes.Buffer
	o := textfmt.New(&out, textfmt.Plain, 0)
	o.SetHints(textfmt.New(&hints, textfmt.Plain, 0))
	err := renderUpdateRun([]byte(`{"parts":[{"text":"Claude Code is being checked on the latest channel."},{"text":"nestbox is not checked (this build has no release key)."}]}`),
		o, time.UTC)
	if err != nil || out.String() != "Claude Code is being checked on the latest channel; nestbox is not checked (this build has no release key).\n" ||
		hints.String() != "\nNext: nestbox update\n" {
		t.Errorf("%v: %q %q", err, out.String(), hints.String())
	}
}

func TestUpdateIsATableOfTheProgramsWithTheSentenceOfAPartWithoutARow(t *testing.T) {
	var out bytes.Buffer
	err := renderUpdate([]byte(`{"parts":[`+
		`{"text":"x","row":{"program":"Claude Code","version":"2.1.330","channel":"latest","mode":"auto","last_check":"2026-12-16T13:59:00Z","state":"switching to 2.1.348, one folder first"}},`+
		`{"text":"y","row":{"program":"nestbox","version":"0.2.0","mode":"auto","state":"no checks: this build has no release key"}},`+
		`{"text":"Something else is up to date."}]}`), textfmt.New(&out, textfmt.Plain, 0), time.UTC)
	want := "PROGRAM  VERSION  CHANNEL  MODE  LAST CHECK  STATE\n" +
		"Claude Code  2.1.330  latest  auto  2026-12-16 13:59  switching to 2.1.348, one folder first\n" +
		"nestbox  0.2.0  -  auto  -  no checks: this build has no release key\n\nSomething else is up to date.\n"
	if err != nil || out.String() != want {
		t.Errorf("%v:\n%s\nwant\n%s", err, out.String(), want)
	}
}

// A session's title that is only the end of its address (entry/1 beside
// studio/entry/1) says nothing more and is left empty; one with a topic is
// shown.
func TestATitleThatOnlyRepeatsTheEndOfItsAddressIsEmpty(t *testing.T) {
	col := decl.Column{Head: "TITLE", Field: "title", Text: true, Repeats: "address"}
	var rows []map[string]json.RawMessage
	json.Unmarshal([]byte(`[{"address":"studio/entry/1","title":"entry/1"},{"address":"studio/entry/2","title":"entry/2 fix the build"},{"address":"-","title":"notes"}]`), &rows)
	r := &run{zone: time.UTC}
	for i, want := range []string{"", "entry/2 fix the build", "notes"} {
		if got := r.noted(rows[i], col); got != want {
			t.Errorf("row %d: %q, want %q", i, got, want)
		}
	}
}

// A path under the home folder is written with ~, as settings --folder
// writes it.
func TestAPathColumnWritesTheHomeFolderWithATilde(t *testing.T) {
	r := &run{zone: time.UTC}
	r.env.Layout.Home = "/home/u"
	col := decl.Column{Path: true}
	for raw, want := range map[string]string{`"/home/u/git/web"`: "~/git/web", `"/srv/web"`: "/srv/web",
		`"/home/u"`: "~", `"/home/uv/web"`: "/home/uv/web"} {
		if got := r.cell(json.RawMessage(raw), col); got != want {
			t.Errorf("%s is %q, want %q", raw, got, want)
		}
	}
}

// A column of word lists writes its words joined by commas, and a list that
// holds a table as its count of items, as the settings screen writes a
// subscription.
func TestAColumnOfWordListsWritesATableAsACountOfItems(t *testing.T) {
	r := &run{zone: time.UTC}
	col := decl.Column{Words: nil, WordList: true}
	for raw, want := range map[string]string{
		`["messages","events"]`:                         "messages,events",
		`["events",{"kind":"event","code":"disk_low"}]`: "2 items",
		`[{"kind":"event"}]`:                            "1 item",
		`[]`:                                            "",
	} {
		if got := r.cell(json.RawMessage(raw), col); got != want {
			t.Errorf("%s: %q, want %q", raw, got, want)
		}
	}
}
