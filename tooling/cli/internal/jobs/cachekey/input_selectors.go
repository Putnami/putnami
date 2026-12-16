package cachekey

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	jobmodel "go.putnami.dev/cli/model/jobs"
	workspacemodel "go.putnami.dev/cli/model/workspace"
	extproto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/sdk/extension/dirlink"
	"go.putnami.dev/tooling/cli/internal/store"
)

// JobInputQueries lists the input selectors a job's task names in its project
// inputs, as queries for the extension that declares the task in the job's
// project directory: one per selector of each input, with the input's other
// patterns. A job whose task names none, or that runs no manifest task, has
// none.
func JobInputQueries(ws *workspacemodel.Workspace, job *jobmodel.ScheduledJob) []store.InputQuery {
	if ws == nil || job == nil || job.Project == nil || job.Extension == nil {
		return nil
	}
	task, ok := jobTask(job)
	if !ok {
		return nil
	}
	inputs := extproto.TaskSelectorInputs(task)
	if len(inputs) == 0 {
		return nil
	}
	dir := filepath.Join(ws.Root, job.Project.Path)
	queries := make([]store.InputQuery, 0, len(inputs))
	for _, input := range inputs {
		queries = append(queries, store.InputQuery{
			Extension: job.Extension.Name,
			Dir:       dir,
			Selector:  input.Selector,
			Patterns:  workspacemodel.StopAtNestedRoots(ws, job.Project, input.Patterns, job.ReadsNestedProjects()),
		})
	}
	return queries
}

// jobTask returns the manifest task a job runs: its pipeline step's task, or,
// for a job with no step, a task whose cache key is the job's.
func jobTask(job *jobmodel.ScheduledJob) (extproto.TaskDefinition, bool) {
	if job.Step != nil && job.Step.Task != "" {
		task, ok := job.Extension.Tasks[job.Step.Task]
		return task, ok
	}
	if job.JobDef == nil || job.JobDef.TaskCachePolicy == nil {
		return extproto.TaskDefinition{}, false
	}
	return extproto.TaskDefinition{Cache: job.JobDef.TaskCachePolicy}, true
}

// planInputQueries lists JobInputQueries for every planned job and the
// producer whose invocation-scoped resource it consumes: every input selector
// the plan's keys read.
func planInputQueries(ws *workspacemodel.Workspace, planned []*jobmodel.ScheduledJob) []store.InputQuery {
	var queries []store.InputQuery
	for _, job := range planned {
		for current := job; current != nil; current = current.InvocationProducer {
			queries = append(queries, JobInputQueries(ws, current)...)
		}
	}
	return queries
}

// PrimePlanInputs asks the extensions once, through the resolver cache
// carries, for every input selector the plan's keys read, before the first key
// asks for one of them.
func PrimePlanInputs(ws *workspacemodel.Workspace, planned []*jobmodel.ScheduledJob, cache *store.CacheManager) {
	if resolver := cache.InputResolver(); resolver != nil {
		if queries := planInputQueries(ws, planned); len(queries) > 0 {
			resolver.PrimeInputs(queries)
		}
	}
}

// JobInputExpander returns the expander a job's cache key expands the input
// selectors of its file patterns with. It answers a selector the job's task
// names in a project input through resolver, in the job's project directory,
// with the union of the answers of every input that names it. It refuses every
// selector of a job whose project filePatterns or --filePatterns flag names
// one: only a task input of the manifest that lists a selector names it.
func JobInputExpander(ws *workspacemodel.Workspace, job *jobmodel.ScheduledJob, params map[string]any, resolver store.InputResolver) store.InputExpander {
	expander := &jobInputExpander{resolver: resolver, queries: JobInputQueries(ws, job)}
	if ws != nil && job != nil && job.Project != nil {
		expander.dir = filepath.Join(ws.Root, job.Project.Path)
		// The check covers the roots the key stops at: a task that declares
		// nestedProjects stops at none, and a root a pattern of the task or
		// of the project names is a declared read. An exclusion of the
		// project's own that removes a nested root names none.
		if !job.ReadsNestedProjects() {
			files, _ := KeyFilePatterns(ws, job, params)
			for _, root := range workspacemodel.NestedProjectRoots(ws, job.Project) {
				if len(workspacemodel.NestedProjectStops([]string{root}, files)) > 0 {
					expander.nestedRoots = append(expander.nestedRoots, root)
				}
			}
		}
		for _, pattern := range append(ParamStrings(params, "filePatterns"), projectFilePatterns(ws, job)...) {
			if extproto.NamesInputSelector(pattern) {
				expander.refused = pattern
				break
			}
		}
	}
	return expander
}

// jobInputExpander is JobInputExpander's expander for one job.
type jobInputExpander struct {
	resolver store.InputResolver
	dir      string
	queries  []store.InputQuery
	// refused is a selector a filePatterns option or flag names.
	refused string
	// nestedRoots are the roots of the projects nested in the job's project,
	// relative to dir, when its task does not declare that it reads below
	// them: an answer that lists a file below one fails the expansion.
	nestedRoots []string
}

func (e *jobInputExpander) ExpandInput(dir, selector string) (store.InputExpansion, error) {
	if e.refused != "" {
		return store.InputExpansion{}, fmt.Errorf("%w: selector %q requires an extension task input, not filePatterns", store.ErrInputSelector, e.refused)
	}
	if !e.inProjectDir(dir) {
		return store.InputExpansion{}, fmt.Errorf("%w: selector %q expands in its project directory %s, not %s", store.ErrInputSelector, selector, e.dir, dir)
	}
	if e.resolver == nil {
		return store.InputExpansion{}, fmt.Errorf("%w: no resolver expands selector %q", store.ErrInputSelector, selector)
	}
	var expansion store.InputExpansion
	named := false
	for _, query := range e.queries {
		if query.Selector != selector {
			continue
		}
		named = true
		answer, err := e.resolver.ResolveInput(query)
		if err != nil {
			return store.InputExpansion{}, err
		}
		expansion.Files = append(expansion.Files, answer.Files...)
		expansion.Basis.Content = append(expansion.Basis.Content, answer.Basis.Content...)
		expansion.Basis.Listing = append(expansion.Basis.Listing, answer.Basis.Listing...)
	}
	if !named {
		return store.InputExpansion{}, fmt.Errorf("%w: selector %q is named by no project input of the task", store.ErrInputSelector, selector)
	}
	slices.Sort(expansion.Files)
	expansion.Files = slices.Compact(expansion.Files)
	for _, file := range expansion.Files {
		if root, below := workspacemodel.UnderNestedRoot(e.nestedRoots, filepath.ToSlash(file)); below {
			return store.InputExpansion{}, fmt.Errorf("%w: selector %q lists %s, below the root of the project nested at %s, "+
				"which the task does not declare: its extension declares nestedProjects on that input, or the project names the root in options.<command>.filePatterns",
				store.ErrInputSelector, selector, filepath.ToSlash(file), root)
		}
	}
	return expansion, nil
}

// inProjectDir reports whether dir is the job's project directory: by its
// path, or by the directory both paths resolve to. A key with a Git input
// hashes the physical directory, which differs from the workspace path when a
// symbolic link is above the workspace root, as /var is on macOS.
func (e *jobInputExpander) inProjectDir(dir string) bool {
	dir = filepath.Clean(dir)
	if dir == e.dir {
		return true
	}
	if e.dir == "" {
		return false
	}
	physical, err := dirlink.Resolve(dir)
	if err != nil {
		return false
	}
	own, err := dirlink.Resolve(e.dir)
	return err == nil && physical == own
}

// Identity names the job's extension, project directory, selector inputs and
// refusal: two jobs with one identity expand every selector alike.
func (e *jobInputExpander) Identity() string {
	var b strings.Builder
	b.WriteString(e.dir)
	b.WriteString("\x00")
	b.WriteString(e.refused)
	b.WriteString("\x00")
	b.WriteString(strings.Join(e.nestedRoots, "\x02"))
	for _, query := range e.queries {
		b.WriteString("\x00")
		b.WriteString(query.Extension)
		b.WriteString("\x01")
		b.WriteString(query.Selector)
		b.WriteString("\x01")
		b.WriteString(strings.Join(query.Patterns, "\x02"))
	}
	return b.String()
}

// RecordIdentity is Identity with what each selector's answer depends on
// beside its basis (inputresolve.Resolver.AnswerIdentity), and "" when one of
// them has none: the input record then keeps no digest of the job's
// selectors.
func (e *jobInputExpander) RecordIdentity() string {
	answers, ok := e.resolver.(interface{ AnswerIdentity(extension string) string })
	if !ok || e.refused != "" {
		return ""
	}
	var b strings.Builder
	b.WriteString(e.Identity())
	for _, query := range e.queries {
		identity := answers.AnswerIdentity(query.Extension)
		if identity == "" {
			return ""
		}
		b.WriteString("\x00")
		b.WriteString(identity)
	}
	return b.String()
}
