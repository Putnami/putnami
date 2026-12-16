package cachekey

import (
	"path/filepath"
	"slices"
	"testing"

	extensionmodel "go.putnami.dev/cli/model/extension"
	jobmodel "go.putnami.dev/cli/model/jobs"
	extproto "go.putnami.dev/protocol/extension"
)

// Prime computes, on several goroutines, the selections a ChangeReach then
// weighs: Reached and ReadsWithin answer for every job what they answer
// without it, the jobs of one project sharing a scanner, a job primed twice
// keeping its first selections, and a job outside the primed set computed
// when it is weighed.
func TestChangeReachPrimeAnswersAsWithout(t *testing.T) {
	f := newNestedFixture(t)
	jobs := []*jobmodel.ScheduledJob{
		nestedJob(f.svc, map[string]extensionmodel.TaskInputPort{
			"sources": {From: extensionmodel.TaskInputFromProject, Files: []string{"**/*.go", "**/*.yaml"}},
		}),
		nestedJob(f.svc, map[string]extensionmodel.TaskInputPort{
			"config": {From: extensionmodel.TaskInputFromProject, Files: []string{"conf/*.yaml"}},
		}),
		nestedJob(f.client, map[string]extensionmodel.TaskInputPort{
			"sources": {From: extensionmodel.TaskInputFromProject, Files: []string{"**/*.go"}},
		}),
		nestedJob(f.app, map[string]extensionmodel.TaskInputPort{
			"config": {From: extproto.TaskInputFromClosure, Files: []string{"**/*.yaml"}},
		}),
		// An input selector: its expansion is read later, from the scanner
		// Prime gave its selection.
		nestedJob(f.svc, map[string]extensionmodel.TaskInputPort{
			"decisions": {From: extensionmodel.TaskInputFromProject, Files: []string{"sel:build", "**/*.yaml"}},
		}),
		nil,
		{Project: f.app},
	}
	// A consumer folds the reads of its invocation's producer.
	consumer := nestedJob(f.app, map[string]extensionmodel.TaskInputPort{
		"sources": {From: extensionmodel.TaskInputFromProject, Files: []string{"**/*.go"}},
	})
	consumer.InvocationProducer = jobs[0]
	jobs = append(jobs, consumer)
	root := f.ws.Root
	paths := []string{
		filepath.Join(root, "svc", "main.go"),
		filepath.Join(root, "svc", "client", "client.go"),
		filepath.Join(root, "svc", "conf", "app.yaml"),
		filepath.Join(root, "app"),
	}
	trees := []bool{false, false, false, true}
	unentered := []string{filepath.Join(root, "svc", "client", "conf")}
	inputs := KeyInputs{Workspace: f.ws, Resolver: listingResolver(map[string][]string{"svc": {"main.go", "conf/app.yaml"}})}

	plain := NewChangeReach(inputs, paths, trees, unentered)
	primed := NewChangeReach(inputs, paths, trees, unentered)
	primed.Prime(jobs[:3], 4)
	first := make(map[*jobmodel.ScheduledJob]*fileSelection, 3)
	for _, job := range jobs[:3] {
		first[job] = &primed.reads[job][0]
	}
	primed.Prime(jobs, 4)
	if got := len(primed.reads); got != 6 {
		t.Fatalf("Prime computed the reads of %d jobs, want the 6 it weighs", got)
	}
	for job, selection := range first {
		if &primed.reads[job][0] != selection {
			t.Fatalf("a second Prime replaced the selections of %s", job.Project.Path)
		}
	}
	if got, want := len(primed.reads[consumer]), len(plain.readsOf(consumer)); got != want || got <= len(primed.reads[jobs[0]]) {
		t.Fatalf("the consumer reads %d selections, want %d, more than its producer's %d", got, want, len(primed.reads[jobs[0]]))
	}
	reachedAny := false
	for i, job := range jobs {
		reachedAny = reachedAny || len(plain.Reached(job)) > 0
		if got, want := primed.Reached(job), plain.Reached(job); !slices.Equal(got, want) {
			t.Errorf("job %d: primed Reached = %v, want %v", i, got, want)
		}
		for _, within := range []string{root, filepath.Join(root, "svc")} {
			if got, want := primed.ReadsWithin(job, within), plain.ReadsWithin(job, within); got != want {
				t.Errorf("job %d: primed ReadsWithin(%s) = %v, want %v", i, within, got, want)
			}
		}
		for _, writer := range jobs {
			if got, want := primed.WrittenBy(writer, job), plain.WrittenBy(writer, job); got != want {
				t.Errorf("job %d: primed WrittenBy = %v, want %v", i, got, want)
			}
		}
	}
	if !reachedAny {
		t.Fatal("no job reached a path: the fixture weighs nothing")
	}
	// A job no Prime named is computed when weighed, as without Prime.
	late := nestedJob(f.app, map[string]extensionmodel.TaskInputPort{
		"sources": {From: extensionmodel.TaskInputFromProject, Files: []string{"**/*.go"}},
	})
	if got, want := primed.Reached(late), plain.Reached(late); !slices.Equal(got, want) {
		t.Errorf("unprimed job: Reached = %v, want %v", got, want)
	}
	// An empty or workspace-less reach primes nothing.
	(&ChangeReach{}).Prime(jobs, 4)
	NewChangeReach(inputs, nil, nil, nil).Prime(nil, 0)
}
