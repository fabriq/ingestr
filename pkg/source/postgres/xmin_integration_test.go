//go:build integration

package postgres

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/bruin-data/ingestr/internal/config"
	"github.com/bruin-data/ingestr/pkg/source"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
)

func TestXminPostgres(t *testing.T) {
	uri := os.Getenv("INGESTR_XMIN_TEST_URI")
	if uri == "" {
		t.Skip("set INGESTR_XMIN_TEST_URI to a disposable PostgreSQL database")
	}
	ctx := context.Background()
	db, err := pgx.Connect(ctx, uri)
	require.NoError(t, err)
	defer func() { _ = db.Close(ctx) }()
	table := "xmin_" + uuid.New().String()[:8]
	exec := func(sql string) {
		t.Helper()
		_, err := db.Exec(ctx, sql)
		require.NoError(t, err)
	}
	exec("CREATE TABLE public." + table + " (id integer primary key, secret text, label text)")
	defer exec("DROP TABLE public." + table)
	exec("INSERT INTO public." + table + " VALUES (1, 'private', 'first')")

	cfg := config.DefaultConfig()
	cfg.SourceURI, cfg.SourceTable = uri, "public."+table
	cfg.DestURI, cfg.DestTable = "snowflake://example:5432/warehouse?token=redacted", "raw.output"
	cfg.PostgresXminState = filepath.Join(t.TempDir(), "checkpoint")
	cfg.PrimaryKeys, cfg.SQLIncludeColumns = []string{"id"}, []string{"id", "label"}
	cfg.IncrementalStrategy = config.StrategyMerge

	open := func() *PostgresSource {
		t.Helper()
		src := NewPostgresSource()
		require.NoError(t, src.Connect(ctx, uri))
		t.Cleanup(func() { _ = src.Close(ctx) })
		return src
	}
	read := func(want map[int32]string) *XminRun {
		t.Helper()
		src := open()
		run, err := src.BeginXmin(cfg)
		require.NoError(t, err)
		tbl, err := src.GetTable(ctx, source.TableRequest{Name: cfg.SourceTable, PrimaryKeys: cfg.PrimaryKeys, Strategy: config.StrategyMerge})
		require.NoError(t, err)
		records, err := tbl.Read(ctx, source.ReadOptions{PageSize: 1})
		require.NoError(t, err)
		got := make(map[int32]string)
		for result := range records {
			require.NoError(t, result.Err)
			batch := result.Batch
			require.Equal(t, int64(2), batch.NumCols())
			got[batch.Column(0).(*array.Int32).Value(0)] = batch.Column(1).(*array.String).Value(0)
			batch.Release()
		}
		require.Equal(t, want, got)
		return run
	}
	commit := func(run *XminRun) {
		t.Helper()
		require.NoError(t, run.Commit())
		require.NoError(t, run.Close())
	}
	run := read(map[int32]string{1: "first"})
	_, err = open().BeginXmin(cfg)
	require.ErrorContains(t, err, "already in use")
	commit(run)
	data, err := os.ReadFile(cfg.PostgresXminState)
	require.NoError(t, err)
	require.NotContains(t, string(data), "redacted")
	cfg.DestURI = "postgres://example:5432/warehouse"
	_, err = open().BeginXmin(cfg)
	require.ErrorContains(t, err, "different")
	cfg.DestURI = "snowflake://example:5432/warehouse?token=rotated"
	commit(read(map[int32]string{}))

	slow, err := pgx.Connect(ctx, uri)
	require.NoError(t, err)
	defer func() { _ = slow.Close(ctx) }()
	tx, err := slow.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback(ctx) }()
	_, err = tx.Exec(ctx, "INSERT INTO public."+table+" VALUES (2, 'private', 'slow')")
	require.NoError(t, err)
	exec("UPDATE public." + table + " SET label = 'fast' WHERE id = 1")
	commit(read(map[int32]string{1: "fast"}))
	require.NoError(t, tx.Commit(ctx))
	overlap := map[int32]string{1: "fast", 2: "slow"}
	require.NoError(t, read(overlap).Close())
	commit(read(overlap))
	exec("DELETE FROM public." + table)
	commit(read(map[int32]string{}))
	cfg.SQLIncludeColumns = []string{"id"}
	_, err = open().BeginXmin(cfg)
	require.ErrorContains(t, err, "different")
}
