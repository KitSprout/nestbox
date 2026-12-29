package login

import (
	"slices"
	"time"

	"nestbox/internal/core"
)

// query is a query that goes by the account in use and waits for a read of the login.
type query struct {
	since  time.Time // a read that began before this does not serve it
	answer func()
	timer  *core.Timer
}

// beforeQuery has the login read, for a query that goes by the account in use: somebody
// can have logged in to another one since it was read. answer is called at once where the
// last read is fresh, a failed one too, or where none can be made now; else when a read
// has ended, that under way for all that come meanwhile, and at the latest after
// queryWait. What is known then is what the query goes by.
func (m *Module) beforeQuery(answer func()) {
	now := m.c.Now()
	since := now.Add(-freshFor)
	if m.readBegan.After(since) {
		answer()
		return
	}
	// One under way that began long ago ends too old: another one follows it.
	if !m.reading || !m.runBegan.After(since) {
		m.read()
	}
	if !m.reading {
		answer()
		return
	}
	q := &query{since: since, answer: answer}
	q.timer = m.c.At(now.Add(queryWait), core.Report, "login.query", func() {
		m.queries = slices.DeleteFunc(m.queries, func(w *query) bool { return w == q })
		answer()
	})
	m.queries = append(m.queries, q)
}

// answerQueries lets the queries go on that a read which ended serves. It comes after
// the other modules have heard of the account that the read named.
func (m *Module) answerQueries(data any) {
	r, ok := data.(core.LoginRead)
	if !ok {
		return
	}
	if r.Began.After(m.readBegan) {
		m.readBegan = r.Began
	}
	waiting := m.queries
	m.queries = nil
	for _, q := range waiting {
		if !r.Began.After(q.since) {
			m.queries = append(m.queries, q)
			continue
		}
		q.timer.Stop()
		q.answer()
	}
}
