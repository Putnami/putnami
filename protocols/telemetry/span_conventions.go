package telemetry

import (
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Sub-resource span conventions. Every runtime records the sub-resources a
// request uses (a database query, batch, copy or transaction, an outbound HTTP
// request, an object storage operation, an event publish) as spans with the
// names, kinds, attributes and statuses these builders return, so the Go and
// TypeScript producers and the trace page agree on one shape. The attribute
// names follow the OpenTelemetry semantic conventions for databases, HTTP
// clients and messaging where they exist; storage, which they do not cover,
// and the transaction outcome use the putnami. namespace.
//
// The cases are committed in fixtures/conventions/database-spans.json,
// http-client-spans.json, storage-spans.json and publish-spans.json, which
// the TypeScript runtime reads in its tests; span_conventions_test.go keeps
// these builders equal to those files. A runtime test can pass a span it
// exported through SpanShapeOf and CheckSubResourceSpan.

// Attribute keys of the sub-resource spans.
const (
	AttrDBSystemName         = "db.system.name"
	AttrDBNamespace          = "db.namespace"
	AttrDBOperationName      = "db.operation.name"
	AttrDBCollectionName     = "db.collection.name"
	AttrDBQueryText          = "db.query.text"
	AttrDBQuerySummary       = "db.query.summary"
	AttrDBOperationBatchSize = "db.operation.batch.size"
	AttrDBReturnedRows       = "db.response.returned_rows"
	AttrDBResponseStatusCode = "db.response.status_code"
	// AttrDBTransactionOutcome is DBTransactionCommit or DBTransactionRollback.
	AttrDBTransactionOutcome = "putnami.db.transaction.outcome"

	AttrServerAddress = "server.address"
	AttrServerPort    = "server.port"
	AttrErrorType     = "error.type"

	AttrHTTPRequestMethod         = "http.request.method"
	AttrHTTPRequestMethodOriginal = "http.request.method_original"
	AttrHTTPResponseStatusCode    = "http.response.status_code"
	AttrURLFull                   = "url.full"

	AttrStorageSystem     = "putnami.storage.system"
	AttrStorageBucket     = "putnami.storage.bucket"
	AttrStorageOperation  = "putnami.storage.operation"
	AttrStorageObjectKey  = "putnami.storage.object.key"
	AttrStorageObjectSize = "putnami.storage.object.size"

	AttrMessagingSystem        = "messaging.system"
	AttrMessagingOperationType = "messaging.operation.type"
)

// Fixed values of the sub-resource spans.
const (
	// DBSystemPostgreSQL is the db.system.name of PostgreSQL.
	DBSystemPostgreSQL = "postgresql"
	// DBOperationBatch names a batch, alone or before the operation all its
	// statements share.
	DBOperationBatch = "BATCH"
	// DBTransactionSpanName is the name of a transaction span.
	DBTransactionSpanName = "transaction"
	DBTransactionCommit   = "commit"
	DBTransactionRollback = "rollback"
	// DBFailureMessage is the status message of a failed database span.
	DBFailureMessage = "db.operation_failed"

	// HTTPMethodOther replaces a method outside HTTPClientKnownMethods.
	HTTPMethodOther = "_OTHER"
	// HTTPClientFailureMessage is the status message of a failed HTTP client span.
	HTTPClientFailureMessage = "http.request_failed"

	// StorageFailureMessage is the status message of a failed storage span.
	StorageFailureMessage = "storage.operation_failed"

	// MessagingOperationPublish is the messaging.operation.name of a publish.
	MessagingOperationPublish = "publish"
	// MessagingOperationTypeSend is the messaging.operation.type of a publish.
	MessagingOperationTypeSend = "send"
	// PublishSpanNamePrefix starts the name of a publish span.
	PublishSpanNamePrefix = "publish "
	// PublishFailureMessage is the status message of a failed publish span.
	PublishFailureMessage = "events.publish_failed"

	// ErrorTypeOther is the error.type of a failure no other value names.
	ErrorTypeOther = "_OTHER"

	// MaxQueryTextLength bounds db.query.text, in Unicode code points.
	MaxQueryTextLength = 2048
	// MaxURLFullLength bounds url.full, in Unicode code points.
	MaxURLFullLength = 2048
	// MaxObjectKeyLength bounds putnami.storage.object.key, in Unicode code points.
	MaxObjectKeyLength = 512
	// MaxAttributeLength bounds every other string attribute, in Unicode code points.
	MaxAttributeLength = 256
	// TruncationMarker ends a value cut to its bound.
	TruncationMarker = "…"
)

// HTTPClientKnownMethods are the http.request.method values kept as they are;
// matching is case-sensitive, as the OpenTelemetry HTTP conventions say.
func HTTPClientKnownMethods() []string {
	return []string{"CONNECT", "DELETE", "GET", "HEAD", "OPTIONS", "PATCH", "POST", "PUT", "QUERY", "TRACE"}
}

// StorageOperations are the values of putnami.storage.operation.
func StorageOperations() []string {
	return []string{"copy", "delete", "exists", "get", "list", "put", "stat"}
}

// StorageSystems are the values of putnami.storage.system.
func StorageSystems() []string {
	return []string{"azure_blob", "file", "gcs", "memory", "other", "s3"}
}

// TransportErrorTypes are the error.type values of a failure that has no
// status code of its own: no SQLSTATE, no HTTP response.
func TransportErrorTypes() []string {
	return []string{"canceled", "connection", "timeout", ErrorTypeOther}
}

// StorageErrorTypes are the error.type values of a failed storage operation.
func StorageErrorTypes() []string {
	return []string{"already_exists", "canceled", "connection", "not_found", "permission_denied", "timeout", ErrorTypeOther}
}

// MessagingSystemOf returns the messaging.system of an event transport kind:
// the OpenTelemetry value when one exists, the Putnami event server's own
// value, else the kind itself.
func MessagingSystemOf(transport string) string {
	switch transport {
	case "pubsub":
		return "gcp_pubsub"
	case "eventserver":
		return "putnami_eventserver"
	}
	return transport
}

// SpanShape is what a convention pins of a span: its name, its kind, its
// attributes, each a string or an int64, and its status. An unset status is
// nil.
type SpanShape struct {
	Name       string         `json:"name"`
	Kind       SpanKind       `json:"kind"`
	Attributes map[string]any `json:"attributes"`
	Status     *SpanStatus    `json:"status,omitempty"`
}

func failed(message, errorType string) *SpanStatus {
	if errorType == "" {
		return nil
	}
	return &SpanStatus{Code: StatusError, Message: message}
}

// ---------------------------------------------------------------------------
// Database

// DatabaseOperation describes a query, a batch or a copy.
type DatabaseOperation struct {
	// System is db.system.name, DBSystemPostgreSQL by default.
	System    string `json:"system,omitempty"`
	Namespace string `json:"namespace,omitempty"`
	// Statements holds the statement as the driver receives it, with its
	// placeholders; a batch holds one per queued statement.
	Statements []string `json:"statements"`
	// Batch marks a batch; a batch of one statement is a single operation.
	Batch bool `json:"batch,omitempty"`
	// Operation and Collection are the db.operation.name and the
	// db.collection.name the caller knows, such as a query builder; they are
	// never read from the statement, as the OpenTelemetry conventions ask
	// for a database whose query can touch several tables.
	Operation     string `json:"operation,omitempty"`
	Collection    string `json:"collection,omitempty"`
	ReturnedRows  *int64 `json:"returnedRows,omitempty"`
	ServerAddress string `json:"serverAddress,omitempty"`
	ServerPort    int    `json:"serverPort,omitempty"`
	// ErrorType is empty on success, the SQLSTATE the server returned, or one
	// of TransportErrorTypes.
	ErrorType string `json:"errorType,omitempty"`
}

// DatabaseSpan returns the span of a query, a batch or a copy: kind client,
// named after its db.query.summary, "<operation> <collection>", or the system
// without one. The summary takes the caller's operation and collection, else
// the ones SummarizeQuery reads from the statement; a batch's summary starts
// with BATCH.
func DatabaseSpan(op DatabaseOperation) SpanShape {
	system := op.System
	if system == "" {
		system = DBSystemPostgreSQL
	}
	attrs := map[string]any{AttrDBSystemName: system}
	if op.Namespace != "" {
		attrs[AttrDBNamespace] = TruncateCodePoints(op.Namespace, MaxAttributeLength)
	}
	batch := op.Batch && len(op.Statements) > 1
	operation, collection, text := summarizeStatements(op.Statements, batch)
	if op.Operation != "" {
		operation = op.Operation
		if batch && !strings.HasPrefix(operation, DBOperationBatch+" ") {
			operation = DBOperationBatch + " " + op.Operation
		}
		attrs[AttrDBOperationName] = TruncateCodePoints(operation, MaxAttributeLength)
	}
	if op.Collection != "" {
		attrs[AttrDBCollectionName] = TruncateCodePoints(op.Collection, MaxAttributeLength)
		collection = op.Collection
	}
	summary := TruncateCodePoints(joinSummary(operation, collection), MaxAttributeLength)
	if summary != "" {
		attrs[AttrDBQuerySummary] = summary
	}
	if text != "" {
		attrs[AttrDBQueryText] = text
	}
	if batch {
		attrs[AttrDBOperationBatchSize] = int64(len(op.Statements))
	}
	if op.ReturnedRows != nil && op.ErrorType == "" {
		attrs[AttrDBReturnedRows] = *op.ReturnedRows
	}
	addServer(attrs, op.ServerAddress, op.ServerPort)
	if op.ErrorType != "" {
		attrs[AttrErrorType] = op.ErrorType
		if isSQLState(op.ErrorType) {
			attrs[AttrDBResponseStatusCode] = op.ErrorType
		}
	}
	name := summary
	if name == "" {
		name = system
	}
	return SpanShape{
		Name:       name,
		Kind:       SpanKindClient,
		Attributes: attrs,
		Status:     failed(DBFailureMessage, op.ErrorType),
	}
}

func joinSummary(operation, collection string) string {
	switch {
	case operation != "" && collection != "":
		return operation + " " + collection
	case operation != "":
		return operation
	default:
		return collection
	}
}

func addServer(attrs map[string]any, address string, port int) {
	if address != "" {
		attrs[AttrServerAddress] = TruncateCodePoints(address, MaxAttributeLength)
		if port > 0 {
			attrs[AttrServerPort] = int64(port)
		}
	}
}

// summarizeStatements returns the operation, the collection and the
// db.query.text of one statement or of a batch. A batch's operation is
// "BATCH <operation>" when every statement shares one, else "BATCH"; its
// collection is set when every statement shares one; its text joins its
// distinct sanitized statements with "; ".
func summarizeStatements(statements []string, batch bool) (string, string, string) {
	if !batch {
		if len(statements) == 0 {
			return "", "", ""
		}
		text := SanitizeQueryText(statements[0])
		operation, collection := SummarizeQuery(text)
		return operation, collection, text
	}
	var texts []string
	seen := map[string]bool{}
	sharedOperation, sharedCollection := "", ""
	for i, statement := range statements {
		text := SanitizeQueryText(statement)
		operation, collection := SummarizeQuery(text)
		if i == 0 {
			sharedOperation, sharedCollection = operation, collection
		} else {
			if operation != sharedOperation {
				sharedOperation = ""
			}
			if collection != sharedCollection {
				sharedCollection = ""
			}
		}
		if text != "" && !seen[text] {
			seen[text] = true
			texts = append(texts, text)
		}
	}
	operation := DBOperationBatch
	if sharedOperation != "" {
		operation += " " + sharedOperation
	}
	return operation, sharedCollection, truncateQueryText(strings.Join(texts, "; "))
}

// DatabaseTransaction describes a transaction, from BEGIN to its COMMIT or
// ROLLBACK.
type DatabaseTransaction struct {
	System        string `json:"system,omitempty"`
	Namespace     string `json:"namespace,omitempty"`
	ServerAddress string `json:"serverAddress,omitempty"`
	ServerPort    int    `json:"serverPort,omitempty"`
	// Outcome is DBTransactionCommit or DBTransactionRollback.
	Outcome string `json:"outcome"`
	// ErrorType is empty when the work and the commit succeeded, even on a
	// rollback the caller asked for.
	ErrorType string `json:"errorType,omitempty"`
}

// DatabaseTransactionSpan returns the span of a transaction: kind internal,
// named DBTransactionSpanName, the parent of the spans of its queries. BEGIN,
// COMMIT and ROLLBACK make no span of their own.
func DatabaseTransactionSpan(tx DatabaseTransaction) SpanShape {
	system := tx.System
	if system == "" {
		system = DBSystemPostgreSQL
	}
	attrs := map[string]any{AttrDBSystemName: system, AttrDBTransactionOutcome: tx.Outcome}
	if tx.Namespace != "" {
		attrs[AttrDBNamespace] = TruncateCodePoints(tx.Namespace, MaxAttributeLength)
	}
	addServer(attrs, tx.ServerAddress, tx.ServerPort)
	if tx.ErrorType != "" {
		attrs[AttrErrorType] = tx.ErrorType
		if isSQLState(tx.ErrorType) {
			attrs[AttrDBResponseStatusCode] = tx.ErrorType
		}
	}
	return SpanShape{
		Name:       DBTransactionSpanName,
		Kind:       SpanKindInternal,
		Attributes: attrs,
		Status:     failed(DBFailureMessage, tx.ErrorType),
	}
}

func isSQLState(value string) bool {
	if len(value) != 5 {
		return false
	}
	for i := 0; i < len(value); i++ {
		c := value[i]
		if (c < '0' || c > '9') && (c < 'A' || c > 'Z') {
			return false
		}
	}
	return true
}

// ---------------------------------------------------------------------------
// Outbound HTTP

// HTTPClientRequest describes an outbound HTTP request.
type HTTPClientRequest struct {
	Method string `json:"method"`
	// URL is the absolute URL as the caller handed it to the HTTP client: the
	// string a TypeScript caller passes to fetch, or the one a Go caller
	// passes to http.NewRequest, never a serialization the client or the
	// platform makes of it, which can differ between runtimes for a
	// non-ASCII host, an IPv6 address or dot segments. A runtime that holds
	// only a parsed URL passes its serialization, and records the same value
	// as the other runtime only for a URL that serialization keeps as it is.
	URL string `json:"url"`
	// StatusCode is the response status, 0 without a response.
	StatusCode int `json:"statusCode,omitempty"`
	// ErrorType is one of TransportErrorTypes on a transport failure, before
	// a response or after one under 400, as when the body read is canceled.
	ErrorType string `json:"errorType,omitempty"`
}

// HTTPClientSpan returns the span of an outbound HTTP request: kind client,
// named "<method> <server.address>", or "HTTP <server.address>" for a method
// outside HTTPClientKnownMethods. A status of 400 or more is an error whose
// error.type is the status; a transport failure, before or after a response
// under 400, is an error whose error.type is one of TransportErrorTypes. A
// URL RedactURL does not record leaves out url.full, server.address and
// server.port, and the span is named after the method alone.
func HTTPClientSpan(req HTTPClientRequest) SpanShape {
	attrs := map[string]any{}
	method := req.Method
	namePrefix := method
	if !slices.Contains(HTTPClientKnownMethods(), method) {
		attrs[AttrHTTPRequestMethodOriginal] = TruncateCodePoints(method, MaxAttributeLength)
		method = HTTPMethodOther
		namePrefix = "HTTP"
	}
	attrs[AttrHTTPRequestMethod] = method
	target := parseHTTPTarget(req.URL)
	name := namePrefix
	if target.ok {
		attrs[AttrServerAddress] = target.host
		attrs[AttrServerPort] = int64(target.port)
		attrs[AttrURLFull] = target.redacted
		name += " " + target.host
	}
	errorType := req.ErrorType
	if req.StatusCode > 0 {
		attrs[AttrHTTPResponseStatusCode] = int64(req.StatusCode)
		if req.StatusCode >= 400 {
			errorType = strconv.Itoa(req.StatusCode)
		}
	}
	if errorType != "" {
		attrs[AttrErrorType] = errorType
	}
	return SpanShape{
		Name:       name,
		Kind:       SpanKindClient,
		Attributes: attrs,
		Status:     failed(HTTPClientFailureMessage, errorType),
	}
}

// RedactURL returns the url.full of an absolute http or https URL, read as a
// string rather than through a URL parser, so every runtime computes the same
// value from the string the caller handed to the client (see
// HTTPClientRequest.URL for a runtime that holds only a parsed URL):
//
//   - a URL holding a byte up to 0x20 (a space or an ASCII control
//     character) or DEL is not recorded; other characters are kept;
//   - the scheme ends at the first "://" and must be http or https, in any
//     case;
//   - the query string and the fragment, from the first ? or #, are dropped;
//   - the authority ends at the first / or \, and the credentials, up to its
//     last @, are dropped;
//   - the host is a bracketed IPv6 address, recorded in server.address
//     without its brackets, or what precedes the last colon;
//   - the port, when present, is one to five ASCII digits whose value is
//     from 1 to 65535, written back in decimal without leading zeros;
//   - the scheme and the host are lowercased in ASCII only, with no punycode,
//     IPv6 or path normalization;
//   - the port is kept only when it is not the scheme's default, 80 or 443,
//     and an empty path becomes /.
//
// The value is cut to MaxURLFullLength code points. RedactURL returns "" for
// any other URL.
func RedactURL(raw string) string {
	return parseHTTPTarget(raw).redacted
}

type httpTarget struct {
	ok       bool
	host     string
	port     int
	redacted string
}

func parseHTTPTarget(raw string) httpTarget {
	for i := 0; i < len(raw); i++ {
		if raw[i] <= 0x20 || raw[i] == 0x7f {
			return httpTarget{}
		}
	}
	schemeEnd := strings.Index(raw, "://")
	if schemeEnd <= 0 {
		return httpTarget{}
	}
	scheme := asciiLower(raw[:schemeEnd])
	defaultPort := 0
	switch scheme {
	case "http":
		defaultPort = 80
	case "https":
		defaultPort = 443
	default:
		return httpTarget{}
	}
	rest := raw[schemeEnd+3:]
	if cut := strings.IndexAny(rest, "?#"); cut >= 0 {
		rest = rest[:cut]
	}
	authority, path := rest, "/"
	if slash := strings.IndexAny(rest, "/\\"); slash >= 0 {
		authority, path = rest[:slash], rest[slash:]
	}
	if at := strings.LastIndexByte(authority, '@'); at >= 0 {
		authority = authority[at+1:]
	}
	host, portText, bracketed := authority, "", false
	if strings.HasPrefix(authority, "[") {
		closing := strings.IndexByte(authority, ']')
		if closing < 0 {
			return httpTarget{}
		}
		host, bracketed = authority[1:closing], true
		after := authority[closing+1:]
		if after != "" {
			if !strings.HasPrefix(after, ":") {
				return httpTarget{}
			}
			portText = after[1:]
		}
	} else if colon := strings.LastIndexByte(authority, ':'); colon >= 0 {
		host, portText = authority[:colon], authority[colon+1:]
	}
	host = asciiLower(host)
	if host == "" {
		return httpTarget{}
	}
	port := defaultPort
	if portText != "" || strings.HasSuffix(authority, ":") {
		if portText == "" || len(portText) > 5 || strings.Trim(portText, "0123456789") != "" {
			return httpTarget{}
		}
		parsed, _ := strconv.Atoi(portText)
		if parsed < 1 || parsed > 65535 {
			return httpTarget{}
		}
		port = parsed
	}
	hostPart := host
	if bracketed {
		hostPart = "[" + host + "]"
	}
	if port != defaultPort {
		hostPart += ":" + strconv.Itoa(port)
	}
	return httpTarget{
		ok:       true,
		host:     TruncateCodePoints(host, MaxAttributeLength),
		port:     port,
		redacted: TruncateCodePoints(scheme+"://"+hostPart+path, MaxURLFullLength),
	}
}

// asciiLower lowercases the ASCII letters of value and leaves every other
// character as it is.
func asciiLower(value string) string {
	b := []byte(value)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + ('a' - 'A')
		}
	}
	return string(b)
}

// ---------------------------------------------------------------------------
// Storage

// StorageOperation describes an object storage operation.
type StorageOperation struct {
	// System is one of StorageSystems.
	System string `json:"system"`
	Bucket string `json:"bucket"`
	// Operation is one of StorageOperations.
	Operation string `json:"operation"`
	// Key is the object key; a copy gives its destination, a list none.
	Key string `json:"key,omitempty"`
	// Size is the object's size in bytes: sent by a put, read by a get or a
	// stat.
	Size *int64 `json:"size,omitempty"`
	// ErrorType is one of StorageErrorTypes on failure.
	ErrorType string `json:"errorType,omitempty"`
}

// StorageSpan returns the span of an object storage operation: kind client,
// named "<operation> <bucket>". The key is recorded only when
// StorageObjectKey accepts it.
func StorageSpan(op StorageOperation) SpanShape {
	bucket := TruncateCodePoints(op.Bucket, MaxAttributeLength)
	attrs := map[string]any{
		AttrStorageSystem:    op.System,
		AttrStorageBucket:    bucket,
		AttrStorageOperation: op.Operation,
	}
	if key, ok := StorageObjectKey(op.Key); ok {
		attrs[AttrStorageObjectKey] = key
	}
	if op.Size != nil && op.ErrorType == "" {
		attrs[AttrStorageObjectSize] = *op.Size
	}
	if op.ErrorType != "" {
		attrs[AttrErrorType] = op.ErrorType
	}
	return SpanShape{
		Name:       op.Operation + " " + bucket,
		Kind:       SpanKindClient,
		Attributes: attrs,
		Status:     failed(StorageFailureMessage, op.ErrorType),
	}
}

// credentialMarkers are the case-insensitive substrings that make a key
// segment look like it carries a credential.
var credentialMarkers = []string{
	"apikey", "api_key", "api-key", "credential", "passwd", "password",
	"private_key", "private-key", "secret", "signature", "token", "x-amz-", "x-goog-",
}

// CredentialMarkers returns the substrings that keep an object key out of a
// span.
func CredentialMarkers() []string {
	return append([]string(nil), credentialMarkers...)
}

// StorageObjectKey returns the putnami.storage.object.key of a key, cut to
// MaxObjectKeyLength code points, and false when the key must not be
// recorded: empty, or holding a ?, a #, a control character (C0, DEL, C1, a
// line or paragraph separator), or a segment
// between slashes that holds one of CredentialMarkers, in any case.
func StorageObjectKey(key string) (string, bool) {
	if key == "" || strings.ContainsAny(key, "?#") || hasControl(key) {
		return "", false
	}
	for segment := range strings.SplitSeq(strings.ToLower(key), "/") {
		for _, marker := range credentialMarkers {
			if strings.Contains(segment, marker) {
				return "", false
			}
		}
	}
	return TruncateCodePoints(key, MaxObjectKeyLength), true
}

// hasControl reports a C0 or C1 control character, DEL, or a line or
// paragraph separator.
func hasControl(value string) bool {
	for _, r := range value {
		if r < 0x20 || (r >= 0x7f && r <= 0x9f) || r == 0x2028 || r == 0x2029 {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// Event publish

// PublishOperation describes an event publish.
type PublishOperation struct {
	// System is messaging.system, from MessagingSystemOf; empty when unknown.
	System    string `json:"system,omitempty"`
	Topic     string `json:"topic"`
	MessageID string `json:"messageId,omitempty"`
	// ErrorType is one of TransportErrorTypes on failure, never the
	// transport's own error text.
	ErrorType string `json:"errorType,omitempty"`
}

// PublishSpan returns the span of an event publish: kind producer, named
// "publish <topic>". The traceparent the event attributes carry, as
// WriteEventTraceAttributes writes it, names this span.
func PublishSpan(op PublishOperation) SpanShape {
	topic := TruncateCodePoints(op.Topic, MaxAttributeLength)
	attrs := map[string]any{
		AttrMessagingOperation:     MessagingOperationPublish,
		AttrMessagingOperationType: MessagingOperationTypeSend,
		AttrMessagingDestination:   topic,
	}
	if op.System != "" {
		attrs[AttrMessagingSystem] = op.System
	}
	if op.MessageID != "" && op.ErrorType == "" {
		attrs[AttrMessagingMessageID] = TruncateCodePoints(op.MessageID, MaxAttributeLength)
	}
	if op.ErrorType != "" {
		attrs[AttrErrorType] = op.ErrorType
	}
	return SpanShape{
		Name:       PublishSpanNamePrefix + topic,
		Kind:       SpanKindProducer,
		Attributes: attrs,
		Status:     failed(PublishFailureMessage, op.ErrorType),
	}
}

// ---------------------------------------------------------------------------
// Bounds

// TruncateCodePoints returns value when it holds at most limit Unicode code
// points, else its first limit-1 code points followed by TruncationMarker.
func TruncateCodePoints(value string, limit int) string {
	if utf8.RuneCountInString(value) <= limit {
		return value
	}
	var b strings.Builder
	n := 0
	for _, r := range value {
		if n == limit-1 {
			break
		}
		b.WriteRune(r)
		n++
	}
	b.WriteString(TruncationMarker)
	return b.String()
}
