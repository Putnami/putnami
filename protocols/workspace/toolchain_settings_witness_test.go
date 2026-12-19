package workspace

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
)

func validToolchainSettingsWitnessRequest() ToolchainSettingsWitnessRequest {
	return ToolchainSettingsWitnessRequest{Toolchain: "go", Executable: "/usr/local/go/bin/go", Args: []string{"env", "CGO_ENABLED"}}
}

func validToolchainSettingsWitnessResult() ToolchainSettingsWitnessResult {
	return ToolchainSettingsWitnessResult{
		Answer: "1", Holdable: true,
		Files:   []string{"/home/u/.config/go/env", "/usr/local/go/go.env"},
		Lookups: []string{"clang", "/usr/bin/cc"},
	}
}

// encodedToolchainSettingsWitnessRequest is the core's side of the exchange
// for the valid request, as the extension reads it on stdin.
func encodedToolchainSettingsWitnessRequest(t *testing.T) *bytes.Buffer {
	t.Helper()
	var request bytes.Buffer
	if err := EncodeToolchainSettingsWitnessRequest(&request, validToolchainSettingsWitnessRequest()); err != nil {
		t.Fatalf("EncodeToolchainSettingsWitnessRequest: %v", err)
	}
	return &request
}

func TestIsToolchainSettingsWitnessInvocationMatchesOnlyTheReservedCall(t *testing.T) {
	spectest.Proves(t, "workspace/workspace-contract", "a-reserved-call-exchanges-one-bounded-document", "only-the-reserved-call-is-claimed")
	for _, tc := range []struct {
		args []string
		want bool
	}{
		{[]string{ProbeControlVerb, ToolchainSettingsWitnessControlCommand}, true},
		{[]string{ToolchainSettingsWitnessControlCommand}, false},
		{[]string{ProbeControlVerb}, false},
		{ToolchainResolveControlArgs(), false},
		{[]string{ProbeControlVerb, ToolchainSettingsWitnessControlCommand, "--json"}, false},
		{nil, false},
	} {
		if got := IsToolchainSettingsWitnessInvocation(tc.args); got != tc.want {
			t.Errorf("IsToolchainSettingsWitnessInvocation(%q) = %v, want %v", tc.args, got, tc.want)
		}
	}
	args := ToolchainSettingsWitnessControlArgs()
	if !IsToolchainSettingsWitnessInvocation(args) || IsProbeInvocation(args) || IsToolchainResolveInvocation(args) {
		t.Fatalf("ToolchainSettingsWitnessControlArgs() = %q is not claimed by its call alone", args)
	}
	args[0] = "mutated"
	if !IsToolchainSettingsWitnessInvocation(ToolchainSettingsWitnessControlArgs()) {
		t.Fatal("ToolchainSettingsWitnessControlArgs() returned a shared slice a caller could poison")
	}
	var stdout bytes.Buffer
	handled, err := ServeToolchainSettingsWitness([]string{"build"}, strings.NewReader(""), &stdout,
		func(ToolchainSettingsWitnessRequest) (ToolchainSettingsWitnessResult, error) {
			t.Fatal("the answer ran for another call")
			return ToolchainSettingsWitnessResult{}, nil
		})
	if handled || err != nil || stdout.Len() != 0 {
		t.Fatalf("ServeToolchainSettingsWitness(build) = (%v, %v, %q), want (false, nil, nothing)", handled, err, stdout.String())
	}
}

func TestServeToolchainSettingsWitnessRoundTrip(t *testing.T) {
	spectest.Proves(t, "workspace/workspace-contract", "a-reserved-call-exchanges-one-bounded-document", "one-bounded-document-each-way")
	spectest.Proves(t, "workspace/workspace-contract", "a-reserved-call-exchanges-one-bounded-document", "the-request-is-stamped-and-the-answer-byte-stable")
	request := encodedToolchainSettingsWitnessRequest(t)
	if !strings.HasPrefix(request.String(), `{"version":1,`) || strings.Count(request.String(), "\n") != 1 {
		t.Fatalf("request %q is not one stamped document line", request.String())
	}
	var seen ToolchainSettingsWitnessRequest
	var stdout bytes.Buffer
	handled, err := ServeToolchainSettingsWitness(ToolchainSettingsWitnessControlArgs(), request, &stdout,
		func(r ToolchainSettingsWitnessRequest) (ToolchainSettingsWitnessResult, error) {
			seen = r
			return validToolchainSettingsWitnessResult(), nil
		})
	if !handled || err != nil {
		t.Fatalf("ServeToolchainSettingsWitness = (%v, %v), want (true, nil)", handled, err)
	}
	want := validToolchainSettingsWitnessRequest()
	if seen.Version != ToolchainSettingsWitnessProtocolVersion || seen.Toolchain != want.Toolchain || seen.Executable != want.Executable || strings.Join(seen.Args, " ") != strings.Join(want.Args, " ") {
		t.Fatalf("the answer read %+v, want %+v", seen, want)
	}
	const wire = `{"version":1,"answer":"1","holdable":true,"files":["/home/u/.config/go/env","/usr/local/go/go.env"],"lookups":["clang","/usr/bin/cc"]}` + "\n"
	if stdout.String() != wire {
		t.Fatalf("stdout = %q, want %q", stdout.String(), wire)
	}
	result, err := DecodeToolchainSettingsWitnessResult(&stdout)
	if err != nil {
		t.Fatalf("DecodeToolchainSettingsWitnessResult: %v", err)
	}
	if !result.Holdable || result.Answer != "1" || len(result.Files) != 2 || len(result.Lookups) != 2 {
		t.Fatalf("the answer did not survive the exchange: %+v", result)
	}
}

func TestServeToolchainSettingsWitnessWritesNothingOnFailure(t *testing.T) {
	spectest.Proves(t, "workspace/workspace-contract", "a-reserved-call-exchanges-one-bounded-document", "nothing-is-written-on-failure")
	refused := map[string]ToolchainSettingsWitnessResult{
		"unholdable without a reason": {Answer: "1", Reason: " "},
		"relative file":               {Answer: "1", Holdable: true, Files: []string{"go.env"}},
		"file with a NUL":             {Answer: "1", Holdable: true, Files: []string{"/a\x00b"}},
		"relative lookup path":        {Answer: "1", Holdable: true, Lookups: []string{"bin/cc"}},
		"empty lookup":                {Answer: "1", Holdable: true, Lookups: []string{""}},
		"too many parts":              {Answer: "1", Holdable: true, Files: []string{"/a"}, Lookups: make([]string, maxToolchainSettingsWitnessParts)},
	}
	for name, result := range refused {
		t.Run(name, func(t *testing.T) {
			var stdout bytes.Buffer
			handled, err := ServeToolchainSettingsWitness(ToolchainSettingsWitnessControlArgs(), encodedToolchainSettingsWitnessRequest(t), &stdout,
				func(ToolchainSettingsWitnessRequest) (ToolchainSettingsWitnessResult, error) { return result, nil })
			if !handled || err == nil || stdout.Len() != 0 {
				t.Fatalf("ServeToolchainSettingsWitness = (%v, %v, %q), want a handled error and nothing written", handled, err, stdout.String())
			}
		})
	}
	for name, answer := range map[string]ToolchainSettingsWitnessFunc{
		"no answer function": nil,
		"answer error": func(ToolchainSettingsWitnessRequest) (ToolchainSettingsWitnessResult, error) {
			return ToolchainSettingsWitnessResult{}, errors.New("go env failed")
		},
	} {
		var stdout bytes.Buffer
		handled, err := ServeToolchainSettingsWitness(ToolchainSettingsWitnessControlArgs(), encodedToolchainSettingsWitnessRequest(t), &stdout, answer)
		if !handled || err == nil || stdout.Len() != 0 {
			t.Errorf("%s: ServeToolchainSettingsWitness = (%v, %v, %q), want a handled error and nothing written", name, handled, err, stdout.String())
		}
	}
}

func TestToolchainSettingsWitnessDocumentsAreStrict(t *testing.T) {
	spectest.Proves(t, "workspace/workspace-contract", "a-reserved-call-exchanges-one-bounded-document", "one-bounded-document-each-way")
	for name, request := range map[string]string{
		"unknown member":      `{"version":1,"toolchain":"go","executable":"/usr/bin/go","args":["env"],"dir":"/w"}`,
		"other version":       `{"version":2,"toolchain":"go","executable":"/usr/bin/go","args":["env"]}`,
		"relative executable": `{"version":1,"toolchain":"go","executable":"go","args":["env"]}`,
		"no toolchain":        `{"version":1,"toolchain":"","executable":"/usr/bin/go","args":["env"]}`,
		"no arguments":        `{"version":1,"toolchain":"go","executable":"/usr/bin/go","args":[]}`,
		"trailing data":       `{"version":1,"toolchain":"go","executable":"/usr/bin/go","args":["env"]}` + "\ninfo: done\n",
		"empty document":      " \n",
	} {
		var stdout bytes.Buffer
		handled, err := ServeToolchainSettingsWitness(ToolchainSettingsWitnessControlArgs(), strings.NewReader(request), &stdout,
			func(ToolchainSettingsWitnessRequest) (ToolchainSettingsWitnessResult, error) {
				t.Fatalf("%s: the answer ran for a request the extension cannot read", name)
				return ToolchainSettingsWitnessResult{}, nil
			})
		if !handled || err == nil || stdout.Len() != 0 {
			t.Errorf("%s: ServeToolchainSettingsWitness = (%v, %v, %q), want a handled error", name, handled, err, stdout.String())
		}
	}
	for name, result := range map[string]string{
		"unknown member":        `{"version":1,"answer":"1","holdable":true,"env":{}}`,
		"other version":         `{"version":2,"answer":"1","holdable":true}`,
		"unholdable, no reason": `{"version":1,"answer":"1","holdable":false}`,
		"relative file":         `{"version":1,"answer":"1","holdable":true,"files":["go.env"]}`,
		"two documents":         `{"version":1,"answer":"1","holdable":true}{"version":1,"answer":"1","holdable":true}`,
		"oversized":             `{"version":1,"answer":"` + strings.Repeat("a", MaxProbeDocumentBytes) + `","holdable":true}`,
	} {
		if _, err := DecodeToolchainSettingsWitnessResult(strings.NewReader(result)); err == nil {
			t.Errorf("%s: DecodeToolchainSettingsWitnessResult accepted the document", name)
		}
	}
	var oversized bytes.Buffer
	request := validToolchainSettingsWitnessRequest()
	request.Args = []string{strings.Repeat("a", MaxProbeDocumentBytes)}
	if err := EncodeToolchainSettingsWitnessRequest(&oversized, request); err == nil || oversized.Len() != 0 {
		t.Fatalf("an oversized request was written: %v", err)
	}
	if err := EncodeToolchainSettingsWitnessRequest(failingWriter{}, validToolchainSettingsWitnessRequest()); err == nil {
		t.Fatal("a failed write reported no error")
	}
}

// failingWriter refuses every write.
type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("closed") }
