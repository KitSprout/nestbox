// Package waiting is the one notice of a nestbox release that an update by itself does not
// take: why it waits, what is concerned, and what the user can do. What waits is kept in the
// row of nestbox's versions; the event is made from that.
package waiting

import (
	"context"
	"strings"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/events"
	"nestbox/internal/logx"
	"nestbox/internal/manifest"
	"nestbox/internal/placing"
	"nestbox/internal/releases/choice"
	"nestbox/internal/versions/items"
)

// The forms of the event, beside the plain one of a conversion.
const (
	formExtensions      = "extensions"       // an extension is installed
	formFolders         = "folders"          // the services of some folders alone make the stop necessary
	formFirst           = "first"            // nothing converts this host's data
	formFirstExtensions = "first_extensions" // the same, with an extension
	formWay             = "way"              // a release that converts it on the way was refused
	formWayExtensions   = "way_extensions"
	formOne             = "extension" // one extension does not run on it
	formMany            = "extension_many"
	formName            = "name" // a command of it has the name of an extension
	formClaudeOff       = "claude_off"
	formClaude          = "claude"
)

const (
	stops     = "nestbox {version} is available and needs all services to stop briefly."
	update    = "Run 'nestbox update' to update."
	firstWhat = "nestbox {version} is available, needs all services to stop briefly and does not convert this host's data."
	wayWhat   = "nestbox {version} is available and needs all services to stop briefly, and the way to it goes by a release that was refused ({code:words})."
	rest      = " Extensions that do not run on it stay stopped until they are updated"
	onIt      = "Run 'nestbox update' to update anyway. nestbox then updates "
)

// The ways out of the two.
var (
	firstToDo = manifest.Capital(choice.ByHand("{first}", "{address}")) + "."
	wayToDo   = manifest.Capital(choice.ByInstall("{first}")) + "."
)

// Code is the event.
var Code = events.Define("nestbox_update_waiting", events.Action, events.Brief("{version} {waits}"),
	events.Says("", stops, update),
	events.Says(formExtensions, stops, update+rest+"; the command lists them."),
	events.Says(formFolders, stops, "Run 'nestbox update' to update, or restart the services of {folders}, which still run an older nestbox; the update then needs no stop."),
	events.Says(formFirst, firstWhat, firstToDo),
	events.Says(formFirstExtensions, firstWhat, firstToDo+rest+"; install names them."),
	events.Says(formWay, wayWhat, wayToDo),
	events.Says(formWayExtensions, wayWhat, wayToDo+rest+"; install names them."),
	events.Says(formOne, "nestbox {version} is available; {extension} does not run on it.", onIt+"it, if a version that fits is out; else it cannot run until it is changed, and the command says how."),
	events.Says(formMany, "nestbox {version} is available; {extension} do not run on it.", onIt+"each for which a version that fits is out; the others cannot run until they are changed, and the command says how."),
	events.Says(formName, "nestbox {version} is available, but it has commands with the same name as these extensions ({extension}).",
		"For each, run 'nestbox extensions remove <name>', then add it again with --as <another name>."),
	events.Says(formClaudeOff, "nestbox {version} is available and needs Claude Code {claude} or newer, and update.claude is off.", "Run 'nestbox update' to update both."),
	events.Says(formClaude, "nestbox {version} is available and needs Claude Code {claude} or newer, and none comes along ({why}).", "It is taken once there is one; 'nestbox update' tries at once."),
	events.Doc("A new nestbox version is there that an update by itself does not take. One is open for the host, for the highest such version. The field `reason` is one of three. "+
		"`conversion`: it can only be switched to with all services stopped. Where the services of some folders alone are too old for more, the event names these folders. "+
		"Where neither the new version nor a release between converts this host's data, or one between was refused, it says so and names the version to install first. No executable is fetched, and a version below it that needs no stop is still taken meanwhile. "+
		"`extension`: an installed extension that runs now does not run on it, or has the name of one of its commands, so that a script's 'nestbox <name> ...' never runs another command; one that does not run now either holds nothing up. "+
		"`claude_minimum`: it needs a newer Claude Code than is used, and none comes along. No executable is fetched. "+
		"It closes once that version or a newer one runs, once it did not run here, when a later check no longer finds it, or once the reason is gone; the version is then taken with the services running. "+
		"It also closes when update.nestbox is turned off; once that is turned on again, the next check opens it anew if the version still waits."))

// Of is a release that waits, and what its event says beside its row.
type Of struct {
	items.Waiting
	Page       func(version string) string // where a version is downloaded
	Extensions bool                        // one is installed
	Code       string                      // why the switch cannot be made, of a conversion
	Why        string                      // why no Claude Code comes along; "" where update.claude is off
}

func key(w *items.Waiting) string { return w.Version + " " + w.Reason }

// Open opens the event of w.
func Open(c core.Core, w Of) {
	f := map[string]string{"version": w.Version, "reason": w.Reason, "waits": "needs 'nestbox update'"}
	form, of := "", strings.Join(w.Of, ", ")
	switch w.Reason {
	case api.ReasonExtension:
		f["extension"], f["waits"] = of, "waits for "+of
		switch {
		case w.Named:
			form = formName
		case len(w.Of) == 1:
			form = formOne
		default:
			form = formMany
		}
	case api.ReasonClaudeMinimum:
		f["claude"], f["waits"], form = w.Minimum, "needs Claude Code "+w.Minimum, formClaudeOff
		if w.Why != "" {
			f["why"], form = w.Why, formClaude
		}
	default:
		if w.Code != "" {
			f["code"] = w.Code
		}
		switch {
		case w.First != "":
			f["first"], f["address"], f["waits"] = w.First, w.Page(w.First), "needs nestbox "+w.First+" first"
			refused := w.Code != "" && w.Code != choice.DataTooOld
			switch {
			case refused && w.Extensions:
				form = formWayExtensions
			case refused:
				form = formWay
			case w.Extensions:
				form = formFirstExtensions
			default:
				form = formFirst
			}
		case of != "":
			f["folders"], form = of, formFolders
		case w.Extensions:
			form = formExtensions
		}
	}
	c.Emit(Code, events.Occurrence{Key: key(&w.Waiting), Form: form, Fields: f})
}

// Close closes the event of w.
func Close(c core.Core, w *items.Waiting) { c.Resolve(Code, "", key(w)) }

// CloseOthers closes every open event but that of w, which is nil for none: those that a
// nestbox of before kept in another way, too.
func CloseOthers(c core.Core, w *items.Waiting) {
	open, err := c.Events().Open(context.Background())
	if err != nil {
		c.Log().WarnErr("nestbox.waits", logx.Code(err, "db_read"), "the open events could not be read")
		return
	}
	for _, e := range open {
		if e.Code == Code.Name() && (w == nil || e.Key != key(w)) {
			c.Resolve(Code, "", e.Key)
		}
	}
}

// Standing is how the updates stand while w waits.
func Standing(w *items.Waiting) api.Standing {
	s := api.Standing{Outcome: api.OutcomeWaiting, Reason: w.Reason, Version: w.Version}
	of := strings.Join(w.Of, ", ")
	switch {
	case w.Reason == api.ReasonClaudeMinimum:
		s.Detail = "Claude Code " + w.Minimum + " or newer"
	case w.Reason == api.ReasonConversion && w.First != "":
		s.Detail = "nestbox " + w.First + " first"
	case w.Reason != api.ReasonExtension || of == "":
	case w.Named:
		s.Detail = of + " has the name of one of its commands"
		if len(w.Of) > 1 {
			s.Detail = of + " have the names of its commands"
		}
	case len(w.Of) == 1:
		s.Detail = of + " does not run on it"
	default:
		s.Detail = of + " do not run on it"
	}
	return s
}

// ByExtensions is the row of a release that waits for these extensions.
func ByExtensions(version string, rests []placing.Resting) items.Waiting {
	w := items.Waiting{Version: version, Reason: api.ReasonExtension, Named: true}
	for _, x := range rests {
		of := x.Name
		if !x.Taken {
			of = strings.TrimSpace(of + " " + x.Version)
		}
		w.Of = append(w.Of, of)
		w.Names = append(w.Names, x.Name)
		w.Named = w.Named && x.Taken
	}
	return w
}
