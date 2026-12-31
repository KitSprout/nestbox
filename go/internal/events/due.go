package events

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"nestbox/internal/store"
)

// A Due is an event of which something is still to be handed out: its opening, its end, or
// both where it ended before anybody was told that it had opened.
type Due struct {
	Event
	Opening, End bool
}

// Due are the events of which something is still to be handed out, oldest first. For one that
// has ended, Ended is when its cause cleared, also where it was acknowledged before: that time
// is not stored, and is taken to be now, since what is due is handed out at once. What to do is
// left out where it names sessions, whose titles stand with their addresses: what is handed out
// can leave the computer.
func (s *Store) Due(ctx context.Context, tx *store.Tx) ([]Due, error) {
	evs, err := query(ctx, tx, `WHERE `+due)
	if err != nil || len(evs) == 0 {
		return nil, err
	}
	s.known(evs)
	out := make([]Due, len(evs))
	for i, ev := range evs {
		var opened bool
		if err := tx.QueryRowContext(ctx, `SELECT opening_handed_out FROM events WHERE id = ?`, ev.ID).Scan(&opened); err != nil {
			return nil, err
		}
		out[i] = Due{Event: ev, Opening: !opened, End: ev.over()}
		if c, ok := s.codes[ev.Code].(*Code); ok && c.advisesSessions(ev.Fields) {
			out[i].ToDo = ""
		}
		if ev.State == Acknowledged && ev.over() {
			out[i].Ended = s.clk.Now().UTC()
		}
	}
	return out, nil
}

// advisesSessions says whether what to do names addresses of the fields.
func (c *Code) advisesSessions(fields map[string]string) bool {
	return slices.ContainsFunc(c.forms, func(f Form) bool {
		return slices.ContainsFunc(sayPart.FindAllStringSubmatch(f.ToDo, -1), func(m []string) bool { return m[2] == ":address" && fields[m[1]] != "" })
	})
}

// over says whether the event's cause has cleared.
func (e Event) over() bool { return e.State != Open && !e.Held }

// HandedOut marks what was due of the events as handed out.
func (s *Store) HandedOut(ctx context.Context, tx *store.Tx, given []Due) error {
	for _, d := range given {
		if _, err := tx.ExecContext(ctx, `UPDATE events SET opening_handed_out = 1, end_handed_out = max(end_handed_out, ?) WHERE id = ?`,
			d.End, d.ID); err != nil {
			return fmt.Errorf("marking event %d as handed out: %w", d.ID, err)
		}
	}
	return nil
}

// Over are those of the ids whose event has ended, by its cause and not by an acknowledgement,
// or is no longer kept.
func (s *Store) Over(ctx context.Context, tx *store.Tx, ids []int64) (map[int64]bool, error) {
	over := map[int64]bool{}
	if len(ids) == 0 {
		return over, nil
	}
	for _, id := range ids {
		over[id] = true
	}
	list, _ := json.Marshal(ids) // numbers always encode
	evs, err := query(ctx, tx, `WHERE id IN (SELECT value FROM json_each(?))`, string(list))
	for _, ev := range evs {
		over[ev.ID] = ev.over()
	}
	return over, err
}
