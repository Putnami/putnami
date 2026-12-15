package cli

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// The model-alias ratchet.
//
// The cli-model packages (go.putnami.dev/cli/model/...) declare the workspace,
// extension and job model; the internal packages they were lifted out of once
// re-declared every model name as an alias (model_alias.go), which gave each
// concept two import paths. The 0.7 prune deleted those aliases, and this test
// keeps them deleted: a package-level declaration in an origin package whose
// whole value is a model name, `type X = model.X` or `const x = model.X`, is
// refused. A consumer imports the model package itself.

// modelAliasOrigins are the module-relative directories of the packages the
// model was lifted out of.
var modelAliasOrigins = []string{
	"internal/extension",
	"internal/jobs/scheduler",
	"internal/workspace",
}

// modelImportPrefix is the import path prefix of the cli-model packages.
const modelImportPrefix = "go.putnami.dev/cli/model/"

// modelAliases returns one finding per package-level declaration, in a file of
// one of origins, that names a model symbol as its whole type or value.
func modelAliases(files map[string]*ast.File, origins []string) []string {
	inOrigin := map[string]bool{}
	for _, dir := range origins {
		inOrigin[dir] = true
	}
	var findings []string
	for rel, file := range files {
		if !inOrigin[path.Dir(rel)] {
			continue
		}
		models := map[string]bool{}
		for _, spec := range file.Imports {
			imported, err := strconv.Unquote(spec.Path.Value)
			if err != nil || !strings.HasPrefix(imported, modelImportPrefix) {
				continue
			}
			name := path.Base(imported)
			if spec.Name != nil {
				name = spec.Name.Name
			}
			models[name] = true
		}
		if len(models) == 0 {
			continue
		}
		modelName := func(expr ast.Expr) (string, bool) {
			selector, ok := expr.(*ast.SelectorExpr)
			if !ok {
				return "", false
			}
			pkg, ok := selector.X.(*ast.Ident)
			if !ok || !models[pkg.Name] {
				return "", false
			}
			return pkg.Name + "." + selector.Sel.Name, true
		}
		for _, decl := range file.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok {
				continue
			}
			for _, spec := range gen.Specs {
				switch spec := spec.(type) {
				case *ast.TypeSpec:
					if target, ok := modelName(spec.Type); ok && spec.Assign.IsValid() {
						findings = append(findings, rel+": type "+spec.Name.Name+" = "+target)
					}
				case *ast.ValueSpec:
					if len(spec.Names) == 1 && len(spec.Values) == 1 {
						if target, ok := modelName(spec.Values[0]); ok {
							findings = append(findings, rel+": "+gen.Tok.String()+" "+spec.Names[0].Name+" = "+target)
						}
					}
				}
			}
		}
	}
	sort.Strings(findings)
	return findings
}

func TestTheOriginPackagesDeclareNoAliasOfAModelName(t *testing.T) {
	t.Parallel()
	_, files := productionASTs(t, moduleRoot(t))
	seen := 0
	for rel := range files {
		for _, dir := range modelAliasOrigins {
			if path.Dir(rel) == dir {
				seen++
			}
		}
	}
	if seen == 0 {
		t.Fatal("no production file in the origin packages: refusing a vacuous check")
	}
	for _, finding := range modelAliases(files, modelAliasOrigins) {
		t.Errorf("%s re-declares a model name; import the model package (%s...) where the name is used instead", finding, modelImportPrefix)
	}
}

func TestAnAliasOfAModelNameIsRefused(t *testing.T) {
	t.Parallel()
	sources := map[string]string{
		"internal/workspace/alias.go": `package workspace

import model "go.putnami.dev/cli/model/workspace"

type Project = model.Project

const canonical = model.CanonicalRoot

type Own struct{ Root string }

type Defined model.Project
`,
		"internal/extension/plain.go": `package extension

import "go.putnami.dev/cli/model/extension"

var Resolve = extension.Resolve

const local = "text"
`,
		"internal/engine/elsewhere.go": `package engine

import model "go.putnami.dev/cli/model/jobs"

type ScheduledJob = model.ScheduledJob
`,
		"internal/jobs/scheduler/protocol.go": `package scheduler

import cache "go.putnami.dev/protocol/cache"

type Entry = cache.Entry
`,
	}
	fset := token.NewFileSet()
	files := map[string]*ast.File{}
	for rel, source := range sources {
		file, err := parser.ParseFile(fset, rel, source, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", rel, err)
		}
		files[rel] = file
	}
	got := modelAliases(files, modelAliasOrigins)
	want := []string{
		"internal/extension/plain.go: var Resolve = extension.Resolve",
		"internal/workspace/alias.go: const canonical = model.CanonicalRoot",
		"internal/workspace/alias.go: type Project = model.Project",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("findings:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}
