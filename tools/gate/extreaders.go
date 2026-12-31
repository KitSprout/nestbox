package main

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"maps"
	"slices"
	"strings"
)

// Who reads what is kept of the extensions. The module extensions alone keeps their
// rows and reads their manifests, with the packages extform and manifest below it: the
// other modules ask it by its contributor, the front ends by an operation. A
// package that uses the files by itself all the same is in the table below with what
// it uses and why. The README of this tool holds the same table, and a test compares
// the two.

// extReader is a package, by its path under go/internal, and what of the
// extensions' files it uses, sorted.
type extReader struct {
	pkg  string
	uses []string
	why  string
}

const (
	extReadersStart = "<!-- extension readers table -->"
	extReadersEnd   = "<!-- end extension readers table -->"
)

var defaultExtReaders = []extReader{
	{"app", []string{"Layout.ExtensionRecord", "Layout.Extensions", "Layout.ExtensionsLock", "disk.FormerNames", "disk.LockExtension", "disk.Look", "record.json"},
		"a switch of versions, which keeps every change of an extension out and copies the records of an earlier version, and an install, which has the version it brings check every extension, both with no warden there"},
	{"cli/apicmd", []string{"extform.Credential", "manifest.File"},
		"`nestbox api` proves with the extension's credential whose request it is, and goes by the manifest of the program that runs it where nothing else says of which interface that is, also with no warden there"},
	{"cli/extcmd", []string{"extform.Credential", "manifest.Check"},
		"`nestbox api send` signs with the credential of the extension that runs it; `extensions check` reads a folder that is not installed"},
	{"inbox/convert", []string{"record.json"},
		"the conversion of the lists of an earlier version, where a sender's name can be an extension's, with no warden there"},
	{"setup/purging", []string{"Layout.ExtensionSecrets", "Layout.Extensions"},
		"an uninstall that deletes the data"},
}

// The packages that the files belong to.
var ownsExtensions = set("extensions", "extensions/changes", "extensions/disk", "extensions/listing", "extensions/programs", "extensions/tables", "extform", "manifest", "layout")

// fileNames are the files of an extension's record and manifest: a text that ends in
// one names such a file.
var fileNames = []string{"record.json", "nestbox-extension.json"}

// manifestReaders are what of the package manifest leads to a manifest's file.
var manifestReaders = set("Load", "Check", "CheckPrepared", "File")

// extUse is what the use of o is of the extensions' files, by its name; "" for none.
// Of extform and of the packages below extensions it is what takes the layout, so that a function that is
// added later counts by itself: with the layout every file can be found.
func extUse(module string, o types.Object) string {
	if o == nil || o.Pkg() == nil {
		return ""
	}
	isLayout := func(t types.Type) bool { return namedPath(t) == module+"/internal/layout.Layout" }
	pkg := strings.TrimPrefix(o.Pkg().Path(), module+"/internal/")
	if strings.HasPrefix(pkg, "extensions/") {
		pkg = "extform"
	}
	switch pkg {
	case "extform":
		switch o := o.(type) {
		case *types.Func:
			for i := range o.Signature().Params().Len() {
				if isLayout(o.Signature().Params().At(i).Type()) {
					return o.Pkg().Name() + "." + o.Name()
				}
			}
		case *types.TypeName:
			if s, ok := o.Type().Underlying().(*types.Struct); ok {
				for i := range s.NumFields() {
					if s.Field(i).Exported() && isLayout(s.Field(i).Type()) {
						return o.Pkg().Name() + "." + o.Name()
					}
				}
			}
		}
	case "manifest":
		if manifestReaders[o.Name()] && o.Parent() == o.Pkg().Scope() {
			return "manifest." + o.Name()
		}
	case "layout":
		if f, ok := o.(*types.Func); ok && f.Signature().Recv() != nil && strings.HasPrefix(o.Name(), "Extension") {
			return "Layout." + o.Name()
		}
	}
	return ""
}

// extReaderProblems compares what each package uses with the table: one that is not
// listed, a use that is not, and, in a whole tree, a row or a use that nothing needs.
func extReaderProblems(table []extReader, found map[string]map[string]string, whole bool) []string {
	const at = "the table of tools/gate/extreaders.go"
	var out []string
	listed := map[string][]string{}
	for _, row := range table {
		if listed[row.pkg] != nil {
			out = append(out, fmt.Sprintf("internal/%s stands twice in %s", row.pkg, at))
		}
		listed[row.pkg] = row.uses
		for _, use := range row.uses {
			if whole && found[row.pkg][use] == "" {
				out = append(out, fmt.Sprintf("internal/%s uses %s no more; take it out of %s and of the README", row.pkg, use, at))
			}
		}
	}
	for _, pkg := range slices.Sorted(maps.Keys(found)) {
		for _, use := range slices.Sorted(maps.Keys(found[pkg])) {
			if !slices.Contains(listed[pkg], use) {
				out = append(out, fmt.Sprintf("%s: internal/%s goes to the extensions' files itself (%s); a module asks by core.Extensions, a front end by an operation, "+
					"and what can do neither is entered in %s and in the README", found[pkg][use], pkg, use, at))
			}
		}
	}
	return out
}

// checkExtReaders returns the problems of who reads the extensions' files, and how
// many packages do beside their owners.
func checkExtReaders(e *env, tm *typedModule) ([]string, int) {
	found := map[string]map[string]string{}
	for _, run := range tm.runs {
		for _, p := range run {
			pkg := strings.TrimPrefix(p.path, tm.module+"/internal/")
			if ownsExtensions[pkg] || classify(tm.module, p.path).kind == kindTestSupport {
				continue
			}
			note := func(use string, at ast.Node) {
				if found[pkg] == nil {
					found[pkg] = map[string]string{}
				}
				if use != "" && found[pkg][use] == "" {
					found[pkg][use] = tm.where(e, at.Pos())
				}
			}
			for _, f := range p.files {
				ast.Inspect(f, func(n ast.Node) bool {
					switch x := n.(type) {
					case *ast.Ident:
						note(extUse(tm.module, p.info.Uses[x]), x)
					case *ast.BasicLit:
						for _, name := range fileNames {
							if x.Kind == token.STRING && strings.HasSuffix(strings.Trim(x.Value, "`\""), name) {
								note(name, x)
							}
						}
					}
					return true
				})
			}
		}
	}
	maps.DeleteFunc(found, func(_ string, uses map[string]string) bool { return len(uses) == 0 })
	return extReaderProblems(defaultExtReaders, found, !e.partial), len(found)
}

// extReaderRows renders the table as the README holds it.
func extReaderRows(table []extReader) [][]string {
	var out [][]string
	for _, row := range table {
		uses := make([]string, len(row.uses))
		for i, u := range row.uses {
			uses[i] = "`" + u + "`"
		}
		out = append(out, []string{"`" + row.pkg + "`", strings.Join(uses, ", "), row.why})
	}
	return out
}
