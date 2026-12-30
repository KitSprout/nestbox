package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// What belongs to one tool stands apart: nestbox serves Claude Code, and may serve another
// tool of its kind. The packages that go by Claude Code itself are listed here, and in the
// README of this tool. Others ask for what they need in words that name no tool. One leaves
// the list once it does so too; a new one is a decision, and not a line that is added here
// so that the step passes.

// claudePackages are those: they import what reads, runs or checks Claude Code, or have its
// own words in a text.
var claudePackages = []string{
	"app",
	"capabilities",
	"ccsettings",
	"changes",
	"changes/view",
	"claudecheck",
	"claudecli",
	"claudetext",
	"claudeway",
	"claudeway/asking",
	"cli/claudecmd",
	"core",
	"core/change",
	"core/coredecl",
	"core/hooktext",
	"core/question",
	"core/records",
	"core/services",
	"core/turns",
	"decl",
	"docgen",
	"folders",
	"hook",
	"launch",
	"launch/background",
	"login",
	"online",
	"plugin",
	"proc",
	"sessions",
	"sessions/activity",
	"sessions/files",
	"sessions/history",
	"sessions/scan",
	"sessions/tokens",
	"setup",
	"setup/answers",
	"setup/config",
	"setup/firstlogin",
	"setup/handtools",
	"setup/hostswitch",
	"usage",
	"versions",
	"versions/claude",
	"versions/claude/repair",
}

const (
	claudeStart = "<!-- claude table -->"
	claudeEnd   = "<!-- end claude table -->"
)

// claudeImports are the packages under internal whose import counts.
var claudeImports = []string{"claudetext", "claudecli", "claudecheck"}

// claudeWords are names of Claude Code's own, of its hooks, modes, tools, settings and fields,
// that mean nothing else. A mode or an event named by an everyday word is not among them.
var claudeWords = regexp.MustCompile(`\b(SessionStart|SessionEnd|UserPromptSubmit|PreToolUse|PostToolUse|StopFailure|SubagentStart|SubagentStop|MessageDisplay|` +
	`AskUserQuestion|permission_prompt|dontAsk|bypassPermissions|acceptEdits|crossSessionInbound|asyncRewake|displayContent|additionalContext|hookSpecificOutput)\b`)

// noEvent are the names of package decl that begin as those of the hook events do.
var noEvent = []string{"Hook", "HookRequest", "HookEvent"}

// namesClaude says where one Go file first goes by Claude Code; "" where it does not.
func namesClaude(module string) func(name string, src []byte) (string, error) {
	return func(name string, src []byte) (string, error) {
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, name, src, parser.SkipObjectResolution)
		if err != nil {
			return "", err
		}
		decls := "decl"
		for _, imp := range f.Imports {
			path, _ := strconv.Unquote(imp.Path.Value)
			if path == module+"/internal/decl" && imp.Name != nil {
				decls = imp.Name.Name
			}
			if in, is := strings.CutPrefix(path, module+"/internal/"); is && slices.Contains(claudeImports, in) {
				return "imports " + in, nil
			}
		}
		at := ""
		ast.Inspect(f, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.BasicLit:
				if w := claudeWords.FindString(x.Value); x.Kind == token.STRING && at == "" && w != "" {
					at = fmt.Sprintf("has the word %s in line %d", w, fset.Position(x.Pos()).Line)
				}
			case *ast.SelectorExpr: // an event of its hooks, by the constant
				if id, ok := x.X.(*ast.Ident); ok && at == "" && id.Name == decls && strings.HasPrefix(x.Sel.Name, "Hook") && !slices.Contains(noEvent, x.Sel.Name) {
					at = fmt.Sprintf("uses decl.%s in line %d", x.Sel.Name, fset.Position(x.Pos()).Line)
				}
			}
			return at == ""
		})
		return at, nil
	}
}

// claudeProblems compares what was found, by file, with the list: a package that is not on
// it, and, in a whole tree, one on it that goes by Claude Code no more.
func claudeProblems(list []string, found map[string]string, whole bool) []string {
	var out []string
	there := map[string]bool{}
	for _, path := range slices.Sorted(maps.Keys(found)) {
		pkg := strings.TrimPrefix(path[:strings.LastIndex(path, "/")], "internal/")
		if !slices.Contains(list, pkg) && !there[pkg] {
			out = append(out, fmt.Sprintf("go/%s %s, and %s is not on the list of the packages that go by Claude Code (tools/gate/toolwords.go); "+
				"it asks for what it needs in words that name no tool, as package core/reach has them", path, found[path], pkg))
		}
		there[pkg] = true
	}
	for _, pkg := range list {
		if whole && !there[pkg] {
			out = append(out, pkg+" goes by Claude Code no more; take it off the list in tools/gate/toolwords.go and in the README")
		}
	}
	return out
}

// checkClaude is the part of the imports step on them. Test files and the test support are
// free.
func checkClaude(e *env, r *report, module string) {
	found, err := productionFiles(e, module, namesClaude(module))
	if err != nil {
		r.fail("%v", err)
		return
	}
	maps.DeleteFunc(found, func(path, _ string) bool { return !strings.HasPrefix(path, "internal/") })
	for _, p := range claudeProblems(claudePackages, found, !e.partial) {
		r.fail("%s", p)
	}
}

// claudeRows renders the list as the README holds it.
func claudeRows(list []string) string {
	out := make([]string, len(list))
	for i, p := range list {
		out[i] = "`" + p + "`"
	}
	return strings.Join(out, ", ")
}
