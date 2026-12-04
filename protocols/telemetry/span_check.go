package telemetry

import (
	"maps"
	"slices"
	"strconv"
	"unicode/utf8"
)

// Rules a sub-resource span can break, as CheckSubResourceSpan reports them.
const (
	SpanRuleFamily               = "family"
	SpanRuleKind                 = "kind"
	SpanRuleName                 = "name"
	SpanRuleAttributeMissing     = "attribute-missing"
	SpanRuleAttributeUnknown     = "attribute-unknown"
	SpanRuleAttributeType        = "attribute-type"
	SpanRuleAttributeValue       = "attribute-value"
	SpanRuleAttributeTooLong     = "attribute-too-long"
	SpanRuleQueryTextNotRedacted = "query-text-not-sanitized"
	SpanRuleURLNotRedacted       = "url-not-redacted"
	SpanRuleObjectKeyNotAllowed  = "object-key-not-allowed"
	SpanRuleStatus               = "status"
)

// SpanRules returns every rule CheckSubResourceSpan reports.
func SpanRules() []string {
	return []string{
		SpanRuleFamily, SpanRuleKind, SpanRuleName, SpanRuleAttributeMissing,
		SpanRuleAttributeUnknown, SpanRuleAttributeType, SpanRuleAttributeValue,
		SpanRuleAttributeTooLong, SpanRuleQueryTextNotRedacted, SpanRuleURLNotRedacted,
		SpanRuleObjectKeyNotAllowed, SpanRuleStatus,
	}
}

// SpanViolation is one rule a span breaks, and the attribute it concerns, if
// any.
type SpanViolation struct {
	Rule      string `json:"rule"`
	Attribute string `json:"attribute,omitempty"`
}

// Families of sub-resource spans.
const (
	SpanFamilyDatabase    = "database"
	SpanFamilyTransaction = "transaction"
	SpanFamilyHTTPClient  = "http-client"
	SpanFamilyStorage     = "storage"
	SpanFamilyPublish     = "publish"
)

// SubResourceSpanFamily returns the family of a span by its attributes, or ""
// when it is no sub-resource span.
func SubResourceSpanFamily(span SpanShape) string {
	has := func(key string) bool { _, ok := span.Attributes[key]; return ok }
	switch {
	case has(AttrDBTransactionOutcome) || (has(AttrDBSystemName) && span.Name == DBTransactionSpanName && span.Kind == SpanKindInternal):
		return SpanFamilyTransaction
	case has(AttrDBSystemName):
		return SpanFamilyDatabase
	case has(AttrHTTPRequestMethod):
		return SpanFamilyHTTPClient
	case has(AttrStorageSystem):
		return SpanFamilyStorage
	case has(AttrMessagingOperationType) || span.Attributes[AttrMessagingOperation] == MessagingOperationPublish:
		return SpanFamilyPublish
	}
	return ""
}

type familyRules struct {
	kind     SpanKind
	required []string
	optional []string
	ints     []string
	message  string
}

var spanFamilies = map[string]familyRules{
	SpanFamilyDatabase: {
		kind:     SpanKindClient,
		required: []string{AttrDBSystemName},
		optional: []string{AttrDBNamespace, AttrDBOperationName, AttrDBCollectionName, AttrDBQuerySummary, AttrDBQueryText, AttrDBOperationBatchSize, AttrDBReturnedRows, AttrServerAddress, AttrServerPort, AttrErrorType, AttrDBResponseStatusCode},
		ints:     []string{AttrDBOperationBatchSize, AttrDBReturnedRows, AttrServerPort},
		message:  DBFailureMessage,
	},
	SpanFamilyTransaction: {
		kind:     SpanKindInternal,
		required: []string{AttrDBSystemName, AttrDBTransactionOutcome},
		optional: []string{AttrDBNamespace, AttrServerAddress, AttrServerPort, AttrErrorType, AttrDBResponseStatusCode},
		ints:     []string{AttrServerPort},
		message:  DBFailureMessage,
	},
	SpanFamilyHTTPClient: {
		kind:     SpanKindClient,
		required: []string{AttrHTTPRequestMethod},
		optional: []string{AttrServerAddress, AttrServerPort, AttrURLFull, AttrHTTPRequestMethodOriginal, AttrHTTPResponseStatusCode, AttrErrorType},
		ints:     []string{AttrServerPort, AttrHTTPResponseStatusCode},
		message:  HTTPClientFailureMessage,
	},
	SpanFamilyStorage: {
		kind:     SpanKindClient,
		required: []string{AttrStorageSystem, AttrStorageBucket, AttrStorageOperation},
		optional: []string{AttrStorageObjectKey, AttrStorageObjectSize, AttrErrorType},
		ints:     []string{AttrStorageObjectSize},
		message:  StorageFailureMessage,
	},
	SpanFamilyPublish: {
		kind:     SpanKindProducer,
		required: []string{AttrMessagingOperation, AttrMessagingOperationType, AttrMessagingDestination},
		optional: []string{AttrMessagingSystem, AttrMessagingMessageID, AttrErrorType},
		message:  PublishFailureMessage,
	},
}

// CheckSubResourceSpan returns the rules a span breaks against its family's
// convention, in attribute order, or nothing when it conforms.
func CheckSubResourceSpan(span SpanShape) []SpanViolation {
	family := SubResourceSpanFamily(span)
	rules, ok := spanFamilies[family]
	if !ok {
		return []SpanViolation{{Rule: SpanRuleFamily}}
	}
	var violations []SpanViolation
	add := func(rule, attribute string) {
		violations = append(violations, SpanViolation{Rule: rule, Attribute: attribute})
	}
	if span.Kind != rules.kind {
		add(SpanRuleKind, "")
	}
	for _, key := range rules.required {
		if _, ok := span.Attributes[key]; !ok {
			add(SpanRuleAttributeMissing, key)
		}
	}
	str := map[string]string{}
	num := map[string]int64{}
	for _, key := range slices.Sorted(maps.Keys(span.Attributes)) {
		value := span.Attributes[key]
		if !slices.Contains(rules.required, key) && !slices.Contains(rules.optional, key) {
			add(SpanRuleAttributeUnknown, key)
			continue
		}
		if slices.Contains(rules.ints, key) {
			n, ok := value.(int64)
			if !ok || n < 0 {
				add(SpanRuleAttributeType, key)
				continue
			}
			num[key] = n
			continue
		}
		text, ok := value.(string)
		if !ok || text == "" {
			add(SpanRuleAttributeType, key)
			continue
		}
		limit := MaxAttributeLength
		switch key {
		case AttrDBQueryText:
			limit = MaxQueryTextLength
		case AttrURLFull:
			limit = MaxURLFullLength
		case AttrStorageObjectKey:
			limit = MaxObjectKeyLength
		}
		if utf8.RuneCountInString(text) > limit {
			add(SpanRuleAttributeTooLong, key)
			continue
		}
		str[key] = text
	}
	violations = append(violations, checkFamily(family, span, str, num)...)
	violations = append(violations, checkStatus(span, str[AttrErrorType], rules.message)...)
	return violations
}

func checkFamily(family string, span SpanShape, str map[string]string, num map[string]int64) []SpanViolation {
	var violations []SpanViolation
	add := func(rule, attribute string) {
		violations = append(violations, SpanViolation{Rule: rule, Attribute: attribute})
	}
	errorType := str[AttrErrorType]
	switch family {
	case SpanFamilyDatabase, SpanFamilyTransaction:
		if text, ok := str[AttrDBQueryText]; ok && SanitizeQueryText(text) != text {
			add(SpanRuleQueryTextNotRedacted, AttrDBQueryText)
		}
		if errorType != "" && !isSQLState(errorType) && !slices.Contains(TransportErrorTypes(), errorType) {
			add(SpanRuleAttributeValue, AttrErrorType)
		}
		if code, ok := str[AttrDBResponseStatusCode]; ok && (code != errorType || !isSQLState(code)) {
			add(SpanRuleAttributeValue, AttrDBResponseStatusCode)
		}
		if _, ok := str[AttrDBResponseStatusCode]; !ok && isSQLState(errorType) {
			add(SpanRuleAttributeMissing, AttrDBResponseStatusCode)
		}
		if family == SpanFamilyTransaction {
			if outcome, ok := str[AttrDBTransactionOutcome]; ok && outcome != DBTransactionCommit && outcome != DBTransactionRollback {
				add(SpanRuleAttributeValue, AttrDBTransactionOutcome)
			}
			if span.Name != DBTransactionSpanName {
				add(SpanRuleName, "")
			}
		} else {
			want := str[AttrDBQuerySummary]
			if want == "" {
				want = str[AttrDBSystemName]
			}
			if span.Name != want {
				add(SpanRuleName, "")
			}
			if size, ok := num[AttrDBOperationBatchSize]; ok && size < 2 {
				add(SpanRuleAttributeValue, AttrDBOperationBatchSize)
			}
		}
	case SpanFamilyHTTPClient:
		method := str[AttrHTTPRequestMethod]
		_, original := str[AttrHTTPRequestMethodOriginal]
		prefix := method
		switch {
		case method == HTTPMethodOther:
			prefix = "HTTP"
			if !original {
				add(SpanRuleAttributeMissing, AttrHTTPRequestMethodOriginal)
			}
		case !slices.Contains(HTTPClientKnownMethods(), method):
			add(SpanRuleAttributeValue, AttrHTTPRequestMethod)
		case original:
			add(SpanRuleAttributeUnknown, AttrHTTPRequestMethodOriginal)
		}
		url, hasURL := str[AttrURLFull]
		_, hasAddress := str[AttrServerAddress]
		_, hasPort := num[AttrServerPort]
		switch {
		case hasURL:
			target := parseHTTPTarget(url)
			if !target.ok || target.redacted != url {
				add(SpanRuleURLNotRedacted, AttrURLFull)
			} else if target.host != str[AttrServerAddress] || int64(target.port) != num[AttrServerPort] {
				add(SpanRuleAttributeValue, AttrServerAddress)
			}
		case hasAddress || hasPort:
			// The address comes from the recorded URL, never without it.
			add(SpanRuleAttributeMissing, AttrURLFull)
		}
		name := prefix
		if hasAddress {
			name += " " + str[AttrServerAddress]
		}
		if span.Name != name {
			add(SpanRuleName, "")
		}
		status, hasStatus := num[AttrHTTPResponseStatusCode]
		switch {
		case hasStatus && status >= 400:
			if errorType != strconv.FormatInt(status, 10) {
				add(SpanRuleAttributeValue, AttrErrorType)
			}
		case errorType != "" && !slices.Contains(TransportErrorTypes(), errorType):
			add(SpanRuleAttributeValue, AttrErrorType)
		}
	case SpanFamilyStorage:
		if system, ok := str[AttrStorageSystem]; ok && !slices.Contains(StorageSystems(), system) {
			add(SpanRuleAttributeValue, AttrStorageSystem)
		}
		if operation, ok := str[AttrStorageOperation]; ok && !slices.Contains(StorageOperations(), operation) {
			add(SpanRuleAttributeValue, AttrStorageOperation)
		}
		if key, ok := str[AttrStorageObjectKey]; ok {
			if recorded, allowed := StorageObjectKey(key); !allowed || recorded != key {
				add(SpanRuleObjectKeyNotAllowed, AttrStorageObjectKey)
			}
		}
		if errorType != "" && !slices.Contains(StorageErrorTypes(), errorType) {
			add(SpanRuleAttributeValue, AttrErrorType)
		}
		if span.Name != str[AttrStorageOperation]+" "+str[AttrStorageBucket] {
			add(SpanRuleName, "")
		}
	case SpanFamilyPublish:
		if value, ok := str[AttrMessagingOperation]; ok && value != MessagingOperationPublish {
			add(SpanRuleAttributeValue, AttrMessagingOperation)
		}
		if value, ok := str[AttrMessagingOperationType]; ok && value != MessagingOperationTypeSend {
			add(SpanRuleAttributeValue, AttrMessagingOperationType)
		}
		if span.Name != PublishSpanNamePrefix+str[AttrMessagingDestination] {
			add(SpanRuleName, "")
		}
		if errorType != "" && !slices.Contains(TransportErrorTypes(), errorType) {
			add(SpanRuleAttributeValue, AttrErrorType)
		}
	}
	return violations
}

// checkStatus holds a span to its status: unset without error.type; with it,
// status error and the family's fixed message, never an error's own text.
func checkStatus(span SpanShape, errorType, message string) []SpanViolation {
	if errorType == "" {
		if span.Status != nil && (span.Status.Code != StatusUnset || span.Status.Message != "") {
			return []SpanViolation{{Rule: SpanRuleStatus}}
		}
		return nil
	}
	if span.Status == nil || span.Status.Code != StatusError || span.Status.Message != message {
		return []SpanViolation{{Rule: SpanRuleStatus}}
	}
	return nil
}

// SpanShapeOf returns the shape of an exported OTLP span, so a runtime test
// can check it with CheckSubResourceSpan: string and integer attributes keep
// their value, a boolean or a double keeps its Go value, which no convention
// accepts.
func SpanShapeOf(span Span) SpanShape {
	attrs := make(map[string]any, len(span.Attributes))
	for _, kv := range span.Attributes {
		switch {
		case kv.Value.StringValue != nil:
			attrs[kv.Key] = *kv.Value.StringValue
		case kv.Value.IntValue != nil:
			n, err := strconv.ParseInt(*kv.Value.IntValue, 10, 64)
			if err != nil {
				attrs[kv.Key] = *kv.Value.IntValue
			} else {
				attrs[kv.Key] = n
			}
		case kv.Value.BoolValue != nil:
			attrs[kv.Key] = *kv.Value.BoolValue
		case kv.Value.DoubleValue != nil:
			attrs[kv.Key] = *kv.Value.DoubleValue
		default:
			attrs[kv.Key] = nil
		}
	}
	shape := SpanShape{Name: span.Name, Kind: span.Kind, Attributes: attrs}
	if span.Status != nil && (span.Status.Code != StatusUnset || span.Status.Message != "") {
		status := *span.Status
		shape.Status = &status
	}
	return shape
}
