package status

import (
	"fmt"
	"strconv"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/statusdoc"
	"nestbox/internal/decl"
	"nestbox/internal/ipc"
)

// rowsField is the member of a host's field that has the rows of services
// (decl.ServiceKind.StatusField).
const rowsField = "services"

// serviceForm is the row of a service that is no folder's.
type serviceForm struct {
	Name     string     `json:"name" doc:"its name: the extension's"`
	State    string     `json:"state" doc:"starting, running, exited (it ended by itself), backoff (it waits for its next start), stopped, held (it waits to be allowed), off (you turned it off, or it is off at first) or unknown" unsure:"unknown"`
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
	state, reason, since := core.ServiceState(c, of)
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

// serviceTables writes a block for each field of the host that has a row of a
// service; one without any is a value at its normal state, counted like the others.
func (t *texter) serviceTables() {
	for _, field := range orderedKeys(t.doc.Host, nil) {
		in := obj(t.doc.Host[field])
		path := field + "." + rowsField
		rows, given := in[rowsField]
		switch {
		case !given:
			continue
		case unread(in, rowsField):
			t.out.Blank()
			t.out.Line(0, 2, "Services of "+field+": "+t.silent(path))
			continue
		case len(list(rows)) == 0:
			continue // counted with the host's
		}
		table := make([][]string, 0, len(list(rows)))
		var below [][]string
		note, oldest := "", time.Time{}
		for _, x := range list(rows) {
			r := obj(x)
			own := path + "." + str(r["name"]) + "."
			for _, k := range []string{"memory_mb", "logs_mb"} {
				if n, at := t.readNote(own+k), t.doc.Sources[own+k].ReadAt; n != "" && (note == "" || at.Before(oldest)) {
					note, oldest = n, at
				}
			}
			var sentences []string
			for _, x := range [][2]string{{"Memory", "memory_mb"}, {"Logs", "logs_mb"}} {
				if unread(r, x[1]) {
					sentences = append(sentences, x[0]+" "+t.silent(own+x[1])+".")
				}
			}
			below = append(below, sentences)
			state := str(r["state"])
			if why := str(r["reason"]); why != "" {
				state += ": " + stateWhy(state, why)
			}
			table = append(table, []string{str(r["name"]), state, strconv.Itoa(count(r["restarts"])),
				megabytes(r, "memory_mb"), megabytes(r, "logs_mb"), homePath(str(r["log"]))})
		}
		t.out.Blank()
		t.out.Heading("Services of " + field + note)
		t.out.GridNotes([]string{"NAME", "STATE", "RESTARTS", "MEMORY", "LOGS", "LOG"}, table, below, 5, 0)
	}
}

func megabytes(row map[string]any, field string) string {
	switch {
	case unread(row, field):
		return Unknown
	case row[field] == nil:
		return "-"
	}
	return fmt.Sprintf("%d MB", count(row[field]))
}
