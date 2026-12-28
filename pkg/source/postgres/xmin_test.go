package postgres

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/bruin-data/ingestr/pkg/schema"
	"github.com/bruin-data/ingestr/pkg/source"
	"github.com/stretchr/testify/require"
)

func TestXminPredicate(t *testing.T) {
	const wrap = 1 << 32
	for _, tt := range []struct {
		name                  string
		lower, horizon, upper uint64
		want                  string
	}{
		{"initial", 0, 100, 103, ""},
		{"stalled", 100, 100, 103, " WHERE (xmin::text::bigint + 4294967196) % 4294967296 < 3"},
		{"wrap", wrap - 2, wrap + 3, wrap + 5, " WHERE (xmin::text::bigint + 2) % 4294967296 < 7"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := xminPredicate(tt.lower, tt.horizon, tt.upper)
			require.NoError(t, err)
			require.Equal(t, tt.want, got)
		})
	}
	_, err := xminPredicate(100, 99, 103)
	require.ErrorContains(t, err, "regressed")
	_, err = xminPredicate(100, 101, 100+wrap/2)
	require.ErrorContains(t, err, "too old")
}

func TestXminProject(t *testing.T) {
	table := &schema.TableSchema{Columns: []schema.Column{{Name: "id"}, {Name: "secret"}, {Name: "label"}}, PrimaryKeys: []string{"id"}}
	run := XminRun{keys: []string{"id"}, columns: []string{"label", "id"}}
	require.NoError(t, run.project(table))
	require.Equal(t, `SELECT "label", "id" FROM "public"."records"`, buildSelectQuery("records", table.Columns, source.ReadOptions{}))
	run.columns = []string{"id", "missing"}
	require.ErrorContains(t, run.project(table), "unknown")
	run.keys = []string{"label"}
	require.ErrorContains(t, run.project(table), "primary key")
}

func TestXminCheckpoint(t *testing.T) {
	path := filepath.Join(t.TempDir(), "checkpoint")
	run := XminRun{path: path}
	require.NoError(t, run.load("binding"))
	require.ErrorContains(t, run.Commit(), "incomplete")
	require.NoFileExists(t, path)
	run.state.Table = 10
	run.completed.Store(200)
	require.NoError(t, run.Commit())

	next := XminRun{path: path}
	require.NoError(t, next.load("binding"))
	require.Equal(t, uint64(200), next.state.Lower)
	require.ErrorContains(t, next.load("different"), "belongs")
	require.NoError(t, os.WriteFile(path, []byte("{"), 0o600))
	require.ErrorContains(t, next.load("binding"), "invalid")
}
