package status

import (
	"fmt"
	"os"
	"slices"
	"strconv"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/statusdoc"
	"nestbox/internal/decl"
	"nestbox/internal/ipc"
	"nestbox/internal/textfmt"
)

// rowsField is the member of a host's field that has the rows of services
// (decl.ServiceKind.StatusField).
const rowsField = "services"

// serviceForm is the row of a service that is no folder's.
type serviceForm struct {
	Name     string     `json:"name" doc:"its name: the extension's"`
	State    string     `json:"state" doc:"starting, running, exited (it ended by itself), backoff (it waits for its next start), stopped, held (it waits to be allowed), off (you turned it off) or unknown" unsure:"unknown"`
	Reason   *string    `json:"reason" doc:"why, as a code such as waiting_environment or not_allowed, or as exit 1"`
	Since    *time.Time `json:"since" doc:"since when it is in this state"`
	Restarts int        `json:"restarts" doc:"how often it was started again after it had ended by itself, since you last added, set, updated or restarted it"`
	MemoryMB *int       `json:"memory_mb" doc:"the memory its processes use"`
	LogsMB   *int       `json:"logs_mb" doc:"the size of its log, without the data of the extension"`
	Log      string     `json:"log" doc:"the file with what its runs printed that ended by themselves"`
	NotRead  []string   `json:"not_read" doc:"the names of the fields of this object that could not be read"`
}

type extensionsForm struct {
	Problem     []string      `json:"problem" doc:"the names of those that do not work as they should, as nestbox extensions says; null before they were looked at" is:"list of text or null"`
	LateReports []string      `json:"late_reports" doc:"the names of those that did not get their report in time" is:"list of text or null"`
	Services    []serviceForm `json:"services" doc:"a row for each extension with a background service" is:"list or null"`
	NotRead     []string      `json:"not_read" doc:"the names of the fields of this object that could not be read"`
}

// serviceRows puts a row for each service whose kind has a field of the host into
// that field.
func serviceRows(c core.Core, host *section, given map[ipc.Service]statusdoc.Fields, now time.Time) {
	kinds := decl.ServiceKindsOf(c.Declarations())
	rows := map[string][]map[string]any{}
	for _, k := range kinds {
		if k.StatusField != "" {
			rows[k.StatusField] = []map[string]any{}
		}
	}
	for _, of := range c.Services().All() {
		field := kinds[of.Kind].StatusField
		if field == "" {
			continue
		}
		row := host.doc.section(field + "." + rowsField + "." + of.Name + ".")
		row.take(given[of])
		serviceDefaults(c, row, of, now)
		rows[field] = append(rows[field], row.fields)
	}
	for field, of := range rows {
		if v, given := obj(host.fields[field])[rowsField]; given && v == nil {
			continue // its module says that they could not be read
		}
		host.set(field+"."+rowsField, statusdoc.Value{Value: of, Source: sourceKeeper, At: now})
	}
}

// serviceDefaults fills the fields of a service's row that the core knows.
func serviceDefaults(c core.Core, s *section, of ipc.Service, now time.Time) {
	state, reason, since := serviceState(c, of)
	s.put("name", of.Name, sourceKeeper, now)
	s.put("state", state, sourceKeeper, now)
	s.put("reason", orNil(reason), sourceKeeper, now)
	if since.IsZero() {
		s.put("since", nil, sourceKeeper, now)
	} else {
		s.put("since", since.UTC(), sourceKeeper, now)
	}
	r, _ := c.Services().Record(of)
	s.put("restarts", r.Restarts, sourceRecord, now)
	s.put("log", c.Layout().ServiceLog(of.Parts()), sourceDataLocation, now)
}

func orNil(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// serviceState is how a service stands, in the words all kinds share, why, and since
// when.
func serviceState(c core.Core, of ipc.Service) (state, reason string, since time.Time) {
	p, reported := c.Servers().StateOf(of)
	holds := c.Services().Holds(of)
	switch {
	case reported && (p.State == ipc.StateRunning || p.State == ipc.StateStarting):
		return p.State, "", p.Since
	case !reported && c.Facts().Keeper().Version == "":
		return StateUnknown, "", time.Time{} // the keeper has not said yet what runs
	case len(holds) > 0:
		for _, h := range holds {
			if h.Reason == ipc.HoldOff {
				return ipc.HoldOff, "", h.Since
			}
		}
		return ipc.StateHeld, holds[0].Reason, holds[0].Since
	case c.Facts().WaitsFor(of) != "":
		return ipc.StateStarting, c.Facts().WaitsFor(of), time.Time{}
	case !reported, p.State == ipc.StateHeld:
		// Held by no hold of a module: its turn to start comes, as after an update,
		// when one service starts first.
		return ipc.StateStarting, "", time.Time{}
	case p.State == ipc.StateExited || p.State == ipc.StateBackoff:
		reason = p.EndReason()
	}
	return p.State, reason, p.Since
}

// serviceTables writes a block for each field of the host that has a row of a
// service.
func (t *texter) serviceTables(host map[string]any) {
	for _, field := range shownInBlocks(host) {
		rows := rowsOf(host[field])
		table := make([][]string, 0, len(rows))
		for _, x := range rows {
			r := obj(x)
			log := str(r["log"])
			if home, err := os.UserHomeDir(); err == nil {
				log = textfmt.HomePath(log, home)
			}
			table = append(table, []string{str(r["name"]), str(r["state"]), strconv.Itoa(count(r["restarts"])),
				megabytes(r, "memory_mb"), megabytes(r, "logs_mb"), log})
		}
		t.out.Blank()
		t.out.Heading("Services of " + field + t.rowsRead(field, rows))
		t.out.GridKeys([]string{"NAME", "STATE", "RESTARTS", "MEMORY", "LOGS", "LOG"}, table, 0, 5)
	}
}

// rowsRead is ", read <time>" for rows of which a figure was read well before the
// status was made, by the oldest.
func (t *texter) rowsRead(field string, rows []any) string {
	note, oldest := "", time.Time{}
	for _, x := range rows {
		prefix := "host." + field + "." + rowsField + "." + str(obj(x)["name"])
		for _, k := range []string{"memory_mb", "logs_mb"} {
			at := t.doc.Sources[prefix+"."+k].ReadAt
			if n := t.readNote(prefix, k, t.doc.Host["observed_at"]); n != "" && (note == "" || at.Before(oldest)) {
				note, oldest = n, at
			}
		}
	}
	return note
}

// serviceFields are the fields of the host that have the rows of services.
func serviceFields(host map[string]any) []string {
	var out []string
	for _, k := range orderedKeys(host, nil) {
		if _, ok := obj(jsonShape(host[k]))[rowsField].([]any); ok {
			out = append(out, k)
		}
	}
	return out
}

// shownInBlocks are those of them that have a row, each shown in a block of its own;
// one without any is a value at its normal state, counted like the others.
func shownInBlocks(host map[string]any) []string {
	return slices.DeleteFunc(serviceFields(host), func(field string) bool { return len(rowsOf(host[field])) == 0 })
}

func rowsOf(v any) []any { return list(obj(jsonShape(v))[rowsField]) }

func megabytes(row map[string]any, field string) string {
	switch {
	case unread(row, field):
		return Unknown
	case row[field] == nil:
		return "-"
	}
	return fmt.Sprintf("%d MB", count(row[field]))
}
