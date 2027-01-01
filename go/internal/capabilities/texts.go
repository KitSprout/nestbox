package capabilities

import (
	"slices"
	"strings"
	"time"

	"nestbox/internal/claudetext"
	"nestbox/internal/core/services"
	"nestbox/internal/core/statusdoc"
	"nestbox/internal/decl"
	"nestbox/internal/releases"
	"nestbox/internal/store"
)

const (
	// silentAfter is for how long services have to run connected under a version, with
	// cause to write a text that an earlier version wrote, before the status lists it
	// as one that no longer comes.
	//
	//nestbox:fixed pattern_silent_after
	silentAfter = 24 * time.Hour
	// lookGap is the most time between two looks that counts as run through: over a
	// longer one the host was asleep, or no service ran, or no warden.
	lookGap = 2 * time.Minute
	// writeTexts is how often what changed of the texts is written, and so the most
	// that a restart of the warden takes from the time counted.
	writeTexts = 15 * time.Minute
)

// limitSilent is the limit that holds while a text no longer comes; the status then
// lists it once for each, with silentText.
var limitSilent = decl.Limit{Name: "claude_text_silent", AtTimes: true,
	Text: "A line that nestbox reads in Claude Code's logs or output, and that an earlier version wrote, has not come from the version in use " +
		"for a day of running services; the status names the line and what holds instead, until it comes again."}

func silentText(version string, p decl.Pattern) string {
	return "Claude Code " + version + " has not written " + p.Lost + " for a day; " + p.Instead + "."
}

// textSeen is what is kept of a text under a version.
type textSeen struct {
	matched int64         // when it was last seen, in Unix milliseconds; 0 for never
	ran     time.Duration // how long services ran since with cause to write it
	// due is when it was last found due, since the last time it was seen; zero for not.
	due     time.Time
	changed bool // since it was last written
}

func (t *textSeen) silent() bool { return t.ran >= silentAfter }

// sawTexts takes a look at a running service. The time since the look before counts
// for each text that is due: one that a run writes at its start stays due under the
// version, with any service, until it is seen; one of a session is due only as long
// as a session is open that should have written it.
func (m *Module) sawTexts(s services.Texts) {
	if !m.there[s.Version] {
		return
	}
	now, turned := m.c.Now(), false
	of := m.texts[s.Version]
	if of == nil {
		of = map[string]*textSeen{}
		m.texts[s.Version] = of
	}
	at := func(name string) *textSeen {
		if of[name] == nil {
			of[name] = &textSeen{}
		}
		return of[name]
	}
	for _, p := range claudetext.Patterns {
		if p.Comes == decl.ByOccasion || !s.Online {
			continue
		}
		since, due := s.Due[p.Name]
		t := of[p.Name]
		if t != nil {
			due = due && since.UnixMilli() > t.matched || p.Comes == decl.AtStart && (t.ran > 0 || !t.due.IsZero())
		}
		if !due {
			continue
		}
		t = at(p.Name)
		if gap := now.Sub(t.due); !t.due.IsZero() && gap > 0 && gap <= lookGap {
			was := t.silent()
			t.ran, t.changed = t.ran+gap, true
			turned = turned || t.silent() != was
		}
		t.due = now
	}
	for name, seen := range s.Seen {
		t, ms := at(name), seen.UnixMilli()
		if ms <= t.matched && t.matched <= now.UnixMilli() { // one from the future is of a clock that was put back
			continue
		}
		turned = turned || t.matched == 0 || t.silent()
		*t = textSeen{matched: ms, changed: true}
	}
	if turned || now.Sub(m.written) >= writeTexts {
		m.saveTexts()
	}
}

// silent are the texts that the version no longer writes, though an earlier one did.
func (m *Module) silent(version string) []decl.Pattern {
	return slices.DeleteFunc(slices.Clone(claudetext.Patterns), func(p decl.Pattern) bool {
		t := m.texts[version][p.Name]
		return p.Comes == decl.ByOccasion || t == nil || !t.silent() || !m.wroteBefore(version, p.Name)
	})
}

// tells says that it is known whether the version writes the text: it was seen, or
// was due for so long without.
func (t *textSeen) tells() bool { return t != nil && (t.matched != 0 || t.silent()) }

// wroteBefore tells whether the version before this one was seen with the text: the
// newest before it of which that is known, so that one that lived too short to show a
// text hides none, and a text that is gone for good is not told of each later version.
func (m *Module) wroteBefore(version, text string) bool {
	before := ""
	for v, of := range m.texts {
		if of[text].tells() && releases.Compare(v, version) < 0 && (before == "" || releases.Compare(v, before) > 0) {
			before = v
		}
	}
	return before != "" && m.texts[before][text].matched != 0
}

func (m *Module) listSilent(b *statusdoc.Builder) {
	version := m.c.Facts().ClaudeInUse()
	for _, p := range m.silent(version) {
		b.Limit(limitSilent.Name, silentText(version, p))
	}
}

// forgetTexts lets go of the versions that are gone, but for the newest that tells of a
// text (textSeen.tells) while no later one does: that one is the version before.
func (m *Module) forgetTexts() {
	gone := map[string][]string{}
	for v, of := range m.texts {
		for text, t := range of {
			if !m.there[v] && (!t.tells() || m.toldLater(v, text)) {
				gone[v] = append(gone[v], text)
			}
		}
	}
	if len(gone) == 0 {
		return
	}
	for v, texts := range gone {
		for _, text := range texts {
			delete(m.texts[v], text)
		}
		if len(m.texts[v]) == 0 {
			delete(m.texts, v)
		}
	}
	m.write(func(tx *store.Tx) error {
		for v, texts := range gone {
			for _, text := range texts {
				if _, err := tx.Exec(`DELETE FROM capabilities_texts WHERE version = ? AND text = ?`, v, text); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

func (m *Module) toldLater(version, text string) bool {
	for v, of := range m.texts {
		if of[text].tells() && releases.Compare(v, version) > 0 {
			return true
		}
	}
	return false
}

// saveTexts writes what changed since the last time.
func (m *Module) saveTexts() {
	m.written = m.c.Now()
	type row struct {
		version, text string
		textSeen
	}
	var rows []row
	for v, of := range m.texts {
		for text, t := range of {
			if t.changed {
				t.changed = false
				rows = append(rows, row{v, text, *t})
			}
		}
	}
	if len(rows) == 0 {
		return
	}
	slices.SortFunc(rows, func(a, b row) int { return strings.Compare(a.version+" "+a.text, b.version+" "+b.text) })
	m.write(func(tx *store.Tx) error {
		for _, r := range rows {
			if _, err := tx.Exec(`INSERT INTO capabilities_texts (version, text, matched, ran) VALUES (?, ?, ?, ?)
				ON CONFLICT (version, text) DO UPDATE SET matched = excluded.matched, ran = excluded.ran`,
				r.version, r.text, r.matched, r.ran.Milliseconds()); err != nil {
				return err
			}
		}
		return nil
	})
}

func (m *Module) loadTexts(tx *store.Tx) error {
	rows, err := tx.Query(`SELECT version, text, matched, ran FROM capabilities_texts`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var version, text string
		var matched, ran int64
		if err := rows.Scan(&version, &text, &matched, &ran); err != nil {
			return err
		}
		if m.texts[version] == nil {
			m.texts[version] = map[string]*textSeen{}
		}
		m.texts[version][text] = &textSeen{matched: matched, ran: time.Duration(ran) * time.Millisecond}
	}
	return rows.Err()
}
