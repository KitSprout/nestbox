package extcmd

import (
	"nestbox/internal/cli/console"
	"nestbox/internal/extension"
	"nestbox/internal/ipc"
	"nestbox/internal/manifest"
	"nestbox/internal/textfmt"
)

// openWord is the command that nestbox gives an extension with a page.
const openWord = "open"

// opensPage is that command as the extension's own ones are listed.
var opensPage = extension.ListedCommand{Name: openWord, Kind: manifest.Change, Brief: "open its page in the browser",
	Help: "Open the page of this extension in the browser and print its address. The page is the extension's own; nestbox serves none. It needs a terminal of your own."}

func opens(x *extension.Listed, c extension.ListedCommand) bool {
	return x.Page != nil && c.Name == openWord
}

// openPage opens the page of an extension in the browser and prints its address. Only a page
// that this computer serves is opened by itself.
func openPage(r *console.Run, x *extension.Listed) int {
	if e := OwnTerminal(r); e != nil {
		return r.PrintError(e)
	}
	url := x.Page.URL
	if _, err := manifest.PageAddress(url); err != nil {
		return r.PrintError(failure("%s has no page now: %s", x.Name, noPage(x)))
	}
	why := ""
	switch {
	case !extension.OnThisHost(url):
		why = "This page is not on this computer, so it is not opened."
	case r.Env.Browse == nil:
		why = "No browser can be opened here."
	default:
		if err := r.Env.Browse(url); err != nil {
			why = "No browser could be opened here: " + textfmt.DiagnosticText(err.Error()) + "."
		}
	}
	if r.JSON {
		return r.EmitOwn(map[string]any{"url": url, "opened": why == ""})
	}
	r.Out.Verbatim(url)
	if why != "" {
		r.Note("%s", why)
	}
	return 0
}

// noPage is why there is no address.
func noPage(x *extension.Listed) string {
	s := x.Service
	switch {
	case x.Reason != "" && s == nil:
		return x.Reason
	case s == nil:
		return "its address cannot be made of its settings; run 'nestbox extensions set " + x.Name + "'"
	case s.State != ipc.StateRunning:
		return "its background service is not running (" + s.State + ")"
	}
	return "its background service has not said where it is; try again in a moment"
}
