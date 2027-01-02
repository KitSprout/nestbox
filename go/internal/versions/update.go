package versions

import (
	"encoding/json"
	"slices"
	"strings"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/decl"
	"nestbox/internal/versions/asked"
)

func declareUpdate(d *decl.Decl) {
	d.Op(decl.Op{Name: asked.OpUpdate, Kind: decl.Action, Unattended: true, Args: struct{}{}, Reply: asked.Reply{},
		Doc: "Check both programs for newer versions and update to them at once."})
	d.Tool(decl.Tool{Name: asked.ToolUpdate, Op: asked.OpUpdate, Command: "update", Confirm: decl.NoConfirm, Group: "update",
		Description: "Update nestbox and Claude Code to their latest versions now, which restarts every service at once, this folder's last, and " +
			"interrupts running turns in all folders, so only when the user asks for the update; when status_show has other folders working, " +
			"say which first and call it once the user still wants it; it answers at once, and the user is shown the result of a switch in the next turn that they begin in this session.",
		Schema: json.RawMessage(`{"type":"object","properties":{}}`)})
	d.Noun("update", "Updating Claude Code and nestbox.")
	d.Command(decl.Command{Name: "update", JSON: api.UpdateResult{}, Schema: 4, TextOfReply: true, NoFields: true,
		JSONNote: "It is given once the update has ended, or the command before it, also where the exit code is not 0. An object with `error` stands for a request that nestbox did not take.",
		Brief:    "update Claude Code and nestbox now",
		Examples: []decl.Example{
			{Line: "nestbox update", Doc: "Update both programs now instead of waiting for the next check."},
		},
		Details: "The command follows the update to its end: it says each stage as it begins and then the result, or that there is no newer " +
			"version. Its exit code is 0 when the update is done or nothing was new, and 1 when it failed, went back, was cancelled, " +
			"a check failed, or no folder can try the new Claude Code for now, which then goes on by itself; a release that was refused " +
			"and a switch that failed are recorded as events too. A new version of either is switched to at once: one folder tries it " +
			"first, then every service restarts together, that of the folder that asked last, and turns in progress are interrupted. " +
			"An update that waits for idle folders is finished at once.\n\n" +
			"A new nestbox is fetched and checked while everything runs, and the extensions that cannot run on it and the folders at " +
			"work are named. Those extensions are updated after the switch, one after the other, where a version is out that runs " +
			"and brings nothing to decide; the command says what became of each. Until the switch begins Ctrl+C cancels the update, with exit code 1, and a restart of nestbox ends it; " +
			"after that Ctrl+C ends the command alone. A version that needs all services stopped, as `nestbox version` then says, is " +
			"never taken by itself, only by this command and the tool update_run. When the switch does not work, the earlier version " +
			"runs again on its data as it was.\n\n" +
			"Where a later nestbox wrote the stored data and the one that runs does not read it, as after an older program was put " +
			"back, the command installs the newest release itself, as `nestbox install --version` does; Claude Code is not checked then.\n\n" +
			"Before the switch the command waits for a login renewal, a backup or a usage reading, and until a new Claude Code is there " +
			"too, which comes with the same switch. While the switch is under way, `install` is refused with exit code 1, and " +
			"`autostart on`, `autostart off` and the commands that change extensions with exit code 4; `uninstall` waits for its end.\n\n" +
			"With `update.claude` and `update.nestbox` on auto, a new version is also checked for every `update.check_interval` and " +
			"taken by itself, as `update.restart` says. One folder takes it first there too, and where its service does not come " +
			"online on it, the earlier version is used again and no other folder was touched. Set to off, a program changes only by this command or the tool. How the " +
			"versions stand, `nestbox version` shows. The channel, latest or stable, is Claude Code's own setting `autoUpdatesChannel`.",
		Synopsis: "nestbox update", Kind: decl.CommandAction, Op: asked.OpUpdate, Group: "update",
		Render: renderUpdate, Help: "Update Claude Code and nestbox to their latest versions now, whatever the update mode."})
}

// renderUpdate is what a session is told, and the first line of the command.
func renderUpdate(data json.RawMessage, out decl.Out) error {
	var r asked.Reply
	if err := json.Unmarshal(data, &r); err != nil {
		return err
	}
	out.Line(0, 2, r.Text)
	return nil
}

// update has both programs checked now, and answers what it began.
func (m *Module) update(c core.Core, call *core.Call) {
	by := asked.By(c, call)
	n, k := m.nestbox.Versions(), m.claude.Versions()
	r := asked.Reply{ClaudeCode: m.claude.Update(by), Nestbox: m.nestbox.Update(by)}
	r.Text = strings.TrimSuffix(r.ClaudeCode.Text, ".") + "; " + r.Nestbox.Text
	waits := "" // an update under way that not every service has come to: its wait for idle folders ends
	switch {
	case r.Nestbox.Checking && n.Switch != nil:
		waits = "nestbox " + n.Switch.To
	case r.Nestbox.Checking && len(n.FoldersOnOtherVersion) > 0:
		waits = "nestbox " + n.Version
	case r.ClaudeCode.Checking && k.Switch != nil:
		waits = "Claude Code " + k.Switch.To
	}
	if call.Caller.Class == decl.ToolProcess && (r.ClaudeCode.Checking || r.Nestbox.Checking) {
		r.Text += " " + m.followsText(by.Folder, waits, r.ClaudeCode.Checking == r.ClaudeCode.Mine && r.Nestbox.Checking == r.Nestbox.Mine)
	}
	call.Reply(r)
}

// followsText says to a session of folder what comes of its request, which it does not
// follow itself; waits is the update that had not reached every service, told that this
// session is the one that gets the result.
func (m *Module) followsText(folder, waits string, told bool) string {
	text := "nestbox " + m.nestbox.Versions().Version + " is in use"
	if v := m.claude.Versions().Version; v != "" {
		text += ", with Claude Code " + v
	}
	if waits == "" {
		text += ". If there is a newer version, every service restarts at once, that of this folder last"
	} else {
		text += ". The update to " + waits + " is under way and waits for no idle folder any more: every service that it has not reached " +
			"restarts at once, that of this folder last, also where there is no newer version"
	}
	if at := slices.DeleteFunc(m.nestbox.Working(), func(f string) bool { return f == folder }); len(at) > 0 {
		text += ", and the turns that run in " + strings.Join(at, ", ") + " are interrupted"
	}
	if told {
		return text + ". The user is shown how a switch ended in the next turn that they begin here; the tool version_show shows how the versions stand."
	}
	return text + ". The tool version_show shows how the versions stand."
}
