// Package listing is the extensions as others see them: the listing with each one's state,
// its page, and its commands as tools.
package listing

import (
	"encoding/json"
	"strconv"

	"nestbox/internal/extform"
	"nestbox/internal/manifest"
)

// ListAll is the listing of the extensions of list. What the warden knows beside
// their files, it adds: the figures of a service, and how many targets are
// registered.
func ListAll(list []*extform.Installed, h manifest.Host) extform.Listing {
	l := extform.Listing{Rows: []extform.Listed{}}
	for _, x := range list {
		l.Rows = append(l.Rows, listed(x, h))
	}
	return l
}

func listed(x *extform.Installed, h manifest.Host) extform.Listed {
	e := extform.Listed{Name: x.Name, Source: x.Record.Source.Shown(), InPlace: x.Record.Source.Kind == extform.FromFolder,
		Previous: x.Record.Previous, Skipped: []string{}, Commands: []extform.ListedCommand{}}
	e.State, e.Reason = State(x, h)
	m := x.Manifest
	if m == nil {
		e.Version, e.Description = x.Version, x.Brief
		return e
	}
	e.Skipped = append(e.Skipped, m.Skipped...)
	e.Version, e.Description, e.Docs = m.Version, m.Brief, docs(x)
	e.Choices, e.Fetch, e.Report, e.Service = ChoicesOf(x), listedFetch(x), listedReport(x), listedService(x)
	e.Health, e.Page = listedHealth(x), listedPage(x)
	if m.Messages != nil {
		e.Messages = &extform.ListedMessages{Send: m.Messages.Send}
	}
	if in := m.Inbox; in != nil {
		e.Inbox = &extform.ListedInbox{Schemes: []extform.ListedScheme{}, Sender: append([]string{}, in.Sender...)}
		for _, s := range in.AllSchemes() {
			e.Inbox.Schemes = append(e.Inbox.Schemes, extform.ListedScheme{Scheme: s.Scheme})
		}
		if in.MaxTextKB > 0 {
			e.Inbox.MaxTextKB = &in.MaxTextKB
		}
	}
	for _, c := range m.Commands {
		e.Commands = append(e.Commands, extform.ListedOf(c))
	}
	return e
}

// ChoicesOf are what the user chose for the extension, whose manifest is read.
func ChoicesOf(x *extform.Installed) *extform.Choices {
	m, c := x.Manifest, &extform.Choices{}
	if len(m.Settings) > 0 {
		c.Settings = map[string]any{}
	}
	for _, s := range m.Settings {
		c.Settings[s.Key] = chosen(x, s)
	}
	for _, a := range m.Commands {
		if a.Kind != manifest.Action || a.Disabled != "" {
			continue
		}
		if c.Sessions == nil {
			c.Sessions = map[string]extform.Who{}
		}
		c.Sessions[a.Name] = x.Record.Allowed[a.Name].Who()
	}
	if m.Messages != nil {
		s := x.Record.Sending()
		c.Messages = &extform.MessageChoices{Folders: append([]string{}, s.Folders...), Handling: s.Handling, Task: s.Task, Events: s.EventsFor(m.Messages.Subscribe)}
		if manifest.Takes(m.Messages.Subscribe, manifest.TakesMessage) {
			from := s.From.Who()
			c.Messages.Senders = &from
		}
	}
	if m.Service != nil && !x.ServiceHeld() {
		c.Service = &extform.ServiceChoice{On: !x.Record.ServiceOff}
	}
	if m.Health != nil {
		c.Health = &extform.EveryChoice{Every: extform.HealthEveryText(x.Record.HealthEvery)}
	}
	if f := x.Record.Fetch; m.Fetch != nil && f != nil {
		c.Fetch = &extform.FetchChoice{On: f.On, Timing: extform.FetchTiming{Every: f.EveryText()}}
	}
	if r := x.Record.Report; m.Report != nil && r != nil {
		c.Report = &extform.ReportEvery{On: r.On, Every: r.EveryText()}
	}
	return c
}

// chosen is a setting's value in force as JSON has it, by the setting's type; nil
// without one. A secret says only whether it has one.
func chosen(x *extform.Installed, s manifest.Setting) any {
	text, ok := x.Value(s)
	switch {
	case s.Secret:
		return map[string]bool{"set": ok}
	case !ok:
		return nil
	case s.Type == manifest.TypeSwitch:
		return text == manifest.On
	case s.Type == manifest.TypeNumber:
		if n := json.Number(text); json.Valid([]byte(text)) {
			return n
		}
		if f, err := strconv.ParseFloat(text, 64); err == nil {
			return f
		}
	}
	return text
}

// listedFetch is nil when the extension looks for no messages.
func listedFetch(x *extform.Installed) *extform.LastRun {
	if x.Manifest.Fetch == nil {
		return nil
	}
	n := x.FetchNow()
	return &extform.LastRun{LastAt: n.TakenAt, NextAt: n.NextAt, Reason: n.Said()}
}

// listedReport is nil when the extension asks for no report.
func listedReport(x *extform.Installed) *extform.LastRun {
	if x.Manifest.Report == nil {
		return nil
	}
	n := x.ReportNow()
	return &extform.LastRun{LastAt: n.TakenAt, NextAt: n.NextAt, Reason: n.Reason}
}
