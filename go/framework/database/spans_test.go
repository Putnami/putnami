package database

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"reflect"
	"strconv"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"go.opentelemetry.io/otel/attribute"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"go.putnami.dev/protocol/features/spectest"
	otlp "go.putnami.dev/protocol/telemetry"
)

const databaseSpansFixturePath = "../../../protocols/telemetry/fixtures/conventions/database-spans.json"

type databaseSpansFixture struct {
	Cases []struct {
		Name      string                 `json:"name"`
		Operation otlp.DatabaseOperation `json:"operation"`
		Span      otlp.SpanShape         `json:"span"`
	} `json:"cases"`
	Transactions []struct {
		Name        string                   `json:"name"`
		Transaction otlp.DatabaseTransaction `json:"transaction"`
		Span        otlp.SpanShape           `json:"span"`
	} `json:"transactions"`
}

func loadDatabaseSpansFixture(t *testing.T) databaseSpansFixture {
	t.Helper()
	data, err := os.ReadFile(databaseSpansFixturePath)
	if err != nil {
		t.Fatalf("read %s: %v", databaseSpansFixturePath, err)
	}
	var fixture databaseSpansFixture
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatalf("decode %s: %v", databaseSpansFixturePath, err)
	}
	// JSON numbers decode as float64; the convention's integers are int64.
	for i := range fixture.Cases {
		normalizeInts(fixture.Cases[i].Span.Attributes)
	}
	for i := range fixture.Transactions {
		normalizeInts(fixture.Transactions[i].Span.Attributes)
	}
	return fixture
}

func normalizeInts(attributes map[string]any) {
	for key, value := range attributes {
		if number, ok := value.(float64); ok {
			attributes[key] = int64(number)
		}
	}
}

// tracing is a sampled request span on an in-memory tracer provider.
type tracing struct {
	recorder *tracetest.SpanRecorder
	ctx      context.Context
	request  trace.Span
}

func newTracing(t *testing.T, sampler sdktrace.Sampler) tracing {
	t.Helper()
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSampler(sampler), sdktrace.WithSpanProcessor(recorder))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
	ctx, request := provider.Tracer("test").Start(context.Background(), "GET /v1/tasks")
	return tracing{recorder: recorder, ctx: ctx, request: request}
}

// databaseSpans returns the ended spans the database package recorded.
func (tr tracing) databaseSpans() []sdktrace.ReadOnlySpan {
	var spans []sdktrace.ReadOnlySpan
	for _, span := range tr.recorder.Ended() {
		if span.InstrumentationScope().Name == spanInstrumentation {
			spans = append(spans, span)
		}
	}
	return spans
}

// exported converts a recorded span the way the OTLP exporter writes it, then
// reads its shape back through the protocol.
func exported(span sdktrace.ReadOnlySpan) otlp.SpanShape {
	attrs := make([]otlp.KeyValue, 0, len(span.Attributes()))
	for _, kv := range span.Attributes() {
		value := otlp.AnyValue{}
		switch kv.Value.Type() {
		case attribute.STRING:
			s := kv.Value.AsString()
			value.StringValue = &s
		case attribute.INT64:
			s := strconv.FormatInt(kv.Value.AsInt64(), 10)
			value.IntValue = &s
		case attribute.BOOL:
			b := kv.Value.AsBool()
			value.BoolValue = &b
		case attribute.FLOAT64:
			f := kv.Value.AsFloat64()
			value.DoubleValue = &f
		}
		attrs = append(attrs, otlp.KeyValue{Key: string(kv.Key), Value: value})
	}
	kind := map[trace.SpanKind]otlp.SpanKind{
		trace.SpanKindInternal: otlp.SpanKindInternal,
		trace.SpanKindClient:   otlp.SpanKindClient,
	}[span.SpanKind()]
	out := otlp.Span{Name: span.Name(), Kind: kind, Attributes: attrs}
	if span.Status().Code == 1 { // codes.Error
		out.Status = &otlp.SpanStatus{Code: otlp.StatusError, Message: span.Status().Description}
	}
	return otlp.SpanShapeOf(out)
}

func assertConforms(t *testing.T, got, want otlp.SpanShape) {
	t.Helper()
	if violations := otlp.CheckSubResourceSpan(got); len(violations) != 0 {
		t.Errorf("span %q breaks the convention: %+v", got.Name, violations)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("span = %+v\nwant %+v", got, want)
	}
}

// fixtureError returns an error the driver would report for errorType.
func fixtureError(errorType string) error {
	switch errorType {
	case "":
		return nil
	case "timeout":
		return context.DeadlineExceeded
	case "canceled":
		return context.Canceled
	case "connection":
		return &pgconn.ConnectError{}
	}
	if isSQLStateCode(errorType) {
		return &pgconn.PgError{Code: errorType, Message: "secret value 'ada@example.com'"}
	}
	return errors.New("other")
}

// TestSpanTracer_RecordsTheConventionCases drives the pool's tracer with every
// fixture case the driver can produce — a query, a batch, a copy, its rows and
// its failure — and checks the exported span against the fixture and the
// convention.
func TestSpanTracer_RecordsTheConventionCases(t *testing.T) {
	spectest.Proves(t, "go/persistence-transactions", "query-and-transaction-spans", "a-query-records-one-span-of-the-convention")
	spectest.Proves(t, "go/persistence-transactions", "query-and-transaction-spans", "a-batch-and-a-copy-record-one-span-each")
	fixture := loadDatabaseSpansFixture(t)
	ran := 0
	for _, tc := range fixture.Cases {
		op := tc.Operation
		// The caller-given operation and collection come from a query
		// builder, which the pool's tracer is not.
		if op.Operation != "" || op.Collection != "" || (op.System != "" && op.System != otlp.DBSystemPostgreSQL) {
			continue
		}
		copyCase := !op.Batch && len(op.Statements) == 1 && len(op.Statements[0]) > 5 && op.Statements[0][:5] == "COPY "
		t.Run(tc.Name, func(t *testing.T) {
			tr := newTracing(t, sdktrace.AlwaysSample())
			tracer := &spanTracer{target: spanTarget{namespace: op.Namespace, address: op.ServerAddress, port: op.ServerPort}}
			err := fixtureError(op.ErrorType)
			switch {
			case copyCase:
				ctx := tracer.TraceCopyFromStart(tr.ctx, nil, pgx.TraceCopyFromStartData{TableName: pgx.Identifier{"tasks"}, ColumnNames: []string{"id", "title"}})
				tracer.TraceCopyFromEnd(ctx, nil, pgx.TraceCopyFromEndData{CommandTag: pgconn.NewCommandTag("COPY 2"), Err: err})
			case op.Batch:
				batch := &pgx.Batch{}
				for _, statement := range op.Statements {
					batch.Queue(statement)
				}
				ctx := tracer.TraceBatchStart(tr.ctx, nil, pgx.TraceBatchStartData{Batch: batch})
				for range op.Statements {
					tracer.TraceBatchQuery(ctx, nil, pgx.TraceBatchQueryData{Err: err})
				}
				tracer.TraceBatchEnd(ctx, nil, pgx.TraceBatchEndData{})
			default:
				tag := pgconn.NewCommandTag("UPDATE 1")
				if op.ReturnedRows != nil {
					tag = pgconn.NewCommandTag("SELECT " + strconv.FormatInt(*op.ReturnedRows, 10))
				}
				ctx := tracer.TraceQueryStart(tr.ctx, nil, pgx.TraceQueryStartData{SQL: op.Statements[0], Args: []any{"secret"}})
				tracer.TraceQueryEnd(ctx, nil, pgx.TraceQueryEndData{CommandTag: tag, Err: err})
			}
			spans := tr.databaseSpans()
			if len(spans) != 1 {
				t.Fatalf("recorded %d database spans, want 1", len(spans))
			}
			if spans[0].Parent().SpanID() != tr.request.SpanContext().SpanID() {
				t.Errorf("parent = %s, want the request span %s", spans[0].Parent().SpanID(), tr.request.SpanContext().SpanID())
			}
			assertConforms(t, exported(spans[0]), tc.Span)
		})
		ran++
	}
	if ran < 8 {
		t.Fatalf("ran %d fixture cases, want at least 8", ran)
	}
}

// TestSpanTracer_TransactionControlRecordsNoSpan pins that BEGIN, COMMIT,
// ROLLBACK and savepoints record no query span, and that the connection
// preparation records none either.
func TestSpanTracer_TransactionControlRecordsNoSpan(t *testing.T) {
	spectest.Proves(t, "go/persistence-transactions", "query-and-transaction-spans", "transaction-control-records-no-query-span")
	tr := newTracing(t, sdktrace.AlwaysSample())
	tracer := &spanTracer{}
	for _, statement := range []string{"begin", "begin isolation level serializable", "commit", "rollback", "savepoint sp_1", "release savepoint sp_1", "rollback to savepoint sp_1", "  START TRANSACTION", "END"} {
		ctx := tracer.TraceQueryStart(tr.ctx, nil, pgx.TraceQueryStartData{SQL: statement})
		tracer.TraceQueryEnd(ctx, nil, pgx.TraceQueryEndData{})
	}
	ctx := tracer.TraceQueryStart(withoutSpans(tr.ctx), nil, pgx.TraceQueryStartData{SQL: "SELECT set_config('search_path', $1, false)"})
	tracer.TraceQueryEnd(ctx, nil, pgx.TraceQueryEndData{})
	if spans := tr.databaseSpans(); len(spans) != 0 {
		t.Fatalf("recorded %d spans for transaction control, want 0: %q", len(spans), spans[0].Name())
	}
	// A statement merely starting with those letters is a query.
	for _, statement := range []string{"BEGINNING", "selECT 1", "ENDPOINT", ""} {
		if isTransactionControl(statement) {
			t.Errorf("isTransactionControl(%q) = true, want false", statement)
		}
	}
}

// TestSpanTracer_UnsampledRecordsNothingAndAllocatesNothing pins that a query
// whose context carries no span, or an unsampled one, records no span and
// allocates nothing in the tracer.
func TestSpanTracer_UnsampledRecordsNothingAndAllocatesNothing(t *testing.T) {
	spectest.Proves(t, "go/persistence-transactions", "query-and-transaction-spans", "an-unsampled-trace-records-no-span")
	unsampled := newTracing(t, sdktrace.NeverSample())
	tracer := &spanTracer{target: spanTarget{namespace: "app"}}
	batch := &pgx.Batch{}
	batch.Queue("SELECT 1")
	for name, ctx := range map[string]context.Context{"no span": context.Background(), "unsampled": unsampled.ctx} {
		allocs := testing.AllocsPerRun(100, func() {
			qctx := tracer.TraceQueryStart(ctx, nil, pgx.TraceQueryStartData{SQL: "SELECT * FROM tasks WHERE id = $1"})
			tracer.TraceQueryEnd(qctx, nil, pgx.TraceQueryEndData{CommandTag: pgconn.NewCommandTag("SELECT 1")})
			bctx := tracer.TraceBatchStart(ctx, nil, pgx.TraceBatchStartData{Batch: batch})
			tracer.TraceBatchQuery(bctx, nil, pgx.TraceBatchQueryData{})
			tracer.TraceBatchEnd(bctx, nil, pgx.TraceBatchEndData{})
			cctx := tracer.TraceCopyFromStart(ctx, nil, pgx.TraceCopyFromStartData{TableName: pgx.Identifier{"t"}})
			tracer.TraceCopyFromEnd(cctx, nil, pgx.TraceCopyFromEndData{})
			if span := startTransactionSpan(ctx); span != nil {
				t.Fatal("a transaction span started without a sampled trace")
			}
		})
		if allocs != 0 {
			t.Errorf("%s: the tracer allocates %v objects per query, want 0", name, allocs)
		}
	}
	if spans := unsampled.recorder.Ended(); len(spans) != 0 {
		t.Fatalf("recorded %d spans on an unsampled trace, want 0", len(spans))
	}
}

// TestTransactionSpans_FollowTheBoundary pins one transaction span per
// transaction WithTx and the unit of work begin, with the convention's
// outcome, and the observers unchanged beside it.
func TestTransactionSpans_FollowTheBoundary(t *testing.T) {
	spectest.Proves(t, "go/persistence-transactions", "query-and-transaction-spans", "a-transaction-span-parents-its-queries")
	fixture := loadDatabaseSpansFixture(t)
	want := map[string]otlp.SpanShape{}
	for _, tc := range fixture.Transactions {
		want[tc.Name] = tc.Span
	}
	strip := func(shape otlp.SpanShape) otlp.SpanShape {
		// The bare pool has no connection, so it records no namespace and no
		// server; the fixture's other attributes must match.
		shape.Attributes = maps.Clone(shape.Attributes)
		for _, key := range []string{otlp.AttrDBNamespace, otlp.AttrServerAddress, otlp.AttrServerPort} {
			delete(shape.Attributes, key)
		}
		return shape
	}

	cases := []struct {
		name    string
		fixture string
		run     func(ctx context.Context, pool *Pool) error
	}{
		{"withtx commit", "a committed transaction", func(ctx context.Context, pool *Pool) error {
			return WithTx(ctx, pool, func(context.Context) error { return nil })
		}},
		{"withtx work fails", "a transaction whose work failed", func(ctx context.Context, pool *Pool) error {
			return WithTx(ctx, pool, func(context.Context) error { return &pgconn.PgError{Code: "40001"} })
		}},
		{"unit of work commit", "a committed transaction", func(ctx context.Context, pool *Pool) error {
			uow := newUnitOfWork(0)
			if _, err := uow.enroll(ctx, pool); err != nil {
				return err
			}
			return uow.Commit(ctx)
		}},
		{"unit of work rollback-only", "a rollback the caller asked for", func(ctx context.Context, pool *Pool) error {
			uow := newUnitOfWork(0)
			if _, err := uow.enroll(ctx, pool); err != nil {
				return err
			}
			uow.SetRollbackOnly()
			return uow.Commit(ctx)
		}},
		{"unit of work request canceled", "a transaction whose commit was canceled", func(ctx context.Context, pool *Pool) error {
			uow := newUnitOfWork(0)
			if _, err := uow.enroll(ctx, pool); err != nil {
				return err
			}
			return uow.FinalizeScope(ctx, context.Canceled)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tr := newTracing(t, sdktrace.AlwaysSample())
			pool, _, observed := observingPool(&mockTx{})
			_ = tc.run(tr.ctx, pool)
			spans := tr.databaseSpans()
			if len(spans) != 1 {
				t.Fatalf("recorded %d spans, want 1 transaction span", len(spans))
			}
			if spans[0].Parent().SpanID() != tr.request.SpanContext().SpanID() {
				t.Errorf("the transaction span is not the child of the request span")
			}
			assertConforms(t, exported(spans[0]), strip(want[tc.fixture]))
			if len(*observed) != 1 {
				t.Errorf("TxObserver saw %d observations, want 1", len(*observed))
			}
		})
	}
}

// TestTransactionSpans_ParentTheirQueries pins that a query sent on a traced
// transaction's connection is the child of the transaction span, whatever
// context it carries, and that the connection leaves the transaction when it
// ends.
func TestTransactionSpans_ParentTheirQueries(t *testing.T) {
	spectest.Proves(t, "go/persistence-transactions", "query-and-transaction-spans", "a-transaction-span-parents-its-queries")
	tr := newTracing(t, sdktrace.AlwaysSample())
	tracer := &spanTracer{}
	conn := map[string]any{} // the connection's CustomData

	span := startTransactionSpan(tr.ctx)
	if span == nil {
		t.Fatal("no transaction span on a sampled trace")
	}
	span.attachTo(conn)
	parentOf := func() trace.SpanID {
		t.Helper()
		before := len(tr.databaseSpans())
		qctx := tracer.begin(tr.ctx, transactionSpanFor(conn, 'T'), []string{"SELECT id FROM tasks WHERE id = $1"}, false)
		tracer.end(qctx, pgconn.NewCommandTag("SELECT 1"), nil)
		spans := tr.databaseSpans()
		if len(spans) != before+1 {
			t.Fatalf("recorded %d spans, want %d", len(spans), before+1)
		}
		return spans[len(spans)-1].Parent().SpanID()
	}
	if got := parentOf(); got != span.span.SpanContext().SpanID() {
		t.Errorf("a query on the transaction is the child of %s, want the transaction span", got)
	}
	span.end(TxOutcomeCommitted, "")
	if got := parentOf(); got != tr.request.SpanContext().SpanID() {
		t.Errorf("a query after the transaction is the child of %s, want the request span", got)
	}

	// A second transaction on the same connection reuses its holder.
	next := startTransactionSpan(tr.ctx)
	next.attachTo(conn)
	if next.holder != span.holder || transactionSpanIn(conn) == nil {
		t.Error("a later transaction on the connection must reuse its holder")
	}
	next.end(TxOutcomeRolledBack, "explicit-rollback")
	if transactionSpanIn(conn) != nil || transactionSpanIn(nil) != nil {
		t.Error("a connection between transactions runs no transaction span")
	}

	// A transaction the caller commits itself before the boundary leaves the
	// connection idle and still marked: an idle connection parents nothing,
	// and the next acquire clears the mark.
	early := startTransactionSpan(tr.ctx)
	early.attachTo(conn)
	if transactionSpanFor(conn, 'I') != nil {
		t.Error("an idle connection must parent no query to a transaction span")
	}
	if transactionSpanFor(conn, 'T') == nil {
		t.Error("a connection in a transaction must parent its queries to the transaction span")
	}
	clearTransactionSpan(conn)
	if transactionSpanFor(conn, 'T') != nil {
		t.Error("an acquire must clear the transaction span a previous holder left")
	}
	clearTransactionSpan(map[string]any{})
	early.end(TxOutcomeCommitted, "")
}

func TestSpanErrorType_UsesTheConventionVocabulary(t *testing.T) {
	cases := map[string]error{
		"":           pgx.ErrNoRows,
		"23505":      &pgconn.PgError{Code: "23505"},
		"canceled":   context.Canceled,
		"timeout":    context.DeadlineExceeded,
		"connection": errPoolNotOpen(),
		"_OTHER":     errors.New("boom"),
	}
	for want, err := range cases {
		if got := spanErrorType(err); got != want {
			t.Errorf("spanErrorType(%v) = %q, want %q", err, got, want)
		}
	}
	for _, tc := range []struct {
		outcome TxOutcome
		cause   string
		want    string
	}{
		{TxOutcomeCommitted, "", ""},
		{TxOutcomeRolledBack, "rollback-only", ""},
		{TxOutcomeRolledBack, "explicit-rollback", ""},
		{TxOutcomeRolledBack, "40001", "40001"},
		{TxOutcomeRolledBack, "canceled", "canceled"},
		{TxOutcomeRolledBack, "timeout", "timeout"},
		{TxOutcomeRolledBack, "db.connection", "connection"},
		{TxOutcomeRolledBack, "panic", "_OTHER"},
		{TxOutcomeRolledBack, "unknown", "_OTHER"},
	} {
		if got := transactionErrorType(tc.outcome, tc.cause); got != tc.want {
			t.Errorf("transactionErrorType(%q, %q) = %q, want %q", tc.outcome, tc.cause, got, tc.want)
		}
	}
}

func TestCopyStatement_QuotesOnlyWhatNeedsIt(t *testing.T) {
	cases := []struct {
		table   pgx.Identifier
		columns []string
		want    string
	}{
		{pgx.Identifier{"tasks"}, []string{"id", "title"}, "COPY tasks (id, title) FROM STDIN"},
		{pgx.Identifier{"core", "tasks"}, []string{"id"}, "COPY core.tasks (id) FROM STDIN"},
		{pgx.Identifier{"Tasks"}, []string{"Weird col"}, `COPY "Tasks" ("Weird col") FROM STDIN`},
	}
	for _, tc := range cases {
		if got := copyStatement(tc.table, tc.columns); got != tc.want {
			t.Errorf("copyStatement(%v, %v) = %q, want %q", tc.table, tc.columns, got, tc.want)
		}
	}
}

// TestSpanTracer_ABatchEndedTwiceRecordsOneSpan pins one span for a batch pgx
// ends twice: from SendBatch when a statement fails early, then from Close.
func TestSpanTracer_ABatchEndedTwiceRecordsOneSpan(t *testing.T) {
	spectest.Proves(t, "go/persistence-transactions", "query-and-transaction-spans", "a-batch-and-a-copy-record-one-span-each")
	tr := newTracing(t, sdktrace.AlwaysSample())
	tracer := &spanTracer{}
	batch := &pgx.Batch{}
	batch.Queue("INSERT INTO missing (id) VALUES ($1)", 1)
	batch.Queue("INSERT INTO missing (id) VALUES ($1)", 2)
	ctx := tracer.TraceBatchStart(tr.ctx, nil, pgx.TraceBatchStartData{Batch: batch})
	failure := &pgconn.PgError{Code: "42P01"}
	tracer.TraceBatchEnd(ctx, nil, pgx.TraceBatchEndData{Err: failure})
	tracer.TraceBatchEnd(ctx, nil, pgx.TraceBatchEndData{Err: failure})
	spans := tr.databaseSpans()
	if len(spans) != 1 {
		t.Fatalf("recorded %d spans for one batch, want 1", len(spans))
	}
	if got := exported(spans[0]).Attributes[otlp.AttrErrorType]; got != "42P01" {
		t.Errorf("error.type = %v, want 42P01", got)
	}
}

// TestTransactionSpans_RecordTheErrorTypeOfTheirFailure pins that a
// transaction failed by an error the boundary holds records the error.type a
// query span would: a connection failure at BEGIN or in the work is
// "connection", not _OTHER.
func TestTransactionSpans_RecordTheErrorTypeOfTheirFailure(t *testing.T) {
	spectest.Proves(t, "go/persistence-transactions", "query-and-transaction-spans", "a-transaction-span-parents-its-queries")
	connectionErr := &pgconn.ConnectError{}
	for name, begin := range map[string]error{"begin fails": connectionErr, "work fails": nil} {
		t.Run(name, func(t *testing.T) {
			tr := newTracing(t, sdktrace.AlwaysSample())
			pool, _, _ := observingPool(&mockTx{})
			if begin != nil {
				pool.beginTx = func(context.Context) (pgx.Tx, error) { return nil, begin }
			}
			_ = WithTx(tr.ctx, pool, func(context.Context) error { return connectionErr })
			spans := tr.databaseSpans()
			if len(spans) != 1 {
				t.Fatalf("recorded %d spans, want 1", len(spans))
			}
			shape := exported(spans[0])
			if violations := otlp.CheckSubResourceSpan(shape); len(violations) != 0 {
				t.Errorf("span breaks the convention: %+v", violations)
			}
			if got := shape.Attributes[otlp.AttrErrorType]; got != "connection" {
				t.Errorf("error.type = %v, want connection", got)
			}
		})
	}
}
