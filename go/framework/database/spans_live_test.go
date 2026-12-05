package database

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"

	"go.putnami.dev/protocol/features/spectest"
	otlp "go.putnami.dev/protocol/telemetry"
)

// TestSpans_Live sends a transaction's queries, a batch, a copy and a failed
// query through a real pool on a sampled trace, and checks the spans it
// records: one per operation, each conforming to the convention, the queries
// of the transaction parented to its span, no span for BEGIN, COMMIT or the
// connection's preparation, and no argument value anywhere. It skips without
// DATABASE_TEST_BINDINGS.
func TestSpans_Live(t *testing.T) {
	spectest.Proves(t, "go/persistence-transactions", "query-and-transaction-spans", "a-transaction-span-parents-its-queries")
	pool := liveTestPool(t, liveTestConnection(t))
	ctx := context.Background()
	if _, err := pool.Exec(ctx, "CREATE TABLE span_tasks (id int, title text)"); err != nil {
		t.Fatalf("create table: %v", err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), "DROP TABLE IF EXISTS span_tasks") })

	tr := newTracing(t, sdktrace.AlwaysSample())
	const secret = "ada@example.com"
	err := WithTx(tr.ctx, pool, func(ctx context.Context) error {
		if _, err := pool.Exec(ctx, "INSERT INTO span_tasks (id, title) VALUES ($1, $2)", 1, secret); err != nil {
			return err
		}
		rows, err := pool.Query(ctx, "SELECT id FROM span_tasks WHERE title = $1", secret)
		if err != nil {
			return err
		}
		for rows.Next() {
		}
		rows.Close()
		var id int
		if err := pool.QueryRow(ctx, "SELECT id FROM span_tasks WHERE id = $1", 1).Scan(&id); err != nil {
			return err
		}
		tx := TxFromContext(ctx, pool)
		batch := &pgx.Batch{}
		batch.Queue("INSERT INTO span_tasks (id, title) VALUES ($1, $2)", 2, secret)
		batch.Queue("INSERT INTO span_tasks (id, title) VALUES ($1, $2)", 3, secret)
		if err := tx.SendBatch(ctx, batch).Close(); err != nil {
			return err
		}
		_, err = tx.CopyFrom(ctx, pgx.Identifier{"span_tasks"}, []string{"id", "title"}, pgx.CopyFromRows([][]any{{4, secret}}))
		return err
	})
	if err != nil {
		t.Fatalf("WithTx: %v", err)
	}
	if _, err := pool.Exec(tr.ctx, "SELECT 1 / (id - id) FROM span_tasks"); err == nil {
		t.Fatal("division by zero succeeded")
	}

	spans := tr.databaseSpans()
	names := make([]string, 0, len(spans))
	var transaction sdktrace.ReadOnlySpan
	for _, span := range spans {
		names = append(names, span.Name())
		if span.Name() == otlp.DBTransactionSpanName {
			transaction = span
		}
		shape := exported(span)
		if violations := otlp.CheckSubResourceSpan(shape); len(violations) != 0 {
			t.Errorf("span %q breaks the convention: %+v", span.Name(), violations)
		}
		for key, value := range shape.Attributes {
			if text, ok := value.(string); ok && strings.Contains(text, "ada@") {
				t.Errorf("span %q attribute %s carries an argument value: %q", span.Name(), key, text)
			}
		}
	}
	want := []string{"INSERT span_tasks", "SELECT span_tasks", "SELECT span_tasks", "BATCH INSERT span_tasks", "COPY span_tasks", "transaction", "SELECT span_tasks"}
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Fatalf("spans = %q, want %q", names, want)
	}
	if transaction.Parent().SpanID() != tr.request.SpanContext().SpanID() {
		t.Error("the transaction span is not the child of the request span")
	}
	for _, span := range spans[:5] {
		if span.Parent().SpanID() != transaction.SpanContext().SpanID() {
			t.Errorf("span %q is not the child of the transaction span", span.Name())
		}
	}
	failed := exported(spans[6])
	if spans[6].Parent().SpanID() != tr.request.SpanContext().SpanID() || failed.Attributes[otlp.AttrErrorType] != "22012" {
		t.Errorf("the failed query span = %+v, want the request's child with error.type 22012", failed)
	}
	if rows := exported(spans[1]).Attributes[otlp.AttrDBReturnedRows]; rows != int64(1) {
		t.Errorf("the query's returned rows = %v, want 1", rows)
	}
	if exported(transaction).Attributes[otlp.AttrDBTransactionOutcome] != otlp.DBTransactionCommit {
		t.Errorf("transaction outcome = %v, want commit", exported(transaction).Attributes)
	}
}
