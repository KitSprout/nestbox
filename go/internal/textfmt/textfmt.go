// Package textfmt lays out the text nestbox prints for a person or an agent.
// Callers build structure (headings, lines, tables, entries, messages) and
// the one renderer, Out, turns it into lines in a mode: Styled for a person
// at a terminal (bold headings, dim details, aligned table columns, rows cut
// at the window, prose wrapped) or Plain for everything else (pipes, agents,
// tool results; no escape codes, nothing cut or wrapped). No caller writes
// an escape code, padding or a cut itself.
package textfmt

import (
	"io"
	"slices"
	"strings"

	"nestbox/internal/decl"
	"nestbox/internal/pattern"
)

// Mode is how text is laid out. The zero value is Plain.
type Mode int

const (
	// Plain: no escape codes, columns two spaces apart without padding,
	// nothing cut or wrapped, one logical line per line.
	Plain Mode = iota
	// Styled: bold headings, dim details, aligned columns, table rows cut and
	// prose wrapped at the window.
	Styled
)

const (
	// DefaultWidth is the width of styled text when neither the terminal nor
	// COLUMNS gives one.
	//
	//nestbox:fixed text_width_default
	DefaultWidth = 80
	// WrapMax is the widest line styled prose is wrapped to.
	//
	//nestbox:fixed text_wrap_max
	WrapMax = 100
	// entryNameMax is the widest name of an entry that keeps its description
	// on the same line.
	entryNameMax = 36
	// gap is the space between two columns.
	gap = "  "
	// emptyCell is what a table prints for a value that is not there.
	emptyCell = "-"

	bold  = "\x1b[1m"
	dim   = "\x1b[2m"
	reset = "\x1b[22m"
)

// Out writes text in one mode to one stream.
type Out struct {
	w     io.Writer
	mode  Mode
	width int
	// hints is the stream hint and notice lines go to (standard error);
	// nil writes them here.
	hints *Out
	// toolOf names the tool of a command, for a session; nil at a terminal.
	toolOf func(command string) string
	// hosts are the names that this host has and had.
	hosts []string
	// wrote says this stream has printed a line; hinted that a hint line
	// followed it.
	wrote, hinted bool
}

// SetHints sends the hint and notice lines of this stream to h: what is not
// the answer itself goes to standard error, so standard output holds the
// answer alone.
func (o *Out) SetHints(h *Out) { o.hints = h }

func (o *Out) hintStream() *Out {
	if o.hints != nil {
		return o.hints
	}
	return o
}

// Hint writes a line that says what to run next (`Next: nestbox add
// <path>`, `... run 'nestbox changes' to answer them.`) to the hint stream,
// the hints of one output separated from what it printed before by one
// empty line.
func (o *Out) Hint(text string) {
	h := o.hintStream()
	if o.wrote && !o.hinted {
		h.raw("")
	}
	o.hinted = true
	h.prose("", 0, 2, text)
}

// ForSession makes the declared hints name tools: toolOf gives the one that does
// what a command does, "" for none.
func (o *Out) ForSession(toolOf func(command string) string) { o.toolOf = toolOf }

// Do writes a declared hint for the reader at hand.
func (o *Out) Do(h decl.Hint) {
	line := ""
	for at := &h; at != nil; at = at.Or {
		tool := ""
		if o.toolOf != nil {
			tool = o.toolOf(at.Command)
		}
		line += at.Line(tool)
	}
	o.Hint(line)
}

// Notice writes a line that is not the answer, such as an empty list's
// `No open events.`, to the hint stream.
func (o *Out) Notice(text string) { o.hintStream().prose("", 0, 2, text) }

// New returns the renderer of one stream. A width of 0 or less is the
// default width.
func New(w io.Writer, mode Mode, width int) *Out {
	if width <= 0 {
		width = DefaultWidth
	}
	return &Out{w: w, mode: mode, width: width}
}

// Styled says whether the renderer styles its text.
func (o *Out) Styled() bool { return o.mode == Styled }

// wrapWidth is the width prose wraps to.
func (o *Out) wrapWidth() int { return min(o.width, WrapMax) }

// raw writes one finished physical line.
func (o *Out) raw(s string) {
	o.wrote = true
	io.WriteString(o.w, s+"\n")
}

// emphasised writes a physical line with its emphasis opened and closed on
// that line, so wrapping and pagers keep it right.
func (o *Out) emphasised(style, text string) {
	if o.mode != Styled || style == "" || text == "" {
		o.raw(strings.TrimRight(text, " "))
		return
	}
	o.raw(style + strings.TrimRight(text, " ") + reset)
}

// Blank writes an empty line.
func (o *Out) Blank() { o.raw("") }

// Heading writes a heading: bold when styled, and wrapped at the window like
// other prose, a continuation line indented two cells.
func (o *Out) Heading(text string) { o.prose(bold, 0, 2, text) }

// Line writes prose that starts at indent cells; when styled it wraps at the
// window with its continuation lines at hang cells, never splitting a word.
//
// A result line stays where it is written also when it ends in a hint
// ("...; run 'nestbox status' to check."); a count line that ends in one
// ("51 more keys ...; run ...") is a hint line, written by Hint.
func (o *Out) Line(indent, hang int, text string) { o.prose("", indent, hang, text) }

// endsInHint is a sentence's last part naming a command to run for a
// purpose.
var endsInHint = pattern.Late(`(^|; )[Rr]un '[^']+' to [^;']*$`)

// EndsInHint says whether a line ends in a hint: its last part, after "; ",
// is "run '<command>' to <purpose>".
func EndsInHint(line string) bool {
	return !strings.Contains(line, "\n") && endsInHint().MatchString(strings.TrimSpace(line))
}

// Detail is Line in dim.
func (o *Out) Detail(indent, hang int, text string) { o.prose(dim, indent, hang, text) }

func (o *Out) prose(style string, indent, hang int, text string) {
	pad := strings.Repeat(" ", indent)
	for _, l := range lines(text) {
		// A line's own leading spaces are kept as indentation.
		lead := len(l) - len(strings.TrimLeft(l, " "))
		l = l[lead:]
		if o.mode != Styled {
			o.raw(strings.TrimRight(pad+strings.Repeat(" ", lead)+l, " "))
			continue
		}
		// A line that fits is written as it is, its inner spaces kept (a
		// diff's changed lines keep the file's indentation); only a line too
		// long for the window is wrapped.
		if indent+lead+DisplayWidth(clean(l)) <= o.wrapWidth() {
			o.emphasisedAt(style, pad+strings.Repeat(" ", lead), clean(l))
			continue
		}
		// A label padded to the hang column (a Label: value line) keeps
		// its padding: its value starts in that column and wraps under it.
		label := ""
		if h := hang - indent; h > 0 && h < len(l) && l[h-1] == ' ' && l[h] != ' ' && strings.TrimSpace(l[:h]) != "" &&
			!strings.Contains(strings.TrimRight(l[:h], " "), "  ") {
			label, l = l[:h], l[h:]
		}
		for i, w := range wrap(l, indent+lead+len(label), hang+lead, o.wrapWidth()) {
			p := pad + strings.Repeat(" ", lead) + label
			if i > 0 {
				p = strings.Repeat(" ", hang+lead)
			}
			o.emphasisedAt(style, p, w)
		}
	}
}

// emphasisedAt is emphasised with an indent kept outside the emphasis.
func (o *Out) emphasisedAt(style, pad, text string) {
	if style == "" || text == "" {
		o.raw(strings.TrimRight(pad+text, " "))
		return
	}
	o.raw(pad + style + text + reset)
}

// Verbatim writes text that must be read in full (a JSON document, a log
// line): never wrapped, never cut.
func (o *Out) Verbatim(text string) {
	if o.toolOf != nil { // a session takes it on as it is
		o.raw(strings.TrimSuffix(text, "\n"))
		return
	}
	for _, l := range lines(text) {
		o.raw(l)
	}
}

// Prompt writes text that asks for an answer typed on the same line: no line
// break after it, never wrapped.
//
// The answer and the line that follows it belong to the question: a hint
// after it is not set apart by an empty line.
func (o *Out) Prompt(text string) {
	io.WriteString(o.w, clean(text))
	o.wrote = false
}

// yesNo ends a question that is answered with yes or no.
const yesNo = " [y/N] "

// Question asks a yes or no question on its own line. One that does not fit
// the window with its answer is written as prose, with a short question of
// its own below it, as a statement of several lines is asked about.
func (o *Out) Question(text string) {
	if o.mode == Styled && text != Continue && DisplayWidth(clean(text)+yesNo)+len("y") > o.width {
		o.Line(0, 2, text)
		text = Continue
	}
	o.Prompt(text + yesNo)
}

// Continue is the question after a statement that is not itself a question
// of one line.
const Continue = "Continue?"

// Break ends a line left open by Prompt.
func (o *Out) Break() { io.WriteString(o.w, "\n") }

// Grid writes a table: a header line and a row each, no borders, "-" for an
// empty value. Styled, the columns are aligned, the header is bold and a
// table wider than the window cuts its rows' cells with "...".
func (o *Out) Grid(header []string, rows [][]string) { o.GridKeys(header, rows, 0) }

// GridKeys is Grid with the columns a later command takes back (an id, a short
// name, a key) named by their index: they are never cut.
func (o *Out) GridKeys(header []string, rows [][]string, keys ...int) {
	o.GridText(header, rows, keys, nil)
}

// GridText is GridKeys with the free-text columns (a sentence, a meaning)
// named by their index: they give way first when the table is too wide.
func (o *Out) GridText(header []string, rows [][]string, keys, texts []int) {
	o.GridWhole(header, rows, keys, texts, nil)
}

// GridWhole is GridText with the columns that are shown whole (a time, which
// cut reads as no time) named by their index: like a key, they are never cut.
//
// One layout, at every width: every column stays in the header and in its
// place, and a heading is never cut. A table wider than the window cuts its
// rows' cells with "...": the last free-text column first (the last column
// when none is named), then the other free text, then the widest of the
// other columns, none below its heading's width or squeezeFloor. A table that
// still does not fit runs past the window, and the terminal wraps it.
func (o *Out) GridWhole(header []string, rows [][]string, keys, texts, whole []int) {
	o.GridSentences(header, rows, keys, texts, whole, nil)
}

// GridSentence is GridKeys with the column at index sentence holding a
// sentence a reader needs whole, such as an event's message; see
// GridSentences.
func (o *Out) GridSentence(header []string, rows [][]string, sentence int, keys ...int) {
	o.GridSentences(header, rows, keys, nil, nil, []int{sentence})
}

// GridSentences is GridWhole with the columns that hold a sentence a reader
// needs whole (an event's message, a change's description) named by their
// index. Such a cell is never cut: in a window too narrow for a row's
// sentence, that row's sentence cell is left empty and the sentence is
// written whole on the lines under the row, from sentenceIndent cells and
// wrapped at the window with a hanging indent; a row whose sentence fits
// stays one line. The other columns are laid out as GridWhole does, the
// sentence columns taking only their heading's width while they do.
func (o *Out) GridSentences(header []string, rows [][]string, keys, texts, whole, sentences []int) {
	o.grid(header, rows, nil, keys, texts, whole, sentences)
}

// GridNotes is GridSentence with sentences below each row, those of notes at its index.
func (o *Out) GridNotes(header []string, rows, notes [][]string, sentence int, keys ...int) {
	o.grid(header, rows, notes, keys, nil, nil, []int{sentence})
}

func (o *Out) grid(header []string, rows, notes [][]string, keys, texts, whole, sentences []int) {
	below := func(n int) { // of the nth line of the table, the header being the first
		if n > 0 && n <= len(notes) {
			for _, s := range notes[n-1] {
				if o.mode == Styled { // wrapped at the window, a quoted command whole
					o.hangingAt(sentenceIndent, sentenceIndent+sentenceHang, s)
				} else {
					o.Line(sentenceIndent, sentenceIndent+sentenceHang, s)
				}
			}
		}
	}
	all := make([][]string, 0, len(rows)+1)
	all = append(all, cells(header, false))
	for _, r := range rows {
		all = append(all, cells(r, true))
	}
	if o.mode != Styled {
		for n, r := range all {
			o.raw(strings.TrimRight(strings.Join(r, gap), " "))
			below(n)
		}
		return
	}
	widths := columnWidths(all, len(header))
	if len(widths) == 0 {
		return
	}
	under := make([][]int, len(all)) // by row, the sentence columns written under it
	if tableWidth(widths) > o.width && len(sentences) > 0 {
		// The other columns are laid out with each sentence column at its
		// heading's width; the room left goes to the sentence columns, and a
		// row whose sentence does not fit it is written under the row.
		for _, i := range sentences {
			if i < len(widths) {
				widths[i] = max(DisplayWidth(all[0][i]), len(emptyCell))
			}
		}
		o.squeeze(all, widths, keys, texts, whole, sentences)
		room := o.width - tableWidth(widths)
		var shown []int
		for _, i := range sentences {
			if i < len(widths) {
				shown = append(shown, i)
			}
		}
		share := 0
		if len(shown) > 0 {
			share = room / len(shown)
		}
		for _, i := range shown {
			fit := widths[i] + max(share, 0)
			w := widths[i]
			for n, r := range all[1:] {
				if i >= len(r) {
					continue
				}
				if cw := DisplayWidth(r[i]); cw <= fit {
					w = max(w, cw)
				} else {
					under[n+1] = append(under[n+1], i)
				}
			}
			widths[i] = w
		}
	} else {
		o.squeeze(all, widths, keys, texts, whole, sentences)
	}
	for n, r := range all {
		if len(under[n]) == 0 {
			o.gridRow(n == 0, r, widths)
			below(n)
			continue
		}
		row := slices.Clone(r)
		for _, i := range under[n] {
			row[i] = ""
		}
		o.gridRow(false, row, widths)
		for _, i := range under[n] {
			o.hangingAt(sentenceIndent, sentenceIndent+sentenceHang, r[i])
		}
		below(n)
	}
}

// sentenceIndent is where a sentence written under its row starts;
// sentenceHang how much further its wrapped lines start.
const (
	sentenceIndent = 2
	sentenceHang   = 2
)

// hangingAt writes a sentence from indent cells, wrapped at the window (not
// at the prose maximum: it continues a table row) with its later lines at
// hang, a quoted command kept whole where it fits a line.
func (o *Out) hangingAt(indent, hang int, text string) {
	for i, w := range wrapSentence(text, indent, hang, o.width) {
		p := strings.Repeat(" ", hang)
		if i == 0 {
			p = strings.Repeat(" ", indent)
		}
		o.raw(strings.TrimRight(p+w, " "))
	}
}

// squeeze narrows the columns of a table wider than the window: the last
// free-text column first (the last column when none is named and it holds
// no sentence), then the other free text, then the widest of the other
// columns, none below its heading's width or squeezeFloor. Keys, whole
// columns and sentences are never narrowed here.
func (o *Out) squeeze(all [][]string, widths []int, keys, texts, whole, sentences []int) {
	fixed := func(i int) bool {
		return slices.Contains(keys, i) || slices.Contains(whole, i) || slices.Contains(sentences, i)
	}
	floor := make([]int, len(widths))
	for i := range widths {
		head := 0
		if i < len(all[0]) {
			head = DisplayWidth(all[0][i])
		}
		floor[i] = max(head, min(squeezeFloor, widths[i]))
	}
	free := slices.Clone(texts)
	if len(free) == 0 && len(sentences) == 0 {
		free = []int{len(widths) - 1}
	}
	slices.Sort(free)
	over := tableWidth(widths) - o.width
	for j := len(free) - 1; j >= 0 && over > 0; j-- {
		if i := free[j]; i < len(widths) && !fixed(i) && widths[i] > floor[i] {
			cut := min(over, widths[i]-floor[i])
			widths[i] -= cut
			over -= cut
		}
	}
	for over > 0 {
		widest := -1
		for i := range widths {
			if !fixed(i) && !slices.Contains(free, i) && widths[i] > floor[i] && (widest < 0 || widths[i] > widths[widest]) {
				widest = i
			}
		}
		if widest < 0 {
			break
		}
		// Down to the next widest at most, so wide columns shrink together.
		next := floor[widest]
		for i := range widths {
			if i != widest && !fixed(i) && !slices.Contains(free, i) && widths[i] < widths[widest] {
				next = max(next, widths[i])
			}
		}
		cut := max(1, min(over, widths[widest]-next))
		widths[widest] -= cut
		over -= cut
	}
}

// columnWidths are the widths of the widest cell of each column.
func columnWidths(all [][]string, columns int) []int {
	for _, r := range all {
		columns = max(columns, len(r))
	}
	widths := make([]int, columns)
	for _, r := range all {
		for i, c := range r {
			if i < len(widths) {
				widths[i] = max(widths[i], DisplayWidth(c))
			}
		}
	}
	return widths
}

// tableWidth is the width of a row whose cells fill their columns.
func tableWidth(widths []int) int {
	n := len(gap) * (len(widths) - 1)
	for _, w := range widths {
		n += w
	}
	return n
}

// gridRow writes one row of an aligned table, its cells cut to the widths;
// the header row, never cut since no width is below its heading, is bold.
func (o *Out) gridRow(header bool, r []string, widths []int) {
	var b strings.Builder
	for i, c := range r {
		w := widths[min(i, len(widths)-1)]
		c = cut(c, w)
		b.WriteString(c)
		if i < len(r)-1 {
			b.WriteString(strings.Repeat(" ", max(w-DisplayWidth(c), 0)) + gap)
		}
	}
	line := strings.TrimRight(b.String(), " ")
	if header {
		o.emphasised(bold, line)
	} else {
		o.raw(line)
	}
}

// squeezeFloor is the narrowest a column is cut to when a table is too wide,
// unless its heading is wider.
const squeezeFloor = 10

// cells makes each cell safe for one line, and an empty one a dash.
func cells(row []string, dash bool) []string {
	out := make([]string, len(row))
	for i, c := range row {
		c = strings.Join(strings.Fields(clean(c)), " ")
		if c == "" && dash {
			c = emptyCell
		}
		out[i] = c
	}
	return out
}

// Entries writes a two-column list (a command and what it does) from indent
// cells. Styled, the descriptions start in one column and wrap under it; a
// name too long for the column leaves its description on the next line.
func (o *Out) Entries(indent int, rows [][2]string) {
	pad := strings.Repeat(" ", indent)
	if o.mode != Styled {
		for _, r := range rows {
			o.raw(strings.TrimRight(pad+clean(r[0])+gap+clean(r[1]), " "))
		}
		return
	}
	col := 0
	for _, r := range rows {
		if w := DisplayWidth(clean(r[0])); w <= entryNameMax {
			col = max(col, w)
		}
	}
	col += indent + len(gap)
	for _, r := range rows {
		name, desc := clean(r[0]), clean(r[1])
		w := DisplayWidth(name)
		if indent+w+len(gap) > col || col >= o.wrapWidth()-20 {
			o.raw(cut(pad+name, o.width))
			o.hanging(col, col, desc, "", strings.Repeat(" ", col))
			continue
		}
		o.hanging(col, col, desc, "", pad+name+strings.Repeat(" ", col-indent-w))
	}
}

// Fields writes a view of one item: a line "Label: value" per row, the
// values starting in one column, "-" for an empty value. Plain and styled
// alike are aligned, so a value reads beside its label; styled, a value too
// long for the window wraps under its own column, and a value of several
// lines continues there.
func (o *Out) Fields(rows [][2]string) {
	col := 0
	for _, r := range rows {
		col = max(col, DisplayWidth(clean(r[0]))+1)
	}
	col += len(gap)
	pad := strings.Repeat(" ", col)
	for _, r := range rows {
		label := clean(r[0]) + ":"
		first := label + strings.Repeat(" ", col-DisplayWidth(label))
		value := strings.TrimRight(r[1], "\n")
		if strings.TrimSpace(value) == "" {
			value = emptyCell
		}
		for i, l := range lines(value) {
			p := first
			if i > 0 {
				p = pad
			}
			if o.mode != Styled || col+DisplayWidth(l) <= o.wrapWidth() {
				o.raw(strings.TrimRight(p+l, " "))
				continue
			}
			o.hanging(col, col, l, "", p)
		}
	}
}

// hanging writes styled text wrapped at the window: the first line after
// first, the others at hang cells.
func (o *Out) hanging(start, hang int, text, style, first string) {
	for i, w := range wrap(text, start, hang, o.wrapWidth()) {
		p := first
		if i > 0 {
			p = strings.Repeat(" ", hang)
		}
		o.emphasisedAt(style, p, w)
	}
}

// Diagnostic writes a message of the form "<severity>: <sentence>", the
// sentence in the form DiagnosticText gives; styled,
// the severity word is bold and the sentence wraps under itself.
func (o *Out) Diagnostic(severity, sentence string) {
	sentence = DiagnosticText(sentence)
	if o.mode != Styled {
		o.raw(severity + ": " + sentence)
		return
	}
	o.diagnosticLines(severity, sentence)
}

// diagnosticLines writes a styled diagnostic: the severity in bold, the
// sentence wrapped under its own start.
func (o *Out) diagnosticLines(severity, sentence string) {
	start := DisplayWidth(severity) + 2
	ls := wrap(sentence, start, start, o.wrapWidth())
	o.raw(bold + severity + reset + ": " + ls[0])
	for _, l := range ls[1:] {
		o.raw(strings.Repeat(" ", start) + l)
	}
}

// lines splits text into its logical lines, each safe for one physical line.
func lines(text string) []string {
	text = strings.TrimRight(text, "\n")
	parts := strings.Split(text, "\n")
	for i, p := range parts {
		parts[i] = strings.TrimRight(clean(strings.TrimRight(p, "\r")), " ")
	}
	return parts
}
