package notice

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"nestbox/internal/inbox/form"
	"nestbox/internal/inbox/plan"
)

// The limits of a notice's text.
const (
	// rowsMost is how many messages or events have a row of their own.
	//
	//nestbox:fixed notice_rows
	rowsMost = 5
	// sendersMost is how many senders one line names.
	//
	//nestbox:fixed notice_senders
	sendersMost = 3
	// wordsMost is how many characters the first words of a message have.
	//
	//nestbox:fixed notice_words
	wordsMost = 40
	// readMost is how much of a message its first words are looked for in.
	readMost = 4000
)

// Row is one message or event that a notice tells of.
type Row struct {
	Sender string // who wrote; the event's code
	Words  string // the message's text; the folder and what happened there; "" to show none
}

// titles are how the text of each notice begins, and what its number counts.
var titles = map[string]struct{ name, state string }{
	plan.NoticeInbox:  {"Nestbox inbox", "unclaimed"},
	plan.NoticeEvents: {"Nestbox events", "open"},
}

// Text is a notice in a form, of the rows, the newest first. It is written here for every
// form, so that nothing of what others wrote gets in as more than plain words.
func Text(name, format string, rows []Row) string {
	t := titles[name]
	plain := markdownPlain
	if !Below(format) {
		plain = rowPlain
	}
	clean := make([]Row, len(rows))
	for i, r := range rows {
		clean[i] = Row{plain(outside(r.Sender)), plain(words(r.Words))}
	}
	count := strconv.Itoa(len(rows))
	number := count + " " + t.state
	line := number + " (" + senders(clean) + ")"
	switch format {
	case Folded:
		out := []string{t.name + ": " + number}
		for _, r := range clean[:min(len(clean), rowsMost)] {
			if r.Words != "" {
				r.Sender += ": " + r.Words
			}
			out = append(out, r.Sender)
		}
		if n := len(clean) - rowsMost; n > 0 {
			out = append(out, "+"+strconv.Itoa(n)+" more")
		}
		return strings.Join(out, "\n")
	case FoldedLine, Plain:
		return t.name + ": " + line
	case Quote:
		return "> **" + t.name + "**: " + line
	case Count:
		return "> " + t.name + ": " + count
	case Table:
		out := []string{"| " + t.name + " | " + number + " |", "| --- | --- |"}
		for _, r := range clean[:min(len(clean), rowsMost)] {
			out = append(out, "| "+r.Sender+" | "+r.Words+" |")
		}
		if n := len(clean) - rowsMost; n > 0 {
			out = append(out, "| +"+strconv.Itoa(n)+" more | |")
		}
		return strings.Join(out, "\n")
	}
	excerpt := ""
	if len(clean) > 0 {
		excerpt = clean[0].Words
	}
	return strings.NewReplacer("{count}", count, "{senders}", senders(clean), "{excerpt}", excerpt).Replace(format)
}

// senders names who wrote, each once, the newest first.
func senders(rows []Row) string {
	var names []string
	for _, r := range rows {
		if !slices.Contains(names, r.Sender) {
			names = append(names, r.Sender)
		}
	}
	if n := len(names) - sendersMost; n > 0 {
		names = append(names[:sendersMost:sendersMost], "+"+strconv.Itoa(n))
	}
	return strings.Join(names, ", ")
}

func words(s string) string {
	if r := []rune(s); len(r) > readMost {
		s = string(r[:readMost])
	}
	return form.FirstWords(outside(s), wordsMost)
}

// links are what an app makes a link or a picture of: the text of one that has a text
// stays.
var links = []struct {
	is *regexp.Regexp
	to string
}{
	{regexp.MustCompile(`!?\[([^\[\]]*)\]\([^()]*(?:\([^()]*\)[^()]*)*\)`), "$1"},
	{regexp.MustCompile(`(?i)<?\b[a-z][a-z0-9+.-]*://[^\s<>]*>?`), ""},
	{regexp.MustCompile(`(?i)<?\b(?:mailto|tel|data|javascript):[^\s<>]+>?`), ""},
	{regexp.MustCompile(`(?i)\bwww\.[^\s<>]+`), ""},
	{regexp.MustCompile(`<?[^\s<>()\[\],;:]+@[^\s<>()\[\],;:]+\.[^\s<>()\[\],;:]+>?`), ""},
}

// outside is a text of somebody else's in one line, without what moves or turns what
// stands beside it, and without links.
func outside(s string) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r), r == '\u2028', r == '\u2029':
			return ' '
		case unicode.IsControl(r), unicode.In(r, unicode.Cf, unicode.Co), r == unicode.ReplacementChar:
			return -1 // marks of direction and characters without a width are among them
		}
		return r
	}, s)
	for was := ""; was != s; { // what is taken out can leave another one
		was = s
		for _, l := range links {
			s = l.is.ReplaceAllString(s, l.to)
		}
	}
	return form.OneLine(s)
}

// markdownPlain writes each sign that Markdown could read so that it stands for itself.
func markdownPlain(s string) string {
	var b strings.Builder
	for i, r := range s {
		if strings.ContainsRune("\\`*_[]<>#|~&$", r) || i == 0 && strings.ContainsRune("+-=.:", r) {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return listNumber.ReplaceAllString(b.String(), `$1\.`)
}

var listNumber = regexp.MustCompile(`^(\d+)\.`)

// rowSigns are the signs that come in pairs, each as one that looks like it and means nothing.
var rowSigns = strings.NewReplacer("*", "\u2217", "`", "'", "~", "\u223c")

var edgeLines = regexp.MustCompile(`(^|[^\pL\pN_])_+|_+([^\pL\pN_]|$)`)

// rowPlain is markdownPlain for the folded row, where a sign written for Markdown could
// itself be seen.
func rowPlain(s string) string { return edgeLines.ReplaceAllString(rowSigns.Replace(s), "$1$2") }
