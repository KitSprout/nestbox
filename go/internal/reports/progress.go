package reports

import (
	"errors"
	"time"

	"nestbox/internal/manifest"
	"nestbox/internal/manifest/ack"
	"nestbox/internal/schedule"
	"nestbox/internal/store"
)

// progress is how far the report is with one extension. Its times are the
// calendar's.
type progress struct {
	began  time.Time // what is given begins here
	until  time.Time // until when the report was taken
	tokens time.Time // the first hour of tokens still to be given
	due    time.Time // the last occurrence done, or from when an interval set since counts; zero: the first is due at once
	taken  time.Time // when the last one was taken; zero: none was
	tries  int       // those since then
	next   time.Time // when it is tried again, after a try
	reason string    // why the last try was not taken
}

// begin is the progress of a report just turned on, which is given what was since from.
func begin(from time.Time) progress {
	return progress{began: from, until: from.Truncate(time.Second), tokens: from.Truncate(time.Hour)}
}

// righted is the progress once the clock ran ahead and was put right: until
// then hours to come were given as if they had passed, so it begins a while
// back again. What comes twice changes nothing for a receiver.
func (p progress) righted(every time.Duration, now time.Time) progress {
	if p.next.After(now.Add(ack.Wait(p.tries))) { // a try that failed meanwhile
		p.next = now
	}
	ahead := now.Add(clockSlack)
	if !p.until.After(ahead) && !p.due.After(ahead) && !p.taken.After(ahead) {
		return p
	}
	again := begin(now.Add(-manifest.ReportFirstSpan))
	p.until, p.tokens, p.due, p.taken, p.tries, p.next = again.until, again.tokens, now.Add(-every), time.Time{}, 0, time.Time{}
	return p
}

// refused is the progress when the extension's manifest asks for no report
// any more: it is asked again an interval later.
func (p progress) refused(now time.Time) progress {
	p.due, p.tries, p.next, p.reason = now, 0, time.Time{}, ""
	return p
}

// scheduled is the schedule of a report at an interval. A live one has none.
func scheduled(c manifest.ReportChoice) schedule.Schedule {
	return schedule.Schedule{Every: c.Every, CatchUp: true}
}

// nextDue is when the next one is due, the first of those that were missed; zero: at once.
func (p progress) nextDue(c manifest.ReportChoice) time.Time {
	switch {
	case p.due.IsZero():
		return time.Time{}
	case c.Live:
		return p.due.Add(c.Interval())
	}
	_, next := scheduled(c).Due(time.Time{}, p.due, p.due, time.Local)
	return next
}

// changed is the progress when another interval was set: that counts from now on. The
// first report stays due at once, and a live one goes by the last.
func (p progress) changed(c manifest.ReportChoice, now time.Time) progress {
	if !p.due.IsZero() && !c.Live {
		p.due = now
	}
	return p
}

// at is when the next one is given or tried again; zero: at once.
func (p progress) at(c manifest.ReportChoice) time.Time {
	if p.tries > 0 {
		return p.next
	}
	return p.nextDue(c)
}

// took is the progress after a report up to until, with the tokens up to the
// hour tokens, was taken. The next is due as if none had failed: this one was that of the
// latest occurrence. A live one is due at the latest an interval after this one.
func (p progress) took(until, tokens time.Time, c manifest.ReportChoice, now time.Time) progress {
	done := until
	if !p.due.IsZero() && !c.Live {
		if latest, _ := scheduled(c).Due(time.Time{}, p.due, until, time.Local); !latest.IsZero() {
			done = latest
		}
	}
	p.due = done
	p.until, p.tokens, p.taken = until, tokens, now
	p.tries, p.next, p.reason = 0, time.Time{}, ""
	return p
}

// failed is the progress after a try that was not taken.
func (p progress) failed(said ack.Said, now time.Time) progress {
	t := ack.Tries{Count: p.tries}.Report(said, now)
	p.tries, p.next, p.reason = t.Count, t.Next, t.Reason
	return p
}

// late says whether a report is overdue for longer than lateAfter.
func (p progress) late(c manifest.ReportChoice, now time.Time) bool {
	due := p.nextDue(c)
	if due.IsZero() {
		due = p.began.Add(manifest.ReportFirstSpan) // when it was turned on
	}
	return now.Sub(due) > lateAfter
}

func ms(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

func fromMs(v int64) time.Time {
	if v == 0 {
		return time.Time{}
	}
	return time.UnixMilli(v).UTC()
}

func readProgress(tx *store.Tx) (out map[string]progress, err error) {
	rows, err := tx.Query(`SELECT extension, began, until, tokens, due, taken, tries, next, reason FROM reports_progress`)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	out = map[string]progress{}
	for rows.Next() {
		var name string
		var p progress
		var t [6]int64
		if err := rows.Scan(&name, &t[0], &t[1], &t[2], &t[3], &t[4], &p.tries, &t[5], &p.reason); err != nil {
			return nil, err
		}
		for i, to := range []*time.Time{&p.began, &p.until, &p.tokens, &p.due, &p.taken, &p.next} {
			*to = fromMs(t[i])
		}
		out[name] = p
	}
	return out, rows.Err()
}

func saveProgress(tx *store.Tx, name string, p progress) error {
	_, err := tx.Exec(`INSERT OR REPLACE INTO reports_progress (extension, began, until, tokens, due, taken, tries, next, reason)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, name, ms(p.began), ms(p.until), ms(p.tokens), ms(p.due), ms(p.taken), p.tries, ms(p.next), p.reason)
	return err
}

func dropProgress(tx *store.Tx, name string) error {
	_, err := tx.Exec(`DELETE FROM reports_progress WHERE extension = ?`, name)
	return err
}
