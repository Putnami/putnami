package stacks

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode"

	readers "go.putnami.dev/evidence/readers"
	diag "go.putnami.dev/protocol/diagnostic"
	"go.putnami.dev/protocol/evidence"
	features "go.putnami.dev/protocol/features"
)

// Diagnostic codes of the case proofs.
const (
	// CodeAmbiguousCheckName names a passed case whose name is a check of two
	// requirements of the project: it proves neither.
	CodeAmbiguousCheckName = "stacks.ambiguous_check_name"
	// CodeFeaturesUnreadable names a feature declaration of the project its
	// reader refuses: no case proves its checks.
	CodeFeaturesUnreadable = "stacks.features_unreadable"
)

// qualifier is a leading run of identifier segments each ending in a dot.
var qualifier = regexp.MustCompile(`^(?:[\p{L}_][\p{L}\p{N}_]*\.)+`)

// CheckName reads a test case's name as a check identity: its words, split
// at camelCase, snake_case, kebab-case and spaces, lowercased and joined by
// hyphens, with a leading "test" dropped. A leading qualifier, a run of
// identifier segments each ending in a dot as TRX states a method's
// namespace and class, is dropped first; a dot elsewhere, as in a parameter
// "(1.5)", is a separator like any other. A name that reads as no word is "".
func CheckName(name string) string {
	name = qualifier.ReplaceAllString(name, "")
	var words []string
	var word []rune
	flush := func() {
		if len(word) > 0 {
			words = append(words, strings.ToLower(string(word)))
			word = word[:0]
		}
	}
	runes := []rune(name)
	for i, r := range runes {
		switch {
		case !unicode.IsLetter(r) && !unicode.IsDigit(r):
			flush()
			continue
		case unicode.IsUpper(r) && len(word) > 0:
			previous := word[len(word)-1]
			nextLower := i+1 < len(runes) && unicode.IsLower(runes[i+1])
			// aB starts a word at B; ABc starts one at B, so an acronym
			// stays one word: parseJSONFile is parse json file.
			if !unicode.IsUpper(previous) || nextLower {
				flush()
			}
		}
		word = append(word, r)
	}
	flush()
	if len(words) > 1 && words[0] == "test" {
		words = words[1:]
	}
	return strings.Join(words, "-")
}

// passedCase is a passed case of a task's own component and the format of
// the report that stated it, junit or trx.
type passedCase struct {
	Format string
	Case   readers.TestCase
}

// ownedCheck is one check of a requirement the project itself declares, and
// the declaration file that holds it, relative to the project.
type ownedCheck struct {
	feature, requirement, file string
}

// ownChecks reads the checks of the requirements the project at projectAbs
// declares, in putnami.features.json and features/*.json, by check
// identity. A declaration its reader refuses gives none, with a warning: the
// project's own validation fails it.
func ownChecks(projectAbs string) (map[string][]ownedCheck, []diag.Diagnostic) {
	checks := map[string][]ownedCheck{}
	var diags []diag.Diagnostic
	add := func(file string, list []features.Feature) {
		for _, feature := range list {
			for _, requirement := range feature.Requirements {
				if requirement.Verification == nil {
					continue
				}
				for _, check := range requirement.Verification.Checks {
					checks[check] = append(checks[check], ownedCheck{feature: feature.ID, requirement: requirement.ID, file: file})
				}
			}
		}
	}
	refuse := func(file string, found []diag.Diagnostic) {
		diags = append(diags, diag.Warningf(CodeFeaturesUnreadable, file,
			"the feature declaration cannot be read, so its checks are proved by no test case: %s", found[0].Message))
	}
	if data, err := os.ReadFile(filepath.Join(projectAbs, features.ManifestFilename)); err == nil {
		manifest, found := features.ParseAndValidateManifest(data)
		if manifest == nil || diag.HasErrors(found) {
			refuse(features.ManifestFilename, found)
		} else {
			add(features.ManifestFilename, manifest.Features)
		}
	}
	documents, _ := filepath.Glob(filepath.Join(projectAbs, features.FeatureDirectory, "*.json"))
	sort.Strings(documents)
	for _, document := range documents {
		file := features.FeatureDirectory + "/" + filepath.Base(document)
		data, err := os.ReadFile(document) //nolint:gosec // a declaration of the task's own project
		if err != nil {
			continue
		}
		parsed, found := features.ParseAndValidateFeatureDocument(data)
		if parsed == nil || diag.HasErrors(found) {
			refuse(file, found)
			continue
		}
		add(file, []features.Feature{parsed.Feature})
	}
	return checks, diags
}

// caseProofs states the passed cases of a test task whose names are checks of
// the project's own requirements as proofs of those checks: a passed case
// whose name, read by CheckName, equals a check identity proves it. A name
// that is a check of two requirements proves neither, with a
// CodeAmbiguousCheckName warning. Several cases of one check give one proof,
// the first's. A proof's subject is the case's file when the report states
// one inside the project, else the declaration that holds the check, and its
// symbol the case's name.
func caseProofs(passed []passedCase, projectAbs string) ([]evidence.Fragment, []diag.Diagnostic) {
	if len(passed) == 0 {
		return nil, nil
	}
	checks, diags := ownChecks(projectAbs)
	if len(checks) == 0 {
		return nil, diags
	}
	var proofs []evidence.Fragment
	proved := map[string]bool{}
	ambiguous := map[string]bool{}
	for _, p := range passed {
		c := p.Case
		check := CheckName(c.Name)
		owners := checks[check]
		switch {
		case len(owners) == 0 || proved[check]:
			continue
		case len(owners) > 1:
			if !ambiguous[check] {
				ambiguous[check] = true
				var names []string
				for _, owner := range owners {
					names = append(names, owner.feature+"#"+owner.requirement)
				}
				diags = append(diags, diag.Warningf(CodeAmbiguousCheckName, "",
					"test case %q is the check %s of %d requirements (%s), so it proves none: rename the case or the check", caseName(c), check, len(owners), strings.Join(names, ", ")))
			}
			continue
		}
		proved[check] = true
		owner := owners[0]
		subject := owner.file
		if file := caseFile(c, projectAbs); file != "" {
			subject = file
		}
		proofs = append(proofs, evidence.ProofOf(evidence.FragmentSource{Format: p.Format},
			features.VerificationObservation{Feature: owner.feature, Requirement: owner.requirement, Check: check,
				Status: features.ObservationPassed, Provenance: features.ObservationProvenance{Path: subject, Symbol: caseName(c)}}))
	}
	return proofs, diags
}

// caseFile is the file a case states, relative to the project, when it is a
// regular file inside it; else "".
func caseFile(c readers.TestCase, projectAbs string) string {
	if c.File == "" {
		return ""
	}
	abs := filepath.FromSlash(c.File)
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(projectAbs, abs)
	}
	rel, err := filepath.Rel(projectAbs, abs)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") || !isRegular(abs) {
		return ""
	}
	return filepath.ToSlash(rel)
}

// writeProofs writes the task's evidence fragment file, empty when it states
// no proof, into the command output.
func writeProofs(outputRoot string, proofs []evidence.Fragment) error {
	data, err := evidence.EncodeFragments(proofs)
	if err != nil {
		return fmt.Errorf("encode the proofs of the test cases: %w", err)
	}
	if err := os.MkdirAll(outputRoot, 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(outputRoot, evidence.FragmentFilename), data, 0o644) //nolint:gosec // a declared output
}
