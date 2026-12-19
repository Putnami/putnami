// Package specreport is the adapter half of the executable-spec loop,
// shared by every language extension: tests bind themselves to
// declared checks through a runtime-native helper (Go's
// go.putnami.dev/protocol/features/spectest, `specTest` in TypeScript, the
// `putnami_proves` pytest marker in Python), each test process writes
// fragments into a directory the test job provides, and after the runner
// returns the fragments are reduced to one observation per check, validated,
// and written as proofs in the project's evidence fragment file,
// putnami-evidence.jsonl — one per project, under batching too, so
// attribution survives every execution shape. The file is written on every
// run, empty when no test bound a check. A proof carries an observation only,
// and core recomputes every verdict against the authored criterion.
//
// The trust rules live here exactly once. Provenance is resolved to a
// project-relative path and a declaration outside the reporting project is
// refused, so a proof can never claim another project's source; byte-identical
// observations collapse; and everything is validated against the strict wire
// before it is written. Because all three extensions merge through this
// package and encode through evidence.EncodeFragments, the proof bytes are
// equivalent across runtimes by construction.
package specreport

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"go.putnami.dev/protocol/evidence"
	features "go.putnami.dev/protocol/features"
	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/sdk/extension/jsonl"
	"go.putnami.dev/sdk/extension/scratch"
)

const (
	// ProofsFilename is the evidence fragment file's name inside the task's
	// command-output directory.
	ProofsFilename = evidence.FragmentFilename
	// maxFragmentFiles and maxFragmentBytes bound the merge: fragments are
	// tiny single observations, so a directory beyond these limits is a defect
	// reported loudly rather than an unbounded read.
	maxFragmentFiles = 4096
	maxFragmentBytes = 64 << 10
)

// NewFragmentDirectory mints the per-run fragment directory handed to the
// test processes. The path is FRESH on every run on purpose: a runner with
// its own result cache (go test) records that a test consulted the
// environment variable, so a new value re-executes every bound test — a
// cached verdict can never be served with its fragment silently unwritten.
// Runners without a result cache lose nothing by the fresh path. The directory
// is scratch-owned: when the job is killed before its cleanup runs, the next
// run removes it. Its owner lock file is hidden, so ReadFragments skips it.
func NewFragmentDirectory() (string, func(), error) {
	directory, err := scratch.New("putnami-spec-fragments-")
	if err != nil {
		return "", nil, fmt.Errorf("create spec fragment directory: %w", err)
	}
	return directory.Path(), func() { _ = directory.Remove() }, nil
}

// ReadFragments loads every fragment the test processes wrote, bounded and
// sorted by file name so the merge is deterministic.
func ReadFragments(directory string) ([]spectest.Fragment, []string) {
	entries, err := os.ReadDir(directory)
	if err != nil {
		return nil, []string{fmt.Sprintf("spec fragments unreadable: %v", err)}
	}
	if len(entries) > maxFragmentFiles {
		return nil, []string{fmt.Sprintf("spec fragment directory exceeds the bounded limit of %d files", maxFragmentFiles)}
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || strings.HasPrefix(entry.Name(), ".") || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		names = append(names, entry.Name())
	}
	sort.Strings(names)

	var warnings []string
	fragments := make([]spectest.Fragment, 0, len(names))
	for _, name := range names {
		path := filepath.Join(directory, name)
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() || info.Size() > maxFragmentBytes {
			warnings = append(warnings, fmt.Sprintf("spec fragment %s dropped: not a bounded regular file", name))
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("spec fragment %s dropped: %v", name, err))
			continue
		}
		var fragment spectest.Fragment
		if err := json.Unmarshal(data, &fragment); err != nil {
			warnings = append(warnings, fmt.Sprintf("spec fragment %s dropped: %v", name, err))
			continue
		}
		fragments = append(fragments, fragment)
	}
	return fragments, warnings
}

// ProjectReport resolves one project's fragments onto the strict wire:
// provenance becomes the declaration file's project-relative path, a
// declaration outside the project is dropped (a report can never claim
// another project's source as proof), and the result is validated before
// anything is published. Fragments whose declaration lives in another project
// are left for that project's own merge and reported through the second
// return value.
//
// The wire admits at most ONE observation per (feature, requirement, check),
// so several tests observing the same check — a legitimate authoring shape —
// are reduced deterministically: a failure beats a pass beats a skip (any
// active contradiction must reach core), and within the winning verdict the
// first provenance in (path, symbol) order is kept. Conflicting verdicts are
// surfaced as a warning; agreeing multiplicity is not, because it is normal.
func ProjectReport(fragments []spectest.Fragment, projectRoot string) (*features.VerificationReport, []spectest.Fragment, []string) {
	return NewAttribution().ProjectReport(fragments, projectRoot)
}

// ProjectReport is the package's ProjectReport, resolving paths through a's
// cache.
func (a *Attribution) ProjectReport(fragments []spectest.Fragment, projectRoot string) (*features.VerificationReport, []spectest.Fragment, []string) {
	var warnings []string
	var foreign []spectest.Fragment
	report := &features.VerificationReport{ProtocolVersion: features.VerificationReportProtocolVersion}

	var order []string
	grouped := make(map[string][]features.VerificationObservation)
	cleanRoot, rootErr := a.canonicalPath(projectRoot)
	if rootErr != nil {
		warnings = append(warnings, fmt.Sprintf("reporting project root cannot be resolved: %v", rootErr))
		return nil, append(foreign, fragments...), warnings
	}
	for _, fragment := range fragments {
		cleanFile, err := a.canonicalPath(fragment.File)
		if err != nil {
			foreign = append(foreign, fragment)
			continue
		}
		relative, err := filepath.Rel(cleanRoot, cleanFile)
		if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
			foreign = append(foreign, fragment)
			continue
		}
		observation := features.VerificationObservation{
			Feature:     fragment.Feature,
			Requirement: fragment.Requirement,
			Check:       fragment.Check,
			Status:      features.ObservationStatus(fragment.Status),
			Hosts:       fragment.Hosts,
			Provenance: features.ObservationProvenance{
				Path:   filepath.ToSlash(relative),
				Symbol: fragment.Symbol,
			},
		}
		// The wire admits a verdict or a measurement, never both. A fragment
		// stating both is a producer defect; keeping only the verdict — loudly
		// — is the one repair that never loses a recorded failure, where
		// letting the defective fragment reach the measured reduction could
		// drop that failure or erase an honest measurement from another test.
		switch {
		case fragment.Status != "" && fragment.Measurement != nil:
			warnings = append(warnings, fmt.Sprintf(
				"spec fragment (%s, %s, %s) carries both a verdict and a measurement; the verdict wins",
				fragment.Feature, fragment.Requirement, fragment.Check))
		case fragment.Measurement != nil:
			observation.Measurement = &features.ObservationMeasurement{
				Name:        fragment.Measurement.Name,
				Aggregation: features.VerificationAggregation(fragment.Measurement.Aggregation),
				Value:       fragment.Measurement.Value,
				Unit:        fragment.Measurement.Unit,
			}
			observation.Environment = fragment.Environment
			if fragment.Window != nil {
				observation.Window = &features.ObservedWindow{Start: fragment.Window.Start, End: fragment.Window.End}
			}
		}
		key := strings.Join([]string{observation.Feature, observation.Requirement, observation.Check}, "\x00")
		if _, exists := grouped[key]; !exists {
			order = append(order, key)
		}
		grouped[key] = append(grouped[key], observation)
	}
	for _, key := range order {
		observation, warning := reduceCheckObservations(grouped[key])
		if warning != "" {
			warnings = append(warnings, warning)
		}
		report.Observations = append(report.Observations, observation)
	}
	if len(report.Observations) == 0 {
		return nil, foreign, warnings
	}
	if findings := features.ValidateVerificationReport(report); len(findings) > 0 {
		// A malformed observation must not erase the valid ones: rebuild with
		// only the observations that survive validation individually.
		valid := report.Observations[:0]
		for _, observation := range report.Observations {
			single := &features.VerificationReport{
				ProtocolVersion: features.VerificationReportProtocolVersion,
				Observations:    []features.VerificationObservation{observation},
			}
			if findings := features.ValidateVerificationReport(single); len(findings) > 0 {
				warnings = append(warnings, fmt.Sprintf(
					"spec observation (%s, %s, %s) dropped: fails the verification wire",
					observation.Feature, observation.Requirement, observation.Check))
				continue
			}
			valid = append(valid, observation)
		}
		report.Observations = valid
		if len(report.Observations) == 0 {
			return nil, foreign, warnings
		}
		// Never publish a report the strict reader would refuse whole: core
		// would then resolve every observation in it as missing, silently.
		if findings := features.ValidateVerificationReport(report); len(findings) > 0 {
			warnings = append(warnings, fmt.Sprintf(
				"spec observations dropped: they still fail the wire after salvage (%v)", findings))
			return nil, foreign, warnings
		}
	}
	return report, foreign, warnings
}

// statusPrecedence orders verdicts fail-closed for the per-check reduction: a
// failure always reaches core, a real pass beats a skip, and a skip beats an
// unsupported host: a test that ran here and skipped says more about this
// host than a stand-in that only names the hosts that can run the check.
var statusPrecedence = map[features.ObservationStatus]int{
	features.ObservationFailed:          0,
	features.ObservationPassed:          1,
	features.ObservationSkipped:         2,
	features.ObservationUnsupportedHost: 3,
}

func reduceCheckObservations(observations []features.VerificationObservation) (features.VerificationObservation, string) {
	if len(observations) == 1 {
		return observations[0], ""
	}
	// A stand-in only says this host cannot run the check. Any other
	// observation of it says what did run here — a verdict or a measurement —
	// so the stand-in drops out before anything else is reduced: it must never
	// erase a measured miss through the verdict-wins rule below.
	if ran := withoutStandIns(observations); len(ran) > 0 && len(ran) < len(observations) {
		observations = ran
		if len(observations) == 1 {
			return observations[0], ""
		}
	}
	// A check is authored as either an acceptance or a threshold criterion,
	// never both, so a group mixing verdicts and measurements is a producer
	// defect. The verdict side wins — a recorded failure must reach core —
	// and the mix is surfaced rather than silently repaired.
	var verdicts, measured []features.VerificationObservation
	for _, observation := range observations {
		if observation.Measurement != nil {
			measured = append(measured, observation)
		} else {
			verdicts = append(verdicts, observation)
		}
	}
	if len(verdicts) > 0 && len(measured) > 0 {
		winner, conflict := reduceCheckObservations(verdicts)
		if conflict != "" {
			// The verdict side's own disagreement is the stronger signal; the
			// mix must not swallow it.
			return winner, fmt.Sprintf(
				"spec check (%s, %s, %s) mixes acceptance verdicts and measurements and has conflicting verdicts across its observing tests; the failure wins",
				winner.Feature, winner.Requirement, winner.Check)
		}
		return winner, fmt.Sprintf(
			"spec check (%s, %s, %s) mixes acceptance verdicts and measurements across its observing tests; the verdicts win",
			winner.Feature, winner.Requirement, winner.Check)
	}
	if len(measured) == len(observations) {
		return reduceMeasuredObservations(measured)
	}
	winner := observations[0]
	conflicting := false
	for _, candidate := range observations[1:] {
		if candidate.Status != winner.Status {
			conflicting = conflicting || candidate.Status == features.ObservationFailed || winner.Status == features.ObservationFailed
		}
		winnerRank, winnerKnown := statusPrecedence[winner.Status]
		candidateRank, candidateKnown := statusPrecedence[candidate.Status]
		switch {
		case !candidateKnown:
			continue
		case !winnerKnown, candidateRank < winnerRank:
			winner = candidate
		case candidateRank == winnerRank && provenanceLess(candidate.Provenance, winner.Provenance):
			winner = candidate
		}
	}
	warning := ""
	if conflicting {
		warning = fmt.Sprintf(
			"spec check (%s, %s, %s) has conflicting verdicts across its observing tests; the failure wins",
			winner.Feature, winner.Requirement, winner.Check)
	}
	return winner, warning
}

// withoutStandIns returns the observations that are not unsupported-host.
func withoutStandIns(observations []features.VerificationObservation) []features.VerificationObservation {
	ran := make([]features.VerificationObservation, 0, len(observations))
	for _, observation := range observations {
		if observation.Status != features.ObservationUnsupportedHost {
			ran = append(ran, observation)
		}
	}
	return ran
}

// reduceMeasuredObservations keeps one measurement per check: the freshest
// observed window wins, then (path, symbol) provenance breaks ties. The merge
// is deliberately criterion-blind — it cannot know which aggregate the
// authored target would judge worse, so divergent values are surfaced as a
// warning instead of silently choosing a favorable one — but recency it CAN
// judge without favoring a value: keeping an older window where a fresher
// observation exists could only fail rolling freshness spuriously, never help
// it. Core recomputes the verdict from whichever observation survives.
func reduceMeasuredObservations(measured []features.VerificationObservation) (features.VerificationObservation, string) {
	winner := measured[0]
	diverging := false
	for _, candidate := range measured[1:] {
		if !sameAggregate(candidate, winner) {
			diverging = true
		}
		if measuredPreferred(candidate, winner) {
			winner = candidate
		}
	}
	warning := ""
	if diverging {
		warning = fmt.Sprintf(
			"spec check (%s, %s, %s) was measured more than once with diverging aggregates; kept %s#%s",
			winner.Feature, winner.Requirement, winner.Check, winner.Provenance.Path, winner.Provenance.Symbol)
	}
	return winner, warning
}

// sameAggregate compares the measured aggregate and environment. Both sides
// always carry a measurement — the partition in reduceCheckObservations sends
// nothing else here. The window is deliberately not compared: two honest
// invocations of one check legitimately cover different spans, and
// measuredPreferred already keeps the freshest.
func sameAggregate(a, b features.VerificationObservation) bool {
	return *a.Measurement == *b.Measurement && a.Environment == b.Environment
}

// measuredPreferred reports whether candidate displaces winner: later observed
// window end first, provenance order on equal ends.
func measuredPreferred(candidate, winner features.VerificationObservation) bool {
	candidateEnd, winnerEnd := windowEnd(candidate), windowEnd(winner)
	if !candidateEnd.Equal(winnerEnd) {
		return candidateEnd.After(winnerEnd)
	}
	return provenanceLess(candidate.Provenance, winner.Provenance)
}

// windowEnd parses the observed window's end instant. An absent or unparsable
// window sorts before every dated one, so it can never displace a real
// observation — and the wire refuses it downstream anyway.
func windowEnd(observation features.VerificationObservation) time.Time {
	if observation.Window == nil {
		return time.Time{}
	}
	end, err := time.Parse(time.RFC3339, observation.Window.End)
	if err != nil {
		return time.Time{}
	}
	return end
}

func provenanceLess(a, b features.ObservationProvenance) bool {
	if a.Path != b.Path {
		return a.Path < b.Path
	}
	return a.Symbol < b.Symbol
}

// Attribution attributes fragments to projects, and resolves each path once
// for the life of the value: one attribution pass asks the same project roots
// and declaration files once per fragment and per member. Use one per pass
// over reports that are complete, never across a run of test code, which may
// move the links it resolved. A failure is not kept. Its zero value is ready
// to use. It is not safe for concurrent use.
type Attribution struct {
	resolved map[string]string
}

// NewAttribution returns an Attribution with nothing resolved yet.
func NewAttribution() *Attribution {
	return &Attribution{resolved: map[string]string{}}
}

// canonicalPath resolves both lexical and filesystem aliases before project
// attribution. macOS exposes temporary directories through both /var and
// /private/var, and workspaces may themselves be symlinked; those aliases
// must not discard valid evidence. Resolving the declaration path also makes
// a symlink inside a project that escapes outside it fail closed.
func (a *Attribution) canonicalPath(path string) (string, error) {
	absolute, err := filepath.Abs(filepath.Clean(path))
	if err != nil {
		return "", err
	}
	if resolved, ok := a.resolved[absolute]; ok {
		return resolved, nil
	}
	resolved, err := filepath.EvalSymlinks(absolute)
	if err != nil {
		return "", err
	}
	if a.resolved == nil {
		a.resolved = map[string]string{}
	}
	a.resolved[absolute] = resolved
	return resolved, nil
}

// OwnedBy reports whether one fragment's declaration file lives inside the
// project root — the same physical containment rule ProjectReport applies —
// so a batching adapter can surface an observation no member owns instead of
// letting it silently vanish between members. An unresolvable path is not
// owned: attribution never guesses.
func OwnedBy(fragment spectest.Fragment, projectRoot string) bool {
	return NewAttribution().OwnedBy(fragment, projectRoot)
}

// OwnedBy is the package's OwnedBy, resolving paths through a's cache.
func (a *Attribution) OwnedBy(fragment spectest.Fragment, projectRoot string) bool {
	root, err := a.canonicalPath(projectRoot)
	if err != nil {
		return false
	}
	file, err := a.canonicalPath(fragment.File)
	if err != nil {
		return false
	}
	relative, err := filepath.Rel(root, file)
	return err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}

// EmitProofs writes one project's merged report as proofs in its evidence
// fragment file in outDir, and announces the file under the reserved artifact
// id, using the absolute path the CLI normalizes to its workspace-relative
// display form. A nil report writes an empty file: the task declares the file
// required, and an empty one states that no test bound a check. A nil emitter
// skips the announcement (batch adapters return artifacts through their wire
// struct instead). Returns the absolute path.
func EmitProofs(emit *jsonl.Emitter, report *features.VerificationReport, outDir string) (string, error) {
	destination := filepath.Join(outDir, ProofsFilename)
	// A failed encode or write leaves no file, never an earlier run's proofs: a
	// missing required file refuses the run, and the cache never stores old
	// proofs.
	if err := os.Remove(destination); err != nil && !os.IsNotExist(err) {
		return "", fmt.Errorf("remove the earlier spec proofs: %w", err)
	}
	encoded, err := evidence.EncodeFragments(Proofs(report, evidence.FragmentSource{Format: proofFormat}))
	if err != nil {
		return "", fmt.Errorf("encode the spec proofs: %w", err)
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return "", fmt.Errorf("prepare the spec proofs output: %w", err)
	}
	if err := os.WriteFile(destination, encoded, 0o644); err != nil {
		_ = os.Remove(destination)
		return "", fmt.Errorf("write the spec proofs: %w", err)
	}
	if emit != nil {
		emit.Artifact(ProofsArtifactID, ProofsArtifactName, "report", destination)
	}
	return destination, nil
}

// ProofsArtifactID and ProofsArtifactName are the reserved identity and the
// display name of the evidence fragment artifact.
const (
	ProofsArtifactID   = evidence.FragmentArtifactID
	ProofsArtifactName = "Evidence fragments"
)

// ObservingTests returns the tests that observed a declared check of the
// project at projectRoot: the project-relative declaration path and the
// symbol of every fragment whose declaration lives inside the project, once
// each, in (path, symbol) order. It keeps every observing test, where the
// report keeps one per check.
func ObservingTests(fragments []spectest.Fragment, projectRoot string) []features.ObservationProvenance {
	return NewAttribution().ObservingTests(fragments, projectRoot)
}

// ObservingTests is the package's ObservingTests, resolving paths through
// a's cache.
func (a *Attribution) ObservingTests(fragments []spectest.Fragment, projectRoot string) []features.ObservationProvenance {
	root, err := a.canonicalPath(projectRoot)
	if err != nil {
		return nil
	}
	seen := make(map[features.ObservationProvenance]bool)
	var observing []features.ObservationProvenance
	for _, fragment := range fragments {
		file, err := a.canonicalPath(fragment.File)
		if err != nil {
			continue
		}
		relative, err := filepath.Rel(root, file)
		if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
			continue
		}
		provenance := features.ObservationProvenance{Path: filepath.ToSlash(relative), Symbol: fragment.Symbol}
		if !seen[provenance] {
			seen[provenance] = true
			observing = append(observing, provenance)
		}
	}
	sort.Slice(observing, func(i, j int) bool { return provenanceLess(observing[i], observing[j]) })
	return observing
}

// MergeSolo is the single-project path: read, resolve, write the proofs, and
// surface every dropped fragment as a warning diagnostic. Reporting problems
// never change the test verdict — the proofs are transport, and core resolves
// a missing one as missing evidence, which is the fail-closed direction.
func MergeSolo(emit *jsonl.Emitter, directory, projectRoot, outDir string) {
	MergeSoloObserving(emit, directory, projectRoot, outDir)
}

// MergeSoloObserving is MergeSolo that also returns the project's
// ObservingTests.
func MergeSoloObserving(emit *jsonl.Emitter, directory, projectRoot, outDir string) []features.ObservationProvenance {
	fragments, warnings := ReadFragments(directory)
	report, foreign, buildWarnings := ProjectReport(fragments, projectRoot)
	warnings = append(warnings, buildWarnings...)
	for _, fragment := range foreign {
		warnings = append(warnings, fmt.Sprintf(
			"spec observation (%s, %s, %s) dropped: declaration %s is outside the reporting project",
			fragment.Feature, fragment.Requirement, fragment.Check, fragment.File))
	}
	if _, err := EmitProofs(emit, report, outDir); err != nil {
		warnings = append(warnings, err.Error())
	}
	for _, warning := range warnings {
		emit.Diagnostic("warning", warning, "", 0)
	}
	return ObservingTests(fragments, projectRoot)
}

// EmitNoProofs writes the empty evidence fragment file of a run that states
// no proof, such as one whose fragments could not be collected: the task
// declares the file required, and no proof is the fail-closed answer. A
// failed write is a warning on emit when emit is not nil.
func EmitNoProofs(emit *jsonl.Emitter, outDir string) {
	if _, err := EmitProofs(emit, nil, outDir); err != nil && emit != nil {
		emit.Diagnostic("warning", err.Error(), "", 0)
	}
}

// proofFormat is the source format of the proofs a spectest binding states.
const proofFormat = "putnami-spectest"

// ReadProofs reads the evidence fragment file at path through its strict
// reader and returns the observations of its proofs, in file order: the
// inverse of EmitProofs, for an extension that checks what its test job
// wrote. A file the reader refuses, or a fragment that is not a proof of a
// spectest binding, is an error.
func ReadProofs(path string) ([]features.VerificationObservation, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	fragments, findings := evidence.ParseFragments(data)
	if findings != nil {
		return nil, fmt.Errorf("%s fails its strict reader: %v", path, findings)
	}
	observations := make([]features.VerificationObservation, 0, len(fragments))
	for _, fragment := range fragments {
		if fragment.Kind != evidence.FragmentKindProof || fragment.Source.Format != proofFormat {
			return nil, fmt.Errorf("%s holds a %s fragment of %s, not a proof of %s", path, fragment.Kind, fragment.Source.Format, proofFormat)
		}
		observations = append(observations, fragment.Observation())
	}
	return observations, nil
}

// Proofs states each observation of report as a proof fragment of source,
// in the report's order, as EmitProofs writes them. A nil report states none.
func Proofs(report *features.VerificationReport, source evidence.FragmentSource) []evidence.Fragment {
	if report == nil {
		return nil
	}
	proofs := make([]evidence.Fragment, 0, len(report.Observations))
	for _, observation := range report.Observations {
		proofs = append(proofs, evidence.ProofOf(source, observation))
	}
	return proofs
}
