package cmd

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestXminFlags(t *testing.T) {
	clearIngestMappingEnv(t)
	args := []string{
		"--source-uri=postgres://localhost/example", "--dest-uri=snowflake://account/example",
		"--source-table=public.input", "--dest-table=raw.output",
		"--postgres-xmin-state=state.json", "--incremental-strategy=merge", "--primary-key=id",
	}
	_, err := parseIngestConfig(t, args...)
	require.ErrorContains(t, err, "sql-include-columns")
	args = append(args, "--sql-include-columns=id,label")
	cfg, err := parseIngestConfig(t, args...)
	require.NoError(t, err)
	require.Equal(t, "state.json", cfg.PostgresXminState)
	require.Equal(t, []string{"id", "label"}, cfg.SQLIncludeColumns)
	_, err = parseIngestConfig(t, append(args, "--dest-uri=postgresql://localhost:5432/warehouse?sslmode=verify-full")...)
	require.NoError(t, err)
	for _, invalid := range []string{
		"--primary-key=other", "--sql-include-columns=*", "--sql-include-columns=ID",
		"--incremental-strategy=replace", "--sql-limit=1", "--incremental-key=updated_at",
		"--full-refresh", "--stream", "--source-table=query:select 1", "--source-uri=postgres+cdc://localhost/example",
		"--dest-uri=csv://output", "--schema-contract=discard_row",
		"--source-table=input", "--dest-table=", "--dest-table=output", "--dest-table=warehouse.raw.output",
		"--source-uri=postgres://localhost", "--dest-uri=postgres://localhost/",
		"--dest-uri=snowflake://account/", "--dest-uri=postgres://localhost/db/another",
		"--source-uri=postgres://localhost/example?host=other", "--source-uri=postgres://localhost/example?snapshot=1",
		"--dest-uri=postgres://localhost/db?%64bname=other", "--dest-uri=postgres://localhost/db?database=other",
		"--dest-uri=postgres://localhost/db?host=other", "--dest-uri=postgres://localhost/db?port=123",
		"--dest-uri=postgres://localhost/db?service=other", "--dest-uri=postgres://localhost/db?options=other",
		"--dest-uri=postgres://localhost/db?search_path=other", "--dest-uri=snowflake://account/db?host=other",
	} {
		t.Run(invalid, func(t *testing.T) {
			_, err := parseIngestConfig(t, append(args, invalid)...)
			require.ErrorContains(t, err, "postgres-xmin-state")
		})
	}
}
