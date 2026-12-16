// Package imageloadtest checks that a stack extension's manifest runs the
// load of package --docker-load as its own uncached step. Only tests import
// it.
package imageloadtest

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	proto "go.putnami.dev/protocol/extension"
)

// Task is the name of the task, and of the runtime job, that loads the
// packaged image into the local Docker daemon.
const Task = "package-docker-load"

type manifest struct {
	Tasks map[string]struct {
		Args  []string        `json:"args"`
		Cache json.RawMessage `json:"cache"`
	} `json:"tasks"`
	Commands map[string]struct {
		Flags map[string]json.RawMessage `json:"flags"`
		Run   []step                     `json:"run"`
	} `json:"commands"`
}

type step struct {
	ID        string   `json:"id"`
	Task      string   `json:"task"`
	DependsOn []string `json:"dependsOn"`
	If        string   `json:"if"`
}

// CheckManifest checks the manifest at path: when its package command
// declares --docker-load, the command runs Task, uncached, after every step
// that packages the image. The package-docker task stays cached, so a second
// identical run hits its cache, and only an uncached step can load the image
// on that run too. The load step is planned exactly when a step that packages
// the image is, whatever --docker-load says, and the job reads the flag: the
// planner drops a step that only feeds steps it excludes, so a load step that
// --docker-load excludes would take the image step out of the plan with it.
func CheckManifest(t testing.TB, path string) {
	t.Helper()
	data, err := os.ReadFile(path) //nolint:gosec // the extension's own committed manifest
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	var doc manifest
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("decode %s: %v", path, err)
	}
	pkg, ok := doc.Commands["package"]
	if !ok || pkg.Flags["docker-load"] == nil {
		t.Fatalf("%s: the package command declares no --docker-load", path)
	}
	task, ok := doc.Tasks[Task]
	if !ok {
		t.Fatalf("%s declares no %s task", path, Task)
	}
	if !slices.Equal(task.Args, []string{Task}) {
		t.Errorf("%s runs %v, want the %s job", Task, task.Args, Task)
	}
	if strings.TrimSpace(string(task.Cache)) != "false" {
		t.Errorf("%s caches as %s, want false: a cache hit cannot load an image into the daemon", Task, task.Cache)
	}
	var packagers []string
	for _, step := range pkg.Run {
		if step.Task == "package-docker" {
			packagers = append(packagers, step.ID)
		}
	}
	if len(packagers) == 0 {
		t.Fatalf("%s: the package command runs no package-docker step", path)
	}
	loads := 0
	for _, step := range pkg.Run {
		if step.Task != Task {
			continue
		}
		loads++
		checkPlannedWithTheImage(t, step.ID, step.If, packagerConditions(pkg.Run))
		for _, id := range packagers {
			if !slices.Contains(step.DependsOn, id) {
				t.Errorf("step %s does not wait for the %s step, which writes the image it loads", step.ID, id)
			}
		}
	}
	if loads != 1 {
		t.Errorf("the package command runs %s in %d steps, want 1", Task, loads)
	}
}

// packagerConditions returns the if condition of each step that packages the
// image.
func packagerConditions(run []step) []string {
	var conditions []string
	for _, s := range run {
		if s.Task == "package-docker" {
			conditions = append(conditions, s.If)
		}
	}
	return conditions
}

var (
	paramReference = regexp.MustCompile(`\b(?:params|commandParams)(?:\.[A-Za-z0-9_-]+)+`)
	stringLiteral  = regexp.MustCompile(`'([^']*)'`)
)

// checkPlannedWithTheImage evaluates the load condition and the packager
// conditions over every value of the parameters they read: a boolean for each
// params reference, and for each commandParams reference unset, each literal
// the conditions name, and one other value. The load must be planned exactly
// when one packager is.
func checkPlannedWithTheImage(t testing.TB, id, load string, packagers []string) {
	t.Helper()
	all := append([]string{load}, packagers...)
	refs := map[string]bool{}
	literals := []any{"", "another value"}
	for _, condition := range all {
		for _, ref := range paramReference.FindAllString(condition, -1) {
			refs[ref] = true
		}
		for _, literal := range stringLiteral.FindAllStringSubmatch(condition, -1) {
			literals = append(literals, literal[1])
		}
	}
	names := make([]string, 0, len(refs))
	for ref := range refs {
		names = append(names, ref)
	}
	slices.Sort(names)
	values := make([][]any, len(names))
	for i, name := range names {
		values[i] = []any{false, true}
		if strings.HasPrefix(name, "commandParams.") {
			values[i] = literals
		}
	}
	choice := make([]int, len(names))
	for {
		ctx := &proto.WhenContext{Params: proto.ParamMap{}, CommandParams: map[string]proto.ParamMap{}}
		var assignment []string
		for i, name := range names {
			value := values[i][choice[i]]
			assignment = append(assignment, fmt.Sprintf("%s=%v", name, value))
			setReference(ctx, name, value)
		}
		packaged := false
		for _, condition := range packagers {
			packaged = packaged || evaluate(t, condition, ctx)
		}
		if loaded := evaluate(t, load, ctx); loaded != packaged {
			t.Errorf("step %s is planned %t when %s, and an image step %t: plan it exactly with the image, whatever --docker-load says, and let the job read the flag",
				id, loaded, strings.Join(assignment, " "), packaged)
			return
		}
		i := 0
		for ; i < len(choice); i++ {
			if choice[i]++; choice[i] < len(values[i]) {
				break
			}
			choice[i] = 0
		}
		if i == len(choice) {
			return
		}
	}
}

func setReference(ctx *proto.WhenContext, name string, value any) {
	segments := strings.Split(name, ".")
	bag := ctx.Params
	if segments[0] == "commandParams" {
		if ctx.CommandParams[segments[1]] == nil {
			ctx.CommandParams[segments[1]] = proto.ParamMap{}
		}
		bag, segments = ctx.CommandParams[segments[1]], segments[1:]
	}
	for _, segment := range segments[1 : len(segments)-1] {
		next, ok := bag[segment].(proto.ParamMap)
		if !ok {
			next = proto.ParamMap{}
			bag[segment] = next
		}
		bag = next
	}
	bag[segments[len(segments)-1]] = value
}

func evaluate(t testing.TB, condition string, ctx *proto.WhenContext) bool {
	t.Helper()
	if condition == "" {
		return true
	}
	value, valid := proto.EvaluateExpressionChecked(condition, ctx)
	if !valid {
		t.Fatalf("cannot evaluate %q", condition)
	}
	return value
}
