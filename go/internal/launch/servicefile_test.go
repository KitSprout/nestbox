package launch

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"nestbox/internal/decl"
	"nestbox/internal/layout"
)

func testInput(t *testing.T) fileInput {
	t.Helper()
	return fileInput{lay: lay(t, layout.Linux, nil), protect: true,
		tools: []decl.Tool{{Name: "whoami", Confirm: decl.NoConfirm}, {Name: "changes_propose", Confirm: decl.Propose},
			{Name: "login_renew_code", Confirm: decl.Asks}},
		block: map[string]string{"NESTBOX_ROLE": "folder"}}
}

func parsed(t *testing.T, b []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, b)
	}
	return m
}

func TestTheServiceFileHoldsOnlyWhatNestboxNeeds(t *testing.T) {
	t.Parallel()
	m := parsed(t, buildServiceFile(testInput(t)))
	for k := range m {
		switch k {
		case "disableAllHooks", "enabledPlugins", "permissions", "env":
		default:
			t.Errorf("the file holds %q, which is not nestbox's", k)
		}
	}
	if m["disableAllHooks"] != false {
		t.Error("hooks are on")
	}
	if p := m["enabledPlugins"].(map[string]any); p["nestbox@inline"] != true || p["nestbox@nestbox-local"] != false || len(p) != 2 {
		t.Errorf("plugins %v", p)
	}
	perms := m["permissions"].(map[string]any)
	for k := range perms {
		if k != "allow" && k != "deny" {
			t.Errorf("permissions hold %q: no mode and no rule of the user's", k)
		}
	}
	if m["env"].(map[string]any)["NESTBOX_ROLE"] != "folder" {
		t.Errorf("env %v", m["env"])
	}
}

func TestOnlyToolsThatNeedNoPromptGetAnAllowRuleByFullName(t *testing.T) {
	t.Parallel()
	perms := parsed(t, buildServiceFile(testInput(t)))["permissions"].(map[string]any)
	got := perms["allow"].([]any)
	if len(got) != 3 || got[0] != "mcp__plugin_nestbox_nestbox__changes_propose" || got[1] != "mcp__plugin_nestbox_nestbox__ext_*" ||
		got[2] != "mcp__plugin_nestbox_nestbox__whoami" {
		t.Fatalf("allow %v", got)
	}
}

func TestTheFileProtectionsDenyTheLoginDataAndTheDataLocation(t *testing.T) {
	t.Parallel()
	in := testInput(t)
	perms := parsed(t, buildServiceFile(in))["permissions"].(map[string]any)
	deny := perms["deny"].([]any)
	want := []string{"Read(//home/u/.claude/.credentials.json)", "Read(//home/u/.local/share/nestbox/secrets/**)",
		"Edit(//home/u/.local/share/nestbox/**)"}
	if len(deny) != len(want) {
		t.Fatalf("deny %v", deny)
	}
	for i := range want {
		if deny[i] != want[i] {
			t.Errorf("deny[%d] = %v, want %s", i, deny[i], want[i])
		}
	}
	in.protect = false
	if _, ok := parsed(t, buildServiceFile(in))["permissions"].(map[string]any)["deny"]; ok {
		t.Error("with the protections off the file has no deny rules")
	}
}

// A sign of a pattern in the path of a folder stands for itself in a rule, which
// else denies nothing there; the "**" that nestbox puts at the end stays a sign.
func TestTheFileProtectionsHoldInFoldersOfAnyName(t *testing.T) {
	t.Parallel()
	for name, written := range map[string]string{"Disk [1]": `Disk \[1\]`, "a*b?": `a\*b\?`, `back\slash`: `back\\slash`,
		"a b (2)": "a b (2)", "\u6587 #1!": "\u6587 #1!"} {
		in := testInput(t)
		in.lay = lay(t, layout.Linux, map[string]string{"XDG_DATA_HOME": "/x/" + name, "CLAUDE_CONFIG_DIR": "/c/" + name})
		var file struct {
			Permissions struct{ Deny []string }
		}
		if err := json.Unmarshal(buildServiceFile(in), &file); err != nil {
			t.Fatal(err)
		}
		if want := []string{"Read(//c/" + written + "/.credentials.json)", "Read(//x/" + written + "/nestbox/secrets/**)",
			"Edit(//x/" + written + "/nestbox/**)"}; !slices.Equal(file.Permissions.Deny, want) {
			t.Errorf("%s: %q, want %q", name, file.Permissions.Deny, want)
		}
	}
}

func TestTheWarningPromptIsSkippedOnlyForTheBypassMode(t *testing.T) {
	t.Parallel()
	in := testInput(t)
	if _, ok := parsed(t, buildServiceFile(in))["skipDangerousModePermissionPrompt"]; ok {
		t.Error("skipped without the bypass mode")
	}
	in.bypass = true
	if parsed(t, buildServiceFile(in))["skipDangerousModePermissionPrompt"] != true {
		t.Error("not skipped in the bypass mode")
	}
}

func TestTheSameInputsGiveTheSameBytes(t *testing.T) {
	t.Parallel()
	a, b := buildServiceFile(testInput(t)), buildServiceFile(testInput(t))
	if string(a) != string(b) || digest(a) != digest(b) || len(digest(a)) != 12 {
		t.Fatal("not stable")
	}
	if !strings.HasSuffix(string(a), "}\n") {
		t.Error("the file ends with a newline")
	}
}

func TestTheFileProtectionsCoverTheFolderOfKeptBlockedContent(t *testing.T) {
	t.Parallel()
	l := lay(t, layout.Linux, nil)
	rule := "Read(" + absolute(l.Secrets()) + "/**)"
	if !slices.Contains(denyRules(l), rule) {
		t.Fatalf("no deny rule %s in %v", rule, denyRules(l))
	}
	if rel, err := filepath.Rel(l.Secrets(), l.SecretsBlocked()); err != nil || strings.HasPrefix(rel, "..") {
		t.Fatalf("the folder of kept blocked content is not under secrets/: %q %v", rel, err)
	}
}
