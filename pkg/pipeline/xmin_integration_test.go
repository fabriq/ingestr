//go:build integration

package pipeline

import (
	"context"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/bruin-data/ingestr/internal/config"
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
	reader := namespace + "_reader"
	password := uuid.NewString()
	exec("CREATE ROLE " + reader + " LOGIN PASSWORD '" + password + "'")
	defer exec("DROP ROLE " + reader)
	exec("CREATE SCHEMA " + namespace)
	defer exec("DROP SCHEMA " + namespace + " CASCADE")
	exec("CREATE TABLE " + namespace + ".input (id integer primary key, label text, secret text)")
	exec("INSERT INTO " + namespace + ".input VALUES (1, 'first', 'hidden')")

	exec("GRANT USAGE ON SCHEMA " + namespace + " TO " + reader)
	exec("GRANT SELECT (id, label, xmin) ON " + namespace + ".input TO " + reader)
	sourceURI, err := url.Parse(uri)
	require.NoError(t, err)
	sourceURI.User = url.UserPassword(reader, password)
	restricted, err := pgx.Connect(ctx, sourceURI.String())
	require.NoError(t, err)
	defer func() { _ = restricted.Close(ctx) }()
	_, err = restricted.Exec(ctx, "SELECT secret FROM "+namespace+".input")
	require.ErrorContains(t, err, "permission denied")
	var visible []string
	require.NoError(t, restricted.QueryRow(ctx, `SELECT array_agg(column_name::text ORDER BY ordinal_position)
		FROM information_schema.columns WHERE table_schema = $1 AND table_name = 'input'`, namespace).Scan(&visible))
	require.Equal(t, []string{"id", "label"}, visible)

	path := filepath.Join(t.TempDir(), "checkpoint")
	run := func() error {
		cfg := config.DefaultConfig()
		cfg.SourceURI, cfg.SourceTable = sourceURI.String(), namespace+".input"
		cfg.DestURI, cfg.DestTable = uri, namespace+".output"
		cfg.PostgresXminState = path
		cfg.PrimaryKeys, cfg.SQLIncludeColumns = []string{"id"}, []string{"id", "label"}
		cfg.IncrementalStrategy, cfg.Yes = config.StrategyMerge, true
		cfg.NoLoadTimestamp, cfg.NoRunID = true, true
		cfg.PageSize = 10
		return New(cfg).Run(ctx)
	}
	exec("CREATE TABLE " + namespace + ".output (id integer primary key, label text, CONSTRAINT reject_merge CHECK (false))")
	require.ErrorContains(t, run(), "reject_merge")
	require.NoFileExists(t, path)
	exec("ALTER TABLE " + namespace + ".output DROP CONSTRAINT reject_merge")
	require.NoError(t, run())
	before, err := os.ReadFile(path)
	require.NoError(t, err)
	exec("UPDATE " + namespace + ".input SET label = 'second'")
	exec("ALTER TABLE " + namespace + ".output ADD CONSTRAINT reject_update CHECK (label <> 'second')")
	require.ErrorContains(t, run(), "reject_update")
	after, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, before, after)
	exec("ALTER TABLE " + namespace + ".output DROP CONSTRAINT reject_update")
	require.NoError(t, run())
	require.NoError(t, run())
	var labels []string
	require.NoError(t, db.QueryRow(ctx, "SELECT array_agg(label) FROM "+namespace+".output").Scan(&labels))
	require.Equal(t, []string{"second"}, labels)
	var excluded int
	require.NoError(t, db.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns
		WHERE table_schema = $1 AND table_name = 'output' AND column_name IN ('secret', 'xmin')`, namespace).Scan(&excluded))
	require.Zero(t, excluded)

	exec("REVOKE SELECT (label) ON " + namespace + ".input FROM " + reader)
	keys := config.DefaultConfig()
	keys.SourceURI, keys.SourceTable = sourceURI.String(), namespace+".input"
	keys.DestURI, keys.DestTable = uri, namespace+".keys_only"
	keys.PostgresXminState = filepath.Join(t.TempDir(), "keys")
	keys.PrimaryKeys, keys.SQLIncludeColumns = []string{"id"}, []string{"id"}
	keys.IncrementalStrategy, keys.Yes = config.StrategyMerge, true
	keys.NoLoadTimestamp, keys.NoRunID = true, true
	require.NoError(t, New(keys).Run(ctx))
	exec("UPDATE " + namespace + ".input SET label = 'third'")
	require.NoError(t, New(keys).Run(ctx))
	var ids []int32
	require.NoError(t, db.QueryRow(ctx, "SELECT array_agg(id) FROM "+namespace+".keys_only").Scan(&ids))
	require.Equal(t, []int32{1}, ids)
}
