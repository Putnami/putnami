package main

import (
	"strings"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/typescript/extension/internal/build"
	"go.putnami.dev/typescript/extension/internal/parse"
)

func TestUnlistedFilesHint(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "test-runners", "the-type-check-leaves-out-what-the-tsconfig-excludes")
	scope := build.TsConfigScope{Include: []string{"src/**", "test/**"}, Exclude: []string{"e2e.config.ts"}, Found: true}
	diag := func(file string) parse.TscDiagnostic { return parse.TscDiagnostic{File: file, Code: "TS2307"} }
	for _, tc := range []struct {
		name   string
		scope  build.TsConfigScope
		diags  []parse.TscDiagnostic
		want   []string
		absent []string
	}{
		{"no tsconfig.json", build.TsConfigScope{}, []parse.TscDiagnostic{diag("playwright.config.ts")}, nil, nil},
		{"no include", build.TsConfigScope{Found: true}, []parse.TscDiagnostic{diag("playwright.config.ts")}, nil, nil},
		{"every file listed", scope, []parse.TscDiagnostic{diag("src/a.ts"), diag("test/a.test.ts")}, nil, nil},
		{"a project file", scope, []parse.TscDiagnostic{diag("playwright.config.ts"), diag("playwright.config.ts")},
			[]string{"checks every TypeScript file of the project", "playwright.config.ts is not listed there", "exclude of the project's tsconfig.json"},
			[]string{"playwright.config.ts, playwright.config.ts", "imports it"}},
		{"a file outside the project", scope, []parse.TscDiagnostic{diag("../../specs/e2e/base.ts")},
			[]string{"../../specs/e2e/base.ts is checked because a checked file imports it", "by adding it to the exclude of the project's tsconfig.json"}, []string{"is not listed there"}},
		{"an excluded test file", build.TsConfigScope{Include: []string{"src/**"}, Exclude: []string{"**/*.test.ts"}, Found: true},
			[]parse.TscDiagnostic{diag("src/a.test.ts")}, nil, nil},
		{"an unlisted test file", build.TsConfigScope{Include: []string{"src"}, Exclude: []string{"test"}, Found: true},
			[]parse.TscDiagnostic{diag("test/a.test.ts")}, []string{"test/a.test.ts is a test file"}, []string{"is not listed there"}},
		{"an unlisted test file and no exclude", build.TsConfigScope{Include: []string{"src"}, Found: true},
			[]parse.TscDiagnostic{diag("test/a.test.ts")}, []string{"test/a.test.ts is a test file"}, []string{"is not listed there"}},
		{"a root __tests__ file", build.TsConfigScope{Include: []string{"src"}, Exclude: []string{"**/__tests__"}, Found: true},
			[]parse.TscDiagnostic{diag("__tests__/a.ts")}, []string{"__tests__/a.ts is a test file"}, []string{"is not listed there"}},
		{"an excluded file", scope, []parse.TscDiagnostic{diag("e2e.config.ts")},
			[]string{"e2e.config.ts is checked because a checked file imports it"}, []string{"is not listed there"}},
	} {
		got := unlistedFilesHint(tc.scope, tc.diags)
		if tc.want == nil && got != "" {
			t.Errorf("%s: hint %q, want none", tc.name, got)
		}
		for _, want := range tc.want {
			if !strings.Contains(got, want) {
				t.Errorf("%s: hint %q lacks %q", tc.name, got, want)
			}
		}
		for _, absent := range tc.absent {
			if strings.Contains(got, absent) {
				t.Errorf("%s: hint %q holds %q", tc.name, got, absent)
			}
		}
	}
}
