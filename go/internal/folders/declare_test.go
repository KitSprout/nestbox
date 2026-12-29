package folders_test

import (
	"slices"
	"strings"
	"testing"

	"nestbox/internal/core"
	"nestbox/internal/decl"
	"nestbox/internal/folders"
)

func TestTheModuleDeclaresItsKeysCodesOperationsTablesAndStatedLimits(t *testing.T) {
	decls := core.Decls(folders.New())
	if errs := decl.Check(decls...); len(errs) > 0 {
		t.Fatalf("declarations: %v", errs)
	}
	var mine *decl.Decl
	for _, d := range decls {
		if d.Module() == folders.Name {
			mine = d
		}
	}
	var keys, tables, limits, commands []string
	for _, k := range mine.Keys() {
		keys = append(keys, k.Name())
	}
	for _, c := range mine.Commands() {
		commands = append(commands, c.Name)
	}
	tables = mine.Tables()
	for _, l := range mine.Limits() {
		limits = append(limits, l.Name)
	}
	for _, want := range []string{"host_name", "folders.add_wait", "folders.missing_check", "folder.short", "folder.path",
		"folder.state", "folder.expires", "folder.config_dir"} {
		if !slices.Contains(keys, want) {
			t.Errorf("key %s is not declared", want)
		}
	}
	for _, k := range mine.Keys() {
		if k.Name() == "folder.config_dir" && k.Reserved() == "" {
			t.Error("folder.config_dir is built, but it is reserved")
		}
	}
	if !slices.Equal(commands, []string{"folders", "add", "disable", "enable", "remove", "expire"}) {
		t.Errorf("commands %v", commands)
	}
	if !slices.Equal(tables, []string{"folders_names", "folders_host_names", "folders_trust"}) {
		t.Errorf("tables %v", tables)
	}
	for _, want := range []string{"folders_trust_asked_again", "folders_home_directory", "folders_protected_by_macos", "folders_home_trust_not_accepted"} {
		if !slices.Contains(limits, want) {
			t.Errorf("limit %s is not declared", want)
		}
	}
	if len(mine.Tools()) != 0 {
		t.Error("the module declares tools; the change tools propose its changes")
	}
	for _, op := range mine.Ops() {
		if op.Kind != decl.Change && op.Name != folders.OpList {
			t.Errorf("operation %s is not a change", op.Name)
		}
	}
}

func TestTheStatedLimitsOfTrustAreDeclared(t *testing.T) {
	d := decl.New(folders.Name)
	folders.New().Declare(d)
	text := map[string]string{}
	for _, l := range d.Limits() {
		text[l.Name] = l.Text
	}
	for name, want := range map[string]string{
		"folders_trust_asked_again":          "asks again",
		"folders_trust_above_home":           "above the home directory",
		"folders_prewritten_answers_refused": "answers once in a terminal",
		"folders_home_directory":             "recorded trust stays",
		"folders_protected_by_macos":         "Operation not permitted",
		"folders_removed_sessions_stay":      "Claude Code has no command that archives a Remote Control session",
	} {
		if !strings.Contains(text[name], want) {
			t.Errorf("limit %s says %q, want a statement with %q", name, text[name], want)
		}
	}
}
