package decl

import (
	"regexp"
	"slices"
	"strings"
)

// What nestbox relies on in Claude Code: the things it can do that not every
// version has (Capability), and the texts, files and lists of it that nestbox
// reads (Pattern).

// Capability is a thing of Claude Code that nestbox relies on. What every
// version from the lowest that nestbox runs on has is none. How it is found
// out of a version stays code, in the claudecheck package.
type Capability struct {
	Name  string
	Owner string // the module whose work rests on it
	Doc   string // what nestbox uses, in one sentence
	// Patterns are the texts and forms that nestbox reads for it, by the names
	// of their Pattern.
	Patterns   []string
	Documented bool // a public page of Claude Code gives it
	Found      FoundBy
	Since      string // of FoundByVersion: the first version that has it
	Need       Need
	While      string // of RequiredWhile: the settings key that needs it by its value; a folder's key stands for the entry's too
	Without    string // what holds for a version without it, in one sentence
	// Lost and Instead are what the user is told where a version is without an
	// Optional one, or stays in use without a Required one that a trial finds, as
	// parts of a sentence: "Claude Code <version> no longer gives <Lost>;
	// <Instead>." They name what the user misses, and what to do where
	// there is something, not what nestbox calls it.
	Lost, Instead string
	// Awaited says that no version of Claude Code is known to have it yet, so that
	// a version without it is told as lacking it only where one before had it.
	Awaited bool
	// Varies says that it can go while the version stays the same, since the program
	// alone does not decide it, or since a file outlives the version that wrote it. Any other that a version had once it has.
	Varies bool
	// ByFolders says that one failure can lie in a session or its folder: it is
	// missing only after failures in several folders with no success between them.
	ByFolders bool
}

// FoundBy is what tells whether a version has a capability. The first four need
// the executable alone.
type FoundBy string

const (
	FoundByVersion FoundBy = "version" // its number
	FoundByHelp    FoundBy = "help"    // what one of its helps lists
	FoundByAnswer  FoundBy = "answer"  // what a command that opens no session answers
	FoundByText    FoundBy = "text"    // a text in the program file
	FoundByTrial   FoundBy = "trial"   // what its services write, the first one on a new version before all
	FoundByUse     FoundBy = "use"     // the first real use that shows it
)

// OfExecutable says that the executable alone tells it.
func (f FoundBy) OfExecutable() bool { return f != FoundByTrial && f != FoundByUse }

// Need says what a version without a capability is to nestbox.
type Need int

const (
	Required      Need = iota + 1 // it cannot be used
	RequiredWhile                 // it cannot be used while a setting needs it
	Optional                      // it is used, and Without holds
)

// Pattern is a text, an answer, a form of a file or a copied list of Claude Code
// that nestbox reads or goes by. Claude Code may change most of them at any
// time, so each says with which version it was last seen.
type Pattern struct {
	Name string
	Doc  string // what it is and where nestbox reads it, in one sentence
	Seen string // the last version, or the day of the public page, it was seen in
	// Documented says that a public page of Claude Code gives the form.
	Documented bool
	Without    string // what holds where it is not there, in one sentence
	// Comes says when services write it, for one whose absence tells something.
	Comes Comes
	// Lost and Instead are what the status says of one with a Comes that no longer
	// comes, as parts of a sentence: "Claude Code <version> has not written <Lost>
	// for a day; <Instead>."
	Lost, Instead string
	// Texts are what tells it, wherever they stand in a longer text, and Words
	// what tells it as a whole: the name of a field, a value. Both stand in the
	// package claudetext alone, or in In; the development checks refuse another
	// package that holds one.
	Texts, Words []string
	In           string // the package that holds it, where that is not claudetext
}

// Comes says when the services of a Claude Code version write a text of it.
type Comes int

const (
	// ByOccasion: only when something happens, such as an error or a question. That
	// it does not come says nothing.
	ByOccasion Comes = iota
	// AtStart: each run of a service, as it begins.
	AtStart
	// WhileOpen: a session, as it begins or again and again.
	WhileOpen
)

var (
	versionForm = regexp.MustCompile(`^\d+\.\d+\.\d+$`)
	seenForm    = regexp.MustCompile(`^(\d+\.\d+\.\d+|\d{4}-\d{2}-\d{2})$`)
)

// capability checks a capability by itself; that its Owner and the key of While
// are declared too is seen where all modules are (a warden of a test has some).
func (c *checker) capability(x Capability) {
	bad := func(what string) { c.bad("capability %q: %s", x.Name, what) }
	if !oneSentence(x.Doc) || !oneSentence(x.Without) {
		bad("what it is and what holds without it must be one sentence each, starting with a capital letter")
	}
	if x.Owner == "" {
		bad("it does not say whose it is")
	}
	if !slices.Contains([]FoundBy{FoundByVersion, FoundByHelp, FoundByAnswer, FoundByText, FoundByTrial, FoundByUse}, x.Found) {
		bad("it does not say how it is found out")
	}
	if (x.Found == FoundByVersion) != versionForm.MatchString(x.Since) || x.Found != FoundByVersion && x.Since != "" {
		bad("the first version that has it goes with one found out by the version, and with no other")
	}
	if x.Need < Required || x.Need > Optional {
		bad("it does not say whether it is required")
	}
	if (x.Need == RequiredWhile) != (x.While != "") {
		bad("a settings key goes with one required while a setting needs it, and with no other")
	}
	if told := x.Lost != "" && x.Instead != ""; !told && (x.Need == Optional || x.Lost+x.Instead != "") ||
		told && x.Need != Optional && (x.Need != Required || x.Found != FoundByTrial) || ends(x.Lost, x.Instead) {
		bad("what the user is told where it is missing goes with an optional one, or with a required one that a trial finds, as parts of a sentence, and with no other")
	}
	if (x.Varies || x.ByFolders) && x.Found != FoundByUse || x.ByFolders && !x.Varies {
		bad("only what a use tells can vary, and what several folders tell does")
	}
	for _, p := range x.Patterns {
		if !c.patterns[p] {
			bad("no pattern " + p)
		}
	}
}

// ends says that a part of a sentence has its full stop already.
func ends(parts ...string) bool {
	return slices.ContainsFunc(parts, func(p string) bool { return strings.HasSuffix(p, ".") })
}

func (c *checker) pattern(p Pattern) {
	if !oneSentence(p.Doc) || !oneSentence(p.Without) {
		c.bad("pattern %q: what it is and what holds without it must be one sentence each, starting with a capital letter", p.Name)
	}
	if !seenForm.MatchString(p.Seen) {
		c.bad("pattern %q: the version or the day it was last seen is missing", p.Name)
	}
	if told := p.Lost != "" && p.Instead != ""; told != (p.Comes != ByOccasion) || !told && p.Lost+p.Instead != "" || ends(p.Lost, p.Instead) {
		c.bad("pattern %q: what the status says of it when it no longer comes goes with one that comes by itself, as parts of a sentence, and with no other", p.Name)
	}
	if slices.Contains(p.Texts, "") || slices.Contains(p.Words, "") {
		c.bad("pattern %q: an empty text", p.Name)
	}
}
