package claude

import (
	"slices"

	"nestbox/internal/core/statusdoc"
	"nestbox/internal/ipc"
)

// sourceVersions is where the status says the version fields come from.
const sourceVersions = "Claude Code versions"

// status gives the version fields of the host and of each folder.
func (m *Part) status(b *statusdoc.Builder) {
	b.Host("claude_code", m.Versions(), sourceVersions)
	for _, f := range m.c.Facts().Folders() {
		if v := m.c.Facts().ClaudeVersion(ipc.Folder(f)); v != "" {
			b.Folder(f, "claude_version", v, sourceVersions)
		}
		var pending any // none waiting: the member is there, empty
		if !m.ro.Over() && m.ro.Stage != "rollback" && !slices.Contains(m.ro.Switched, f) {
			pending = m.ro.Version
		}
		b.Folder(f, "pending_version", pending, sourceVersions)
	}
}

// updateState is what the update request answers: the update mode and checks, the
// version being rolled out and its stage (empty with none).
func (m *Part) updateState() map[string]any {
	upd := m.checkSummary()
	upd["waiting"], upd["rollout"] = "", ""
	if !m.ro.Over() {
		upd["waiting"], upd["rollout"] = m.ro.Version, string(m.ro.Stage)
	}
	return upd
}
