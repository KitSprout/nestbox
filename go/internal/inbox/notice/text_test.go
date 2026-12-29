package notice_test

import (
	"os"
	"strings"
	"testing"
	"unicode"

	"nestbox/internal/inbox/notice"
	"nestbox/internal/inbox/plan"
)

var three = []notice.Row{{Sender: "kim", Words: "Which version of the API is in use, v2 or v3? The page says v2."}, {Sender: "backup", Words: "Done in 4 minutes."},
	{Sender: "git/2", Words: "The docs build again.\nAll of them."}}

// Every form with the samples that the documents show, and the most that one has room for.
func TestTheFormsOfANotice(t *testing.T) {
	many := append(append([]notice.Row{}, three...), notice.Row{Sender: "kim", Words: "And one more"}, notice.Row{Sender: "docs"}, notice.Row{Sender: "nestbox", Words: "x"},
		notice.Row{Sender: "amy", Words: "y"})
	events := []notice.Row{{Sender: "disk_low", Words: "Free disk 9.4% (limit 10%)"}, {Sender: "folder_down", Words: "git: Not online since 2026-12-29 09:00 (the network); nestbox keeps restarting it"}}
	var b strings.Builder
	for _, form := range []string{notice.Folded, notice.FoldedLine, notice.Table, notice.Quote, notice.Plain, notice.Count, "**Inbox** {count}: {senders} - {excerpt}"} {
		for _, c := range []struct {
			name string
			rows []notice.Row
		}{{plan.NoticeInbox, three}, {plan.NoticeInbox, many}, {plan.NoticeEvents, events}, {plan.NoticeInbox, []notice.Row{{Sender: "kim"}}}} {
			b.WriteString("== " + form + "\n" + notice.Text(c.name, form, c.rows) + "\n")
		}
	}
	const file = "testdata/forms.txt"
	if os.Getenv("NESTBOX_WRITE_ANSWERS") != "" {
		if err := os.WriteFile(file, []byte(b.String()), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(file)
	if err != nil || b.String() != string(want) {
		t.Errorf("%v\n%s", err, b.String())
	}
}

// What others wrote stands in every form in its own line or cell, without links and
// without anything that turns or hides what is beside it.
func TestWhatOthersWroteIsPlainWordsInEveryForm(t *testing.T) {
	hostile := []string{"a | b\nc", "one\r\ntwo\u2028three\u0085four\vfive", "see [the page](https://evil.example/a(b)c) now", "![x](https://evil.example/p.png)", "<https://evil.example>",
		"ht\u200btps://evil.example/x", "www.evil.example/x and mail me@evil.example", "\u202eright to left\u202c \u2066x\u2069\u200f", "\x1b[31mred\x07", "{count} {senders}",
		"<details><summary>s</summary>", "# head", "- item", "1. item", "> quote", "```", "**bold** _it_ `code` ~~no~~", "a\\", "$$x$$", "&lt;b&gt;", "| --- | --- |", "ht[x](y)tps://evil.example",
		"[a](javascript:alert)", "_https://evil.example/x_", "_www.evil.example", "1https://evil.example", "[a[b]c](//evil.example)", "[x](//evil.example/a(b(c)))",
		"[x]( //evil.example )", strings.Repeat("[", 250) + "a" + strings.Repeat("](b)", 80), "kim@evil.example"}
	for _, text := range hostile {
		for _, form := range []string{notice.Folded, notice.FoldedLine, notice.Table, notice.Quote, notice.Plain, notice.Count, "{senders}: {excerpt}"} {
			got := notice.Text(plan.NoticeInbox, form, []notice.Row{{Sender: text, Words: text}, {Sender: "kim", Words: "hello"}})
			lines := map[string]int{notice.Folded: 3, notice.Table: 4}[form]
			if lines == 0 {
				lines = 1
			}
			if n := len(strings.Split(got, "\n")); n != lines {
				t.Errorf("%q as %s has %d lines:\n%s", text, form, n, got)
			}
			if strings.Contains(got, "evil.example") || strings.Contains(got, "](") || strings.Contains(got, "javascript:") {
				t.Errorf("%q as %s has a link:\n%s", text, form, got)
			}
			if i := strings.IndexFunc(got, func(r rune) bool {
				return r != '\n' && (unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp))
			}); i >= 0 {
				t.Errorf("%q as %s keeps a character that is not shown:\n%q", text, form, got)
			}
			if form == notice.Table {
				for _, l := range strings.Split(got, "\n") {
					if n := strings.Count(l, "|") - strings.Count(l, `\|`); n != 3 {
						t.Errorf("%q: a row of %d cells: %s", text, n-1, l)
					}
				}
			}
		}
	}
	for text, want := range map[string]string{
		"a | b\nc": `a \| b c`,
		"see [the page](https://x.example/a(b)c) now": "see the page now",
		"**bold** _it_ `code`":                        "\\*\\*bold\\*\\* \\_it\\_ \\`code\\`",
		"1. item":                                     `1\. item`,
		"1) item":                                     `1\) item`,
		"- item":                                      `\- item`,
		"5 * 3 & x_y":                                 `5 \* 3 \& x\_y`,
		"\u4f60\u597d <b>":                            `` + "\u4f60\u597d" + ` \<b\>`,
	} {
		if got := notice.Text(plan.NoticeInbox, "{excerpt}", []notice.Row{{Sender: "kim", Words: text}}); got != want {
			t.Errorf("%q below an answer: %q, want %q", text, got, want)
		}
	}
	for text, want := range map[string]string{"**bold** _it_ `code` a_b __init__": "\u2217\u2217bold\u2217\u2217 it 'code' a_b init", "a < b | c": "a < b | c"} {
		if got := notice.Text(plan.NoticeInbox, notice.Folded, []notice.Row{{Sender: "kim", Words: text}}); !strings.HasSuffix(got, "\nkim: "+want) {
			t.Errorf("%q in a folded row: %q, want %q", text, got, want)
		}
	}
}

// However many messages there are and whatever they hold, little is read of them.
func TestALongInboxIsToldOfWithoutReadingItAll(t *testing.T) {
	long := strings.Repeat("[", 2000) + "a" + strings.Repeat("](b)", 2000)
	rows := make([]notice.Row, 10000)
	for i := range rows {
		rows[i] = notice.Row{Sender: "kim", Words: long}
	}
	n := testing.AllocsPerRun(1, func() {
		for _, form := range []string{notice.Folded, notice.Table, notice.Count, notice.Plain, "{excerpt}"} {
			notice.Text(plan.NoticeInbox, form, rows)
		}
	})
	if n > 20000 {
		t.Errorf("%v allocations", n)
	}
	for _, sender := range []string{"_", "kim@mail.example"} {
		if got := notice.Text(plan.NoticeInbox, notice.FoldedLine, []notice.Row{{Sender: sender}}); got != "Nestbox inbox: 1 unclaimed (no name)" {
			t.Errorf("a name of which nothing is left: %q", got)
		}
	}
}
