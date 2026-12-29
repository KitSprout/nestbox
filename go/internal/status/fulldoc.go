package status

import (
	"strings"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/decl"
)

// fullText is the document as the full text lays it out: a line for each value, so
// what stands in one object of the document comes apart under a label of its own, and
// what one line says of two values comes together. A value that could not be read is the
// word unknown there.
func fullText(d Doc) Doc {
	d = plain(d)
	out := Doc{Host: map[string]any{}, Sources: map[string]Source{}, Events: d.Events}
	object := func(field string) map[string]any { return obj(d.Host[field]) }
	line := func(label, path string) { // of the value at the path, where it was given
		in, name := d.Host, path
		if o, member, deeper := strings.Cut(path, "."); deeper {
			in, name = object(o), member
		}
		v, given := in[name]
		if !given {
			return
		}
		if unread(in, name) {
			v = Unknown
		}
		out.Host[label] = v
		src, own := d.Sources[path]
		if !own { // it was read with its object
			o, _, _ := strings.Cut(path, ".")
			src = d.Sources[o]
		}
		out.Sources["host."+label] = src
	}
	for _, l := range [][2]string{{"name", "host"}, {"summary", "summary"}, {"observed_at", "observed_at"}, {"keeper", "keeper"}, {"limits", "limits"},
		{"logins", "logins"}, {"backup", "backup"}, {"blocked", "inbox.blocked"}, {"entry_sender_only", "inbox.entry_sender_only"},
		{"claude_missing", "claude_code.missing"}, {"claude_logs_outside", "resources.claude_logs_outside"}, {"usage_recording", "usage.recording"},
		{"link", "install.link"}, {"start_at_boot", "install.start_at_boot"}, {"system_service", "install.system_service"},
		{"extensions", "extensions"}, {"extension_problem", "extensions.problem"}, {"late_reports", "extensions.late_reports"}, {"inbox", "inbox"}} {
		line(l[0], l[1])
	}
	if in := object("inbox"); in != nil {
		if unread(in, "unread") {
			out.Host["inbox"] = Unknown
		}
		delete(in, "blocked")
		delete(in, "entry_sender_only")
		delete(in, "not_read")
	}
	for _, field := range []string{"backup", "extensions"} {
		delete(object(field), "not_read")
	}
	delete(object("extensions"), "problem")
	delete(object("extensions"), "late_reports")
	at, _ := timeOf(d.Host["observed_at"])
	if cc := object("claude_code"); cc != nil {
		out.Host["claude_code"] = map[string]any{"state": cc["state"], "version": cc["version"]}
		out.Sources["host.claude_code"] = d.Sources["claude_code"]
		if u := updates(cc, at, d.CheckFailedAfter); u != nil {
			u["channel"] = cc["channel"]
			out.Host["claude_update"], out.Sources["host.claude_update"] = u, d.Sources["claude_code"]
		}
	}
	if u := updates(object("nestbox"), at, d.CheckFailedAfter); u != nil {
		out.Host["nestbox_update"], out.Sources["host.nestbox_update"] = u, d.Sources["nestbox"]
	}
	for _, f := range d.Folders {
		short, of := str(f["folder"]), map[string]any{}
		for k, v := range f {
			if k == "not_read" {
				continue
			}
			label := k
			switch k {
			case "folder":
				label = "short"
			case "claude_version":
				label = "version"
			}
			if unread(f, k) {
				v = Unknown
			}
			of[label], out.Sources["folders."+short+"."+label] = v, d.Sources["folders."+short+"."+k]
		}
		of["observed_at"] = d.Host["observed_at"]
		out.Folders = append(out.Folders, of)
	}
	for path, src := range d.Sources {
		if strings.Contains(path, "."+rowsField+".") {
			out.Sources["host."+path] = src
		}
	}
	for _, field := range orderedKeys(d.Host, nil) { // one that no line above knows
		if _, known := PlacementOf("host", field); known || field == decl.NotRead || isObject(field) {
			continue
		}
		line(field, field)
		delete(object(field), decl.NotRead)
	}
	return out
}

// updates is how the updates of one program stand, for a line; nil where that is not
// said, as while nothing gives it.
func updates(versions map[string]any, at time.Time, limit time.Duration) map[string]any {
	if str(versions["mode"]) == "" {
		return nil
	}
	s := api.Standing{Outcome: str(versions["outcome"]), Reason: str(versions["reason"]), Detail: str(versions["detail"]), Version: str(versions["available"])}
	if to := obj(versions["switch"]); to != nil {
		s.Version, s.Stage = str(to["to"]), str(to["stage"])
	}
	if s.Version == "" { // what is said is of the version in use
		s.Version = str(versions["version"])
	}
	since, failing := timeOf(versions["check_failed_since"])
	return map[string]any{"mode": versions["mode"], "last_check_at": versions["last_check_at"], "last_text": s.Text(), "last_reason": s.Reason,
		"check_warning": failing && at.Sub(since) >= limit}
}
