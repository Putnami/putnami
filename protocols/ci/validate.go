package ci

import (
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	diag "go.putnami.dev/protocol/diagnostic"
	distributionproto "go.putnami.dev/protocol/distribution"
)

var (
	mirrorTargetPattern = regexp.MustCompile(distributionproto.MirrorTargetPattern)
	commandPattern      = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{0,63}$`)
	flagPattern         = regexp.MustCompile(`^--[a-z0-9][a-z0-9-]*(=[^\s]+)?$`)
	channelPattern      = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	ecosystemPattern    = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)
	namespacePattern    = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
	projectIDPattern    = regexp.MustCompile(`^/?[A-Za-z0-9][A-Za-z0-9._/-]*$`)
	domainLabelPattern  = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
)

// visibilityLevels is the ordered closed vocabulary of the inheritance chain.
var visibilityLevels = map[string]struct{}{"internal": {}, "private": {}, "public": {}}

// rolloutStrategies is the closed vocabulary of a rollout strategy.
var rolloutStrategies = map[string]struct{}{"progressive": {}, "all-at-once": {}}

// selectorPrefixes are the CLI selection vocabulary prefixes a select value may
// carry. A value with no prefix is a project id.
var selectorPrefixes = []string{"tag:", "group:", "scope:"}

// Validate returns deterministic, field-addressable findings without mutating
// document.
func Validate(document Document) []diag.Diagnostic {
	findings := make([]diag.Diagnostic, 0)
	add := func(finding diag.Diagnostic) { findings = append(findings, finding) }

	if document.Schema != "" && document.Schema != SchemaURL {
		add(diag.Errorf("ci.unknown_schema", "$schema", "must be %q when present", SchemaURL))
	}
	if document.Version != Version {
		add(diag.Errorf("ci.unknown_version", "version", "must be %d; migrate the document by hand", Version))
	}
	validateCommands(add, document)
	validateFlags(add, document)
	validateRunner(add, document)
	validateDistribution(add, document.Distribution)
	validateRules(add, document)
	validateEnvs(add, document)
	validateReview(add, document.Review)
	return findings
}

func validateCommands(add func(diag.Diagnostic), document Document) {
	if len(document.Commands) == 0 {
		add(diag.Errorf("ci.required", "commands", "must name at least one command"))
	}
	if len(document.Commands) > MaxCommands {
		add(diag.Errorf("ci.too_many_entries", "commands", "has %d entries; maximum is %d", len(document.Commands), MaxCommands))
	}
	seen := map[string]int{}
	for index, command := range document.Commands {
		field := fmt.Sprintf("commands[%d]", index)
		if strings.TrimSpace(command.Name) != command.Name || !commandPattern.MatchString(command.Name) {
			add(diag.Errorf("ci.invalid_task", field, "must be a canonical Putnami graph job name"))
		}
		if previous, duplicate := seen[command.Name]; duplicate {
			add(diag.Errorf("ci.duplicate_task", field, "duplicates commands[%d]", previous))
		} else {
			seen[command.Name] = index
		}
	}
}

func validateFlags(add func(diag.Diagnostic), document Document) {
	for index, flag := range document.Flags {
		if !flagPattern.MatchString(flag) {
			add(diag.Errorf("ci.invalid_flag", fmt.Sprintf("flags[%d]", index),
				"must be a long flag such as --enforce-coverage or --name=value"))
		}
	}
}

func validateRunner(add func(diag.Diagnostic), document Document) {
	if len(document.Runner) == 0 {
		return
	}
	if _, err := canonicalObject(document.Runner); err != nil {
		add(diag.Errorf("ci.invalid_json", "runner", "must be a JSON object: %v", err))
	}
}

func validateDistribution(add func(diag.Diagnostic), distribution *Distribution) {
	if distribution == nil {
		return
	}
	if distribution.Namespace == "" {
		add(diag.Errorf("ci.required", "distribution.namespace", "field is required"))
	} else if !namespacePattern.MatchString(distribution.Namespace) {
		add(diag.Errorf("ci.invalid_namespace", "distribution.namespace", "must match %s", namespacePattern))
	}
	validateVisibility(add, "distribution.visibility", distribution.Visibility)
	for _, ecosystem := range sortedMapKeys(distribution.Registries) {
		registry := distribution.Registries[ecosystem]
		field := "distribution.registries." + ecosystem
		if !ecosystemPattern.MatchString(ecosystem) {
			add(diag.Errorf("ci.invalid_ecosystem", field, "registry key must match the ecosystem id alphabet %s", ecosystemPattern))
		}
		validateVisibility(add, field+".visibility", registry.Visibility)
		if registry.Mirror != nil {
			target := registry.Mirror.To
			switch {
			case strings.TrimSpace(target) == "":
				add(diag.Errorf("ci.required", field+".mirror.to", "field is required"))
			case len(target) > distributionproto.MaxMirrorTargetBytes || !mirrorTargetPattern.MatchString(target):
				add(diag.Errorf("ci.invalid_mirror_target", field+".mirror.to", "must be a non-secret HTTPS or native registry destination of at most %d bytes", distributionproto.MaxMirrorTargetBytes))
			}
		}
	}
	for _, name := range sortedMapKeys(distribution.Channels) {
		field := "distribution.channels." + name
		if !channelPattern.MatchString(name) {
			add(diag.Errorf("ci.invalid_channel", field, "must match the portable channel alphabet %s", channelPattern))
		}
		validateVisibility(add, field+".visibility", distribution.Channels[name].Visibility)
	}
	if distribution.Versions != nil {
		validateVisibility(add, "distribution.versions.stable", distribution.Versions.Stable)
		validateVisibility(add, "distribution.versions.prerelease", distribution.Versions.Prerelease)
	}
	for index, member := range distribution.Members {
		field := fmt.Sprintf("distribution.members[%d]", index)
		validateSelectors(add, field+".select", member.Select)
		if member.Visibility == "" {
			add(diag.Errorf("ci.required", field+".visibility", "field is required"))
		} else {
			validateVisibility(add, field+".visibility", member.Visibility)
		}
	}
}

func validateRules(add func(diag.Diagnostic), document Document) {
	if len(document.Rules) > MaxRules {
		add(diag.Errorf("ci.too_many_entries", "rules", "has %d entries; maximum is %d", len(document.Rules), MaxRules))
	}
	seen := map[string]int{}
	for index, rule := range document.Rules {
		field := fmt.Sprintf("rules[%d]", index)
		event, ok := rule.Trigger()
		if !ok {
			add(diag.Errorf("ci.rule_trigger", field, "must select exactly one of branches, tags, or pullRequests"))
			continue
		}
		validateRuleGlobs(add, field, rule)
		predicate := string(event) + "\x00" + strings.Join(rule.Branches, ",") + "\x00" + strings.Join(rule.Tags, ",")
		if previous, duplicate := seen[predicate]; duplicate {
			add(diag.Errorf("ci.duplicate_rule", field, "duplicates rules[%d]", previous))
		} else {
			seen[predicate] = index
		}
		validateRulePublish(add, field, rule, event, document.Distribution)
		validateRuleRetain(add, field, rule, event)
		validateRuleBaseline(add, field, rule)
	}
}

func validateRuleGlobs(add func(diag.Diagnostic), field string, rule Rule) {
	for globIndex, glob := range rule.Branches {
		if err := ValidateBranchGlob(glob); err != nil {
			add(diag.Errorf("ci.invalid_branch_glob", fmt.Sprintf("%s.branches[%d]", field, globIndex), "%v", err))
		}
	}
	for globIndex, glob := range rule.Tags {
		if err := ValidateBranchGlob(glob); err != nil {
			add(diag.Errorf("ci.invalid_branch_glob", fmt.Sprintf("%s.tags[%d]", field, globIndex), "%v", err))
		}
	}
}

func validateRulePublish(add func(diag.Diagnostic), field string, rule Rule, event Event, distribution *Distribution) {
	for channelIndex, channel := range rule.Publish.Channels {
		channelField := fmt.Sprintf("%s.publish[%d]", field, channelIndex)
		if !validChannelName(channel, event == EventPullRequest) {
			add(diag.Errorf("ci.invalid_channel", channelField,
				"must match the portable channel alphabet %s; %s is allowed once, on a pullRequests rule",
				channelPattern, PullRequestNumberPlaceholder))
			continue
		}
		if distribution != nil && distribution.Channels[channel].Protected {
			add(diag.Errorf("ci.protected_channel_in_rule", channelField,
				"channel %q is protected; only a user moves it, with the release-set provider's channel command", channel))
		}
	}
}

// validateRuleRetain checks the declared lifetime of the channels this rule
// publishes. A lifetime with no channel to apply to is an authoring mistake,
// not a silent no-op; `while-open` needs a pull request to be open and a
// channel that belongs to exactly one; and a duration is authored in whole
// days, the single accepted spelling (ADR 0003).
func validateRuleRetain(add func(diag.Diagnostic), field string, rule Rule, event Event) {
	if rule.Retain == "" {
		return
	}
	retainField := field + ".retain"
	if len(rule.Publish.Channels) == 0 {
		add(diag.Errorf("ci.invalid_retain", retainField,
			"declares a lifetime, but this rule publishes no channel"))
		return
	}
	if rule.RetainsWhileOpen() {
		if event != EventPullRequest {
			add(diag.Errorf("ci.invalid_retain", retainField,
				"%q needs a pull request to be open; a %s rule declares a number of days such as \"30d\"",
				RetainWhileOpen, event))
			return
		}
		validateWhileOpenChannels(add, retainField, rule)
		return
	}
	if _, ok := rule.RetainDays(); !ok {
		add(diag.Errorf("ci.invalid_retain", retainField,
			"must be %q or a whole number of days from 1d to %dd, such as \"30d\"; a Go duration such as \"720h\" is not accepted here",
			RetainWhileOpen, MaxRetainDays))
	}
}

// validateRuleBaseline checks the channel this rule's publish measures against
// when its first published channel is still empty. The baseline is read and
// never advanced, which is what makes the three rules below the whole contract:
// it needs a publish to be the baseline OF, it cannot carry `{number}` because
// every pull request reads the same head, and it cannot be one of the channels
// the same rule advances — that channel is already its own baseline, and naming
// it twice would state two different things about one head. A protected channel
// is a valid baseline: protection forbids advancing a channel, not reading it.
func validateRuleBaseline(add func(diag.Diagnostic), field string, rule Rule) {
	if rule.Baseline == "" {
		return
	}
	baselineField := field + ".baseline"
	if rule.Publish.Disabled || len(rule.Publish.Channels) == 0 {
		add(diag.Errorf("ci.invalid_baseline", baselineField,
			"names a baseline channel, but this rule publishes no channel to measure against it"))
		return
	}
	if !validChannelName(rule.Baseline, false) {
		add(diag.Errorf("ci.invalid_baseline", baselineField,
			"must match the portable channel alphabet %s; %s is not allowed, because every pull request measures against the same baseline",
			channelPattern, PullRequestNumberPlaceholder))
		return
	}
	if slices.Contains(rule.Publish.Channels, rule.Baseline) {
		add(diag.Errorf("ci.invalid_baseline", baselineField,
			"channel %q is advanced by this rule's publish; a baseline is read and never advanced, and an advanced channel is already its own baseline",
			rule.Baseline))
	}
}

// validateWhileOpenChannels refuses a `while-open` lifetime on a channel
// several pull requests share. The declaration asks a provider to retract the
// channel when *the* pull request closes, which only names one channel when
// the channel belongs to one pull request; `{number}` is the only thing in
// this contract that makes it so. The lifetime applies to every channel the
// rule publishes, so one shared channel in the list is enough to make the
// declaration unsound, and the finding is anchored on the lifetime rather than
// on a channel name that is perfectly valid on its own.
func validateWhileOpenChannels(add func(diag.Diagnostic), retainField string, rule Rule) {
	shared := make([]string, 0, len(rule.Publish.Channels))
	for _, channel := range rule.Publish.Channels {
		if !strings.Contains(channel, PullRequestNumberPlaceholder) {
			shared = append(shared, fmt.Sprintf("%q", channel))
		}
	}
	if len(shared) == 0 {
		return
	}
	add(diag.Errorf("ci.invalid_retain", retainField,
		"%q retracts the channel when one pull request closes, so every channel this rule publishes must belong to one: %s carries no %s; carry it, as in \"pr-%s\", or declare a number of days such as \"30d\" for a channel several pull requests share",
		RetainWhileOpen, strings.Join(shared, ", "), PullRequestNumberPlaceholder, PullRequestNumberPlaceholder))
}

func validateEnvs(add func(diag.Diagnostic), document Document) {
	if len(document.Envs) > MaxEnvironments {
		add(diag.Errorf("ci.too_many_entries", "envs", "has %d entries; maximum is %d", len(document.Envs), MaxEnvironments))
	}
	for _, name := range sortedMapKeys(document.Envs) {
		validateEnvironment(add, "envs."+name, document.Envs[name])
	}
	validateDomainOwners(add, document.Envs)
}

// domainOwner is the environment and the workload rule that claim a host.
type domainOwner struct {
	environment string
	rule        int
}

func (o domainOwner) field() string {
	return fmt.Sprintf("envs.%s.workloads[%d]", o.environment, o.rule)
}

// validateDomainOwners refuses a host that two owners claim. One environment
// owns a host: two environments that serve one host would route it to two
// instances. Two rules of one environment that claim one host would route it
// to two workloads, so they are refused with the same code. Environments are
// visited in name order and rules in declaration order, so the first claim is
// the one the finding names first.
func validateDomainOwners(add func(diag.Diagnostic), envs map[string]Environment) {
	owners := map[string]domainOwner{}
	for _, name := range sortedMapKeys(envs) {
		for index, workload := range envs[name].Workloads {
			domains, _ := workload.DomainOverride()
			claimant := domainOwner{environment: name, rule: index}
			for domainIndex, domain := range domains {
				if !validDomain(domain) {
					continue
				}
				owner, claimed := owners[domain]
				if !claimed {
					owners[domain] = claimant
					continue
				}
				if owner == claimant {
					continue
				}
				field := fmt.Sprintf("%s.domains[%d]", claimant.field(), domainIndex)
				if owner.environment != name {
					add(diag.Errorf("ci.domain_owner", field,
						"host %q is claimed by the environments %q and %q; one environment owns a host, so set this rule's domains to other hosts, or to [] for no custom domain",
						domain, owner.environment, name))
					continue
				}
				add(diag.Errorf("ci.domain_owner", field,
					"host %q is claimed by %s and %s of the environment %q; one rule owns a host in an environment",
					domain, owner.field(), claimant.field(), name))
			}
		}
	}
}

// validateDomains checks the domains one workload rule sets: lowercase DNS
// host names, each once, at most MaxDomains. An empty list is valid: it means
// no custom domain.
func validateDomains(add func(diag.Diagnostic), field string, domains []string) {
	if len(domains) > MaxDomains {
		add(diag.Errorf("ci.too_many_entries", field, "has %d entries; maximum is %d", len(domains), MaxDomains))
	}
	seen := map[string]int{}
	for index, domain := range domains {
		domainField := fmt.Sprintf("%s[%d]", field, index)
		if !validDomain(domain) {
			add(diag.Errorf("ci.invalid_domain", domainField,
				"must be a lowercase DNS host name of at most %d bytes, such as \"www.example.com\", with no scheme, port, path or wildcard",
				MaxDomainBytes))
			continue
		}
		if previous, duplicate := seen[domain]; duplicate {
			add(diag.Errorf("ci.duplicate_domain", domainField, "duplicates %s[%d]", field, previous))
			continue
		}
		seen[domain] = index
	}
}

// validDomain reports a lowercase DNS host name of two labels or more, each
// label of 1 to 63 letters, digits or inner hyphens, the last one starting
// with a letter.
func validDomain(domain string) bool {
	if domain == "" || len(domain) > MaxDomainBytes {
		return false
	}
	labels := strings.Split(domain, ".")
	if len(labels) < 2 {
		return false
	}
	for _, label := range labels {
		if !domainLabelPattern.MatchString(label) {
			return false
		}
	}
	// The top-level label starts with a letter, as every top-level domain
	// does, which refuses an IP address literal such as 10.0.0.1: a domain
	// names a host, not an address.
	last := labels[len(labels)-1]
	return last[0] >= 'a' && last[0] <= 'z'
}

// everyWorkload stands for the selection of an environment that declares no
// workload rule: it selects every workload.
const everyWorkload = "*"

// InheritedDomainWarnings warns when two environments may serve the same host
// without saying so: each selects the same workloads, by the same selector or
// by declaring no rule, and neither sets domains, so both keep the artifact's
// runtime.ingress.domains. Validate cannot refuse it, because the artifact's
// domains are not in this document; a validating command that reads the
// workspace reports it. Selectors are compared as written, a project id with
// or without its leading slash, so a tag and a path naming one project are
// not matched.
func InheritedDomainWarnings(document Document) []diag.Diagnostic {
	inheriting := map[string]map[string]int{}
	for _, name := range sortedMapKeys(document.Envs) {
		environment := document.Envs[name]
		selections := map[string]int{}
		if len(environment.Workloads) == 0 {
			selections[everyWorkload] = -1
		}
		for index, workload := range environment.Workloads {
			if _, set := workload.DomainOverride(); set {
				continue
			}
			for _, selector := range workload.Select {
				key := strings.TrimPrefix(selector, "/")
				if _, seen := selections[key]; !seen {
					selections[key] = index
				}
			}
		}
		inheriting[name] = selections
	}
	var findings []diag.Diagnostic
	names := sortedMapKeys(inheriting)
	for first, name := range names {
		for _, other := range names[first+1:] {
			shared := sharedSelections(inheriting[name], inheriting[other])
			for _, selection := range shared {
				field := "envs." + other
				if index, named := inheriting[other][selection]; named && index >= 0 {
					field = fmt.Sprintf("envs.%s.workloads[%d]", other, index)
				}
				findings = append(findings, diag.Warningf("ci.inherited_domains_shared", field,
					"the environments %q and %q both select %s and set no domains, so both serve the artifact's runtime.ingress.domains; set domains on one of them, [] for no custom domain",
					name, other, describeSelection(selection)))
			}
		}
	}
	return findings
}

// sharedSelections lists, in order, the selections two environments share. An
// environment that selects every workload shares each selection of the other.
func sharedSelections(left, right map[string]int) []string {
	_, leftAll := left[everyWorkload]
	_, rightAll := right[everyWorkload]
	shared := map[string]struct{}{}
	for selection := range left {
		if _, both := right[selection]; both || rightAll {
			shared[selection] = struct{}{}
		}
	}
	for selection := range right {
		if leftAll {
			shared[selection] = struct{}{}
		}
	}
	return sortedMapKeys(shared)
}

func describeSelection(selection string) string {
	if selection == everyWorkload {
		return "every workload"
	}
	return fmt.Sprintf("%q", selection)
}

func validateEnvironment(add func(diag.Diagnostic), field string, environment Environment) {
	validateEnvChannel(add, field+".channel", environment.Channel)
	validateAccess(add, field+".access", environment.Access)
	validateConstraints(add, field+".constraints", environment.Constraints)
	validateRollout(add, field+".rollout", environment.Rollout)
	validateVariants(add, field+".variants", environment)
	if len(environment.Workloads) > MaxWorkloads {
		add(diag.Errorf("ci.too_many_entries", field+".workloads",
			"has %d entries; maximum is %d", len(environment.Workloads), MaxWorkloads))
	}
	for index, workload := range environment.Workloads {
		workloadField := fmt.Sprintf("%s.workloads[%d]", field, index)
		validateSelectors(add, workloadField+".select", workload.Select)
		validateEnvChannel(add, workloadField+".channel", workload.Channel)
		validateConstraints(add, workloadField+".constraints", workload.Constraints)
		validateRollout(add, workloadField+".rollout", workload.Rollout)
		if domains, set := workload.DomainOverride(); set {
			validateDomains(add, workloadField+".domains", domains)
		}
	}
}

func validateAccess(add func(diag.Diagnostic), field, access string) {
	if access == "" || access == AccessPublic || access == AccessMembers {
		return
	}
	add(diag.Errorf("ci.invalid_access", field, "must be %q, the default, or %q", AccessPublic, AccessMembers))
}

// validateVariants checks each variant's channel, then refuses a variant that
// can match a channel another variant, the main channel or a workload rule of
// the same environment follows: that channel would be followed twice, once
// with the environment's domains and once as an instance that claims none.
func validateVariants(add func(diag.Diagnostic), field string, environment Environment) {
	variants := environment.Variants
	names := sortedMapKeys(variants)
	valid := make([]string, 0, len(names))
	for _, name := range names {
		channelField := field + "." + name + ".channel"
		channel := variants[name].Channel
		switch {
		case channel == "":
			add(diag.Errorf("ci.required", channelField, "field is required"))
		case !validVariantChannel(channel):
			add(diag.Errorf("ci.invalid_channel", channelField,
				"must match the portable channel alphabet %s, or be a non-empty prefix in that alphabet followed by one trailing %s, as in \"pr-%s\"",
				channelPattern, VariantChannelWildcard, VariantChannelWildcard))
		default:
			valid = append(valid, name)
		}
	}
	for _, name := range valid {
		variant := variants[name]
		if variant.Matches(environment.Channel) {
			add(diag.Errorf("ci.variant_overlap", field+"."+name+".channel",
				"channel %q matches the environment's main channel %q; a variant routes another channel beside it",
				variant.Channel, environment.Channel))
		}
		for index, workload := range environment.Workloads {
			if variant.Matches(workload.Channel) {
				add(diag.Errorf("ci.variant_overlap", field+"."+name+".channel",
					"channel %q matches channel %q of workloads[%d]; a variant routes another channel beside it",
					variant.Channel, workload.Channel, index))
			}
		}
	}
	for left := 0; left < len(valid); left++ {
		for right := left + 1; right < len(valid); right++ {
			first, second := variants[valid[left]], variants[valid[right]]
			if variantsOverlap(first, second) {
				add(diag.Errorf("ci.variant_overlap", field+"."+valid[right]+".channel",
					"channel %q can match the same channel as variant %q (%q); one channel is one variant instance",
					second.Channel, valid[left], first.Channel))
			}
		}
	}
}

// validVariantChannel accepts a portable channel name, or a non-empty prefix
// followed by one trailing wildcard whose instances are portable channels.
func validVariantChannel(channel string) bool {
	prefix, pattern := strings.CutSuffix(channel, VariantChannelWildcard)
	if !pattern {
		return channelPattern.MatchString(channel)
	}
	if prefix == "" || strings.Contains(prefix, VariantChannelWildcard) {
		return false
	}
	// The shortest instance adds one character to the prefix.
	return channelPattern.MatchString(prefix + "0")
}

// variantsOverlap reports whether some channel is an instance of both
// variants: two equal names, a name the other's pattern matches, or two
// patterns one of whose prefixes extends the other.
func variantsOverlap(first, second Variant) bool {
	switch {
	case !first.IsPattern() && !second.IsPattern():
		return first.Channel == second.Channel
	case !first.IsPattern():
		return second.Matches(first.Channel)
	case !second.IsPattern():
		return first.Matches(second.Channel)
	}
	left := strings.TrimSuffix(first.Channel, VariantChannelWildcard)
	right := strings.TrimSuffix(second.Channel, VariantChannelWildcard)
	return strings.HasPrefix(left, right) || strings.HasPrefix(right, left)
}

func validateEnvChannel(add func(diag.Diagnostic), field, channel string) {
	if channel == "" {
		return
	}
	if !channelPattern.MatchString(channel) {
		add(diag.Errorf("ci.invalid_channel", field, "must match the portable channel alphabet %s", channelPattern))
	}
}

func validateConstraints(add func(diag.Diagnostic), field string, constraints map[string]any) {
	approval, present := constraints["approval"]
	if !present {
		return
	}
	if value, ok := approval.(string); !ok || value != "manual" {
		add(diag.Errorf("ci.invalid_constraint", field+".approval", "must be \"manual\" when present"))
	}
}

func validateRollout(add func(diag.Diagnostic), field string, rollout *Rollout) {
	if rollout == nil {
		return
	}
	if _, ok := rolloutStrategies[rollout.Strategy]; !ok {
		add(diag.Errorf("ci.invalid_rollout", field+".strategy", "must be progressive or all-at-once"))
	}
	validateRolloutSteps(add, field, rollout.Steps)
	if rollout.Advance != "" && rollout.Advance != "manual" {
		if _, err := time.ParseDuration(rollout.Advance); err != nil {
			add(diag.Errorf("ci.invalid_rollout", field+".advance", "must be \"manual\" or a Go duration"))
		}
	}
}

func validateRolloutSteps(add func(diag.Diagnostic), field string, steps []int) {
	if len(steps) == 0 {
		return
	}
	previous := 0
	for index, step := range steps {
		if step < 1 || step > 100 || step <= previous {
			add(diag.Errorf("ci.invalid_rollout", fmt.Sprintf("%s.steps[%d]", field, index),
				"steps must ascend strictly within 1..100"))
			return
		}
		previous = step
	}
	if steps[len(steps)-1] != 100 {
		add(diag.Errorf("ci.invalid_rollout", field+".steps", "the last step must be 100"))
	}
}

func validateSelectors(add func(diag.Diagnostic), field string, selectors Selectors) {
	if len(selectors) == 0 {
		add(diag.Errorf("ci.required", field, "must name at least one selector"))
		return
	}
	for index, selector := range selectors {
		if !validSelector(selector) {
			add(diag.Errorf("ci.invalid_selector", fmt.Sprintf("%s[%d]", field, index),
				"must be tag:<tag>, group:<group>, scope:<path>, or a project id"))
		}
	}
}

func validateVisibility(add func(diag.Diagnostic), field, value string) {
	if value == "" {
		return
	}
	if _, ok := visibilityLevels[value]; !ok {
		add(diag.Errorf("ci.invalid_visibility", field, "must be internal, private, or public"))
	}
}

// ValidateTaskReferences resolves the document's command names against the
// workspace graph's known job vocabulary. known maps accepted spellings to
// canonical identities.
func ValidateTaskReferences(document Document, known map[string]string) []diag.Diagnostic {
	var findings []diag.Diagnostic
	for index, command := range document.Commands {
		canonical, exists := known[command.Name]
		if !exists || canonical == "" {
			findings = append(findings, diag.Errorf(
				"ci.unknown_task", fmt.Sprintf("commands[%d]", index),
				"command %q is not present in the workspace graph", command.Name,
			))
		}
	}
	return findings
}

func validChannelName(channel string, allowPlaceholder bool) bool {
	rendered := channel
	if strings.Contains(channel, PullRequestNumberPlaceholder) {
		if !allowPlaceholder || strings.Count(channel, PullRequestNumberPlaceholder) != 1 {
			return false
		}
		rendered = strings.Replace(channel, PullRequestNumberPlaceholder, "1", 1)
	}
	if strings.ContainsAny(rendered, "{}") {
		return false
	}
	return channelPattern.MatchString(rendered)
}

func validSelector(selector string) bool {
	if strings.TrimSpace(selector) != selector || selector == "" {
		return false
	}
	for _, prefix := range selectorPrefixes {
		if strings.HasPrefix(selector, prefix) {
			return strings.TrimSpace(strings.TrimPrefix(selector, prefix)) == strings.TrimPrefix(selector, prefix) &&
				strings.TrimPrefix(selector, prefix) != ""
		}
	}
	return projectIDPattern.MatchString(selector) && !containsDotSegment(selector)
}

func containsDotSegment(value string) bool {
	for _, segment := range strings.Split(strings.TrimPrefix(value, "/"), "/") {
		if segment == "." || segment == ".." || segment == "" {
			return true
		}
	}
	return false
}

func sortedMapKeys[V any](values map[string]V) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
