package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"nestbox/internal/cli/console"
	"nestbox/internal/coretest"
	"nestbox/internal/coretest/extdir"
	"nestbox/internal/extform"
)

var secretManifest = extdir.Head("keeps", "1.0.0", "keep a token") + `,
	"settings": [{"key": "user", "ask": "User", "default": "me"}, {"key": "token", "ask": "Token", "secret": true}],
	"commands": [{"name": "show", "kind": "query", "brief": "show", "run": ["sh", "-c",
		"echo \"$NESTBOX_EXT_SET_USER ${NESTBOX_EXT_SET_TOKEN-unset} $(cat \"$NESTBOX_EXT_SECRET_TOKEN\")\""]}]}`

func TestASecretSettingIsNeverShownAndKeptApart(t *testing.T) {
	env := demo(t, nil)
	home := env.Layout.Home
	writeExtension(t, home, "keeps", secretManifest, nil)
	const secret = "s3cr3t-value"

	// Add goes to the token first; what is typed is not shown.
	code, out, errOut := inMenu(env, enter+enter+secret+enter+down+enter, "extensions", "add", "./keeps")
	if code != 0 || strings.Contains(out+errOut, secret) || !strings.Contains(out, "\xe2\x80\xa2\xe2\x80\xa2\xe2\x80\xa2") ||
		!strings.Contains(out, "Token:  set, not shown\n") || !strings.HasSuffix(out, "keeps was added; run 'nestbox help keeps' to see its commands.\n") {
		t.Fatalf("add: %d\n%s%s", code, out, errOut)
	}
	if _, out, _ := runDemo(env, "keeps", "show"); out != "me unset "+secret+"\n" {
		t.Errorf("the program reads it from its file: %q", out)
	}
	file := filepath.Join(env.Layout.ExtensionSecrets("keeps"), "token")
	if info, err := os.Stat(file); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("its file: %v %v", info, err)
	}
	if b, _ := os.ReadFile(env.Layout.ExtensionRecord("keeps")); strings.Contains(string(b), secret) || strings.Contains(string(b), "token") {
		t.Errorf("the record holds it:\n%s", b)
	}
	if b, _ := os.ReadFile(env.Layout.InstallLog()); strings.Contains(string(b), secret) {
		t.Errorf("the log holds it")
	}
	_, out, _ = runDemo(env, "extensions", "--json")
	var l struct{ Rows []extform.Listed }
	if err := json.Unmarshal([]byte(out), &l); err != nil || strings.Contains(out, secret) {
		t.Fatalf("as JSON: %v\n%s", err, out)
	}
	listed := false
	for _, x := range l.Rows {
		listed = listed || x.Name == "keeps"
		if x.Name == "keeps" && !reflect.DeepEqual(x.Choices.Settings, map[string]any{"user": "me", "token": map[string]any{"set": true}}) {
			t.Errorf("the token as JSON: %+v %+v", x.Choices.Settings, x.State)
		}
	}
	if !listed {
		t.Errorf("keeps is not listed:\n%s", out)
	}

	// set keeps it on an empty Enter, and replaces it when one is typed.
	if code, out, errOut := inMenu(env, down+enter+enter+down+enter, "extensions", "set", "keeps"); code != 0 || !strings.HasSuffix(out, "keeps was changed.\n") ||
		strings.Contains(out+errOut, secret) {
		t.Errorf("set, kept: %d\n%s", code, out)
	}
	if _, out, _ := runDemo(env, "keeps", "show"); out != "me unset "+secret+"\n" {
		t.Errorf("after an empty Enter: %q", out)
	}
	if code, out, errOut := inMenu(env, down+enter+"new-token"+enter+down+enter, "extensions", "set", "keeps"); code != 0 ||
		!strings.HasSuffix(out, "keeps was changed.\n") || strings.Contains(out+errOut, "new-token") {
		t.Errorf("set, changed: %d\n%s", code, out)
	}
	if _, out, _ := runDemo(env, "keeps", "show"); out != "me unset new-token\n" {
		t.Errorf("after a new one: %q", out)
	}

	// Without its file it has no value; remove takes the file.
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if _, out, _ := runDemo(env, "extensions"); !strings.Contains(out, `the setting "token" has no value; run 'nestbox extensions set keeps'`) {
		t.Errorf("without its file:\n%s", out)
	}
	if code, _, _ := manage(env, []string{"y"}, "extensions", "remove", "keeps"); code != 0 {
		t.Errorf("remove: %d", code)
	}
	if _, err := os.Stat(env.Layout.ExtensionSecrets("keeps")); !os.IsNotExist(err) {
		t.Errorf("its secrets stay: %v", err)
	}
}

func TestTwoOfOneExtensionHaveSettingsAndSecretsOfTheirOwn(t *testing.T) {
	env := demo(t, nil)
	writeExtension(t, env.Layout.Home, "keeps", secretManifest, nil)
	for name, secret := range map[string]string{"keeps-home": "token-of-home", "keeps-work": "token-of-work"} {
		if code, out, errOut := inMenu(env, enter+enter+secret+enter+down+enter, "extensions", "add", "./keeps", "--as", name); code != 0 {
			t.Fatalf("add %s: %d\n%s%s", name, code, out, errOut)
		}
	}
	shows := func(when string, want map[string]string) {
		t.Helper()
		for name, says := range want {
			if _, out, errOut := runDemo(env, name, "show"); out != says+"\n" {
				t.Errorf("%s %s has %q %q, want %q", when, name, out, errOut, says)
			}
		}
	}
	shows("added,", map[string]string{"keeps-home": "me unset token-of-home", "keeps-work": "me unset token-of-work"})
	keys := enter + "\x7f\x7fyou" + enter + down + enter + "another-token" + enter + down + enter
	if code, out, errOut := inMenu(env, keys, "extensions", "set", "keeps-work"); code != 0 {
		t.Fatalf("set: %d\n%s%s", code, out, errOut)
	}
	shows("after a change of the other,", map[string]string{"keeps-home": "me unset token-of-home", "keeps-work": "you unset another-token"})
}

func TestInstallTakesAVersion(t *testing.T) {
	env := demo(t, nil)
	env.Decls = append(env.Decls, installDecl())
	var asked []string
	env.Setup = func(_ string, o console.SetupOptions) (int, string, error) {
		asked = append(asked, o.Version)
		return 0, "done", nil
	}
	for _, args := range [][]string{{"install"}, {"install", "--version", "1.2.3"}} {
		if code, _, errOut := runDemo(env, args...); code != 0 || errOut != "" {
			t.Errorf("%q: %d %q", args, code, errOut)
		}
	}
	for _, v := range []string{"", "1.2", "v1.2.3", "latest"} {
		if code, _, errOut := runDemo(env, "install", "--version", v); code != 2 || !strings.Contains(errOut, "--version needs a version, such as 0.5.0") {
			t.Errorf("%q: %d %q", v, code, errOut)
		}
	}
	if !slices.Equal(asked, []string{"", "1.2.3"}) {
		t.Errorf("asked was for %q", asked)
	}
}

// An extension with the name of a command does not stop an install, which itself names
// what will rest.
func TestInstallGoesOnBesideAnExtensionWithTheNameOfACommand(t *testing.T) {
	env := demo(t, nil)
	env.Decls = append(env.Decls, installDecl())
	ran := false
	env.Setup = func(string, console.SetupOptions) (int, string, error) { ran = true; return 0, "done", nil }
	if _, out, _ := runDemo(env, "version", "--json"); !strings.Contains(out, `"status"`) || !strings.Contains(out, `"words"`) {
		t.Errorf("version --json: %s", out)
	}
	if err := coretest.SaveExtension(env.Layout, "status", extform.Record{}); err != nil {
		t.Fatal(err)
	}
	if code, _, errOut := runDemo(env, "install"); code != 0 || !ran || errOut != "" {
		t.Errorf("install: %d %v %q", code, ran, errOut)
	}
}
