package database

import (
	"context"
	stderrors "errors"
	"io"
	"net"
	"strings"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"go.putnami.dev/errors"
	otlp "go.putnami.dev/protocol/telemetry"
)

// Database spans. When the context of a query carries a sampled span, the
// physical pool's pgx tracer records the query, the batch or the copy as a
// span of the protocols/telemetry database convention, the child of that span;
// WithTx and the request unit of work record each transaction they begin as a
// transaction span, which parents the spans of the queries sent on it. The
// spans start on the tracer provider of their parent span, so the package needs
// no telemetry plugin of its own and records nothing in a process that traces
// nothing. An unsampled or absent span costs one context lookup per query and
// allocates nothing. The query logs, QueryObserver and TxObserver are
// independent of the spans and unchanged by them.

// spanInstrumentation is the instrumentation scope of the database spans.
const spanInstrumentation = "go.putnami.dev/database"

// sampledSpan returns the span of ctx when it is recording a sampled trace.
func sampledSpan(ctx context.Context) (trace.Span, bool) {
	span := trace.SpanFromContext(ctx)
	if !span.SpanContext().IsSampled() || !span.IsRecording() {
		return nil, false
	}
	return span, true
}

// spanTarget is what every span of one physical pool says of its database.
type spanTarget struct {
	namespace string
	address   string
	port      int
}

// newSpanTarget reads the database name and the network address of a
// connection config. A Unix socket records no server.address.
func newSpanTarget(cfg *pgx.ConnConfig) spanTarget {
	if cfg == nil {
		return spanTarget{}
	}
	target := spanTarget{namespace: cfg.Database}
	if cfg.Host != "" && !isUnixSocket(cfg.Host) {
		target.address = cfg.Host
		target.port = int(cfg.Port)
	}
	return target
}

// spanTracer is the pgx tracer of a physical pool: it records a database span
// per query, batch and copy whose context carries a sampled span.
type spanTracer struct {
	target spanTarget
}

var (
	_ pgx.QueryTracer    = (*spanTracer)(nil)
	_ pgx.BatchTracer    = (*spanTracer)(nil)
	_ pgx.CopyFromTracer = (*spanTracer)(nil)
)

// pendingSpanKey keys the operation a tracer start hands to its end.
type pendingSpanKey struct{}

// untracedKey marks a context whose statements record no span: the
// connection preparation the framework runs on acquire.
type untracedKey struct{}

// withoutSpans returns ctx marked so its statements record no span.
func withoutSpans(ctx context.Context) context.Context {
	return context.WithValue(ctx, untracedKey{}, true)
}

// pendingSpan is an operation started on a sampled trace, recorded as a span
// when it ends.
type pendingSpan struct {
	parent     trace.Span
	start      time.Time
	statements []string
	batch      bool
	// err is the first error a statement of a batch reported.
	err error
	// ended marks an operation already recorded: pgx ends a batch that fails
	// early from SendBatch and again from its results' Close.
	ended bool
}

// begin returns ctx carrying the pending operation of statements, or ctx
// unchanged when it records no span.
func (t *spanTracer) begin(ctx context.Context, tx trace.Span, statements []string, batch bool) context.Context {
	parent, ok := sampledSpan(ctx)
	if !ok {
		return ctx
	}
	if ctx.Value(untracedKey{}) != nil {
		return ctx
	}
	// A query sent on a transaction the framework traces is the child of the
	// transaction span, wherever its context came from: the queries of a
	// request unit of work carry the request's context.
	if tx != nil {
		parent = tx
	}
	return context.WithValue(ctx, pendingSpanKey{}, &pendingSpan{
		parent:     parent,
		start:      time.Now(),
		statements: statements,
		batch:      batch,
	})
}

// end records the pending operation of ctx, if any.
func (t *spanTracer) end(ctx context.Context, tag pgconn.CommandTag, err error) {
	pending, ok := ctx.Value(pendingSpanKey{}).(*pendingSpan)
	if !ok || pending.ended {
		return
	}
	pending.ended = true
	if err == nil {
		err = pending.err
	}
	op := otlp.DatabaseOperation{
		System:        otlp.DBSystemPostgreSQL,
		Namespace:     t.target.namespace,
		Statements:    pending.statements,
		Batch:         pending.batch,
		ServerAddress: t.target.address,
		ServerPort:    t.target.port,
		ErrorType:     spanErrorType(err),
	}
	if err == nil && tag.Select() {
		rows := tag.RowsAffected()
		op.ReturnedRows = &rows
	}
	recordSpan(pending.parent, otlp.DatabaseSpan(op), pending.start, time.Now())
}

// TraceQueryStart implements pgx.QueryTracer. Statements that control a
// transaction record no span: the transaction span stands for them.
func (t *spanTracer) TraceQueryStart(ctx context.Context, conn *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if _, ok := sampledSpan(ctx); !ok || isTransactionControl(data.SQL) {
		return ctx
	}
	return t.begin(ctx, transactionSpanOf(conn), []string{data.SQL}, false)
}

// TraceQueryEnd implements pgx.QueryTracer. A Query ends when its rows close.
func (t *spanTracer) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryEndData) {
	t.end(ctx, data.CommandTag, data.Err)
}

// TraceBatchStart implements pgx.BatchTracer.
func (t *spanTracer) TraceBatchStart(ctx context.Context, conn *pgx.Conn, data pgx.TraceBatchStartData) context.Context {
	if _, ok := sampledSpan(ctx); !ok || data.Batch == nil {
		return ctx
	}
	statements := make([]string, len(data.Batch.QueuedQueries))
	for i, queued := range data.Batch.QueuedQueries {
		statements[i] = queued.SQL
	}
	return t.begin(ctx, transactionSpanOf(conn), statements, true)
}

// TraceBatchQuery implements pgx.BatchTracer: it keeps the first error of the
// batch's statements.
func (t *spanTracer) TraceBatchQuery(ctx context.Context, _ *pgx.Conn, data pgx.TraceBatchQueryData) {
	if pending, ok := ctx.Value(pendingSpanKey{}).(*pendingSpan); ok && pending.err == nil {
		pending.err = data.Err
	}
}

// TraceBatchEnd implements pgx.BatchTracer. A batch ends when its results
// close.
func (t *spanTracer) TraceBatchEnd(ctx context.Context, _ *pgx.Conn, data pgx.TraceBatchEndData) {
	t.end(ctx, pgconn.CommandTag{}, data.Err)
}

// TraceCopyFromStart implements pgx.CopyFromTracer. The statement is the COPY
// pgx sends, without its binary format option.
func (t *spanTracer) TraceCopyFromStart(ctx context.Context, conn *pgx.Conn, data pgx.TraceCopyFromStartData) context.Context {
	if _, ok := sampledSpan(ctx); !ok {
		return ctx
	}
	return t.begin(ctx, transactionSpanOf(conn), []string{copyStatement(data.TableName, data.ColumnNames)}, false)
}

// TraceCopyFromEnd implements pgx.CopyFromTracer. A COPY FROM returns no
// rows, so its span has no db.response.returned_rows.
func (t *spanTracer) TraceCopyFromEnd(ctx context.Context, _ *pgx.Conn, data pgx.TraceCopyFromEndData) {
	t.end(ctx, pgconn.CommandTag{}, data.Err)
}

// copyStatement returns the COPY statement of a CopyFrom, each name quoted
// only when PostgreSQL would not read it unquoted.
func copyStatement(table pgx.Identifier, columns []string) string {
	names := make([]string, len(table))
	for i, part := range table {
		names[i] = spanIdentifier(part)
	}
	quoted := make([]string, len(columns))
	for i, column := range columns {
		quoted[i] = spanIdentifier(column)
	}
	return "COPY " + strings.Join(names, ".") + " (" + strings.Join(quoted, ", ") + ") FROM STDIN"
}

// spanIdentifier returns name as written when it is a lowercase identifier,
// else quoted.
func spanIdentifier(name string) string {
	plain := name != ""
	for i := 0; plain && i < len(name); i++ {
		c := name[i]
		plain = (c >= 'a' && c <= 'z') || c == '_' || (i > 0 && (c >= '0' && c <= '9' || c == '$'))
	}
	if plain {
		return name
	}
	return pgx.Identifier{name}.Sanitize()
}

// transactionControl are the first keywords of the statements that open,
// close or mark a transaction, which record no span of their own.
var transactionControl = []string{"BEGIN", "START", "COMMIT", "END", "ROLLBACK", "ABORT", "SAVEPOINT", "RELEASE"}

// isTransactionControl reports whether statement opens, closes or marks a
// transaction: its first keyword, past whitespace, is one of
// transactionControl.
func isTransactionControl(statement string) bool {
	statement = strings.TrimLeft(statement, " \t\r\n")
	end := 0
	for end < len(statement) && isKeywordByte(statement[end]) {
		end++
	}
	if end == 0 {
		return false
	}
	keyword := statement[:end]
	for _, control := range transactionControl {
		if strings.EqualFold(keyword, control) {
			return true
		}
	}
	return false
}

func isKeywordByte(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

// spanErrorType returns the error.type of a failed database operation: the
// SQLSTATE the server returned, or one of the convention's transport error
// types. A nil error and pgx.ErrNoRows, the not-found result of a QueryRow,
// return "".
func spanErrorType(err error) string {
	if err == nil || IsNoRows(err) {
		return ""
	}
	if code := pgErrorCode(err); code != "" {
		return code
	}
	var netErr net.Error
	var connectErr *pgconn.ConnectError
	switch {
	case stderrors.Is(err, context.Canceled):
		return "canceled"
	case stderrors.Is(err, context.DeadlineExceeded), pgconn.Timeout(err):
		return "timeout"
	case stderrors.As(err, &connectErr), stderrors.As(err, &netErr),
		stderrors.Is(err, io.EOF), stderrors.Is(err, io.ErrUnexpectedEOF),
		errors.GetCode(err) == CodeConnection:
		return "connection"
	}
	return otlp.ErrorTypeOther
}

// transactionErrorType returns the error.type of a transaction span from the
// classified rollback cause of its TxObservation (see txRollbackCause): empty
// on a commit and on a rollback the caller asked for, else the SQLSTATE or the
// transport error type of the failure, otherwise ErrorTypeOther.
func transactionErrorType(outcome TxOutcome, cause string) string {
	if outcome == TxOutcomeCommitted {
		return ""
	}
	switch cause {
	case "", "rollback-only", "explicit-rollback":
		return ""
	case "canceled", "timeout":
		return cause
	case string(CodeConnection):
		return "connection"
	}
	if isSQLStateCode(cause) {
		return cause
	}
	return otlp.ErrorTypeOther
}

// isSQLStateCode reports whether value has the shape of a SQLSTATE: five
// digits or uppercase letters.
func isSQLStateCode(value string) bool {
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

// recordSpan records shape as a finished span, the child of parent, on
// parent's tracer provider.
func recordSpan(parent trace.Span, shape otlp.SpanShape, start, end time.Time) {
	tracer := parent.TracerProvider().Tracer(spanInstrumentation)
	_, span := tracer.Start(
		trace.ContextWithSpan(context.Background(), parent),
		shape.Name,
		trace.WithTimestamp(start),
		trace.WithSpanKind(spanKind(shape.Kind)),
		trace.WithAttributes(spanAttributes(shape.Attributes)...),
	)
	if shape.Status != nil && shape.Status.Code == otlp.StatusError {
		span.SetStatus(codes.Error, shape.Status.Message)
	}
	span.End(trace.WithTimestamp(end))
}

// spanAttributes converts the attributes of a convention span, each a string or
// an int64.
func spanAttributes(attributes map[string]any) []attribute.KeyValue {
	kvs := make([]attribute.KeyValue, 0, len(attributes))
	for key, value := range attributes {
		switch v := value.(type) {
		case string:
			kvs = append(kvs, attribute.String(key, v))
		case int64:
			kvs = append(kvs, attribute.Int64(key, v))
		}
	}
	return kvs
}

func spanKind(kind otlp.SpanKind) trace.SpanKind {
	switch kind {
	case otlp.SpanKindClient:
		return trace.SpanKindClient
	case otlp.SpanKindServer:
		return trace.SpanKindServer
	case otlp.SpanKindProducer:
		return trace.SpanKindProducer
	case otlp.SpanKindConsumer:
		return trace.SpanKindConsumer
	}
	return trace.SpanKindInternal
}

// ---------------------------------------------------------------------------
// Transaction spans

// transactionSpanKey keys the holder of a connection's transaction span in its
// CustomData.
const transactionSpanKey = "putnami.database.transactionSpan"

// transactionSpanHolder holds the transaction span of the transaction a
// connection runs, nil between transactions. A connection keeps one holder for
// its lifetime, so the CustomData map is written once, by the goroutine that
// holds the connection; the span inside is swapped atomically.
type transactionSpanHolder struct {
	span atomic.Pointer[transactionSpan]
}

// connData returns the CustomData of conn, nil without a connection.
func connData(conn *pgx.Conn) map[string]any {
	if conn == nil || conn.PgConn() == nil {
		return nil
	}
	return conn.PgConn().CustomData()
}

// transactionSpanOf returns the span of the transaction conn runs, or nil.
func transactionSpanOf(conn *pgx.Conn) trace.Span {
	data := connData(conn)
	if data == nil {
		return nil
	}
	return transactionSpanFor(data, conn.PgConn().TxStatus())
}

// transactionSpanFor returns the span of the transaction the connection whose
// CustomData is data runs, or nil. A connection idle outside a transaction
// (status 'I'), such as one whose transaction the caller committed itself
// before the boundary, runs none, whatever its mark says.
func transactionSpanFor(data map[string]any, status byte) trace.Span {
	if status == 'I' {
		return nil
	}
	return transactionSpanIn(data)
}

// clearTransactionSpan takes an acquired connection out of any transaction
// span a previous holder left on it.
func clearTransactionSpan(data map[string]any) {
	if holder, ok := data[transactionSpanKey].(*transactionSpanHolder); ok {
		holder.span.Store(nil)
	}
}

// transactionSpanIn returns the span of the transaction the connection whose
// CustomData is data is marked with, or nil.
func transactionSpanIn(data map[string]any) trace.Span {
	holder, ok := data[transactionSpanKey].(*transactionSpanHolder)
	if !ok {
		return nil
	}
	if span := holder.span.Load(); span != nil {
		return span.span
	}
	return nil
}

// transactionSpan is the span of one transaction WithTx or a unit of work
// began, open from before its BEGIN to after its COMMIT or ROLLBACK.
type transactionSpan struct {
	span   trace.Span
	target spanTarget
	holder *transactionSpanHolder
	// failure is the error that failed the transaction, when the boundary
	// holds it: its error.type is then the one a query span would record.
	failure error
}

// startTransactionSpan starts the span of a transaction about to begin, the
// child of ctx's span, or returns nil when ctx's trace is not sampled.
func startTransactionSpan(ctx context.Context) *transactionSpan {
	parent, ok := sampledSpan(ctx)
	if !ok {
		return nil
	}
	tracer := parent.TracerProvider().Tracer(spanInstrumentation)
	_, span := tracer.Start(ctx, otlp.DBTransactionSpanName, trace.WithSpanKind(trace.SpanKindInternal))
	return &transactionSpan{span: span}
}

// attach marks tx's connection as running this transaction, so the spans of
// its queries are the children of s, and reads the connection's database.
func (s *transactionSpan) attach(tx pgx.Tx) {
	if s == nil || tx == nil {
		return
	}
	conn := tx.Conn()
	data := connData(conn)
	if data == nil {
		return
	}
	s.attachTo(data)
	s.target = newSpanTarget(conn.Config())
}

// attachTo marks the connection whose CustomData is data.
func (s *transactionSpan) attachTo(data map[string]any) {
	holder, ok := data[transactionSpanKey].(*transactionSpanHolder)
	if !ok {
		holder = &transactionSpanHolder{}
		data[transactionSpanKey] = holder
	}
	holder.span.Store(s)
	s.holder = holder
}

// detach ends the connection's mark before the transaction releases it, so a
// later holder of the connection records no span under this transaction.
func (s *transactionSpan) detach() {
	if s == nil || s.holder == nil {
		return
	}
	s.holder.span.CompareAndSwap(s, nil)
}

// fail keeps err as the error that failed the transaction.
func (s *transactionSpan) fail(err error) {
	if s != nil && s.failure == nil {
		s.failure = err
	}
}

// end records the transaction's outcome and ends its span.
func (s *transactionSpan) end(outcome TxOutcome, cause string) {
	if s == nil {
		return
	}
	s.detach()
	result := otlp.DBTransactionCommit
	if outcome != TxOutcomeCommitted {
		result = otlp.DBTransactionRollback
	}
	shape := otlp.DatabaseTransactionSpan(otlp.DatabaseTransaction{
		System:        otlp.DBSystemPostgreSQL,
		Namespace:     s.target.namespace,
		ServerAddress: s.target.address,
		ServerPort:    s.target.port,
		Outcome:       result,
		ErrorType:     s.errorType(outcome, cause),
	})
	s.span.SetAttributes(spanAttributes(shape.Attributes)...)
	if shape.Status != nil && shape.Status.Code == otlp.StatusError {
		s.span.SetStatus(codes.Error, shape.Status.Message)
	}
	s.span.End()
}

// errorType returns the error.type of the transaction: the one of the error
// that failed it when the boundary holds it, else the one of its classified
// rollback cause.
func (s *transactionSpan) errorType(outcome TxOutcome, cause string) string {
	errorType := transactionErrorType(outcome, cause)
	if errorType == "" || s.failure == nil {
		return errorType
	}
	if fromErr := spanErrorType(s.failure); fromErr != "" {
		return fromErr
	}
	return errorType
}
