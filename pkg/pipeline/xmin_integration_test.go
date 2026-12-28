//go:build integration

package pipeline

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/bruin-data/ingestr/internal/config"
	"github.com/bruin-data/ingestr/internal/registry"
	"github.com/bruin-data/ingestr/pkg/destination"
	"github.com/bruin-data/ingestr/pkg/destination/postgres"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
)

func TestXminMergeCheckpoint(t *testing.T) {
	uri := os.Getenv("INGESTR_XMIN_TEST_URI")
	if uri == "" {
		t.Skip("set INGESTR_XMIN_TEST_URI to a disposable PostgreSQL database")
	}
	ctx := context.Background()
	db, err := pgx.Connect(ctx, uri)
	require.NoError(t, err)
	defer func() { _ = db.Close(ctx) }()
	namespace := "xmin_" + uuid.New().String()[:8]
	exec := func(sql string) {
		t.Helper()
		_, err := db.Exec(ctx, sql)
		require.NoError(t, err)
	}
	exec("CREATE SCHEMA " + namespace)
	defer exec("DROP SCHEMA " + namespace + " CASCADE")
	exec("CREATE TABLE " + namespace + ".input (id integer primary key, label text, secret text)")
	exec("INSERT INTO " + namespace + ".input VALUES (1, 'first', 'hidden')")

	// Exercise the real staging/merge pipeline against a local SQL destination.
	previous, err := registry.Default.GetDestinationConstructor("snowflake")
	require.NoError(t, err)
	defer registry.RegisterDestination([]string{"snowflake"}, previous)
	var fail error
	registry.RegisterDestination([]string{"snowflake"}, func() any {
		return &xminTestDestination{PostgresDestination: postgres.NewPostgresDestination(), uri: uri, fail: fail}
	})
	path := filepath.Join(t.TempDir(), "checkpoint")
	run := func() error {
		cfg := config.DefaultConfig()
		cfg.SourceURI, cfg.SourceTable = uri, namespace+".input"
		cfg.DestURI, cfg.DestTable = "snowflake://example/warehouse", namespace+".output"
		cfg.PostgresXminState = path
		cfg.PrimaryKeys, cfg.SQLIncludeColumns = []string{"id"}, []string{"id", "label"}
		cfg.IncrementalStrategy, cfg.Yes = config.StrategyMerge, true
		cfg.PageSize = 10
		return New(cfg).Run(ctx)
	}
	fail = errors.New("injected merge failure")
	require.ErrorIs(t, run(), fail)
	require.NoFileExists(t, path)
	fail = nil
	require.NoError(t, run())
	before, err := os.ReadFile(path)
	require.NoError(t, err)
	exec("UPDATE " + namespace + ".input SET label = 'second'")
	fail = errors.New("retry merge")
	require.ErrorIs(t, run(), fail)
	after, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, before, after)
	fail = nil
	require.NoError(t, run())
	require.NoError(t, run())
	var labels []string
	require.NoError(t, db.QueryRow(ctx, "SELECT array_agg(label) FROM "+namespace+".output").Scan(&labels))
	require.Equal(t, []string{"second"}, labels)
	var excluded int
	require.NoError(t, db.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns
		WHERE table_schema = $1 AND table_name = 'output' AND column_name IN ('secret', 'xmin')`, namespace).Scan(&excluded))
	require.Zero(t, excluded)
}

type xminTestDestination struct {
	*postgres.PostgresDestination
	uri  string
	fail error
}

func (d *xminTestDestination) Connect(ctx context.Context, _ string) error {
	return d.PostgresDestination.Connect(ctx, d.uri)
}

func (d *xminTestDestination) MergeTable(ctx context.Context, opts destination.MergeOptions) error {
	if d.fail != nil {
		return d.fail
	}
	return d.PostgresDestination.MergeTable(ctx, opts)
}
