package launch

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/ccsettings"
	"nestbox/internal/core/hooktext"
	"nestbox/internal/decl"
	"nestbox/internal/layout"
	"nestbox/internal/manifest"
)

// fileInput is what a service's settings file is made from. Nothing else
// goes in: the user's own settings, mode, sandbox, model and plugins are
// Claude Code's, read from its own files.
type fileInput struct {
	lay     layout.Layout
	tools   []decl.Tool
	block   map[string]string // nestbox's variables, for the env block
	protect bool              // protect.files
	bypass  bool              // the start mode is bypassPermissions
	accept  bool              // lines from outside are let in, for nestbox's question
	below   string            // nestbox's executable, where something is shown below an answer; "" for nothing
}

// buildServiceFile is the service settings file's content: nestbox's plugin
// and hooks on and the plugin of sessions opened by hand off (above the
// folder's and the user's files, so they cannot change either), an allow rule for each of nestbox's tools that needs no
// confirmation, nestbox's variables, the file protections while on, and the
// skip of the warning prompt while the start mode is bypassPermissions, there
// also the setting that lets nestbox's question in while it is wanted. The one hook
// it registers itself is that for each text of Claude's, only while a notice
// stands below an answer: every other is the plugin's. The
// keys are sorted, so the same inputs give the same bytes.
func buildServiceFile(in fileInput) []byte {
	doc := map[string]any{
		"disableAllHooks": false,
		"enabledPlugins":  map[string]any{pluginID: true, ccsettings.HandPluginID: false},
	}
	perms := map[string]any{"allow": allowRules(in.tools)}
	if in.protect {
		perms["deny"] = denyRules(in.lay)
	}
	doc["permissions"] = perms
	if len(in.block) > 0 {
		doc["env"] = in.block
	}
	if in.bypass {
		doc["skipDangerousModePermissionPrompt"] = true
	}
	if in.accept {
		doc[inboundKey] = inboundAccept
	}
	if in.below != "" {
		doc["hooks"] = map[string]any{decl.HookMessageDisplay: []any{map[string]any{"hooks": []any{map[string]any{
			"type": "command", "command": hooktext.Shell, "args": hooktext.EntryArgs(in.below, decl.HookMessageDisplay),
			"timeout": int(api.DisplayHookWait / time.Second)}}}}}
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	_ = enc.Encode(doc) // maps of plain values cannot fail
	return buf.Bytes()
}

// allowRules is one rule by full name for each tool whose confirmation
// column is none or propose; without it the default mode asks on every call
// and the auto mode may refuse the call.
func allowRules(tools []decl.Tool) []string {
	out := []string{}
	for _, t := range tools {
		if t.Confirm != decl.Asks {
			out = append(out, toolPrefix+t.Name)
		}
	}
	// One rule for the tools of every extension, so that adding one changes no
	// settings file: whether an action may run, nestbox checks at each call.
	out = append(out, toolPrefix+manifest.ToolPrefix+"*")
	sort.Strings(out)
	return out
}

// denyRules keep file tools from reading the login data and the folder of
// stored secrets and from changing the data location, which holds the
// services' settings files. Rules write an absolute path as //path, and only
// an Edit rule stops writes. Claude Code applies them to file tools,
// redirection targets and the file commands it recognises.
func denyRules(l layout.Layout) []string {
	return []string{
		"Read(" + absolute(filepath.Join(l.ConfigDir, credentialsFile)) + ")",
		"Read(" + absolute(l.Secrets()) + "/**)",
		"Edit(" + absolute(l.Data) + "/**)",
	}
}

// absolute writes an absolute path as a permission rule does, whose pattern has the
// syntax of a .gitignore file: a sign of it in the name of a folder is escaped. A
// rule with a bare bracket was seen to deny nothing, and with the bracket escaped to
// hold (Claude Code 2.1.358); the other signs follow from the syntax.
func absolute(p string) string { return "/" + patternSigns.Replace(filepath.Clean(p)) }

var patternSigns = strings.NewReplacer(`\`, `\\`, "[", `\[`, "]", `\]`, "*", `\*`, "?", `\?`)

// digest is a short name of a file's content, for the spec.
func digest(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:6])
}
