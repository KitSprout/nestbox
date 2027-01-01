package textfmt

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/decl"
)

func TestAListsKeyColumnIsNeverCutAndAColumnWithNoValueStillShows(t *testing.T) {
	l := &decl.List{Key: "name", Columns: []decl.Column{{Head: "STATE", Field: "state"}, {Head: "KEY", Field: "name"},
		{Head: "MEANING", Field: "text"}, {Head: "RESERVED", Field: "reserved"}}}
	var rows []map[string]json.RawMessage
	json.Unmarshal([]byte(`[{"state":"x","name":"usage.something.very_long_key_name","text":"a meaning that is long enough to be cut"}]`), &rows)
	var buf bytes.Buffer
	r := &ListText{Out: New(&buf, Styled, 80), Zone: time.UTC}
	cols := l.Columns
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
	r.Out.GridKeys(header, body, keyColumns(&decl.List{Key: l.Key, Columns: cols})...)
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
	r := &ListText{Out: New(&buf, Styled, 50), Zone: time.UTC}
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
	r := &ListText{Zone: time.UTC}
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
	r := &ListText{Zone: time.UTC}
	col := decl.Column{Setting: true}
	for raw, want := range map[string]string{`"\"1d\""`: "1d", `"unset"`: "", `"[7, 3, 1]"`: "[7, 3, 1]",
		`"required"`: "required", `"10"`: "10"} {
		if got := r.cell(json.RawMessage(raw), col); got != want {
			t.Errorf("%s is %q, want %q", raw, got, want)
		}
	}
}

// A session's title that is only the end of its address (entry/1 beside
// studio/entry/1) says nothing more and is left empty; one with a topic is
// shown.
func TestATitleThatOnlyRepeatsTheEndOfItsAddressIsEmpty(t *testing.T) {
	col := decl.Column{Head: "TITLE", Field: "title", Text: true, Repeats: "address"}
	var rows []map[string]json.RawMessage
	json.Unmarshal([]byte(`[{"address":"studio/entry/1","title":"entry/1"},{"address":"studio/entry/2","title":"entry/2 fix the build"},{"address":"-","title":"notes"}]`), &rows)
	r := &ListText{Zone: time.UTC}
	for i, want := range []string{"", "entry/2 fix the build", "notes"} {
		if got := r.noted(rows[i], col); got != want {
			t.Errorf("row %d: %q, want %q", i, got, want)
		}
	}
}

// A path under the home folder is written with ~, as settings --folder
// writes it.
func TestAPathColumnWritesTheHomeFolderWithATilde(t *testing.T) {
	r := &ListText{Zone: time.UTC}
	r.Home = "/home/u"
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
	r := &ListText{Zone: time.UTC}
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

func TestAColumnCanNameAMemberInsideAnObjectOfTheRow(t *testing.T) {
	var row map[string]json.RawMessage
	if err := json.Unmarshal([]byte(`{"context":{"percent":42.5},"nothing":null}`), &row); err != nil {
		t.Fatal(err)
	}
	if got := string(member(row, "context.percent")); got != "42.5" {
		t.Errorf("nested member %q", got)
	}
	for _, f := range []string{"nothing.percent", "context.absent", "absent.percent"} {
		if got := member(row, f); len(got) != 0 && string(got) != "null" {
			t.Errorf("%s gave %q", f, got)
		}
	}
}

// A count column reads in thousands and writes its share in parentheses
// when the row has one; JSON keeps the numbers.
func TestACountColumnWritesItsShareInParenthesesWhenThereIsOne(t *testing.T) {
	col := decl.Column{Head: "CONTEXT", Field: "context.used_tokens", Count: true, Share: "context.percent"}
	for in, want := range map[string]string{
		`{"context":{"used_tokens":102345,"percent":51.1}}`: "102k (51.1%)",
		`{"context":{"used_tokens":850,"percent":0.4}}`:     "850 (0.4%)",
		`{"context":{"used_tokens":102345,"percent":null}}`: "102k",
		`{"context":null}`: "",
	} {
		var row map[string]json.RawMessage
		if err := json.Unmarshal([]byte(in), &row); err != nil {
			t.Fatal(err)
		}
		if got := (ListText{}).noted(row, col); got != want {
			t.Errorf("%s gives %q, want %q", in, got, want)
		}
	}
}

func TestAnEmptyListSaysWhyWhenItsReplyTellsIt(t *testing.T) {
	l := &decl.List{Empty: "None.", EmptyBecause: []decl.EmptyReason{{Member: "recording.on", Value: "false", Line: "Recording is off."}}}
	var off, on map[string]json.RawMessage
	_ = json.Unmarshal([]byte(`{"recording":{"on":false},"records":[]}`), &off)
	_ = json.Unmarshal([]byte(`{"recording":{"on":true},"records":[]}`), &on)
	if got := emptyBecause(l, off); got != "Recording is off." {
		t.Errorf("off: %q", got)
	}
	if got := emptyBecause(l, on); got != "" {
		t.Errorf("on: %q", got)
	}
}

func TestATimeLeftIsWrittenInItsLargestWholeUnitAndAsPastOnceGone(t *testing.T) {
	for d, want := range map[time.Duration]string{52*time.Minute + 30*time.Second: "52m", 4 * time.Minute: "4m",
		40 * time.Second: "40s", 61 * time.Minute: "1h", 0: "cold", -time.Minute: "cold"} {
		if got := leftUntil(d, "cold"); got != want {
			t.Errorf("%v: %q, want %q", d, got, want)
		}
	}
}

func TestATimeWrittenAfterAValueIsNeverCut(t *testing.T) {
	l := &decl.List{Key: "id", Columns: []decl.Column{{Head: "ID", Field: "id"}, {Head: "STATE", Field: "state"},
		{Head: "NEXT", Field: "what", After: "at"}, {Head: "FROM", Field: "from", Key: true}, {Head: "TO", Field: "to", Key: true},
		{Head: "RECEIVED", Field: "received", Time: true}, {Head: "TEXT", Field: "text", Sentence: true}}}
	var rows []map[string]json.RawMessage
	json.Unmarshal([]byte(`[{"id":"msg-01JF5Z8Q3V7M2K4N6P8R0T2W4Y","state":"unread","from":"box/website/1","to":"documents","what":"after","at":"2026-12-24T18:00:00Z","received":"2026-12-24T09:00:00Z","text":"The docs were built."}]`), &rows)
	for _, width := range []int{80, 100, 120} {
		var buf bytes.Buffer
		r := &ListText{Out: New(&buf, Styled, width), Zone: time.UTC}
		r.table(l, rows)
		if !strings.Contains(buf.String(), "after 2026-12-24 18:00") {
			t.Errorf("%d columns:\n%s", width, buf.String())
		}
	}
}

func TestAListSaysHowManyRowsOfAnotherAccountAreLeftOut(t *testing.T) {
	l := &decl.List{Rows: "rows", Empty: "None.", Unshown: "sessions", Columns: []decl.Column{{Head: "ID", Field: "id"}}}
	row := []map[string]json.RawMessage{{"id": json.RawMessage(`"a"`)}}
	for _, c := range []struct {
		n    string
		rows []map[string]json.RawMessage
		want string
	}{{"0", row, "ID\na\n"}, {"1", row, "ID\na\n\n1 session of another account is not shown.\n"},
		{"12", row, "ID\na\n\n12 sessions of another account are not shown.\n"},
		{"0", nil, "None.\n"}, {"2", nil, "None.\n2 sessions of another account are not shown.\n"}} {
		var buf bytes.Buffer
		ListText{Out: New(&buf, Plain, 0), Zone: time.UTC}.Show(l, map[string]json.RawMessage{decl.OfOtherAccounts: json.RawMessage(c.n)}, c.rows, false)
		if buf.String() != c.want {
			t.Errorf("%s left out of %d: %q, want %q", c.n, len(c.rows), buf.String(), c.want)
		}
	}
}

func TestTheLineBelowAListNamesNoRowAsTheOneWhereItIsForSeveral(t *testing.T) {
	id := []decl.HintArg{{Name: "id", Value: "<id>"}}
	l := &decl.List{Key: "id", Columns: []decl.Column{{Head: "ID", Field: "id"}}, FooterWhen: map[string]string{"state": "open"},
		Footer:     decl.Hint{Text: "When done: {do}", Command: "events ack", Args: id},
		FooterMany: decl.Hint{Text: "When one is done: {do}, such as <id>", Command: "events ack", Args: []decl.HintArg{{Name: "id", Value: "<its ID>"}}}}
	row := func(id, state string) map[string]json.RawMessage {
		return map[string]json.RawMessage{"id": json.RawMessage(`"` + id + `"`), "state": json.RawMessage(`"` + state + `"`)}
	}
	for _, c := range []struct {
		rows []map[string]json.RawMessage
		want string
	}{
		{[]map[string]json.RawMessage{row("evt-8", "closed"), row("evt-7", "open")}, "ID\nevt-8\nevt-7\n\nWhen done: nestbox events ack evt-7\n"},
		{[]map[string]json.RawMessage{row("evt-8", "open"), row("evt-7", "open")}, "ID\nevt-8\nevt-7\n\nWhen one is done: nestbox events ack <its ID>, such as evt-8\n"},
		{[]map[string]json.RawMessage{row("evt-8", "closed")}, "ID\nevt-8\n"},
	} {
		var buf bytes.Buffer
		ListText{Out: New(&buf, Plain, 0), Zone: time.UTC}.Show(l, nil, c.rows, false)
		if buf.String() != c.want {
			t.Errorf("%q, want %q", buf.String(), c.want)
		}
	}
}
