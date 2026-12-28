package cmd

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestXminFlags(t *testing.T) {
	clearIngestMappingEnv(t)
	args := []string{
		"--source-uri=postgres://localhost/example", "--dest-uri=snowflake://account/example",
		"--postgres-xmin-state=state.json", "--incremental-strategy=merge", "--primary-key=id",
	}
	_, err := parseIngestConfig(t, args...)
	require.ErrorContains(t, err, "sql-include-columns")
	args = append(args, "--sql-include-columns=id,label")
	cfg, err := parseIngestConfig(t, args...)
	require.NoError(t, err)
	require.Equal(t, "state.json", cfg.PostgresXminState)
	require.Equal(t, []string{"id", "label"}, cfg.SQLIncludeColumns)
	for _, invalid := range []string{
		"--primary-key=other", "--sql-include-columns=*", "--sql-include-columns=ID",
		"--incremental-strategy=replace", "--sql-limit=1", "--incremental-key=updated_at",
		"--full-refresh", "--stream", "--source-table=query:select 1", "--source-uri=postgres+cdc://localhost/example",
		"--dest-uri=csv://output", "--schema-contract=discard_row",
	} {
		t.Run(invalid, func(t *testing.T) {
			_, err := parseIngestConfig(t, append(args, invalid)...)
			require.ErrorContains(t, err, "postgres-xmin-state")
		})
	}
}
