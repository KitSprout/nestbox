package cli

import (
	"errors"
	"slices"
	"strings"

	"nestbox/internal/api"
	"nestbox/internal/cli/console"
	"nestbox/internal/cli/extcmd"
	"nestbox/internal/cli/menu"
	"nestbox/internal/cli/setmenu"
	"nestbox/internal/decl"
	"nestbox/internal/settings"
)

// The operations of the settings menu.
const (
	opSetting      = "setting"
	opSettingsMenu = "settings_menu"
	opSettingsLook = "settings_look"
	opSettings     = "settings"
)

// settingsMenu is settings set without a key: the menu of the settings, and
// one change of what was changed in it, whose list in the menu is the question
// the confirmation answers.
func settingsMenu(r *console.Run, c console.Command, p console.Parsed) int {
	for _, f := range c.Flags {
		if _, given := p.Flags[f.Name]; given && f.Name != "folder" {
			return r.Usage(&c, "option --%s goes with a key", f.Name)
		}
	}
	switch {
	case r.JSON || !r.Env.Terminal:
		return r.Usage(&c, "missing <%s>", c.Pos[0].Name)
	}
	if e := extcmd.OwnTerminal(r); e != nil {
		return r.PrintError(e)
	}
	resp, err := r.Call(opSettingsMenu, nil)
	if err != nil {
		return r.CallFailed(err)
	}
	r.Notices(resp)
	if !resp.OK {
		return r.Refused(resp)
	}
	var d setmenu.Data
	if err := resp.DecodeData(&d); err != nil {
		return r.PrintError(&api.Error{Code: api.CodeInternal, Exit: api.ExitError, Message: "The warden's answer could not be read."})
	}
	folder := ""
	if f := p.Flags["folder"]; len(f) > 0 {
		folder = f[len(f)-1]
		if !slices.ContainsFunc(d.Folders, func(x setmenu.Folder) bool { return x.Folder == folder }) {
			return r.PrintError(&api.Error{Code: api.CodeNotFound, Exit: api.ExitError, Message: "There is no listed folder " + folder + "."})
		}
	}
	r.Cmd.Cancelled = "" // nothing was changed, whatever was looked at
	r.Hear()             // a hang-up must not leave a change proposed
	screen, restore, ok := r.MenuScreen()
	if !ok {
		return r.PrintError(&api.Error{Code: "no_menu", Exit: api.ExitError,
			Message: "The settings are changed in a menu, and this terminal cannot show one; see the keys with " +
				"'nestbox settings keys' and set one with 'nestbox settings set <key> <value>'"})
	}
	h := &menuHost{r: r}
	plan := setmenu.Run(menu.New(r.Keys(), screen), d, folder, h)
	restore()
	switch {
	case plan != nil && plan.Applied:
		return appliedAtOnce(r, h.made)
	case plan != nil:
		return sendConfirm(r, h.made)
	case h.made.ID != "": // it could not be taken back in the menu
		return cancelOwn(r, h.made)
	}
	r.Say("%s", r.Cancelled())
	return api.ExitOK
}

// menuHost is what the menu needs of the command; made is the change proposed
// and not taken back.
type menuHost struct {
	r    *console.Run
	made proposed
}

func (h *menuHost) Parse(key, typed string) (string, error) {
	if rest, ok := strings.CutPrefix(typed, "~"); ok && (rest == "" || rest[0] == '/') {
		typed = h.r.Env.Layout.Home + rest // no shell reads it
	}
	for _, d := range h.r.Env.Decls {
		if i := slices.IndexFunc(d.Keys(), func(k decl.Key) bool { return k.Name() == key }); i >= 0 {
			return settings.ParseTyped(d.Keys()[i], typed)
		}
	}
	return "", errors.New("this nestbox has no setting " + key)
}

func (h *menuHost) List(op string, a decl.ListAsk) (decl.ListShown, error) {
	var out decl.ListShown
	resp, err := h.ask(op, a)
	if err == nil && resp.DecodeData(&out) != nil {
		err = errors.New("the warden's answer could not be read")
	}
	return out, err
}

func (h *menuHost) Look(e setmenu.Edits) (setmenu.Plan, error) {
	var plan setmenu.Plan
	resp, err := h.ask(opSettingsLook, e)
	if err == nil && resp.DecodeData(&plan) != nil {
		err = errors.New("the warden's answer could not be read")
	}
	return plan, err
}

func (h *menuHost) Propose(e setmenu.Edits) (setmenu.Plan, error) {
	var plan setmenu.Plan
	resp, err := h.ask(opSettings, e)
	if err != nil {
		return plan, err
	}
	if err := errors.Join(resp.DecodeData(&h.made), resp.DecodeData(&plan)); err != nil {
		return plan, errors.New("the warden's answer could not be read")
	}
	h.made.raw = resp.Data
	plan.Applied = !h.made.NeedsConfirm
	return plan, nil
}

// ask gives the answer to an operation; the error says why it is refused.
func (h *menuHost) ask(op string, e any) (api.Response, error) {
	resp, err := h.r.Call(op, e)
	switch {
	case err != nil:
		return resp, err
	case !resp.OK && resp.Error != nil:
		return resp, resp.Error
	case !resp.OK:
		return resp, errors.New("the warden refused the change and gave no reason")
	}
	return resp, nil
}

// Drop takes the change back; one that was decided elsewhere meanwhile stays
// made, so that leaving the menu says what became of it.
func (h *menuHost) Drop(id string) {
	var s stateReply
	if resp, err := h.r.Call(opReject, idArgs{ID: id}); err == nil && resp.OK && resp.DecodeData(&s) == nil && s.State == "rejected" {
		h.made = proposed{}
	}
}
