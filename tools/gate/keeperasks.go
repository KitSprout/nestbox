package main

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/types"
	"maps"
	"slices"
	"strings"
)

// Who asks the keeper itself. A folder's server is asked about and ordered through
// core/serverholder, whoever holds it, so what goes to the keeper by another way is
// what belongs to the keeper alone: each package that does is in the table below with
// what it asks and why. The README of this tool holds the same table, and a test
// compares the two.

// keeperAsk is a package, by its path under go/internal, and what it asks of the
// keeper, sorted.
type keeperAsk struct {
	pkg  string
	asks []string
	why  string
}

const (
	keeperAsksStart = "<!-- keeper table -->"
	keeperAsksEnd   = "<!-- end keeper table -->"
)

var defaultKeeperAsks = []keeperAsk{
	{"app", []string{"its file"}, "`nestbox claude` without a warden, and what an install and an uninstall stop"},
	{"cli/bundle", []string{"its file"}, "the state of the keeper, for a report of a fault"},
	{"core", []string{"first service", "health", "service facts", "set_state", "switch", "switch_canary", "warden_ending"}, "the connection: the desired state, the health check, the end of the warden"},
	{"core/holds", []string{"service facts"}, "whether a service that is held, or is to be restarted, runs"},
	{"core/serverholder", []string{"get_output", "restart", "service facts", "start", "stop"}, "the keeper as the holder of the folders' servers"},
	{"extensions", []string{"get_output", "restart", "service facts", "start", "stop"}, "the services of extensions, which the keeper alone holds"},
	{"extensions/channel", []string{"channel_in", "channel_taken", "its messages", "service facts"}, "the channels of the extensions' services, whose lines the keeper passes on"},
	{"resources", []string{"its messages", "log_debug", "service facts"}, "the keeper's own log; the figures of every kind of service"},
	{"versions/claude", []string{"service facts"}, "the Claude Code of each kind of service that runs it"},
	{"versions/nestbox", []string{"first service", "its messages", "switch", "switch_canary", "switch_proceed"}, "a switch of versions"},
}

// toKeeper are the types of the messages that ask the keeper for something, by their
// constants in ipc.
var toKeeper = set("TypeSetState", "TypeStart", "TypeStop", "TypeRestart", "TypeGetOutput", "TypeHealth", "TypeLogDebug",
	"TypeWardenEnding", "TypeSwitch", "TypeSwitchCanary", "TypeSwitchProceed",
	"TypeChannelIn", "TypeChannelTaken")

// fromKeeper are those of the messages that ask it for nothing: its own, and the hello
// that both sides say. A type of ipc that is in neither list fails, so that a new one is
// entered.
var fromKeeper = set("TypeHello", "TypeSwitchState", "TypeServiceState", "TypeHealthReply", "TypePendingRecords", "TypeAck", "TypeOutput", "TypeChannelOut")

// unlistedTypes are the message types of the package ipc that are in neither list.
func unlistedTypes(ipc *types.Package) []string {
	var out []string
	for _, name := range ipc.Scope().Names() {
		c, ok := ipc.Scope().Lookup(name).(*types.Const)
		if ok && strings.HasPrefix(name, "Type") && c.Val().Kind() == constant.String && !toKeeper[name] && !fromKeeper[name] {
			out = append(out, name)
		}
	}
	return out
}

// keeperWays are the functions and methods by which the keeper is asked beside a
// message, by package under internal, type and name, each with what is asked.
var keeperWays = map[string]string{
	"core.OnKeeper":                     "its messages",
	"core.Services.StartFirst":          "first service",
	"core.Services.StartRest":           "first service",
	"core/facts.Facts.Service":          "service facts",
	"core/facts.Facts.Spec":             "service facts",
	"core/facts.Facts.SpecID":           "service facts",
	"core/serverholder.Servers.StateOf": "service facts",
	"core/serverholder.Servers.SpecOf":  "service facts",
	"layout.Layout.KeeperFile":          "its file",
	"layout.Layout.KeeperState":         "its file",
	"keeper/statefile.Read":             "its file",
	"keeper/statefile.ReadOf":           "its file",
	"keeper/statefile.ReadSpecs":        "its file",
}

// The packages that are no askers: the keeper, and those that these ways are of.
var notAsked = set("keeper", "keeper/statefile", "ipc", "core/facts")

// asksOf notes in found what the package asks of the keeper, each with the place where
// it first does, and returns the messages whose type cannot be read.
func asksOf(module string, p *typedPackage, note func(ask string, at ast.Node)) (unread []ast.Node) {
	in := func(pkg *types.Package) string { return strings.TrimPrefix(pkg.Path(), module+"/internal/") }
	isType := func(x ast.Expr) bool {
		o, ok := usedObject(p.info, x).(*types.Const)
		return ok && o.Pkg() != nil && in(o.Pkg()) == "ipc"
	}
	for _, f := range p.files {
		ast.Inspect(f, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.Ident:
				switch o := p.info.Uses[x].(type) {
				case *types.Const:
					if o.Pkg() != nil && in(o.Pkg()) == "ipc" && toKeeper[o.Name()] {
						note(constant.StringVal(o.Val()), x)
					}
				case *types.Func:
					if ask := keeperWays[wayName(in, o)]; ask != "" {
						note(ask, x)
					}
				}
			case *ast.AssignStmt:
				for i, l := range x.Lhs {
					sel, ok := l.(*ast.SelectorExpr)
					if !ok || sel.Sel.Name != "Type" || namedPath(p.info.TypeOf(sel.X)) != module+"/internal/ipc.Message" {
						continue
					}
					if len(x.Lhs) != len(x.Rhs) || !isType(x.Rhs[i]) {
						unread = append(unread, l)
					}
				}
			case *ast.CompositeLit:
				if namedPath(p.info.TypeOf(x)) != module+"/internal/ipc.Message" {
					return true
				}
				for _, e := range x.Elts {
					kv, ok := e.(*ast.KeyValueExpr)
					if !ok {
						unread = append(unread, x) // without the names of its fields
						return true
					}
					if id, ok := kv.Key.(*ast.Ident); ok && id.Name == "Type" && !isType(kv.Value) {
						unread = append(unread, kv.Value)
					}
				}
			}
			return true
		})
	}
	return unread
}

// wayName is a function's name as keeperWays has it.
func wayName(in func(*types.Package) string, fn *types.Func) string {
	if fn.Pkg() == nil {
		return ""
	}
	name := fn.Name()
	if recv := fn.Signature().Recv(); recv != nil {
		t := recv.Type()
		if p, ok := t.(*types.Pointer); ok {
			t = p.Elem()
		}
		if n, ok := types.Unalias(t).(*types.Named); ok {
			name = n.Obj().Name() + "." + name
		}
	}
	return in(fn.Pkg()) + "." + name
}

// keeperAskProblems compares what each package asks with the table: one that is not
// listed, an ask that is not, and, in a whole tree, a row or an ask that nothing needs.
func keeperAskProblems(table []keeperAsk, found map[string]map[string]string, whole bool) []string {
	const at = "the table of tools/gate/keeperasks.go"
	var out []string
	listed := map[string][]string{}
	for _, row := range table {
		if listed[row.pkg] != nil {
			out = append(out, fmt.Sprintf("internal/%s stands twice in %s", row.pkg, at))
		}
		listed[row.pkg] = row.asks
		for _, ask := range row.asks {
			if whole && found[row.pkg][ask] == "" {
				out = append(out, fmt.Sprintf("internal/%s asks the keeper for %q no more; take it out of %s and of the README", row.pkg, ask, at))
			}
		}
	}
	for _, pkg := range slices.Sorted(maps.Keys(found)) {
		for _, ask := range slices.Sorted(maps.Keys(found[pkg])) {
			if !slices.Contains(listed[pkg], ask) {
				out = append(out, fmt.Sprintf("%s: internal/%s asks the keeper itself (%s); a folder's server is asked through Core.Servers, whoever holds it, "+
					"and what is the keeper's alone is entered in %s and in the README", found[pkg][ask], pkg, ask, at))
			}
		}
	}
	return out
}

// checkKeeperAsks returns the problems of who asks the keeper, and how many packages do.
func checkKeeperAsks(e *env, tm *typedModule) ([]string, int) {
	found := map[string]map[string]string{}
	var out []string
	for _, run := range tm.runs {
		for _, p := range run {
			pkg := strings.TrimPrefix(p.path, tm.module+"/internal/")
			if pkg == "ipc" {
				for _, name := range unlistedTypes(p.pkg) {
					problem := fmt.Sprintf("ipc.%s is in neither list of message types in tools/gate/keeperasks.go; enter it as one that asks the keeper or one that does not", name)
					if !slices.Contains(out, problem) {
						out = append(out, problem)
					}
				}
			}
			if notAsked[pkg] || classify(tm.module, p.path).kind == kindTestSupport {
				continue
			}
			for _, n := range asksOf(tm.module, p, func(ask string, at ast.Node) {
				if found[pkg] == nil {
					found[pkg] = map[string]string{}
				}
				if found[pkg][ask] == "" {
					found[pkg][ask] = tm.where(e, at.Pos())
				}
			}) {
				problem := tm.where(e, n.Pos()) + ": a message's type is to be one of ipc's constants, so that it can be seen what is asked of the keeper"
				if !slices.Contains(out, problem) {
					out = append(out, problem)
				}
			}
		}
	}
	return append(out, keeperAskProblems(defaultKeeperAsks, found, !e.partial)...), len(found)
}

// keeperAskRows renders the table as the README holds it.
func keeperAskRows(table []keeperAsk) [][]string {
	var out [][]string
	for _, row := range table {
		out = append(out, []string{"`" + row.pkg + "`", strings.Join(row.asks, ", "), row.why})
	}
	return out
}
