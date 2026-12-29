package decl

// VersionKind is one kind of what has versions on the host. How a version of it is
// checked, fetched and tried is code of its own; what the texts, the rows and the
// documents say of a kind is read here.
type VersionKind struct {
	Name    string // the kind's name in the rows and the answers
	Program string // what the texts call it
	Doc     string // where its versions come from and what verifies them, in one sentence
	// Trial is the word that texts have for the trial of a new version; "" for a
	// kind whose check stands for it.
	Trial string
	// Scheduled says that new versions are looked for by a schedule.
	Scheduled bool
	// Back is the version it goes back to when a new one fails, in a few words.
	Back string
}

func (c *checker) versionKind(k VersionKind) {
	if !oneSentence(k.Doc) {
		c.bad("kind of version %q: the description must be one sentence starting with a capital letter", k.Name)
	}
	if k.Program == "" || k.Back == "" {
		c.bad("kind of version %q: it must say what the texts call it and what it goes back to", k.Name)
	}
}
