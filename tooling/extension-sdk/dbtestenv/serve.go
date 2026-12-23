package dbtestenv

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	pdb "go.putnami.dev/protocol/database"
	diag "go.putnami.dev/protocol/diagnostic"
	"go.putnami.dev/protocol/infra"
	pctx "go.putnami.dev/sdk/extension/context"
)

// envServeBindings is the variable the runtime reads its database binding from
// (DATABASE_BINDINGS, the transport a deploy target injects). A serve hands the
// served process the binding of its own development server through it, unless
// the environment already sets it.
const envServeBindings = "DATABASE_BINDINGS"

// serveLabelKey, serveNamePrefix and serveDatabase keep the development server
// of `putnami serve` apart from the test server: another label, so the test
// environment's reaping and `--infra-down` never touch it, another container,
// so the data a developer created survives a test run and a serve restart.
const (
	serveLabelKey   = "putnami.serve.workspace"
	serveNamePrefix = "putnami-serve-pg-"
	serveDatabase   = "putnami_serve"
)

// NewServeProvisioner returns the provisioner of the development server
// `putnami serve` starts: the test server's image, credentials and lifecycle,
// under the serve label and name.
func NewServeProvisioner() *Provisioner {
	p := NewProvisioner()
	p.label = serveLabelKey
	p.prefix = serveNamePrefix
	p.cfg.Database = serveDatabase
	p.persistent = true
	return p
}

// envDatabaseURL, envConfigData, envNodeEnv and envEnv are the variables that
// say the served process already has a database, or is not a development run:
// a URL the developer set, the configuration a composed run hands each member
// (putnami serve, putnami qualify), and a production mode.
const (
	envDatabaseURL = "DATABASE_URL"
	envConfigData  = "CONFIG_DATA"
	envNodeEnv     = "NODE_ENV"
	envEnv         = "ENV"
)

// serveSkip says why the serve makes no binding in this environment, or "".
func serveSkip() string {
	switch {
	case strings.TrimSpace(os.Getenv(envServeBindings)) != "":
		return envServeBindings + " is set"
	case strings.TrimSpace(os.Getenv(envDatabaseURL)) != "":
		return envDatabaseURL + " is set"
	case strings.TrimSpace(os.Getenv(envConfigData)) != "":
		return "the run that composes the service provides its databases, and putnami serve names them once they are ready"
	case os.Getenv(envNodeEnv) == "production" || os.Getenv(envEnv) == "production":
		return "a production serve starts no development database"
	case os.Getenv(EnvCI) != "":
		return "CI starts no development database"
	}
	return ""
}

// ServeResult is what ServeBinding did, without the credential: the binding
// itself travels apart.
type ServeResult struct {
	// Binding is the runtime binding document (credentials included), or "".
	Binding string
	// Databases names each datasource and the physical database it binds, for
	// a log line: "default -> app__default".
	Databases []string
	// Skipped says why no binding was made, for a log line; "" when one was.
	Skipped string
	// Diagnostics are the requirement manifests that did not load.
	Diagnostics []diag.Diagnostic
}

// ServeBinding starts, or reuses, the development server of `putnami serve`
// for a project whose dependency closure declares databases, makes one
// physical database per declared datasource on it, and returns the runtime
// binding the served process reads from DATABASE_BINDINGS: every datasource
// through the binding transport, not only the primary.
//
// It makes none in an environment serveSkip names (a binding or a
// DATABASE_URL already set, a composed run, production, CI), when the closure
// declares no database, or when the provisioner cannot run (no Docker); the
// served process then connects as it would without it.
func ServeBinding(ctx *pctx.Context, prov *Provisioner) ServeResult {
	if skip := serveSkip(); skip != "" {
		return ServeResult{Skipped: skip}
	}
	databases, diags := ClosureDatabases(ctx)
	if len(databases) == 0 {
		return ServeResult{Skipped: "the project declares no database", Diagnostics: diags}
	}
	if !prov.available() {
		return ServeResult{
			Skipped:     "no docker on PATH: start a Postgres server and set DATABASE_URL or " + envServeBindings,
			Diagnostics: diags,
		}
	}
	conn, digest, err := prov.Provision()
	if err != nil {
		return ServeResult{Skipped: "the development database did not start: " + err.Error(), Diagnostics: diags}
	}
	binding, names, err := prov.serveBinding(digest, ctx.WorkspaceRoot, ctx.Project.Name, databases, conn)
	if err != nil {
		return ServeResult{Skipped: err.Error(), Diagnostics: diags}
	}
	return ServeResult{Binding: binding, Databases: names, Diagnostics: diags}
}

// serveBinding makes the physical database of each datasource, when missing,
// and returns the binding that names them.
func (p *Provisioner) serveBinding(digest, workspace, project string, databases []infra.Database, conn pdb.Connection) (string, []string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), p.provisionTimeout)
	defer cancel()
	binding := pdb.Binding{ProtocolVersion: pdb.ProtocolVersion, Databases: make(map[string]pdb.Database, len(databases))}
	var names []string
	for _, db := range databases {
		if db.Engine != infra.EnginePostgres {
			return "", nil, fmt.Errorf("datasource %q engine %q is not supported (postgres only)", db.Name, db.Engine)
		}
		physical := serveDatabaseName(workspace, project, db.Name)
		if err := p.ensureDatabase(ctx, digest, physical); err != nil {
			return "", nil, err
		}
		c := conn
		c.Database = physical
		binding.Databases[db.Name] = pdb.Database{Engine: pdb.EnginePostgres, Schema: firstSchema(db.Schemas), Connection: &c}
		names = append(names, db.Name+" -> "+physical)
	}
	raw, err := json.Marshal(binding)
	if err != nil {
		return "", nil, fmt.Errorf("marshal serve binding: %w", err)
	}
	if _, diags := pdb.ParseAndValidateBinding(raw); diag.HasErrors(diags) {
		return "", nil, errors.New("serve binding is invalid: " + diagMessages(diags))
	}
	return string(raw), names, nil
}

// ensureDatabase creates name unless it exists. A concurrent serve of the
// same project may create it between the read and the create: a create that
// fails while the database now exists is that race, not an error.
func (p *Provisioner) ensureDatabase(ctx context.Context, digest, name string) error {
	existing, err := p.ListDatabases(ctx, digest, name)
	if err != nil {
		return err
	}
	if slices.Contains(existing, name) {
		return nil
	}
	createErr := p.CreateDatabase(ctx, digest, name)
	if createErr == nil {
		return nil
	}
	if again, err := p.ListDatabases(ctx, digest, name); err == nil && slices.Contains(again, name) {
		return nil
	}
	return createErr
}

var nonIdentifier = regexp.MustCompile(`[^a-z0-9_]+`)

// serveDatabaseName is the physical database of a project's datasource on the
// development server: "<project>__<datasource>_<digest>", lowercased to
// [a-z0-9_] for a reader, and suffixed with a digest of the workspace root,
// the project and the datasource as given. Two checkouts, two workspaces, and
// two names that clean to the same text never share a database. The readable
// part is cut so the whole stays within Postgres's 63 bytes.
func serveDatabaseName(workspace, project, datasource string) string {
	if resolved, err := filepath.EvalSymlinks(workspace); err == nil {
		workspace = resolved
	}
	clean := func(s string) string {
		return strings.Trim(nonIdentifier.ReplaceAllString(strings.ToLower(s), "_"), "_")
	}
	sum := sha256.Sum256([]byte(workspace + "\x00" + project + "\x00" + datasource))
	suffix := "_" + hex.EncodeToString(sum[:])[:10]
	readable := clean(project) + "__" + clean(datasource)
	if len(readable) > maxIdentifierBytes-len(suffix) {
		readable = readable[:maxIdentifierBytes-len(suffix)]
	}
	return readable + suffix
}
