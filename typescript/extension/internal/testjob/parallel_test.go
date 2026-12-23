package testjob

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/sdk/extension/cpubudget"
)

const (
	declaredDatabase = `{"protocolVersion":2,"databases":[{"name":"default","engine":"postgres","schemas":["public"]}]}`
	provisionedTest  = "import { beforeAll, it } from 'bun:test';\nimport { createTestApp } from '@putnami/application/testing';\nimport { provision } from '@putnami/database';\n"
	sharedAppTest    = "// provision() isolates a suite; this one reads conf/.env.test.yaml.\nimport { createTestApp, type TestApp } from '@putnami/application/testing';\nimport { it } from 'bun:test';\n"
)

func suite(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, content := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// The test files of a Bun suite run in parallel by default, each with its own
// globals even on a budget of one, and up to eight at once.
func TestTestFilesRunInParallelByDefault(t *testing.T) {
	spectest.Proves(t, toolchainFeature, "test-runners", "test-files-run-in-parallel-by-default")
	root := suite(t, map[string]string{"test/a.test.ts": provisionedTest, "infra/requirements.json": declaredDatabase})
	parallel, sharedBy := ParallelFor(Command{Runner: RunnerBun}, root, "")
	if sharedBy != "" {
		t.Fatalf("a suite whose files provision their database stays sequential for %s", sharedBy)
	}
	for budget, want := range map[string]string{"1": "--parallel=1", "4": "--parallel=4", "64": "--parallel=8"} {
		t.Setenv(cpubudget.Env, budget)
		if args := buildTestArgs("/out", TestParams{Parallel: parallel}); !slices.Contains(args, want) {
			t.Errorf("a budget of %s: args = %v, want %s", budget, args, want)
		}
	}
	for _, param := range []string{"false", "3", "true"} {
		if got, _ := ParallelFor(Command{Runner: RunnerBun}, root, param); got != param {
			t.Errorf("--parallel %s became %q", param, got)
		}
	}
}

// Two files on one database share its tables, so a suite with a file that can
// reach it without provision() stays sequential, unless the parameter says
// otherwise.
func TestASuiteThatSharesItsDatabaseStaysSequential(t *testing.T) {
	spectest.Proves(t, toolchainFeature, "test-runners", "a-suite-that-shares-its-database-stays-sequential")
	const (
		client     = "import { database } from '@putnami/database';\n"
		repository = "import { Repository } from '@putnami/database';\nexport class Users {}\n"
		useUsers   = "import { Users } from '../src/users';\n"
	)
	for name, test := range map[string]struct {
		files map[string]string
		want  string
	}{
		"an application test without provision": {map[string]string{"test/a.test.ts": sharedAppTest}, "test/a.test.ts"},
		"a client opened by the test":           {map[string]string{"test/a.test.ts": client}, "test/a.test.ts"},
		"a namespace import":                    {map[string]string{"test/a.test.ts": "import * as db from '@putnami/database';\n"}, "test/a.test.ts"},
		"imports over several lines":            {map[string]string{"test/a.test.ts": "import {\n  closeAllDatabases,\n  database,\n} from '@putnami/database';\n"}, "test/a.test.ts"},
		"a dynamic import":                      {map[string]string{"test/a.test.ts": "const { database } = await import('@putnami/database');\n"}, "test/a.test.ts"},
		"Bun's own client":                      {map[string]string{"test/a.test.ts": "import { SQL } from 'bun';\n"}, "test/a.test.ts"},
		"Bun's global client":                   {map[string]string{"test/a.test.ts": "await Bun.sql`SELECT 1`;\n"}, "test/a.test.ts"},
		"a tsconfig path":                       {map[string]string{"test/a.test.ts": "import { users } from 'src/users';\n"}, "test/a.test.ts"},
		"another driver":                        {map[string]string{"test/a.test.ts": "import { Pool } from 'pg';\n"}, "test/a.test.ts"},
		"a helper that starts the application":  {map[string]string{"test/a.test.ts": "import { start } from './app';\n", "test/app.ts": sharedAppTest}, "test/a.test.ts"},
		"a helper two imports away":             {map[string]string{"test/a.test.ts": "import './b';\n", "test/b/index.ts": "export * from '../c.js';\n", "test/c.ts": client}, "test/a.test.ts"},
		"a repository of the sources":           {map[string]string{"test/a.test.ts": useUsers, "src/users.ts": repository}, "test/a.test.ts"},
		"another package of the workspace":      {map[string]string{"test/a.test.ts": "import { identity } from '@acme/identity';\n"}, "test/a.test.ts"},
		"an alias":                              {map[string]string{"test/a.test.ts": "import { users } from '#users';\n"}, "test/a.test.ts"},
		"a module that does not resolve":        {map[string]string{"test/a.test.ts": "import { users } from './generated';\n"}, "test/a.test.ts"},
		"a preload":                             {map[string]string{"test/a.test.ts": "", "bunfig.toml": "[test]\npreload = [\"./setup.ts\"]\n", "setup.ts": client}, "test/a.test.ts"},
		"a file named _test":                    {map[string]string{"test/a_test.ts": client}, "test/a_test.ts"},
		"one file of two":                       {map[string]string{"test/a.test.ts": provisionedTest, "test/b.test.ts": client}, "test/b.test.ts"},

		"a provisioned suite":       {map[string]string{"test/a.test.ts": provisionedTest}, ""},
		"a provisioned repository":  {map[string]string{"test/a.test.ts": provisionedTest + useUsers, "src/users.ts": repository}, ""},
		"a helper that provisions":  {map[string]string{"test/a.test.ts": "import { start } from './app';\n" + client, "test/app.ts": provisionedTest}, ""},
		"a preload that provisions": {map[string]string{"test/a.test.ts": client, "bunfig.toml": "[test]\npreload = \"./setup.ts\"\n", "setup.ts": provisionedTest}, ""},
		"no database in reach":      {map[string]string{"test/a.test.ts": "import { slug } from '../src/slug';\nimport data from './data.json';\nimport { join } from 'path';\n", "test/data.json": "{}", "src/slug.ts": "export const slug = 1;\n", "src/users.ts": repository}, ""},
		"a type alone":              {map[string]string{"test/a.test.ts": "import type { Repository } from '@putnami/database';\n"}, ""},
		"a nested project":          {map[string]string{"test/a.test.ts": provisionedTest, "client/putnami.json": "{}", "client/a.test.ts": client}, ""},
	} {
		root := suite(t, test.files)
		if got := SharedDatabaseFile(root); got != "" {
			t.Errorf("%s, in a project without a database: shared by %q, want none", name, got)
		}
		for manifest, content := range map[string]string{
			"package.json":            `{"dependencies":{"@putnami/database":"catalog:","@acme/identity":"workspace:*","react":"^19.0.0"}}`,
			"infra/requirements.json": declaredDatabase,
		} {
			if manifest != "package.json" && name == "another package of the workspace" {
				continue
			}
			root := suite(t, test.files)
			if err := os.MkdirAll(filepath.Join(root, "infra"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(manifest)), []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
			parallel, sharedBy := ParallelFor(Command{Runner: RunnerBun}, root, "")
			wantParallel := "true"
			if test.want != "" {
				wantParallel = "false"
			}
			if sharedBy != test.want || parallel != wantParallel {
				t.Errorf("%s, declared by %s: parallel %q, shared by %q; want %q, %q", name, manifest, parallel, sharedBy, wantParallel, test.want)
			}
			if got, _ := ParallelFor(Command{Runner: RunnerBun}, root, "true"); got != "true" {
				t.Errorf("%s: an explicit --parallel true became %q", name, got)
			}
		}
	}
}
