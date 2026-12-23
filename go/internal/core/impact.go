package core

// ImpactKind is what a folder's change would do, for the modules that hold
// things aimed at the folder: the inbox's messages and rules, triggers,
// subscriptions and source registrations.
type ImpactKind string

const (
	ImpactDisable ImpactKind = "disable"
	ImpactRemove  ImpactKind = "remove"
	// ImpactEnable is a disabled folder's enabling: what may come back
	// differently when its service starts again.
	ImpactEnable ImpactKind = "enable"
)

// ImpactContributor lists, in plain words, what the change would affect in
// the contributing module's part of the host, one line each; none for
// nothing. It runs in the loop and must not block.
type ImpactContributor func(folder string, kind ImpactKind) []string

// Notifications about the folder list. The folders module sends them; the
// modules that hold things aimed at a folder act on them.
const (
	// NotifyFolderRemoved is sent, once the removal is committed, with a
	// FolderRemoved: sessions are marked folder_removed, messages
	// marked target removed, rules pointing there disabled.
	NotifyFolderRemoved = "folder_removed"
	// NotifyTrustRefused is sent by the module that judges online states
	// with the folder's short name when its service refused the trust nestbox
	// wrote in advance.
	NotifyTrustRefused = "trust_refused"
	// NotifyRestartHeld is sent with a folder's short name when a restart
	// was asked for on a folder held for a cause; the module that placed a
	// hold of a cause that shows only by starting releases it for one start.
	NotifyRestartHeld = "restart_held"
	// NotifyExtensionCalled is sent with an ExtensionCalled when a session
	// calls an extension's tool; the inbox lets that extension report to the
	// session while it is open.
	NotifyExtensionCalled = "extension_called"
)

// ExtensionCalled is the data of NotifyExtensionCalled.
type ExtensionCalled struct {
	Extension string
	Session   string // the calling session's id
}

// FolderRemoved is the data of NotifyFolderRemoved.
type FolderRemoved struct {
	Short string
	Path  string
}

// Impact asks every contributor what the change would affect.
func (w *Warden) Impact(folder string, kind ImpactKind) []string {
	var out []string
	for _, p := range w.impactParts {
		w.handle("core.impact", folder, func() { out = append(out, p(folder, kind)...) })
	}
	return out
}

func (h *handle) Impact(folder string, kind ImpactKind) []string {
	return h.w.Impact(folder, kind)
}
