package claudetext

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func readTestdata(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestControlSequencesAreRemovedFromServiceOutput(t *testing.T) {
	cases := []struct{ in, want string }{
		{"\x1b[7A\x1b[J·|· Reconnecting · retrying in 2.3s · disconnected 0s\n", "·|· Reconnecting · retrying in 2.3s · disconnected 0s\n"},
		{"\x1b[?25l·✔︎· Connected · a\x1b[0m\n", "·✔︎· Connected · a\n"},
		{"\x1b]0;window title\x07text", "text"},
		{"\x1b]8;;https://claude.ai/code\x1b\\link\x1b]8;;\x1b\\ end", "link end"},
		{"\x1b(Bplain\x1b7saved\x1b8", "plainsaved"},
		{"a\r\nb", "a\nb"},
		{"old\rnew", "old\nnew"},
		{"\x07bell\x08\x7f", "bell"},
		{"tab\there", "tab\there"},
		{"cut at the end\x1b[", "cut at the end"},
		{"cut at the end\x1b", "cut at the end"},
		{"cut in a title\x1b]0;unterminated", "cut in a title"},
		{"·—· and ·\\· stay", "·—· and ·\\· stay"},
	}
	for _, c := range cases {
		if got := string(StripANSI([]byte(c.in))); got != c.want {
			t.Errorf("StripANSI(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// The three real status lines, as Claude Code 2.1.323 printed them
// (redrawn with cursor movements, other lines after the status line).
func TestEachKindOfStatusLineIsRecognised(t *testing.T) {
	cases := []struct {
		file, kind, text string
	}{
		{"stdout-connected.bin", KindConnected, "Connected · mybox/notes"},
		{"stdout-reconnecting.bin", KindReconnecting, "Reconnecting · retrying in 125.3s · disconnected 2m 0s"},
		{"stdout-gaveup.bin", KindGaveUp, "[23:26:37] Error: Server unreachable for 11 minutes, giving up."},
		// Claude Code 2.1.328 after reconnecting by itself: a Reconnected line,
		// and no Connected line drawn again (seen 2026-11-19).
		{"stdout-reconnected.bin", KindConnected, "[14:41:43] Reconnected after 1s"},
	}
	for _, c := range cases {
		got, ok := LastStatusLine(readTestdata(t, c.file))
		if !ok || got.Kind != c.kind || got.Text != c.text {
			t.Errorf("%s: got %+v %v, want kind %q text %q", c.file, got, ok, c.kind, c.text)
		}
	}
}

func TestAStatusLineAmongOtherLinesIsFound(t *testing.T) {
	cases := []struct {
		name, out, kind, text string
		ok                    bool
	}{
		// A service without a pre-created session shows Ready.
		{"ready", "·✔︎· Ready · fakehome\nspace to show QR code\n", KindConnected, "Ready · fakehome", true},
		// The give-up that drops the environment (Claude Code 2.1.345).
		{"persistent errors", "·/· Reconnecting · retrying in 36.9s · disconnected 9m 29s\n[12:28:15] Error: Persistent errors for 10 minutes, giving up.\n",
			KindGaveUp, "[12:28:15] Error: Persistent errors for 10 minutes, giving up.", true},
		{"back to connected", "·|· Reconnecting · retrying in 2.3s · disconnected 0s\n\x1b[1A\x1b[J·✔︎· Connected · mybox/notes\n", KindConnected, "Connected · mybox/notes", true},
		{"carriage return redraw", "·✔︎· Connected · a\r·/· Reconnecting · retrying in 1.0s · disconnected 1s\r\n", KindReconnecting, "Reconnecting · retrying in 1.0s · disconnected 1s", true},
		{"no status yet", "Continue coding in the Claude mobile app or https://claude.ai/code?environment=env_x\n", KindUnknown, "", false},
		{"empty", "", KindUnknown, "", false},
		{"not a status word", "Disconnected · a\n", KindUnknown, "", false},
	}
	for _, c := range cases {
		got, ok := LastStatusLine([]byte(c.out))
		if ok != c.ok || got.Kind != c.kind || got.Text != c.text {
			t.Errorf("%s: got %+v %v, want kind %q text %q ok %v", c.name, got, ok, c.kind, c.text, c.ok)
		}
	}
}

// Texts from the official remote-control and errors pages (saved 2026-11-16)
// and the T24 test on this Mac; each names a reason a person must handle.
func TestAReasonForAPersonIsReadFromTheOutput(t *testing.T) {
	cases := []struct{ name, out, want string }{
		{"trust", "Error: Workspace not trusted. Please run `claude` in /x/notes first to review and accept the workspace trust dialog.\n", NeedTrust},
		{"trust home", "Error: Workspace not trusted. /x is your home directory, and for security home-directory trust is never saved, so running `claude` here first won't help.\n", NeedTrust},
		{"consent", "Remote Control did not start: \"Enable Remote Control?\" got no answer. Run `claude remote-control` at a terminal and answer y once; it won't ask again.\n", NeedConsent},
		{"spawn question", "Remote Control did not start: \"Choose [1/2] (default: 1):\" got no answer. You can run `claude remote-control` and choose, or pass --spawn=same-dir or --spawn=worktree.\n", NeedQuestion},
		{"org policy", "Remote Control is disabled by your organization's policy\n", NeedDisabled},
		{"turned off while running", "·✔︎· Connected · a\nRemote Control was turned off by your organization's policy\n", NeedDisabled},
		{"account", "Remote Control isn't enabled for this account\n", NeedDisabled},
		{"feature flags", "Remote Control requires feature-flag evaluation: CLAUDE_CODE_DISABLE_FEATURE_FLAGS is set\n", NeedEnv},
		{"api key", "Remote Control requires claude.ai subscription auth. ANTHROPIC_API_KEY is set, so this session is using API-key auth\n", NeedEnv},
		{"logged out", "You must be logged in to use Remote Control. Remote Control is only available with claude.ai subscriptions.\n", NeedLogin},
		{"network is not a person's job", "Couldn't verify your organization's policy for remote control. Check your network connection and try again.\n", ""},
		{"an earlier run's text before a later status line", "Error: Workspace not trusted. Please run `claude` in /x first.\n·✔︎· Connected · a\n", ""},
		{"wrapped in control codes", "\x1b[31mError: Workspace not trusted.\x1b[0m\n", NeedTrust},
		{"the last reason wins", "Error: Workspace not trusted.\nRemote Control is disabled by your organization's policy\n", NeedDisabled},
		{"nothing", "·✔︎· Connected · a\n", ""},
	}
	for _, c := range cases {
		if got := DetectReason([]byte(c.out)); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

// StatusLines lists every status line of an output in order, so a check can
// see the service go through Ready, Reconnecting and Reconnected (the format
// check), with a real no-session service's output (Claude Code 2.1.328).
func TestStatusLinesAreListedOldestFirst(t *testing.T) {
	out := "\x1b[1A\x1b[J·|· Connecting · f2\n" +
		"\x1b[1A\x1b[J·✔︎· Ready · f2\nCapacity: 0/32 · New sessions will be created in the current directory\nspace to show QR code\n" +
		"\x1b[1A\x1b[J·|· Reconnecting · retrying in 412ms · disconnected 0s\n" +
		"\x1b[1A\x1b[J·/· Reconnecting · retrying in 984ms · disconnected 0s\n" +
		"[03:25:15] Reconnected after 1m 17s\n" +
		"\x1b[1A\x1b[J·✔︎· Ready · f2\n"
	got := StatusLines([]byte(out))
	want := []StatusLine{
		{KindConnected, "Ready · f2"},
		{KindReconnecting, "Reconnecting · retrying in 412ms · disconnected 0s"},
		{KindReconnecting, "Reconnecting · retrying in 984ms · disconnected 0s"},
		{KindConnected, "[03:25:15] Reconnected after 1m 17s"},
		{KindConnected, "Ready · f2"},
	}
	if len(got) != len(want) {
		t.Fatalf("StatusLines = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("line %d = %+v, want %+v", i, got[i], want[i])
		}
	}
	if got := StatusLines([]byte("·✔︎· Linked · f2\n·|· Link lost · next try soon\n")); len(got) != 0 {
		t.Errorf("lines of an unknown format read as %+v", got)
	}
}

// How long a Reconnecting line says the service has been disconnected
// (Claude Code 2.1.345's lines), and lines that say nothing of it.
func TestTheDisconnectedTimeIsReadFromAReconnectingLine(t *testing.T) {
	t.Parallel()
	cases := []struct {
		text string
		want time.Duration
		ok   bool
	}{
		{"Reconnecting · retrying in 36.9s · disconnected 9m 29s", 9*time.Minute + 29*time.Second, true},
		{"Reconnecting · retrying in 412ms · disconnected 0s", 0, true},
		{"Reconnecting · retrying in 2.3s · disconnected 1h 2m 3s", time.Hour + 2*time.Minute + 3*time.Second, true},
		{"Reconnecting · retrying in 2.3s", 0, false},
		{"Reconnecting · disconnected soon", 0, false},
	}
	for _, c := range cases {
		if d, ok := DisconnectedFor(c.text); ok != c.ok || d != c.want {
			t.Errorf("%q: %s %v, want %s %v", c.text, d, ok, c.want, c.ok)
		}
	}
}
