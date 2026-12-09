package runtime

import (
	"encoding/json"
	"os"
	"reflect"
	"sort"
	"strings"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
)

// schemaEventTypes extracts the enum values from the EventType $defs entry in the schema.
func schemaEventTypes(t *testing.T) []string {
	t.Helper()
	data, err := os.ReadFile("schemas/event.json")
	if err != nil {
		t.Fatalf("read schema: %v", err)
	}
	var schema struct {
		Defs map[string]struct {
			Enum []string `json:"enum"`
		} `json:"$defs"`
	}
	if err := json.Unmarshal(data, &schema); err != nil {
		t.Fatalf("parse schema: %v", err)
	}
	def, ok := schema.Defs["EventType"]
	if !ok {
		t.Fatal("no $defs/EventType in schema")
	}
	result := make([]string, len(def.Enum))
	copy(result, def.Enum)
	sort.Strings(result)
	return result
}

// goEventTypes returns the event type constants defined in Go.
func goEventTypes() []string {
	types := []string{
		string(EventLog),
		string(EventProgress),
		string(EventArtifact),
		string(EventDiagnostic),
		string(EventMetric),
		string(EventPhase),
		string(EventSummary),
		string(EventResult),
		string(EventMeta),
	}
	sort.Strings(types)
	return types
}

func TestDrift_EventTypes(t *testing.T) {
	spectest.Proves(t, "runtime/event-stream", "the-schemas-and-the-go-types-agree", "every-vocabulary-matches-its-schema")
	schemaTypes := schemaEventTypes(t)
	goTypes := goEventTypes()

	schemaSet := make(map[string]bool)
	for _, s := range schemaTypes {
		schemaSet[s] = true
	}
	goSet := make(map[string]bool)
	for _, g := range goTypes {
		goSet[g] = true
	}

	for _, s := range schemaTypes {
		if !goSet[s] {
			t.Errorf("event type %q exists in schema but not in Go constants", s)
		}
	}
	for _, g := range goTypes {
		if !schemaSet[g] {
			t.Errorf("event type %q exists in Go constants but not in schema", g)
		}
	}
}

func schemaLogLevels(t *testing.T) []string {
	t.Helper()
	data, err := os.ReadFile("schemas/event.json")
	if err != nil {
		t.Fatalf("read schema: %v", err)
	}
	var schema struct {
		Defs map[string]struct {
			Enum []string `json:"enum"`
		} `json:"$defs"`
	}
	if err := json.Unmarshal(data, &schema); err != nil {
		t.Fatalf("parse schema: %v", err)
	}
	def, ok := schema.Defs["LogLevel"]
	if !ok {
		t.Fatal("no $defs/LogLevel in schema")
	}
	result := make([]string, len(def.Enum))
	copy(result, def.Enum)
	sort.Strings(result)
	return result
}

func goLogLevels() []string {
	levels := []string{
		string(LevelDebug),
		string(LevelInfo),
		string(LevelWarn),
		string(LevelError),
	}
	sort.Strings(levels)
	return levels
}

func TestDrift_LogLevels(t *testing.T) {
	spectest.Proves(t, "runtime/event-stream", "the-schemas-and-the-go-types-agree", "every-vocabulary-matches-its-schema")
	schemaLevels := schemaLogLevels(t)
	goLevels := goLogLevels()

	schemaSet := make(map[string]bool)
	for _, s := range schemaLevels {
		schemaSet[s] = true
	}
	goSet := make(map[string]bool)
	for _, g := range goLevels {
		goSet[g] = true
	}

	for _, s := range schemaLevels {
		if !goSet[s] {
			t.Errorf("log level %q exists in schema but not in Go constants", s)
		}
	}
	for _, g := range goLevels {
		if !schemaSet[g] {
			t.Errorf("log level %q exists in Go constants but not in schema", g)
		}
	}
}

func TestDrift_ResultStatuses(t *testing.T) {
	spectest.Proves(t, "runtime/event-stream", "the-schemas-and-the-go-types-agree", "every-vocabulary-matches-its-schema")
	// Extract result statuses from the ResultEvent data.status enum in schema.
	data, err := os.ReadFile("schemas/event.json")
	if err != nil {
		t.Fatalf("read schema: %v", err)
	}
	var schema struct {
		Defs map[string]struct {
			Properties map[string]struct {
				Properties map[string]struct {
					Enum []string `json:"enum"`
				} `json:"properties"`
			} `json:"properties"`
		} `json:"$defs"`
	}
	if err := json.Unmarshal(data, &schema); err != nil {
		t.Fatalf("parse schema: %v", err)
	}

	resultDef, ok := schema.Defs["ResultEvent"]
	if !ok {
		t.Fatal("no $defs/ResultEvent in schema")
	}
	dataProp, ok := resultDef.Properties["data"]
	if !ok {
		t.Fatal("no data property in ResultEvent")
	}
	statusProp, ok := dataProp.Properties["status"]
	if !ok {
		t.Fatal("no status property in ResultEvent.data")
	}

	schemaStatuses := make([]string, len(statusProp.Enum))
	copy(schemaStatuses, statusProp.Enum)
	sort.Strings(schemaStatuses)

	goStatuses := []string{
		string(ResultOK),
		string(ResultFailed),
		string(ResultSkip),
	}
	sort.Strings(goStatuses)

	schemaSet := make(map[string]bool)
	for _, s := range schemaStatuses {
		schemaSet[s] = true
	}
	goSet := make(map[string]bool)
	for _, g := range goStatuses {
		goSet[g] = true
	}

	for _, s := range schemaStatuses {
		if !goSet[s] {
			t.Errorf("result status %q exists in schema but not in Go constants", s)
		}
	}
	for _, g := range goStatuses {
		if !schemaSet[g] {
			t.Errorf("result status %q exists in Go constants but not in schema", g)
		}
	}
}

func TestDrift_DiagnosticSeverities(t *testing.T) {
	spectest.Proves(t, "runtime/event-stream", "the-schemas-and-the-go-types-agree", "every-vocabulary-matches-its-schema")
	data, err := os.ReadFile("schemas/event.json")
	if err != nil {
		t.Fatalf("read schema: %v", err)
	}
	var schema struct {
		Defs map[string]struct {
			Properties map[string]struct {
				Enum []string `json:"enum"`
			} `json:"properties"`
		} `json:"$defs"`
	}
	if err := json.Unmarshal(data, &schema); err != nil {
		t.Fatalf("parse schema: %v", err)
	}

	diagDef, ok := schema.Defs["DiagnosticEvent"]
	if !ok {
		t.Fatal("no $defs/DiagnosticEvent in schema")
	}
	sevProp, ok := diagDef.Properties["severity"]
	if !ok {
		t.Fatal("no severity property in DiagnosticEvent")
	}

	schemaSeverities := make([]string, len(sevProp.Enum))
	copy(schemaSeverities, sevProp.Enum)
	sort.Strings(schemaSeverities)

	goSeverities := []string{
		string(SeverityError),
		string(SeverityWarning),
		string(SeverityInfo),
		string(SeverityHint),
	}
	sort.Strings(goSeverities)

	assertEnumSync(t, "diagnostic severity", schemaSeverities, goSeverities)
}

func TestDrift_PhaseActions(t *testing.T) {
	spectest.Proves(t, "runtime/event-stream", "the-schemas-and-the-go-types-agree", "every-vocabulary-matches-its-schema")
	data, err := os.ReadFile("schemas/event.json")
	if err != nil {
		t.Fatalf("read schema: %v", err)
	}
	var schema struct {
		Defs map[string]struct {
			Properties map[string]struct {
				Enum []string `json:"enum"`
			} `json:"properties"`
		} `json:"$defs"`
	}
	if err := json.Unmarshal(data, &schema); err != nil {
		t.Fatalf("parse schema: %v", err)
	}

	phaseDef, ok := schema.Defs["PhaseEvent"]
	if !ok {
		t.Fatal("no $defs/PhaseEvent in schema")
	}

	// Check action enum
	actionProp, ok := phaseDef.Properties["action"]
	if !ok {
		t.Fatal("no action property in PhaseEvent")
	}
	schemaActions := make([]string, len(actionProp.Enum))
	copy(schemaActions, actionProp.Enum)
	sort.Strings(schemaActions)

	goActions := []string{string(PhaseStart), string(PhaseEnd)}
	sort.Strings(goActions)

	assertEnumSync(t, "phase action", schemaActions, goActions)

	// Check status enum
	statusProp, ok := phaseDef.Properties["status"]
	if !ok {
		t.Fatal("no status property in PhaseEvent")
	}
	schemaStatuses := make([]string, len(statusProp.Enum))
	copy(schemaStatuses, statusProp.Enum)
	sort.Strings(schemaStatuses)

	goStatuses := []string{string(PhaseSuccess), string(PhaseFailed), string(PhaseSkipped)}
	sort.Strings(goStatuses)

	assertEnumSync(t, "phase status", schemaStatuses, goStatuses)
}

// assertEnumSync checks that two sorted string slices match, reporting drift.
func assertEnumSync(t *testing.T, label string, schemaVals, goVals []string) {
	t.Helper()
	schemaSet := make(map[string]bool, len(schemaVals))
	for _, s := range schemaVals {
		schemaSet[s] = true
	}
	goSet := make(map[string]bool, len(goVals))
	for _, g := range goVals {
		goSet[g] = true
	}
	for _, s := range schemaVals {
		if !goSet[s] {
			t.Errorf("%s %q exists in schema but not in Go constants", label, s)
		}
	}
	for _, g := range goVals {
		if !schemaSet[g] {
			t.Errorf("%s %q exists in Go constants but not in schema", label, g)
		}
	}
}

// TestDrift_CoverageGranularities holds the coverage summary's granularity
// enum in the payload schema against the Go constants.
func TestDrift_CoverageGranularities(t *testing.T) {
	spectest.Proves(t, "runtime/event-stream", "the-schemas-and-the-go-types-agree", "every-vocabulary-matches-its-schema")
	data, err := os.ReadFile("schemas/payloads.json")
	if err != nil {
		t.Fatalf("read schema: %v", err)
	}
	var schema struct {
		Defs map[string]struct {
			Properties map[string]struct {
				Enum []string `json:"enum"`
			} `json:"properties"`
		} `json:"$defs"`
	}
	if err := json.Unmarshal(data, &schema); err != nil {
		t.Fatalf("parse schema: %v", err)
	}
	granularity, ok := schema.Defs["CoverageSummary"].Properties["granularity"]
	if !ok || len(granularity.Enum) == 0 {
		t.Fatal("no granularity enum in $defs/CoverageSummary")
	}
	goGranularities := []string{CoverageStatements, CoverageLines, CoverageFunctions, CoverageBranches}
	assertEnumSync(t, "coverage granularity", granularity.Enum, goGranularities)
	for _, g := range goGranularities {
		if !validCoverageGranularities[g] {
			t.Errorf("coverage granularity %q is a constant the validator refuses", g)
		}
	}
	if len(validCoverageGranularities) != len(goGranularities) {
		t.Errorf("the validator admits %d granularities, the constants declare %d", len(validCoverageGranularities), len(goGranularities))
	}
}

// TestDrift_ResultDataMembers keeps the result payload's members the same in
// Go and in both event schemas, so a member the CLI reads, such as
// hostDependence, is one a producer can find in the schema.
func TestDrift_ResultDataMembers(t *testing.T) {
	spectest.Proves(t, "runtime/event-stream", "the-schemas-and-the-go-types-agree", "every-vocabulary-matches-its-schema")
	var goMembers []string
	resultData := reflect.TypeOf(ResultData{})
	for i := 0; i < resultData.NumField(); i++ {
		name, _, _ := strings.Cut(resultData.Field(i).Tag.Get("json"), ",")
		goMembers = append(goMembers, name)
	}
	sort.Strings(goMembers)

	for _, file := range []string{"schemas/event.json", "schemas/event-v2.json"} {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatalf("read schema: %v", err)
		}
		var schema struct {
			Defs map[string]struct {
				Properties map[string]struct {
					Properties map[string]struct {
						Type string `json:"type"`
					} `json:"properties"`
				} `json:"properties"`
			} `json:"$defs"`
		}
		if err := json.Unmarshal(data, &schema); err != nil {
			t.Fatalf("parse %s: %v", file, err)
		}
		members := schema.Defs["ResultEvent"].Properties["data"].Properties
		var schemaMembers []string
		for name := range members {
			schemaMembers = append(schemaMembers, name)
		}
		sort.Strings(schemaMembers)
		if !reflect.DeepEqual(schemaMembers, goMembers) {
			t.Errorf("%s result data members = %v, want the Go struct's %v", file, schemaMembers, goMembers)
		}
		if got := members["hostDependence"].Type; got != "string" {
			t.Errorf("%s hostDependence type = %q, want string", file, got)
		}
	}
}

// TestDrift_JobErrorMembers keeps the result error's members the same in Go
// and in both event schemas, with the type each schema declares.
func TestDrift_JobErrorMembers(t *testing.T) {
	spectest.Proves(t, "runtime/event-stream", "the-schemas-and-the-go-types-agree", "every-vocabulary-matches-its-schema")
	goMembers := map[string]string{}
	jobError := reflect.TypeOf(JobError{})
	for i := 0; i < jobError.NumField(); i++ {
		field := jobError.Field(i)
		name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		switch field.Type.Kind() {
		case reflect.String:
			goMembers[name] = "string"
		case reflect.Bool:
			goMembers[name] = "boolean"
		default:
			t.Fatalf("JobError.%s has kind %s, which this test does not map to a schema type", field.Name, field.Type.Kind())
		}
	}

	for _, file := range []string{"schemas/event.json", "schemas/event-v2.json"} {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatalf("read schema: %v", err)
		}
		var schema struct {
			Defs map[string]struct {
				Properties map[string]struct {
					Type string `json:"type"`
				} `json:"properties"`
			} `json:"$defs"`
		}
		if err := json.Unmarshal(data, &schema); err != nil {
			t.Fatalf("parse %s: %v", file, err)
		}
		def, ok := schema.Defs["JobError"]
		if !ok {
			t.Fatalf("no $defs/JobError in %s", file)
		}
		schemaMembers := map[string]string{}
		for name, property := range def.Properties {
			schemaMembers[name] = property.Type
		}
		if !reflect.DeepEqual(schemaMembers, goMembers) {
			t.Errorf("%s JobError members = %v, want the Go struct's %v", file, schemaMembers, goMembers)
		}
	}
}
