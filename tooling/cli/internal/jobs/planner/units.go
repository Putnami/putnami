package planner

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"

	extensionmodel "go.putnami.dev/cli/model/extension"
	workspacemodel "go.putnami.dev/cli/model/workspace"
	"go.putnami.dev/tooling/cli/internal/jobs/cachekey"
)

// A plan is two layers: the per-project units, and the assembly over them.
//
// A unit is what the planner computes for one project, one command and one
// job definition: the job definitions a project matches for a command
// (matchJobs: its type, its disabled jobs, its publish channels, its
// extensions and the activation probes of its root), and the expansion of one
// definition's pipeline for it (mergeCommandParams, the step conditions and
// activation gates, its closure roots for a closureFiles gate). A unit reads
// its project, the command parameters, the workspace configuration and root,
// the extensions, the project roots, the changed files the project owns, the
// effective commands of its selection, the roots of its dependency closure,
// and the tree through its activation answers; nothing of any other project's
// configuration.
//
// Assembly is everything that orders, joins or numbers units across the plan
// (Plan after the units): it reads no file. It always runs whole, so a plan
// whose units come from a held plan is the plan a cold run computes from the
// same units by construction (doc/adr/a-warm-change-reuses-the-held-plan-when-no-changed-path-reaches-it.md).

// Units is what the units of one plan computed, keyed by what each read. A
// later plan given them (PlanWithUnits) takes a unit whose key it computes
// again instead of computing the unit; any other unit is computed.
//
// A unit's activation answers are not in its key: a caller that hands held
// units to a plan of a changed tree first checks that no changed path reaches
// what those answers read (workspace.ActivationReads.Reached), as it does
// before it reuses a whole plan. The workspace's project roots, which every
// recursive answer reads, are in the plan's key, so adding or removing a
// project computes every unit.
//
// Units are immutable once the plan that computed them returns: a later plan
// reads them and builds its own, so two plans may read the same Units at once.
type Units struct {
	// global names what every unit of the plan read: the workspace root, its
	// configuration and project roots, the extensions and the disabled jobs
	// and extensions. Units of a plan with another global are never taken.
	global string
	match  map[string]*matchUnit
	expand map[string]*expandUnit
	// computed counts, by project ID, the units the plan that returned u
	// computed, and reused the ones it took from held units.
	computed map[string]int
	reused   int
}

// Computed is the IDs of the projects whose units the plan that returned u
// computed, sorted: with held units, the projects the change reached.
func (u *Units) Computed() []string {
	if u == nil {
		return nil
	}
	return slices.Sorted(maps.Keys(u.computed))
}

// Counts is the number of units the plan that returned u computed, and the
// number it took from held units.
func (u *Units) Counts() (computed, reused int) {
	if u == nil {
		return 0, 0
	}
	for _, n := range u.computed {
		computed += n
	}
	return computed, u.reused
}

// Len is the number of units u holds.
func (u *Units) Len() int {
	if u == nil {
		return 0
	}
	return len(u.match) + len(u.expand)
}

// matchUnit is matchJobs' answer for one command and one project.
type matchUnit struct {
	defs []*extensionmodel.JobDefinition
}

// expandUnit is the expansion of one job definition's pipeline steps for one
// project. jobDef and ext are kept so the pointers its key names stay
// allocated while the unit is held.
type expandUnit struct {
	jobDef *extensionmodel.JobDefinition
	ext    *extensionmodel.ExtensionDescription
	steps  []extensionmodel.ExpandedStep
	// closure is the roots of the project's dependency closure the expansion
	// read for a closureFiles gate; readsClosure says it read them.
	closure      []string
	readsClosure bool
}

// unitsComputed and unitsReused count the units plans computed and took from
// held units since the process started.
var unitsComputed, unitsReused atomic.Int64

// UnitsComputed is the number of units plans computed since the process
// started, and UnitsReused the number they took from held units. A test reads
// them around a run.
func UnitsComputed() int64 { return unitsComputed.Load() }

// UnitsReused is the number of units plans took from held units since the
// process started.
func UnitsReused() int64 { return unitsReused.Load() }

// unitMemo is one plan's view of the units: the held ones it may take, and
// the ones it used, which it returns as its own Units.
type unitMemo struct {
	held *Units
	next *Units
	// params is the plan's command parameters, whose digest is computed once.
	params       extensionmodel.ParamMap
	paramsDigest string
	// projects keeps each project's digest for the plan; keying by the
	// pointer keeps it allocated, so no other project takes its address.
	projects map[*workspacemodel.Project]string
	// facts keeps the digest of each (project, provider) effective command
	// facts, which are final once primeEffectiveCommands returns.
	facts map[string]string
}

// newUnitMemo returns the memo of a plan of ws over extensions, which takes
// units of held when its global key is the plan's.
func newUnitMemo(
	held *Units,
	ws *workspacemodel.Workspace,
	extensions []*extensionmodel.ExtensionDescription,
	commandParams extensionmodel.ParamMap,
	disabledJobs, disabledExtensions []string,
	rootsDigest string,
) *unitMemo {
	memo := &unitMemo{
		next:     &Units{match: map[string]*matchUnit{}, expand: map[string]*expandUnit{}, computed: map[string]int{}},
		params:   commandParams,
		projects: map[*workspacemodel.Project]string{},
		facts:    map[string]string{},
	}
	memo.paramsDigest, _ = digestJSON(commandParams)
	memo.next.global = unitsGlobal(ws, extensions, disabledJobs, disabledExtensions, rootsDigest)
	if held != nil && held.global != "" && held.global == memo.next.global {
		memo.held = held
	}
	return memo
}

// unitsGlobal is the key of what every unit of a plan reads alike, or "" when
// it cannot be named: such a plan takes and keeps no unit.
func unitsGlobal(
	ws *workspacemodel.Workspace,
	extensions []*extensionmodel.ExtensionDescription,
	disabledJobs, disabledExtensions []string,
	rootsDigest string,
) string {
	if ws == nil || rootsDigest == "" {
		return ""
	}
	config, ok := digestJSON(ws.Config)
	if !ok {
		return ""
	}
	parts := []string{"root=" + ws.Root, "roots=" + rootsDigest, "config=" + config}
	// An extension is named by its identity: a unit holds job definitions
	// of its manifest, which a plan takes only from the same description.
	for _, ext := range extensions {
		parts = append(parts, fmt.Sprintf("ext=%s@%s %p", ext.Name, ext.Version, ext))
	}
	parts = append(parts, "jobs="+strings.Join(slices.Sorted(slices.Values(disabledJobs)), "\x01"))
	parts = append(parts, "exts="+strings.Join(slices.Sorted(slices.Values(disabledExtensions)), "\x01"))
	return digestParts(parts...)
}

// counted counts a unit of proj the plan took from held units (reused) or
// computed.
func (m *unitMemo) counted(proj *workspacemodel.Project, reused bool) {
	if reused {
		unitsReused.Add(1)
		m.next.reused++
		return
	}
	unitsComputed.Add(1)
	m.next.computed[proj.ID]++
}

// project is proj's digest: every field of it, its configuration included,
// which is all a unit reads of it. "" when it cannot be encoded.
func (m *unitMemo) project(proj *workspacemodel.Project) string {
	if digest, ok := m.projects[proj]; ok {
		return digest
	}
	digest, _ := digestJSON(proj)
	m.projects[proj] = digest
	return digest
}

// commandParams is the digest of params, "" when they cannot be encoded.
func (m *unitMemo) commandParams(params extensionmodel.ParamMap) string {
	if reflect.ValueOf(params).Pointer() == reflect.ValueOf(m.params).Pointer() {
		return m.paramsDigest
	}
	digest, _ := digestJSON(params)
	return digest
}

// effectiveFacts is the digest of the effective command facts of the
// (project, provider) pair contextKey names.
func (m *unitMemo) effectiveFacts(cache *planCache, contextKey string) string {
	if digest, ok := m.facts[contextKey]; ok {
		return digest
	}
	digest, _ := digestJSON(struct {
		Commands map[string]bool
		Params   map[string]extensionmodel.ParamMap
	}{cache.effectiveCommands[contextKey], cache.effectiveCommandParams[contextKey]})
	m.facts[contextKey] = digest
	return digest
}

// matched answers matchJobs for cmdName and proj from the plan's units, or
// computes it with compute and keeps it.
func (m *unitMemo) matched(cmdName string, proj *workspacemodel.Project, compute func() []*extensionmodel.JobDefinition) []*extensionmodel.JobDefinition {
	project := m.project(proj)
	if project == "" {
		m.counted(proj, false)
		return compute()
	}
	key := digestParts("match", cmdName, project)
	if unit, ok := m.next.match[key]; ok {
		return slices.Clone(unit.defs)
	}
	if m.held != nil {
		if unit, ok := m.held.match[key]; ok {
			m.counted(proj, true)
			m.next.match[key] = unit
			return slices.Clone(unit.defs)
		}
	}
	m.counted(proj, false)
	defs := compute()
	m.next.match[key] = &matchUnit{defs: slices.Clone(defs)}
	return defs
}

// expanded answers the expansion of steps of jobDef for proj from the plan's
// units, or computes it with compute and keeps it. steps nil expands the
// whole pipeline. closure returns the project's closure roots; closureAsks
// counts the closures the plan resolved, so a computed unit knows whether it
// read one.
func (m *unitMemo) expanded(
	cache *planCache,
	proj *workspacemodel.Project,
	ext *extensionmodel.ExtensionDescription,
	cmdName string,
	jobDef *extensionmodel.JobDefinition,
	steps []extensionmodel.PipelineStep,
	params extensionmodel.ParamMap,
	namespace bool,
	compute func() ([]extensionmodel.ExpandedStep, error),
) ([]extensionmodel.ExpandedStep, error) {
	key := m.expandKey(cache, proj, ext, cmdName, jobDef, steps, params, namespace)
	if key == "" {
		m.counted(proj, false)
		return compute()
	}
	unit, ok := m.next.expand[key]
	if !ok && m.held != nil {
		if held, found := m.held.expand[key]; found && (!held.readsClosure || slices.Equal(held.closure, closureRootsOf(cache, proj))) {
			m.counted(proj, true)
			unit, ok = held, true
			m.next.expand[key] = held
		}
	}
	if ok {
		return slices.Clone(unit.steps), nil
	}
	m.counted(proj, false)
	asks := cache.closureAsks
	expanded, err := compute()
	if err != nil {
		return nil, err
	}
	unit = &expandUnit{jobDef: jobDef, ext: ext, steps: slices.Clone(expanded)}
	if cache.closureAsks != asks {
		unit.readsClosure = true
		unit.closure = closureRootsOf(cache, proj)
	}
	m.next.expand[key] = unit
	return expanded, nil
}

// expandKey names what an expansion reads but its activation answers and its
// closure roots, or "" when a part cannot be named.
func (m *unitMemo) expandKey(
	cache *planCache,
	proj *workspacemodel.Project,
	ext *extensionmodel.ExtensionDescription,
	cmdName string,
	jobDef *extensionmodel.JobDefinition,
	steps []extensionmodel.PipelineStep,
	params extensionmodel.ParamMap,
	namespace bool,
) string {
	project, paramsDigest := m.project(proj), m.commandParams(params)
	if project == "" || paramsDigest == "" || ext == nil || jobDef == nil {
		return ""
	}
	stepIDs := "all"
	if steps != nil {
		ids := make([]string, len(steps))
		for i, step := range steps {
			ids[i] = step.ID
		}
		stepIDs = "steps=" + strings.Join(ids, "\x01")
	}
	return digestParts("expand", cmdName, project,
		fmt.Sprintf("%s %p %p", ext.Name, ext, jobDef), stepIDs, paramsDigest, fmt.Sprint(namespace),
		m.effectiveFacts(cache, proj.ID+"\x00"+ext.Name),
		strings.Join(cache.ownedChangedFiles[proj.ID], "\x01"))
}

// closureRootsOf is proj's closure roots as the plan resolves them for a
// closureFiles gate (pipelineExpansionOptions).
func closureRootsOf(cache *planCache, proj *workspacemodel.Project) []string {
	if roots, ok := cache.closureRoots[proj.ID]; ok {
		return roots
	}
	if cache.ws == nil {
		return nil
	}
	roots := cachekey.ProjectClosureRoots(cache.ws, proj)
	cache.closureRoots[proj.ID] = roots
	return roots
}

func digestJSON(value any) (string, bool) {
	encoded, err := json.Marshal(value)
	if err != nil {
		return "", false
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:]), true
}

func digestParts(parts ...string) string {
	h := sha256.New()
	for _, part := range parts {
		h.Write([]byte(part))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}
