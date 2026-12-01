package main

import (
	"slices"
	"testing"

	proto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/protocol/features/spectest"
)

// The test-env step waits for generate, which reconciles the committed
// infra/requirements.json its task keys through the requirements closure
// input. test-run folds test-env's action and what reaches it, so the edge to
// generate binds generate's declared gen output as an artifact: the engine
// then relays its digest on that edge, not generate's key, which moves with
// every source of the closure (ADR 0016, decision 6).
func TestTestEnvStepFoldsWhatGenerateWroteNotItsKey(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "a-test-run-keys-on-the-javascript-its-dependencies-emit", "the-test-environment-relays-what-generate-wrote")
	m := loadExtensionManifest(t)
	steps := map[string]proto.PipelineStep{}
	for _, step := range m.Commands["test"].Run {
		steps[step.ID] = step
	}
	env, test := steps["test-env"], steps["test"]
	if env.Task != "test-env-up" || !slices.Contains(env.DependsOn, "generate") {
		t.Fatalf("test-env step = %+v, want test-env-up after generate", env)
	}

	generateBindings := func(step proto.PipelineStep) []proto.ArtifactBinding {
		var bindings []proto.ArtifactBinding
		for _, binding := range proto.StepArtifactBindings(step, m.Tasks[step.Task]) {
			if binding.Step == "generate" {
				bindings = append(bindings, binding)
			}
		}
		return bindings
	}
	envBindings, testBindings := generateBindings(env), generateBindings(test)
	if len(envBindings) == 0 {
		t.Fatal("test-env binds no output of generate, so the edge folds generate's key")
	}
	// The output the test step binds already: the relay adds no byte the test
	// step's key does not read.
	if len(envBindings) != len(testBindings) {
		t.Fatalf("test-env binds %+v of generate, want the outputs the test step binds %+v", envBindings, testBindings)
	}
	producer := m.Tasks[steps["generate"].Task]
	for i, binding := range envBindings {
		if binding.Output != testBindings[i].Output || binding.Upstream {
			t.Errorf("binding %+v, want this project's generate output %q, as the test step binds it", binding, testBindings[i].Output)
		}
		if _, _, err := proto.ArtifactOutputFor(producer, binding.Output); err != nil {
			t.Errorf("binding %s names output %q of generate, which is no artifact: %v", binding.Port, binding.Output, err)
		}
	}

	// No edge of test-env folds a key: each one binds an artifact.
	bound := map[string]bool{}
	for _, binding := range proto.StepArtifactBindings(env, m.Tasks[env.Task]) {
		bound[binding.Step] = true
	}
	for _, edge := range env.DependsOn {
		if !bound[edge] {
			t.Errorf("test-env edge %q binds no artifact, so it folds the key of %s", edge, edge)
		}
	}

	// What the task reads stays an input of its own: the closure's committed
	// requirements.
	if port := m.Tasks["test-env-up"].Inputs["requirements"]; port.From != proto.TaskInputFromClosure ||
		!slices.Equal(port.Files, []string{"infra/requirements.json"}) {
		t.Errorf("test-env-up requirements = %+v, want the closure's infra/requirements.json", port)
	}
}
