package compose

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"unicode/utf8"

	pdb "go.putnami.dev/protocol/database"
	"go.putnami.dev/sdk/extension/dbtestenv"
	"go.putnami.dev/tooling/dev/internal/proxy"
)

// databaseProvider is the part of dbtestenv.Provider a composition uses: one
// ready server and its non-secret digest. A provider that also implements
// dbtestenv.DatabaseIsolator gives every datasource its own database.
type databaseProvider interface {
	Provision() (pdb.Connection, string, error)
}

// Isolation values a composition reports.
const (
	// IsolationDatabase: every (member, datasource) has its own physical
	// database, created for this composition and dropped with it.
	IsolationDatabase = "database"
	// IsolationNone: members share the provided server's database, or the
	// composition declares no database at all.
	IsolationNone = "none"
)

// maxDatabaseNameBytes is PostgreSQL's identifier limit.
const maxDatabaseNameBytes = 63

// databasePrefix is the prefix every database of composition id carries.
func databasePrefix(id string) string {
	return "compose_" + id + "_"
}

// databaseNameHashBytes is the hex length of the suffix a truncated name
// carries.
const databaseNameHashBytes = 8

// databaseName is compose_<id>_<slug>_<datasource>, where slug is the project
// id lowercased with every byte outside [a-z0-9] replaced by `_`. A name past
// PostgreSQL's 63-byte identifier limit is cut on a UTF-8 boundary and ends
// with `_` and the first 8 hex digits of the SHA-256 of the full name, so two
// datasources that differ only after the cut still get distinct databases.
func databaseName(id, projectID, datasource string) string {
	name := databasePrefix(id) + projectSlug(projectID) + "_" + datasource
	if len(name) <= maxDatabaseNameBytes {
		return name
	}
	sum := sha256.Sum256([]byte(name))
	suffix := "_" + hex.EncodeToString(sum[:])[:databaseNameHashBytes]
	head := name[:maxDatabaseNameBytes-len(suffix)]
	for len(head) > 0 && !utf8.ValidString(head) {
		head = head[:len(head)-1]
	}
	return head + suffix
}

// keptDatabasesPrefix starts every database putnami serve keeps, whatever
// the worktree.
const keptDatabasesPrefix = "serve_"

// keptDatabasePrefix is the prefix of every database putnami serve keeps
// for the worktree whose record key is worktreeKey (proxy.WorktreeKey, the
// first eight hexadecimal digits of the SHA-256 of its canonical root).
func keptDatabasePrefix(worktreeKey string) string {
	return keptDatabasesPrefix + worktreeKey + "_"
}

// keptDatabaseName is the database putnami serve keeps for a member's
// datasource in a worktree:
// serve_<worktree>_<slug>_<datasource>_<hash>, where <worktree> is the
// worktree record's key and hash is the first eight
// hexadecimal digits of the SHA-256 of the project id, a NUL byte and the
// datasource, so two project ids that share a slug do not share a database.
// A name past 63 bytes is cut before _<hash>, on a UTF-8 boundary.
func keptDatabaseName(worktreeKey, projectID, datasource string) string {
	sum := sha256.Sum256([]byte(projectID + "\x00" + datasource))
	suffix := "_" + hex.EncodeToString(sum[:])[:databaseNameHashBytes]
	head := keptDatabasePrefix(worktreeKey) + projectSlug(projectID) + "_" + datasource
	if len(head)+len(suffix) > maxDatabaseNameBytes {
		head = head[:maxDatabaseNameBytes-len(suffix)]
		for len(head) > 0 && !utf8.ValidString(head) {
			head = head[:len(head)-1]
		}
	}
	return head + suffix
}

// keptDatabaseNames are the databases the worktree whose record key is key
// keeps for every datasource of the plan's members.
func keptDatabaseNames(key string, plan *Plan) []string {
	var names []string
	for _, member := range plan.Members {
		for _, binding := range member.Databases {
			names = append(names, keptDatabaseName(key, member.Project.ID, binding.Datasource))
		}
	}
	return names
}

func projectSlug(projectID string) string {
	lower := strings.ToLower(projectID)
	slug := make([]byte, len(lower))
	for i := 0; i < len(lower); i++ {
		c := lower[i]
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') {
			slug[i] = c
			continue
		}
		slug[i] = '_'
	}
	return string(slug)
}

// databaseSet is the composition's database state: the provider it used, the
// server digest, and the databases it created.
type databaseSet struct {
	id        string
	isolator  dbtestenv.DatabaseIsolator
	digest    string
	isolation string
	created   []string
}

// databaseMode is how a composition names and keeps its databases.
type databaseMode struct {
	// keepKey, when set, keeps the databases for the worktree whose record
	// key it is (keptDatabaseName): created when missing, never dropped, never
	// in the lease. Empty gives each datasource a database of this
	// composition alone, recorded in the lease and dropped at its end.
	keepKey string
	// reset drops and recreates the kept databases of the selected members
	// before they start.
	reset bool
}

// provisionDatabases gives every datasource of the plan a connection. It
// provisions the server once, through the provider dbtestenv selects for this
// host. On a provider that isolates, it gives each (member, datasource) its
// own database: a kept one when mode keeps them, otherwise one of this
// composition, recorded in the lease BEFORE it is created. On a provided
// server every member shares the server's database, and a reset is refused.
func provisionDatabases(ctx context.Context, id string, plan *Plan, lease *leaseHandle, provider databaseProvider, mode databaseMode) (*databaseSet, error) {
	set := &databaseSet{id: id, isolation: IsolationNone}
	var first *Member
	for _, member := range plan.Members {
		if len(member.Databases) > 0 {
			first = member
			break
		}
	}
	if first == nil {
		return set, nil
	}
	if provider == nil {
		return set, newError(CodeDatabaseFailed, first.Project.ID, PhaseDatabases, "no database provider is available")
	}
	isolator, isolates := provider.(dbtestenv.DatabaseIsolator)
	if mode.reset && !isolates {
		return set, newError(CodeResetRefused, first.Project.ID, PhaseDatabases,
			"--reset-databases needs a provider that gives each datasource its own database; the provided server's database is shared")
	}
	conn, digest, err := provider.Provision()
	if err != nil {
		return set, newError(CodeDatabaseFailed, first.Project.ID, PhaseDatabases,
			"provision the postgres server: "+err.Error())
	}
	set.digest = digest
	if err := lease.update(func(l *Lease) { l.ProvisionerDigest = digest }); err != nil {
		return set, newError(CodeLeaseFailed, "", PhaseDatabases, err.Error())
	}
	if isolates {
		set.isolator = isolator
		set.isolation = IsolationDatabase
	}
	existing := map[string]bool{}
	if isolates && mode.keepKey != "" {
		listed, err := isolator.ListDatabases(ctx, digest, keptDatabasePrefix(mode.keepKey))
		if err != nil {
			return set, newError(CodeDatabaseFailed, first.Project.ID, PhaseDatabases, "list the kept databases: "+err.Error())
		}
		for _, name := range listed {
			existing[name] = true
		}
	}

	for _, member := range plan.Members {
		for i := range member.Databases {
			binding := &member.Databases[i]
			connection := conn
			if !isolates {
				binding.Database = conn.Database
				binding.connection = &connection
				binding.access = accessOf(binding.Datasource, provider, digest, connection)
				continue
			}
			var name string
			if mode.keepKey != "" {
				name = keptDatabaseName(mode.keepKey, member.Project.ID, binding.Datasource)
				if err := keepDatabase(ctx, isolator, digest, name, existing[name], mode.reset && member.Selected); err != nil {
					return set, newError(CodeDatabaseFailed, member.Project.ID, PhaseDatabases,
						"keep the database of datasource "+binding.Datasource+": "+err.Error())
				}
			} else {
				name = databaseName(id, member.Project.ID, binding.Datasource)
				if err := lease.update(func(l *Lease) { l.Databases = append(l.Databases, name) }); err != nil {
					return set, newError(CodeLeaseFailed, member.Project.ID, PhaseDatabases, err.Error())
				}
				if err := isolator.CreateDatabase(ctx, digest, name); err != nil {
					return set, newError(CodeDatabaseFailed, member.Project.ID, PhaseDatabases,
						"create the database of datasource "+binding.Datasource+": "+err.Error())
				}
				set.created = append(set.created, name)
			}
			connection.Database = name
			binding.Database = name
			binding.connection = &connection
			binding.access = accessOf(binding.Datasource, provider, digest, connection)
		}
	}
	return set, nil
}

// databaseAccess is how a person reaches a datasource's database. It never
// holds the password.
type databaseAccess struct {
	datasource string
	// url is the connection URL, its password masked.
	url string
	// open is the shell command that opens the database.
	open string
}

// accessOf describes the database conn reaches, which provider serves. The
// server a pipeline provides (providedDatabaseEnv) opens by the variable that
// names it.
func accessOf(datasource string, provider databaseProvider, digest string, conn pdb.Connection) databaseAccess {
	access := databaseAccess{datasource: datasource, url: maskedURL(conn)}
	if opener, ok := provider.(dbtestenv.DatabaseOpener); ok {
		access.open = opener.OpenCommand(digest, conn)
	} else if os.Getenv(providedDatabaseEnv) != "" {
		access.open = `psql "$` + providedDatabaseEnv + `"`
	}
	return access
}

// maskedURL is the URL of conn with *** for its password. The query of a
// connection string is left out: a driver reads a password there too.
func maskedURL(conn pdb.Connection) string {
	user, host, database := conn.User, net.JoinHostPort(conn.Host, strconv.Itoa(conn.Port)), conn.Database
	if conn.DSN != "" {
		parsed, err := url.Parse(conn.DSN)
		// An unescaped password can end the login early, and part of it then
		// reads as the host or the path: such a URL is not shown.
		if err != nil || parsed.Host == "" || parsed.Fragment != "" || strings.Contains(parsed.Path+parsed.RawQuery, "@") {
			return "a connection string that is not a URL"
		}
		user, host = parsed.User.Username(), parsed.Host
		database = strings.TrimPrefix(parsed.Path, "/")
	}
	login := ""
	if user != "" {
		login = url.User(user).String() + ":***@"
	}
	return "postgres://" + login + host + "/" + database
}

// keepDatabase makes a kept database exist: it creates a missing one, and
// drops and recreates an existing one when reset asks for it.
func keepDatabase(ctx context.Context, isolator dbtestenv.DatabaseIsolator, digest, name string, exists, reset bool) error {
	if exists && !reset {
		return nil
	}
	if exists {
		if err := isolator.DropDatabase(ctx, digest, name); err != nil {
			return err
		}
	}
	return isolator.CreateDatabase(ctx, digest, name)
}

// dropKept drops the kept databases a collected worktree record names
// (proxy.DropDatabases), on the server this composition provisioned. A
// composition that provisioned none cannot reach the server without starting
// it, so it keeps the record for a later collection. Only a name kept for
// that worktree, serve_<key>_, is dropped: any other name the record holds is
// left alone.
func (d *databaseSet) dropKept(ctx context.Context, key string, record proxy.Record) error {
	if d == nil || d.isolator == nil || d.digest == "" {
		return errors.New("this run provisioned no database server to drop the kept databases on")
	}
	prefix := keptDatabasePrefix(key)
	for _, name := range record.Databases {
		if !strings.HasPrefix(name, prefix) {
			continue
		}
		if err := d.isolator.DropDatabase(ctx, d.digest, name); err != nil {
			return err
		}
	}
	return nil
}

// drop drops every database the composition created and confirms none of
// this composition's databases is left. leftovers names what it could not
// release; remaining lists the databases that may still exist, which the lease
// keeps for the next reap: a failed drop, a database the confirmation still
// lists, and every created database when the confirmation itself failed.
func (d *databaseSet) drop(ctx context.Context) (leftovers, remaining []string) {
	if d == nil || d.isolator == nil || d.digest == "" {
		return nil, nil
	}
	failed := make(map[string]bool)
	for _, name := range d.created {
		if err := d.isolator.DropDatabase(ctx, d.digest, name); err != nil {
			failed[name] = true
			remaining = append(remaining, name)
			leftovers = append(leftovers, "database "+name+" ("+err.Error()+")")
		}
	}
	listed, err := d.isolator.ListDatabases(ctx, d.digest, databasePrefix(d.id))
	if err != nil {
		if len(d.created) > 0 {
			leftovers = append(leftovers, "databases of composition "+d.id+" could not be listed ("+err.Error()+")")
			remaining = append([]string{}, d.created...)
		}
		return leftovers, remaining
	}
	for _, name := range listed {
		if !failed[name] {
			remaining = append(remaining, name)
			leftovers = append(leftovers, "database "+name)
		}
	}
	return leftovers, remaining
}
