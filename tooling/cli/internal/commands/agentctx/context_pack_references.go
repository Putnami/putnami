package agentctx

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	workspacemodel "go.putnami.dev/cli/model/workspace"
	agentcontext "go.putnami.dev/protocol/agentcontext"
)

// The framework references of a context pack: the AI.md that each @putnami
// package a project depends on ships. They travel beside the agent-context
// documents in the pack result, so the document wire contract is unchanged.

const (
	frameworkPackageScope = "@putnami/"
	frameworkReferenceDoc = "AI.md"
)

// frameworkReference is the AI.md of one @putnami package a project depends on.
type frameworkReference struct {
	// Package is the npm package name, such as @putnami/application.
	Package string `json:"package"`
	// Path is the workspace-relative path of the package's AI.md.
	Path string `json:"path"`
	// Tokens is the bytes/4 estimate over the whole file.
	Tokens agentcontext.TokenEstimate `json:"tokens"`
}

// projectReferences lists the framework references of one packed project.
type projectReferences struct {
	// Project is the workspace project id.
	Project string `json:"project"`
	// AIDocs are the AI.md files, sorted by package.
	AIDocs []frameworkReference `json:"aiDocs"`
}

// frameworkReferenceResolver resolves a package's AI.md: the workspace project
// that publishes the package wins, then the installed copy under the nearest
// node_modules between the project and the workspace root.
type frameworkReferenceResolver struct {
	root string
	// published maps a package name to the workspace-relative directory of the
	// project whose package.json declares it.
	published map[string]string
}

func newFrameworkReferenceResolver(ws *workspacemodel.Workspace) *frameworkReferenceResolver {
	resolver := &frameworkReferenceResolver{root: ws.Root, published: map[string]string{}}
	for _, p := range ws.Projects {
		name := readPackageManifest(filepath.Join(ws.Root, p.Path)).Name
		if strings.HasPrefix(name, frameworkPackageScope) {
			if _, taken := resolver.published[name]; !taken {
				resolver.published[name] = filepath.ToSlash(p.Path)
			}
		}
	}
	return resolver
}

// packageManifest is the part of a package.json the references read.
type packageManifest struct {
	Name            string            `json:"name"`
	Dependencies    map[string]string `json:"dependencies"`
	DevDependencies map[string]string `json:"devDependencies"`
}

// readPackageManifest decodes dir/package.json; a missing or unreadable file
// reads as empty, since a project without one depends on no npm package.
func readPackageManifest(dir string) packageManifest {
	var manifest packageManifest
	data, err := os.ReadFile(filepath.Join(dir, "package.json"))
	if err != nil {
		return manifest
	}
	if json.Unmarshal(data, &manifest) != nil {
		return packageManifest{}
	}
	return manifest
}

// frameworkDependencies returns the @putnami packages a manifest depends on,
// runtime and development alike, sorted and listed once.
func frameworkDependencies(manifest packageManifest) []string {
	seen := map[string]bool{}
	var names []string
	for _, deps := range []map[string]string{manifest.Dependencies, manifest.DevDependencies} {
		for name := range deps {
			if strings.HasPrefix(name, frameworkPackageScope) && !seen[name] {
				seen[name] = true
				names = append(names, name)
			}
		}
	}
	sort.Strings(names)
	return names
}

// references returns the framework references of project p, sorted by package.
func (r *frameworkReferenceResolver) references(p *workspacemodel.Project) ([]frameworkReference, error) {
	projDir := filepath.Join(r.root, p.Path)
	var refs []frameworkReference
	for _, name := range frameworkDependencies(readPackageManifest(projDir)) {
		rel, data, err := r.resolve(projDir, name)
		if err != nil {
			return nil, err
		}
		if rel == "" {
			continue
		}
		refs = append(refs, frameworkReference{Package: name, Path: rel, Tokens: tokenEstimate(data)})
	}
	return refs, nil
}

// candidates returns the directories that may hold package name for the
// project at projDir, in the order they win: the workspace project that
// publishes it, then node_modules/<name> from projDir up to the workspace
// root.
func (r *frameworkReferenceResolver) candidates(projDir, name string) []string {
	var candidates []string
	if dir, ok := r.published[name]; ok {
		candidates = append(candidates, filepath.Join(r.root, filepath.FromSlash(dir)))
	}
	for dir := projDir; ; dir = filepath.Dir(dir) {
		candidates = append(candidates, filepath.Join(dir, "node_modules", filepath.FromSlash(name)))
		if rel, err := filepath.Rel(r.root, dir); err != nil || rel == "." || strings.HasPrefix(rel, "..") {
			break
		}
	}
	return candidates
}

// resolve returns the workspace-relative path and bytes of a package's AI.md,
// or "" when neither the workspace nor an installed copy holds one.
func (r *frameworkReferenceResolver) resolve(projDir, name string) (string, []byte, error) {
	for _, dir := range r.candidates(projDir, name) {
		abs := filepath.Join(dir, frameworkReferenceDoc)
		data, err := os.ReadFile(abs)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return "", nil, fmt.Errorf("read %s: %w", abs, err)
		}
		rel, err := filepath.Rel(r.root, abs)
		if err != nil {
			return "", nil, err
		}
		return filepath.ToSlash(rel), data, nil
	}
	return "", nil, nil
}

// writeFrameworkReferences prints one project's references after its document
// in the text output.
func writeFrameworkReferences(w io.Writer, refs projectReferences) error {
	var out strings.Builder
	out.WriteString("\nAI.md of the @putnami dependencies of " + refs.Project + " (bytes/4 token estimate):\n")
	for _, ref := range refs.AIDocs {
		fmt.Fprintf(&out, "- %s: %s (%d tokens)\n", ref.Package, ref.Path, ref.Tokens.Estimated)
	}
	_, err := io.WriteString(w, out.String())
	return err
}
