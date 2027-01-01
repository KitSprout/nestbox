package extform

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	"nestbox/internal/manifest"
	"nestbox/internal/textfmt"
)

// Wanted are the parts of the choices that a change is to set. One that is left out
// stays as it is. What the user chooses for an extension is one object (Choices); what is
// asked for is that object or the parts of it that are meant: at a terminal those that the
// menu changed, in the entry those that the session names.
type Wanted struct {
	Settings map[string]json.RawMessage `json:"settings,omitempty" doc:"by the key of each setting, its value; null takes it out, so that its default counts" is:"an object by key; a secret setting is given at a terminal only"`
	Sessions map[string]Who             `json:"sessions,omitempty" doc:"by the name of each action, which folders' sessions Claude may run it in" is:"an object by action, each {all, folders}; neither is nowhere"`
	Messages *WantedMessages            `json:"messages,omitempty" doc:"what is done with its messages"`
	Service  *ServiceChoice             `json:"service,omitempty" doc:"whether its background service runs"`
	Health   *EveryChoice               `json:"health,omitempty" doc:"when its health check runs"`
	Fetch    *WantedFetch               `json:"fetch,omitempty" doc:"whether it looks for messages at set times, and how often"`
	Report   *WantedReport              `json:"report,omitempty" doc:"whether it is given the report of this host, and how often"`
}

// WantedMessages are what is to change of an extension's messages.
type WantedMessages struct {
	Folders  *[]string       `json:"folders,omitempty" doc:"the folders it may send to" is:"short names, entry for the entry"`
	Handling string          `json:"handling,omitempty" doc:"how a session takes what it sends" is:"data, task or request"`
	Task     string          `json:"task,omitempty" doc:"the user's words on what to do with each message" is:"with the handling task"`
	Senders  *Who            `json:"senders,omitempty" doc:"which folders' sessions may send it messages"`
	Events   map[string]bool `json:"events,omitempty" doc:"by the code of an event of nestbox that it takes, whether it is given it" is:"an object by code, each true or false"`
	// Deliver is refused: it stands in the delivery lists.
	Deliver *json.RawMessage `json:"deliver,omitempty" set:"nestbox" instead:"folder.deliver of each folder that the extension sends to, entry.deliver, and defaults.deliver for its messages of no folder, by a change of kind settings of its own"`
}

func (w WantedMessages) any() bool {
	return w.Folders != nil || w.Handling != "" || w.Task != "" || w.Senders != nil || w.Events != nil || w.Deliver != nil
}

// WantedFetch is what is to change of when an extension looks for messages.
type WantedFetch struct {
	On     *bool        `json:"on,omitempty" doc:"whether it does"`
	Timing *FetchTiming `json:"timing,omitempty" doc:"how often" is:"{every}, an interval such as 30m"`
}

// WantedReport is what is to change of when an extension is given the report.
type WantedReport struct {
	On    *bool  `json:"on,omitempty" doc:"whether it is given the report"`
	Every string `json:"every,omitempty" doc:"how often" is:"live, or an interval such as 1h"`
}

// Empty says that nothing is asked for.
func (w Wanted) Empty() bool {
	return len(w.Settings)+len(w.Sessions) == 0 && w.Messages == nil && w.Service == nil && w.Health == nil && w.Fetch == nil && w.Report == nil
}

// The capabilities whose choices can be taken back to where nobody was asked about them.
const (
	PartMessages = "messages"
	PartService  = "service"
	PartFetch    = "fetch"
	PartReport   = "report"
)

// TakesFrom is who may send an extension messages when nothing was chosen: the sessions
// of every folder, where it takes messages.
func TakesFrom(m *manifest.Manifest) Allowed {
	return Allowed{All: manifest.Takes(m.Messages.Subscribe, manifest.TakesMessage)}
}

func sameWho(a, b Allowed) bool {
	return a.All == b.All && (a.All || slices.Equal(slices.Sorted(slices.Values(a.Folders)), slices.Sorted(slices.Values(b.Folders))))
}

// Between are the parts in which what to chooses differs from how x is now, as a menu
// gives it: with each setting that has a value. A secret one is not looked at.
func Between(x *Installed, to Record) Wanted {
	w := Wanted{}
	m := x.Manifest
	for _, s := range m.Settings {
		if s.Secret {
			continue
		}
		was, had := x.Value(s)
		is, has := to.Settings[s.Key]
		if given, there := x.Record.Settings[s.Key]; had == has && was == is && (!there || given == was) {
			continue
		}
		w.set(s, is, has)
	}
	w.others(x.Record, to, m)
	return w
}

func (w *Wanted) set(s manifest.Setting, value string, given bool) {
	if w.Settings == nil {
		w.Settings = map[string]json.RawMessage{}
	}
	w.Settings[s.Key] = json.RawMessage("null")
	if given {
		w.Settings[s.Key] = settingJSON(s, value)
	}
}

// others are the parts beside the settings in which to differs from the record from.
func (w *Wanted) others(from, to Record, m *manifest.Manifest) {
	for _, a := range m.Actions() {
		if !sameWho(from.Allowed[a.Name], to.Allowed[a.Name]) {
			if w.Sessions == nil {
				w.Sessions = map[string]Who{}
			}
			w.Sessions[a.Name] = to.Allowed[a.Name].Who()
		}
	}
	if m.Messages != nil && to.Messages != nil {
		had, now, some := from.Sending(), to.Sending(), WantedMessages{}
		anew := from.Messages == nil
		if m.Messages.Send != "" {
			if anew || !slices.Equal(had.Folders, now.Folders) {
				folders := append([]string{}, now.Folders...)
				some.Folders = &folders
			}
			if anew || had.Handling != now.Handling || had.Task != now.Task {
				some.Handling, some.Task = now.Handling, now.Task
			}
		}
		if manifest.Takes(m.Messages.Subscribe, manifest.TakesMessage) && (anew || !sameWho(had.From, now.From)) {
			from := now.From.Who()
			some.Senders = &from
		}
		for code, on := range now.EventsFor(m.Messages.Subscribe) {
			if was := had.EventsFor(m.Messages.Subscribe); anew || was[code] != on {
				if some.Events == nil {
					some.Events = map[string]bool{}
				}
				some.Events[code] = on
			}
		}
		if anew || some.any() {
			w.Messages = &some
		}
	}
	if m.Service != nil && to.ServiceAsked && (!from.ServiceAsked || from.ServiceOff != to.ServiceOff) {
		w.Service = &ServiceChoice{On: !to.ServiceOff}
	}
	if m.Health != nil && from.HealthEvery != to.HealthEvery {
		w.Health = &EveryChoice{Every: HealthEveryText(to.HealthEvery)}
	}
	if m.Fetch != nil && to.Fetch != nil && (from.Fetch == nil || *from.Fetch != *to.Fetch) {
		on := to.Fetch.On
		w.Fetch = &WantedFetch{On: &on, Timing: &FetchTiming{Every: to.Fetch.EveryText()}}
	}
	if m.Report != nil && to.Report != nil && (from.Report == nil || *from.Report != *to.Report) {
		on := to.Report.On
		w.Report = &WantedReport{On: &on, Every: to.Report.EveryText()}
	}
}

// PutBack are the parts that put what was chosen in was back in the place of what a change
// made of it, is, and unasked the capabilities about which nobody had been asked then.
func PutBack(was, is Record, m *manifest.Manifest) (w Wanted, unasked []string) {
	for _, s := range m.Settings {
		old, had := was.Settings[s.Key]
		now, has := is.Settings[s.Key]
		if !s.Secret && (had != has || old != now) {
			w.set(s, old, had)
		}
	}
	w.others(is, was, m)
	if m.Messages != nil && was.Messages == nil && is.Messages != nil {
		unasked = append(unasked, PartMessages)
	}
	if m.Service != nil && !was.ServiceAsked && is.ServiceAsked {
		unasked = append(unasked, PartService)
	}
	if m.Fetch != nil && was.Fetch == nil && is.Fetch != nil {
		unasked = append(unasked, PartFetch)
	}
	if m.Report != nil && was.Report == nil && is.Report != nil {
		unasked = append(unasked, PartReport)
	}
	return w, unasked
}

// Unask takes from the record that anybody was asked about these capabilities.
func (r *Record) Unask(parts []string) {
	for _, p := range parts {
		switch p {
		case PartMessages:
			r.Messages = nil
		case PartService:
			r.ServiceAsked, r.ServiceOff = false, false
		case PartFetch:
			r.Fetch = nil
		case PartReport:
			r.Report = nil
		}
	}
}

// settingJSON is a value as it is kept in the form that settingText reads.
func settingJSON(s manifest.Setting, text string) json.RawMessage {
	var v any = text
	switch {
	case s.Type == manifest.TypeSwitch:
		v = text == manifest.On
	case s.Type == manifest.TypeNumber:
		if f, err := strconv.ParseFloat(text, 64); err == nil && !json.Valid([]byte(text)) {
			v = f // written as 007
		} else if err == nil {
			v = json.Number(text)
		}
	}
	b, _ := json.Marshal(v)
	return b
}

// SettingShown is a setting's value as a menu and a statement show it, ok false for
// none.
func SettingShown(s manifest.Setting, v string, ok bool, home string) string {
	switch {
	case !ok && s.Optional:
		return "none"
	case !ok:
		return "needs a value"
	case s.Secret:
		return "set, not shown"
	case s.Type == manifest.TypeSwitch && v == manifest.On:
		return "yes"
	case s.Type == manifest.TypeSwitch:
		return "no"
	}
	return textfmt.HomePath(v, home)
}

// WhoShown is which folders' sessions may do something.
func WhoShown(a Allowed) string {
	switch {
	case a.All:
		return "yes"
	case len(a.Folders) > 0:
		return "only in " + strings.Join(a.Folders, ", ")
	}
	return "no"
}

// HandlingShown is how a session takes what the extension sends.
func HandlingShown(s Sending) string {
	switch s.Handling {
	case HandlingTask:
		return "handled as: " + s.Task
	case HandlingRequest:
		return "requests"
	}
	return "information only"
}

// ReportShown is when an extension is given the report.
func ReportShown(c manifest.ReportChoice) string {
	switch {
	case c.On && c.Live:
		return "live, with each usage reading"
	case c.On:
		return "every " + textfmt.Span(c.Every)
	}
	return "no"
}

// ReportText says what an extension that is given the report of the host gets, all of
// it: what the user agrees to.
func ReportText(c manifest.ReportChoice) string {
	often := "every " + textfmt.Span(c.Every)
	if c.Live {
		often = "with each reading of the usage (`usage.interval`), at least every " + textfmt.Span(manifest.LiveAtLeast) + ","
	}
	return strings.ReplaceAll(manifest.ReportCapability.Permission[0], "{every}", often)
}
