package configcli

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	clicore "go.putnami.dev/cloud/extension/internal/clicore"
)

// TestASensitiveFieldThatReadsAnEnvironmentVariableIsNotPublished pins that a
// committed `${VAR}` reference in a sensitive field, such as
// `cookieSecret: ${AUTH_SECRET}`, is neither published nor refused: the member
// carries the field's secret reference, as for any other committed value.
func TestASensitiveFieldThatReadsAnEnvironmentVariableIsNotPublished(t *testing.T) {
	root := authoredConfigWorkspace(t)
	stubAuthoredGit(t)
	conf := "server:\n  port: 8080\n  token: ${AUTH_SECRET}\n  options:\n    enabled: true\n"
	if err := os.WriteFile(filepath.Join(root, "conf", "env.prod.yaml"), []byte(conf), 0o600); err != nil {
		t.Fatal(err)
	}
	prepared, err := PrepareAuthoredConfig(map[string]any{
		"app": "my-app", "namespace": "workspace-native", "env": "prod",
	}, nil, root, clicore.IO{})
	if err != nil {
		t.Fatalf("a ${VAR} reference in a sensitive field was refused: %v", err)
	}
	if bytes.Contains(prepared.Member.Bytes, []byte("AUTH_SECRET")) {
		t.Fatalf("the member carries the reference: %s", prepared.Member.Bytes)
	}
	if !bytes.Contains(prepared.Member.Bytes, []byte("config-secret://server/token")) {
		t.Fatalf("the member lost the field's secret reference: %s", prepared.Member.Bytes)
	}

	fields := []schemaField{{Name: "port", Type: "int"}, {Name: "token", Type: "string", Sensitive: true}}
	published := publishValuesForSchema(fields, map[string]any{"port": 8080, "token": "${AUTH_SECRET}"})
	if _, ok := published["token"]; ok || published["port"] != 8080 {
		t.Fatalf("published values = %v, want the port alone", published)
	}
}
