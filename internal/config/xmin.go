package config

import (
	"regexp"
	"slices"
	"strings"
)

var xminTable = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z_0-9]*(\.[a-zA-Z_][a-zA-Z_0-9]*)?$`)

func (c *IngestConfig) ValidatePostgresXmin() error {
	if c.PostgresXminState == "" && len(c.SQLIncludeColumns) == 0 {
		return nil
	}
	invalid := func(message string) error {
		return &ValidationError{Field: "postgres-xmin-state", Message: message}
	}
	if strings.TrimSpace(c.PostgresXminState) == "" || len(c.SQLIncludeColumns) == 0 {
		return invalid("provide both --postgres-xmin-state and --sql-include-columns")
	}
	if !isPostgresURI(c.SourceURI) || !strings.HasPrefix(c.DestURI, "snowflake://") ||
		!xminTable.MatchString(c.SourceTable) || !xminTable.MatchString(c.DestTable) || len(c.SourceTables) != 0 {
		return invalid("requires one PostgreSQL table and one Snowflake table (table or schema.table)")
	}
	if c.IncrementalStrategy != StrategyMerge || len(c.PrimaryKeys) == 0 {
		return invalid("requires --incremental-strategy merge and --primary-key")
	}
	if c.Stream || c.FullRefresh || c.IncrementalKey != "" || c.IncrementalPredicate != "" ||
		c.IntervalStart != nil || c.IntervalEnd != nil || c.SQLLimit != 0 || c.ExtractPartitionBy != "" ||
		len(c.SQLExcludeColumns) > 0 || c.Columns != "" || c.NoInference || len(c.Mask) > 0 || c.TrimWhitespace ||
		(c.SchemaContract != "evolve" && c.SchemaContract != "freeze") {
		return invalid("requires an unfiltered batch merge without column overrides, transformations or discard policies")
	}
	seen := make(map[string]bool)
	for _, column := range c.SQLIncludeColumns {
		name := strings.ToLower(column)
		if !xminTable.MatchString(column) || strings.Contains(column, ".") || seen[name] ||
			strings.HasPrefix(name, "_cdc_") || strings.HasPrefix(name, "_ingestr_") {
			return invalid("select distinct, simple source column names without reserved prefixes")
		}
		seen[name] = true
	}
	for _, key := range c.PrimaryKeys {
		if !slices.Contains(c.SQLIncludeColumns, key) {
			return invalid("include every primary key in --sql-include-columns")
		}
	}
	return nil
}
