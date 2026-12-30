package versions

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/decl"
	"nestbox/internal/releases"
	"nestbox/internal/store"
	"nestbox/internal/switchlog"
	"nestbox/internal/versions/items"
)

// convertRows brings the rows of the two modules of before, one for Claude Code
// and one for nestbox, into the tables of this one, and gives it their holds. Their
// tables go afterwards, with this module's own migration. What only served an
// update that was under way is dropped: the switch that converts the data is the
// answer to it.
var convertRows = decl.Converter{Format: store.FormatName, From: 1,
	Converts: []string{"claudever_versions", "claudever_state", "selfupdate_versions", "selfupdate_state", "holds.module"},
	Run: func(c decl.Conversion) error {
		for _, step := range []func(decl.Conversion) error{convertClaude, convertNestbox} {
			if err := step(c); err != nil {
				return err
			}
		}
		if _, err := c.Tx().Exec(`UPDATE holds SET module = ? WHERE module = 'claudever'`, items.Module); err != nil {
			return fmt.Errorf("holds: %w", err)
		}
		return nil
	}}

func convertClaude(c decl.Conversion) error {
	const versions, state = "claudever_versions", "claudever_state"
	states, err := formerRows(c.Tx(), state, "channel", "active", "previous", "last_check_at", "last_outcome", "last_found", "last_success_at", "failing_since", "rollout")
	if err != nil {
		return err
	}
	rows, err := formerRows(c.Tx(), versions, "version", "state", "reason", "sha256", "verified_at", "ran_here", "held_by")
	if err != nil {
		return err
	}
	st := former{}
	if len(states) > 0 {
		st = states[0]
		word, reason := outcomeOf(items.Claude, st.text("last_outcome"))
		if st.text("last_outcome") == "new_version" && st.text("last_found") != st.text("active") && !hasVersion(rows, st.text("last_found")) {
			reason = api.ReasonFetchFailed // the row of one that could not be fetched was taken away
		}
		if err := put(c.Tx(), "versions_checks", former{"kind": items.Claude, "name": items.Claude, "channel": st["channel"], "in_use": st["active"],
			"previous": st["previous"], "last_check_at": st["last_check_at"], "last_outcome": word, "last_reason": reason,
			"last_found": st["last_found"], "last_success_at": st["last_success_at"], "failing_since": st["failing_since"]}); err != nil {
			return err
		}
		var under struct {
			Version string `json:"version"`
			Stage   string `json:"stage"`
		}
		if text := st.text("rollout"); text != "" {
			_ = json.Unmarshal([]byte(text), &under) // one that cannot be read is dropped too
			became := "The switch of the services to it was under way; it begins anew with the next check that finds it."
			if under.Stage == "rollback" {
				became = "The services were going back from it; the update starts each with the version in use."
			}
			c.Changed(state, under.Version, became, false)
		}
	}
	for _, r := range rows {
		version, word := r.text("version"), r.text("state")
		switch word {
		case "active", "canary", items.Verified:
			word = items.Verified
			if version == st.text("active") {
				word = items.InUse
			}
		case items.Bad, items.Held:
		case items.Downloading:
			c.Changed(versions, version, "It was being fetched; it is fetched again at the next check that finds it.", false)
			continue
		default:
			c.Changed(versions, version, "Its state, "+word+", is not known; it is looked at anew.", false)
			continue
		}
		if err := put(c.Tx(), "versions_items", former{"kind": items.Claude, "name": items.Claude, "version": version, "state": word, "reason": r["reason"],
			"sha256": r["sha256"], "verified_at": r["verified_at"], "ran_here": r["ran_here"], "held_by": r["held_by"]}); err != nil {
			return err
		}
	}
	return nil
}

func convertNestbox(c decl.Conversion) error {
	const versions, state = "selfupdate_versions", "selfupdate_state"
	rows, err := formerRows(c.Tx(), state, "last_check_at", "last_outcome", "last_success_at", "failing_since", "warden_version", "updated_at",
		"previous_bin", "last_found", "waiting", "forced", "forced_by")
	if err != nil {
		return err
	}
	st := former{}
	if len(rows) > 0 {
		st = rows[0]
		word, reason := outcomeOf(items.Nestbox, st.text("last_outcome"))
		waits := ""
		if w := strings.Fields(st.text("waiting")); len(w) > 0 {
			w = append(w, "", "")
			b, _ := json.Marshal(items.Waiting{Version: w[0], Minimum: w[1], First: w[2], Reason: api.ReasonConversion})
			waits = string(b)
		}
		// Nothing waits for idle folders after the switch, so waiting_since is empty.
		if err := put(c.Tx(), "versions_checks", former{"kind": items.Nestbox, "name": items.Nestbox, "in_use": st["warden_version"],
			"in_use_since": st.inMillis("updated_at"), "previous": st["previous_bin"], "last_check_at": st.inMillis("last_check_at"),
			"last_outcome": word, "last_reason": reason, "last_found": st["last_found"], "last_success_at": st.inMillis("last_success_at"),
			"failing_since": st.inMillis("failing_since"), "waits": waits}); err != nil {
			return err
		}
		c.Changed(switchlog.OnCommands, "update", "'nestbox update' now updates at once. To see the versions, use 'nestbox version'.", true)
		// One that is complete left its version there; it is no request any more.
		if v := st.text("forced"); releases.Compare(v, st.text("warden_version")) > 0 {
			c.Changed(state, v, "An update to it was asked for; this switch is the answer.", false)
		}
	}
	if rows, err = formerRows(c.Tx(), versions, "version", "state", "reason", "sha256", "placed_at"); err != nil {
		return err
	}
	for _, r := range rows {
		version, word := r.text("version"), r.text("state")
		switch word {
		case "placed":
			word = items.Verified
			if version == st.text("warden_version") {
				word = items.InUse
			}
		case items.Bad, items.Refused:
		default:
			c.Changed(versions, version, "Its state, "+word+", is not known; it is looked at anew.", false)
			continue
		}
		if err := put(c.Tx(), "versions_items", former{"kind": items.Nestbox, "name": items.Nestbox, "version": version, "state": word,
			"reason": r["reason"], "sha256": r["sha256"], "placed_at": r.inMillis("placed_at")}); err != nil {
			return err
		}
	}
	return nil
}

// outcomes are the outcomes of a check as the modules before stored them, each kind in
// words of its own, and what they become. A word without a line here stays.
var outcomes = []struct{ kind, former, word, reason string }{
	{items.Claude, "new_version_waits", api.OutcomeNewVersion, ""},
	{items.Claude, "below_minimum", api.OutcomeRefused, api.ReasonBelowMinimum},
	{items.Claude, "failed", api.OutcomeCheckFailed, ""},
	{items.Nestbox, "current", api.OutcomeUpToDate, ""},
	{items.Nestbox, "new", api.OutcomeNewVersion, ""},
	{items.Nestbox, "failed", api.OutcomeCheckFailed, ""},
	{items.Nestbox, "clash", api.OutcomeWaiting, api.ReasonExtension},
	{items.Nestbox, "waiting", api.OutcomeWaiting, api.ReasonConversion},
	{items.Nestbox, "no_key", api.OutcomeNotChecked, ""},
}

func outcomeOf(kind, former string) (word, reason string) {
	for _, o := range outcomes {
		if o.kind == kind && o.former == former {
			return o.word, o.reason
		}
	}
	return former, ""
}

func hasVersion(rows []former, version string) bool {
	return slices.ContainsFunc(rows, func(r former) bool { return r.text("version") == version })
}

// former is a row by its columns.
type former map[string]any

func (r former) text(column string) string {
	s, _ := r[column].(string)
	return s
}

// inMillis is a time that was stored in seconds.
func (r former) inMillis(column string) int64 {
	s, _ := r[column].(int64)
	return s * int64(time.Second/time.Millisecond)
}

// formerRows are the rows of a table of before, of the columns named those that it
// has: an earlier release wrote fewer. There are none without the table.
func formerRows(tx *sql.Tx, table string, columns ...string) ([]former, error) {
	has, err := columnsOf(tx, table)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", table, err)
	}
	columns = slices.DeleteFunc(slices.Clone(columns), func(c string) bool { return !slices.Contains(has, c) })
	if len(columns) == 0 {
		return nil, nil
	}
	rows, err := tx.Query(`SELECT ` + strings.Join(columns, ", ") + ` FROM ` + table + ` ORDER BY rowid`)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", table, err)
	}
	defer rows.Close()
	var out []former
	for rows.Next() {
		vals, at := make([]any, len(columns)), make([]any, len(columns))
		for i := range vals {
			at[i] = &vals[i]
		}
		if err := rows.Scan(at...); err != nil {
			return nil, fmt.Errorf("%s: %w", table, err)
		}
		r := former{}
		for i, c := range columns {
			r[c] = vals[i]
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func columnsOf(tx *sql.Tx, table string) ([]string, error) {
	rows, err := tx.Query(`SELECT name FROM pragma_table_info(?)`, table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		out = append(out, name)
	}
	return out, rows.Err()
}

// put writes a row; a column that r lacks, or that the table of before had not,
// keeps its default.
func put(tx *sql.Tx, table string, r former) error {
	var columns, marks []string
	var vals []any
	for c, v := range r {
		if v != nil {
			columns, marks, vals = append(columns, c), append(marks, "?"), append(vals, v)
		}
	}
	_, err := tx.Exec(`INSERT OR REPLACE INTO `+table+` (`+strings.Join(columns, ", ")+`) VALUES (`+strings.Join(marks, ", ")+`)`, vals...)
	if err != nil {
		return fmt.Errorf("%s: %w", table, err)
	}
	return nil
}

// ClaudeInUse reads the Claude Code version in use from the database as it stands,
// of this form or of the one before, for a program that works on it without a
// warden; "" when it says none.
func ClaudeInUse(tx *sql.Tx) (string, error) {
	for _, from := range []struct{ table, query string }{
		{"versions_checks", `SELECT in_use FROM versions_checks WHERE kind = '` + items.Claude + `'`},
		{"claudever_state", `SELECT active FROM claudever_state WHERE id = 1`},
	} {
		has, err := columnsOf(tx, from.table)
		if err != nil {
			return "", err
		}
		if len(has) == 0 {
			continue
		}
		var version string
		err = tx.QueryRow(from.query).Scan(&version)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return "", err
		}
		if version != "" {
			return version, nil
		}
	}
	return "", nil
}
