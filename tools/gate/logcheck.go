package main

import (
	"fmt"
	"go/ast"
	"go/types"
	"regexp"
	"sort"
	"strconv"
)

// The logging step reads the program's typed syntax for its log calls. Every
// record goes through the logx package's Logger, whose methods take the
// operation (and on Warn the reason code) as parameters; where those are
// constants they must be well formed and not empty, and so must the code
// given to logx.Code and a constant message. A logx.Record built outside the
// logx package must carry a well-formed operation and a message, and with a
// constant warn or error level a code. A call through an interface or a
// method value of the Logger cannot be checked and is counted in the note. No
// other logging is allowed outside logx: the standard log package, or
// log/slog's own loggers and handlers, would write records without an
// operation.

var opNamePattern = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)*$`)

// loggerMethods gives, for each method of logx.Logger that writes a record,
// the index of its message argument and of its reason code (-1: none, the
// code comes from the error).
var loggerMethods = map[string]struct{ msg, code int }{
	"Debug":   {1, -1},
	"Info":    {1, -1},
	"Warn":    {2, 1},
	"WarnErr": {2, -1},
	"Error":   {2, -1},
	"Span":    {-1, -1},
}

// slogWriters are log/slog's functions that log or make a logger or handler.
var slogWriters = set("Debug", "Info", "Warn", "Error", "Log", "LogAttrs", "DebugContext", "InfoContext",
	"WarnContext", "ErrorContext", "New", "Default", "SetDefault", "SetLogLoggerLevel", "NewJSONHandler",
	"NewTextHandler", "NewLogLogger")

func stepLogging(e *env, r *report) {
	tm, err := loadTyped(e)
	if err != nil {
		r.fail("%v", err)
		return
	}
	problems, counts := checkLogging(e, tm)
	for _, p := range problems {
		r.fail("%s", p)
	}
	r.note("%s", counts)
}

func checkLogging(e *env, tm *typedModule) ([]string, string) {
	logxPath := tm.module + "/internal/logx"
	found := map[string]bool{}
	calls, dynamic, hidden := map[string]bool{}, map[string]bool{}, map[string]bool{}
	bad := func(format string, a ...any) { found[fmt.Sprintf(format, a...)] = true }
	for _, run := range tm.runs {
		for _, p := range run {
			if p.path == logxPath {
				continue
			}
			for _, f := range p.files {
				for _, imp := range f.Imports {
					if path, _ := strconv.Unquote(imp.Path.Value); path == "log" {
						bad("%s: the standard log package is imported; log through logx", tm.where(e, imp.Pos()))
					}
				}
				called := map[ast.Expr]bool{}
				ast.Inspect(f, func(n ast.Node) bool {
					switch x := n.(type) {
					case *ast.CallExpr:
						called[ast.Unparen(x.Fun)] = true
						checkLogCall(e, tm, p.info, x, logxPath, bad, calls, dynamic)
						if isInterfaceLogCall(p.info, x) {
							hidden[tm.where(e, x.Pos())] = true
						}
					case *ast.SelectorExpr:
						// A Logger method taken as a value is called later
						// through a variable the step cannot follow.
						if fn, ok := p.info.Uses[x.Sel].(*types.Func); ok && !called[x] && isMethod(fn) &&
							fn.Pkg() != nil && fn.Pkg().Path() == logxPath && namedPath(recvType(fn)) == logxPath+".Logger" {
							if _, writes := loggerMethods[fn.Name()]; writes {
								hidden[tm.where(e, x.Pos())] = true
							}
						}
					case *ast.CompositeLit:
						checkRecordLiteral(e, tm, p.info, x, logxPath, bad)
					}
					return true
				})
			}
		}
	}
	var out []string
	for p := range found {
		out = append(out, p)
	}
	sort.Strings(out)
	return out, fmt.Sprintf("%d log calls read; %d pass their operation or reason code as a variable; "+
		"%d go through an interface or a method value and are not checked", len(calls), len(dynamic), len(hidden))
}

func checkLogCall(e *env, tm *typedModule, info *types.Info, call *ast.CallExpr, logxPath string,
	bad func(string, ...any), calls, dynamic map[string]bool) {
	fn := calleeFunc(info, call)
	if fn == nil || fn.Pkg() == nil {
		return
	}
	where := tm.where(e, call.Pos())
	switch {
	case fn.Pkg().Path() == "log/slog" && !isMethod(fn) && slogWriters[fn.Name()]:
		bad("%s: slog.%s writes or makes a logger outside logx; log through logx", where, fn.Name())
	case fn.Pkg().Path() == logxPath && fn.Name() == "Code" && !isMethod(fn) && len(call.Args) == 2:
		calls[where] = true
		checkName(info, call.Args[1], where, "the reason code given to logx.Code", wordNamePattern, bad, dynamic)
	case fn.Pkg().Path() == logxPath && isMethod(fn) && namedPath(recvType(fn)) == logxPath+".Logger":
		m, ok := loggerMethods[fn.Name()]
		if !ok || len(call.Args) == 0 {
			return
		}
		calls[where] = true
		checkName(info, call.Args[0], where, "the operation of a log call", opNamePattern, bad, dynamic)
		if m.code >= 0 && m.code < len(call.Args) {
			checkName(info, call.Args[m.code], where, "the reason code of a warn record", wordNamePattern, bad, dynamic)
		}
		if m.msg >= 0 && m.msg < len(call.Args) {
			if text, ok := constString(info, call.Args[m.msg]); ok && text == "" {
				bad("%s: a log call with an empty message", where)
			}
		}
	}
}

// checkName requires a constant name to be well formed; a name passed in a
// variable is counted and left to the code's own tests.
func checkName(info *types.Info, x ast.Expr, where, what string, pattern *regexp.Regexp, bad func(string, ...any),
	dynamic map[string]bool) {
	text, ok := constString(info, x)
	switch {
	case !ok:
		dynamic[where] = true
	case text == "":
		bad("%s: %s is empty", where, what)
	case !pattern.MatchString(text):
		bad("%s: %s %q is not a lowercase name", where, what, text)
	}
}

// isInterfaceLogCall reports a call of an interface method that has the name
// of a Logger method writing a record and takes a text first, as a module's
// own logging interface would.
func isInterfaceLogCall(info *types.Info, call *ast.CallExpr) bool {
	fn := calleeFunc(info, call)
	if fn == nil || !isMethod(fn) {
		return false
	}
	if _, ok := loggerMethods[fn.Name()]; !ok {
		return false
	}
	if _, ok := recvType(fn).Underlying().(*types.Interface); !ok {
		return false
	}
	params := fn.Type().(*types.Signature).Params()
	if params.Len() == 0 {
		return false
	}
	b, ok := params.At(0).Type().Underlying().(*types.Basic)
	return ok && b.Kind() == types.String
}

// checkRecordLiteral requires a logx.Record built outside logx to carry a
// well-formed operation and a message, and with a constant warn or error
// level a reason code.
func checkRecordLiteral(e *env, tm *typedModule, info *types.Info, lit *ast.CompositeLit, logxPath string,
	bad func(string, ...any)) {
	tv, ok := info.Types[lit]
	if !ok || namedPath(tv.Type) != logxPath+".Record" {
		return
	}
	fields := literalFields(info, lit)
	where := tm.where(e, lit.Pos())
	if op, ok := fields["Op"]; !ok {
		bad("%s: a log record without an operation", where)
	} else if text, isConst := constString(info, op); isConst && text == "" {
		bad("%s: a log record without an operation", where)
	} else if isConst && !opNamePattern.MatchString(text) {
		bad("%s: the operation of a log record %q is not a lowercase name", where, text)
	}
	if msg, ok := fields["Msg"]; !ok {
		bad("%s: a log record without a message", where)
	} else if text, isConst := constString(info, msg); isConst && text == "" {
		bad("%s: a log record with an empty message", where)
	}
	lvl, ok := fields["Level"]
	if !ok {
		return
	}
	obj, _ := usedObject(info, lvl).(*types.Const)
	if obj == nil || obj.Pkg() == nil || obj.Pkg().Path() != logxPath || obj.Name() != "Warn" && obj.Name() != "Error" {
		return
	}
	code, ok := fields["Code"]
	if text, isConst := constString(info, code); !ok || isConst && text == "" {
		bad("%s: a log record at level %s without a reason code", tm.where(e, lit.Pos()), obj.Name())
	}
}

func recvType(fn *types.Func) types.Type {
	sig, ok := fn.Type().(*types.Signature)
	if !ok || sig.Recv() == nil {
		return nil
	}
	return sig.Recv().Type()
}
