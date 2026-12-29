package sessions

import (
	"context"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/logx"
	"nestbox/internal/sessions/files"
	"nestbox/internal/store"
)

// Whose a session is: the account it was begun under, which its transcript names. It is
// read with the title at the session's signals, and for the recorded sessions of which it
// is not known at the warden's start, in the sweep and when another account is in use.

const (
	// ownersBatch is how many transcripts one worker reads; what it found is recorded
	// before the next begins, so a warden that ends in between has lost no more.
	ownersBatch = 200
	// ownersTimeout bounds one worker: reading a batch takes well under a second.
	ownersTimeout = 30 * time.Second
	// ownersEvery is the time between two readings by the sweep, which comes each hour:
	// what a transcript has not said it seldom says later without a signal.
	ownersEvery = 24 * time.Hour
)

// ownersRead is the reading of the recorded sessions.
type ownersRead struct {
	busy  bool      // one is under way
	again bool      // another one was asked for meanwhile
	at    time.Time // when the last one began, by the calendar
}

// followOwner reads whose a session is from its transcript, until it is known.
func followOwner(cv *session) {
	if cv.organization == "" && cv.transcript != "" {
		cv.organization = files.OwnerOf(cv.transcript)
	}
}

func (m *Module) startOwners() {
	m.owners = ownersRead{}
	m.c.On(core.OnNotify(core.NotifySweep, core.Act, func(any) {
		if m.c.Now().Sub(m.owners.at) >= ownersEvery {
			m.readOwners()
		}
	}))
	m.c.On(core.OnFact(facts.FactAccount, core.Observe, func(fc facts.Change) {
		if fc.Old == nil {
			return // the first account known, not another one
		}
		// The active sessions of the services at once, since the query that brought the change
		// to light is answered after this; they are few. Their rows, and the others, follow.
		for _, cv := range m.sessions {
			followOwner(cv)
		}
		m.readOwners()
	}))
	m.readOwners()
}

// ownerJob is a recorded session of which it is not known whose it is.
type ownerJob struct{ id, localID, transcript string }

// readOwners reads the transcripts of the recorded sessions of which it is not known whose
// they are, the newest first. One whose transcript is gone or does not say stays unknown.
func (m *Module) readOwners() {
	if m.owners.busy {
		m.owners.again = true
		return
	}
	m.owners.at = clock.Calendar(m.c.Now())
	var jobs []ownerJob
	err := m.c.Tx(func(tx *store.Tx) error {
		rows, err := tx.Query(`SELECT id, local_id, transcript FROM sessions WHERE organization = '' ORDER BY created DESC, id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var j ownerJob
			if err := rows.Scan(&j.id, &j.localID, &j.transcript); err != nil {
				return err
			}
			jobs = append(jobs, j)
		}
		return rows.Err()
	})
	if err != nil {
		m.c.Log().WarnErr("sessions.owners", logx.Code(err, "db_read"), "the sessions of no known account could not be read")
		return
	}
	if len(jobs) > 0 {
		m.owners.busy = true
		m.nextOwners(jobs, len(jobs), 0, m.c.Now())
	}
}

// nextOwners reads the next batch of jobs in a worker and records what it found.
func (m *Module) nextOwners(jobs []ownerJob, all, found int, began time.Time) {
	if len(jobs) == 0 {
		m.owners.busy = false
		say := m.c.Log().Debug
		if found > 0 {
			say = m.c.Log().Info
		}
		say("sessions.owners", "the transcripts of the sessions of no known account were read", "sessions", all,
			"found", found, "ms", m.c.Now().Sub(began).Milliseconds())
		if m.owners.again {
			m.owners.again = false
			m.readOwners()
		}
		return
	}
	configDir, batch := m.c.Layout().ConfigDir, jobs[:min(len(jobs), ownersBatch)]
	core.Go(m.c, "sessions.owners", ownersTimeout, batch, func(ctx context.Context, batch []ownerJob) (ownersFound, error) {
		return ownersOf(ctx, configDir, batch), nil
	}, func(out ownersFound, err error) {
		if err == nil {
			err = m.keepOwners(out.owners)
		}
		if err != nil {
			m.c.Log().WarnErr("sessions.owners", logx.Code(err, "session_save_failed"), "whose some sessions are could not be recorded")
		}
		if out.read == 0 {
			out.read = len(batch) // passed over, or it would go on for good
		}
		m.nextOwners(jobs[out.read:], all, found+len(out.owners), began)
	})
}

// ownersFound is what a worker found: whose sessions are, by their ids, and how many of
// its jobs it came to.
type ownersFound struct {
	owners map[string]string
	read   int
}

// ownersOf reads the transcripts of the jobs until the time is over; the next worker goes
// on with the rest.
func ownersOf(ctx context.Context, configDir string, jobs []ownerJob) ownersFound {
	out := ownersFound{owners: map[string]string{}}
	for _, j := range jobs {
		if ctx.Err() != nil {
			break
		}
		if o := files.OwnerOf(files.TranscriptOf(j.transcript, j.localID, j.id, configDir)); o != "" {
			out.owners[j.id] = o
		}
		out.read++
	}
	return out
}

// keepOwners records whose sessions are, where it was not known.
func (m *Module) keepOwners(owners map[string]string) error {
	return m.c.Tx(func(tx *store.Tx) error {
		for id, o := range owners {
			if _, err := tx.Exec(`UPDATE sessions SET organization = ? WHERE id = ? AND organization = ''`, o, id); err != nil {
				return err
			}
			if cv := m.sessions[id]; cv != nil && cv.organization == "" {
				cv.organization = o
			}
		}
		return nil
	})
}
