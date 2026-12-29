package nestbox

import (
	"maps"
	"reflect"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/releases"
	"nestbox/internal/store"
	"nestbox/internal/versions/items"
)

// load reads what is kept of nestbox's versions.
func (m *Part) load() error {
	return m.c.Tx(func(tx *store.Tx) (err error) {
		if m.vers, err = m.rows.Items(tx); err != nil {
			return err
		}
		c, _, err := m.rows.Checks(tx)
		if err != nil {
			return err
		}
		m.st = state{LastCheck: c.LastCheck, LastSuccess: c.LastSuccess, FailingSince: c.FailingSince,
			Outcome: c.Outcome, Reason: c.Reason, Found: c.Found, WardenVersion: c.InUse, UpdatedAt: c.InUseSince,
			KeeperWaitSince: c.WaitingSince, PreviousBin: c.Previous, LastSwitch: c.LastSwitch}
		if w := c.Waits; w != nil {
			m.st.Waiting, m.st.WaitingMinimum, m.st.WaitingFirst = w.Version, w.Minimum, w.First
		}
		m.loadAsked()
		return nil
	})
}

// loadAsked takes what was asked for from the versions it was asked of.
func (m *Part) loadAsked() {
	var before *before
	for name, v := range m.vers {
		switch a := v.Asked; {
		case a == nil:
		case a.Conversion:
			m.st.Forced, m.st.Standing, m.st.Opts, m.st.By = name, true, coredecl.UpdateArgs{Now: a.Begun}, a.By
		default:
			before = beforeOf(name, a)
		}
	}
	switch {
	case before == nil:
	case m.st.Standing:
		m.st.Before = before
	default:
		m.st.Forced, m.st.Opts, m.st.By = before.Forced, before.Opts, before.By
	}
}

func beforeOf(version string, a *items.Asked) *before {
	return &before{Forced: version, Opts: coredecl.UpdateArgs{Now: a.Now, NoTrial: a.NoTrial}, By: a.By}
}

// asked is, by its version, what was asked for and still stands.
func (s state) asked() map[string]*items.Asked {
	out := map[string]*items.Asked{}
	was := s.Before
	if s.Forced != "" && !s.Standing {
		was = &before{s.Forced, s.Opts, s.By}
	}
	if was != nil {
		out[was.Forced] = &items.Asked{Now: was.Opts.Now, NoTrial: was.Opts.NoTrial, By: was.By}
	}
	if s.Standing {
		out[s.Forced] = &items.Asked{Conversion: true, Begun: s.Opts.Now, By: s.By}
	}
	return out
}

func (m *Part) saveState() {
	if err := m.c.Tx(m.writeState); err != nil {
		m.c.Log().WarnErr("nestbox.save", err, "the update state could not be stored")
	}
}

func (m *Part) writeState(tx *store.Tx) error {
	s := m.st
	c := items.Checks{InUse: s.WardenVersion, InUseSince: s.UpdatedAt, Previous: s.PreviousBin, LastCheck: s.LastCheck, LastSuccess: s.LastSuccess,
		FailingSince: s.FailingSince, Outcome: s.Outcome, Reason: s.Reason, Found: s.Found, WaitingSince: s.KeeperWaitSince, LastSwitch: s.LastSwitch}
	if s.Waiting != "" {
		c.Waits = &items.Waiting{Version: s.Waiting, Minimum: s.WaitingMinimum, First: s.WaitingFirst, Reason: api.ReasonConversion}
	}
	if err := m.rows.PutChecks(tx, c); err != nil {
		return err
	}
	return m.writeAsked(tx)
}

// writeAsked keeps with each version what was asked of it. The version that waits
// for the user and one asked for have a row before they are fetched, which goes
// with the last of these.
func (m *Part) writeAsked(tx *store.Tx) error {
	want := m.st.asked()
	found := maps.Clone(want)
	if m.st.Waiting != "" {
		found[m.st.Waiting] = nil
	}
	for name := range found {
		if m.vers[name] == nil {
			m.vers[name] = &items.Item{State: m.stateHere(name, items.Available)}
			if err := m.rows.Put(tx, name, m.vers[name]); err != nil {
				return err
			}
		}
	}
	for name, v := range m.vers {
		_, stands := found[name]
		if v.State == items.Available && !stands {
			delete(m.vers, name)
			if err := m.rows.Put(tx, name, nil); err != nil {
				return err
			}
			continue
		}
		if reflect.DeepEqual(v.Asked, want[name]) {
			continue
		}
		v.Asked = want[name]
		if err := m.rows.Put(tx, name, v); err != nil {
			return err
		}
	}
	return nil
}

// stateHere is the state of a version that nothing stands against: in use where it
// is the one that runs, else the one given.
func (m *Part) stateHere(version, other string) string {
	if version == m.c.Version() {
		return items.InUse
	}
	return other
}

func (m *Part) saveVersion(name string) {
	err := m.c.Tx(func(tx *store.Tx) error { return m.rows.Put(tx, name, m.vers[name]) })
	if err != nil {
		m.c.Log().WarnErr("nestbox.save", err, "a version's record could not be stored", "version", name)
	}
}

func (m *Part) setVersion(name, st, reason, sha string) {
	v := m.vers[name]
	if v == nil {
		v = &items.Item{}
		m.vers[name] = v
	}
	v.State, v.Reason = st, reason
	if sha != "" {
		v.SHA, v.PlacedAt = sha, m.c.Now()
	}
	m.saveVersion(name)
}

// setRefused records a release that was refused, with the mark of what the site had for
// it.
func (m *Part) setRefused(ref *releases.RefusedError) {
	v := m.vers[ref.Version]
	if v == nil {
		v = &items.Item{}
		m.vers[ref.Version] = v
	}
	v.SHA, v.PlacedAt = ref.Mark, time.Time{}
	m.setVersion(ref.Version, items.Refused, ref.Reason, "")
}

// placed records that the version is here and nothing stands against it; sha is
// its SHA-256 where that is new.
func (m *Part) placed(name, sha string) {
	m.setVersion(name, m.stateHere(name, items.Verified), "", sha)
}

// noteInUse has the running version be the one in use, in place of the one before.
func (m *Part) noteInUse(tx *store.Tx, before string) error {
	put := func(name, state string) error {
		m.vers[name].State = state
		return m.rows.Put(tx, name, m.vers[name])
	}
	if v := m.vers[before]; v != nil && v.State == items.InUse {
		if err := put(before, items.Verified); err != nil {
			return err
		}
	}
	name := m.c.Version()
	switch v := m.vers[name]; {
	case v == nil:
		m.vers[name] = &items.Item{}
	case v.State != items.Verified && v.State != items.Available: // one that failed stays so
		return nil
	}
	return put(name, items.InUse)
}
