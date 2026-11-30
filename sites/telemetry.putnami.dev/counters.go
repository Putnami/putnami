package main

import (
	"context"
	"strconv"
	"strings"
	"sync"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	telemetry "go.putnami.dev/protocol/telemetry"
	cliusage "go.putnami.dev/protocol/telemetry/cliusage"
)

// Emitter receives the sanitized CLI-usage records of one accepted request.
// Emit must never block the request path, allocate without bound, or surface
// an error: an unauthenticated caller gets an identical 202 whatever happens
// to the records.
type Emitter interface {
	Emit(resourceLogs []telemetry.ResourceLogs)
}

// meterName is the instrumentation scope of the CLI-usage counters.
const meterName = "telemetry.putnami.dev/cli-usage"

// The counters, one per question, each fed by one event. A multi-valued field
// of an event, the commands or the flags of a session start, gets a counter of
// its own, so no attribute set is a product of lists.
const (
	// MetricSessionStarts counts session starts by run context and run shape.
	MetricSessionStarts = "cli.session.starts"
	// MetricCommands counts each command a session start names.
	MetricCommands = "cli.commands"
	// MetricFlags counts each flag a session start sets.
	MetricFlags = "cli.flags"
	// MetricSessionEnds counts session ends by run context, outcome, duration
	// range, and whether the run is the machine's first of its UTC week and
	// month: summing the ends that say so counts active machines.
	MetricSessionEnds = "cli.session.ends"
	// MetricPlatforms counts session ends by CLI version, OS and architecture.
	MetricPlatforms = "cli.platforms"
	// MetricFirstRuns counts the first-run outcomes of init and serve by
	// command and success.
	MetricFirstRuns = "cli.first_runs"
)

// Counter attribute keys besides the cliusage attribute keys they reuse.
const (
	attrCommand = "command"
	attrFlag    = "flag"
	attrOutcome = "outcome"
)

// outcomeSuccess is the outcome of a successful session end; a failed one
// takes its error category.
const outcomeSuccess = "success"

// seriesLimit bounds the attribute sets one counter keeps. Every attribute is
// a closed value, but their product across a counter is large: an anonymous
// sender must not grow the number of series the collector stores.
const seriesLimit = 2000

// attrOverflow marks the one attribute set a counter adds to once it keeps
// seriesLimit sets, as the OpenTelemetry SDKs name it.
const attrOverflow = "otel.metric.overflow"

// sizeRange is one fixed range of a run-shape count: values from min up to
// the next range's min belong to key.
type sizeRange struct {
	min int64
	key string
}

// The fixed ranges project counts, job counts and session durations fold
// into. No exact value reaches a counter.
var (
	projectRanges = []sizeRange{
		{0, "0"}, {1, "1"}, {2, "2-5"}, {6, "6-20"},
		{21, "21-50"}, {51, "51-100"}, {101, "101-500"}, {501, "501+"},
	}
	jobRanges = []sizeRange{
		{0, "0"}, {1, "1"}, {2, "2-5"}, {6, "6-20"},
		{21, "21-100"}, {101, "101-500"}, {501, "501-2000"}, {2001, "2001+"},
	}
	durationRanges = []sizeRange{
		{0, "0-1s"}, {1_000, "1-5s"}, {5_000, "5-30s"}, {30_000, "30s-2m"},
		{120_000, "2-10m"}, {600_000, "10-30m"}, {1_800_000, "30m+"},
	}
)

// flagKeys are the presence-only flags of a session start, keyed by the flag
// name without its "flag." prefix. A flag counts once per session that set
// it; an absent or false flag adds nothing.
var flagKeys = []struct{ attr, key string }{
	{cliusage.AttrFlagImpacted, "impacted"},
	{cliusage.AttrFlagCoverage, "coverage"},
	{cliusage.AttrFlagOutput, "output"},
	{cliusage.AttrFlagNoCache, "no-cache"},
	{cliusage.AttrFlagProjects, "projects"},
	{cliusage.AttrFlagWatch, "watch"},
}

// cliCounters adds each sanitized CLI-usage record to OTel counters. It keeps
// no record: the counters are its only state, and the platform's collector
// stores them.
type cliCounters struct {
	sessionStarts *boundedCounter
	commands      *boundedCounter
	flags         *boundedCounter
	sessionEnds   *boundedCounter
	platforms     *boundedCounter
	firstRuns     *boundedCounter
}

// newCLICounters creates the counters on meter.
func newCLICounters(meter metric.Meter) (*cliCounters, error) {
	counters := &cliCounters{}
	for _, c := range []struct {
		target      **boundedCounter
		name        string
		description string
	}{
		{&counters.sessionStarts, MetricSessionStarts, "CLI session starts by run context and run shape"},
		{&counters.commands, MetricCommands, "Commands CLI session starts name"},
		{&counters.flags, MetricFlags, "Flags CLI session starts set"},
		{&counters.sessionEnds, MetricSessionEnds, "CLI session ends by run context, outcome, duration and first run of the UTC week and month"},
		{&counters.platforms, MetricPlatforms, "CLI session ends by CLI version, OS and architecture"},
		{&counters.firstRuns, MetricFirstRuns, "First runs of init and serve on a machine by command and success"},
	} {
		counter, err := meter.Int64Counter(c.name, metric.WithDescription(c.description))
		if err != nil {
			return nil, err
		}
		*c.target = newBoundedCounter(counter, seriesLimit)
	}
	return counters, nil
}

// Emit adds every record of resourceLogs to the counters. The records are
// already sanitized: every attribute is a closed value of the vocabulary.
func (c *cliCounters) Emit(resourceLogs []telemetry.ResourceLogs) {
	ctx := context.Background()
	for _, rl := range resourceLogs {
		for _, sl := range rl.ScopeLogs {
			for _, record := range sl.LogRecords {
				c.add(ctx, record)
			}
		}
	}
}

func (c *cliCounters) add(ctx context.Context, record telemetry.LogRecord) {
	attrs := make(map[string]telemetry.AnyValue, len(record.Attributes))
	for _, kv := range record.Attributes {
		attrs[kv.Key] = kv.Value
	}
	event, _ := stringAttr(attrs, cliusage.AttrEventName)
	runContext := runContextAttrs(attrs)

	switch event {
	case cliusage.EventSessionStart:
		var shape []attribute.KeyValue
		if n, ok := intAttr(attrs, cliusage.AttrProjects); ok {
			shape = append(shape, attribute.String(cliusage.AttrProjects, rangeKey(projectRanges, n)))
		}
		if n, ok := intAttr(attrs, cliusage.AttrJobs); ok {
			shape = append(shape, attribute.String(cliusage.AttrJobs, rangeKey(jobRanges, n)))
		}
		c.sessionStarts.add(ctx, with(runContext, shape...)...)
		if commands, ok := stringAttr(attrs, cliusage.AttrCommands); ok && commands != "" {
			for _, command := range strings.Split(commands, ",") {
				c.commands.add(ctx, with(runContext, attribute.String(attrCommand, command))...)
			}
		}
		for _, flag := range flagKeys {
			if set, ok := boolAttr(attrs, flag.attr); ok && set {
				c.flags.add(ctx, with(runContext, attribute.String(attrFlag, flag.key))...)
			}
		}
	case cliusage.EventSessionEnd:
		firstRuns := firstRunAttrs(attrs)
		var end []attribute.KeyValue
		if success, ok := boolAttr(attrs, cliusage.AttrSuccess); ok {
			outcome := outcomeSuccess
			if !success {
				outcome, _ = stringAttr(attrs, cliusage.AttrErrorCategory)
			}
			end = append(end, attribute.String(attrOutcome, outcome))
		}
		if ms, ok := intAttr(attrs, cliusage.AttrDuration); ok {
			end = append(end, attribute.String(cliusage.AttrDuration, rangeKey(durationRanges, ms)))
		}
		c.sessionEnds.add(ctx, with(with(runContext, firstRuns...), end...)...)

		var platform []attribute.KeyValue
		for _, key := range []string{cliusage.AttrCLIVersion, cliusage.AttrOS, cliusage.AttrArch} {
			if value, ok := stringAttr(attrs, key); ok {
				platform = append(platform, attribute.String(key, value))
			}
		}
		c.platforms.add(ctx, with(firstRuns, platform...)...)
	case cliusage.EventFirstRunOutcome:
		// A first run is counted by its command and its outcome only: the
		// envelope belongs to the session counters.
		command, hasCommand := stringAttr(attrs, cliusage.AttrCommand)
		success, hasSuccess := boolAttr(attrs, cliusage.AttrSuccess)
		if hasCommand && hasSuccess {
			c.firstRuns.add(ctx, attribute.String(attrCommand, command), attribute.Bool(cliusage.AttrSuccess, success))
		}
	}
}

// with returns a new slice that holds base, then extra: a counter's set never
// shares the array of another.
func with(base []attribute.KeyValue, extra ...attribute.KeyValue) []attribute.KeyValue {
	out := make([]attribute.KeyValue, 0, len(base)+len(extra))
	out = append(out, base...)
	return append(out, extra...)
}

// runContextAttrs are the attributes every counter of a session carries: ci
// and agent when the record has them, and interactive. A record of a released
// CLI that predates ci and agent counts without them.
func runContextAttrs(attrs map[string]telemetry.AnyValue) []attribute.KeyValue {
	var out []attribute.KeyValue
	for _, key := range []string{cliusage.AttrCI, cliusage.AttrAgent} {
		if value, ok := stringAttr(attrs, key); ok {
			out = append(out, attribute.String(key, value))
		}
	}
	if interactive, ok := boolAttr(attrs, cliusage.AttrInteractive); ok {
		out = append(out, attribute.Bool(cliusage.AttrInteractive, interactive))
	}
	return out
}

// firstRunAttrs are firstOfWeek and firstOfMonth when the record has them.
func firstRunAttrs(attrs map[string]telemetry.AnyValue) []attribute.KeyValue {
	var out []attribute.KeyValue
	for _, key := range []string{cliusage.AttrFirstOfWeek, cliusage.AttrFirstOfMonth} {
		if value, ok := boolAttr(attrs, key); ok {
			out = append(out, attribute.Bool(key, value))
		}
	}
	return out
}

// rangeKey returns the key of the range n falls into. A negative value is
// clamped into the first range: the sanitizer accepts any int64, and dropping
// the value would make the range totals disagree with the session count.
func rangeKey(ranges []sizeRange, n int64) string {
	key := ranges[0].key
	for _, r := range ranges {
		if n < r.min {
			break
		}
		key = r.key
	}
	return key
}

func stringAttr(attrs map[string]telemetry.AnyValue, key string) (string, bool) {
	value, ok := attrs[key]
	if !ok || value.StringValue == nil {
		return "", false
	}
	return *value.StringValue, true
}

func boolAttr(attrs map[string]telemetry.AnyValue, key string) (bool, bool) {
	value, ok := attrs[key]
	if !ok || value.BoolValue == nil {
		return false, false
	}
	return *value.BoolValue, true
}

func intAttr(attrs map[string]telemetry.AnyValue, key string) (int64, bool) {
	value, ok := attrs[key]
	if !ok || value.IntValue == nil {
		return 0, false
	}
	n, err := strconv.ParseInt(strings.TrimSpace(*value.IntValue), 10, 64)
	if err != nil {
		return 0, false
	}
	return n, true
}

// boundedCounter is an Int64Counter that keeps at most limit attribute sets.
// A set past the bound adds to the one overflow set instead.
type boundedCounter struct {
	counter metric.Int64Counter
	limit   int

	mu   sync.Mutex
	seen map[attribute.Distinct]struct{}
}

var overflowSet = attribute.NewSet(attribute.Bool(attrOverflow, true))

func newBoundedCounter(counter metric.Int64Counter, limit int) *boundedCounter {
	return &boundedCounter{counter: counter, limit: limit, seen: make(map[attribute.Distinct]struct{})}
}

// add adds one to the attribute set of attrs, or to the overflow set when the
// counter already keeps limit other sets.
func (b *boundedCounter) add(ctx context.Context, attrs ...attribute.KeyValue) {
	set := attribute.NewSet(attrs...)
	key := set.Equivalent()
	b.mu.Lock()
	_, known := b.seen[key]
	if !known && len(b.seen) < b.limit {
		b.seen[key] = struct{}{}
		known = true
	}
	b.mu.Unlock()
	if !known {
		set = overflowSet
	}
	b.counter.Add(ctx, 1, metric.WithAttributeSet(set))
}
