package config

import (
	"net/url"
	"regexp"
	"slices"
	"strings"
)

var xminIdentifier = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z_0-9]*$`)

func xminTable(name string) bool {
	schema, table, ok := strings.Cut(name, ".")
	return ok && xminIdentifier.MatchString(schema) && xminIdentifier.MatchString(table)
}

func validXminURI(raw string, destination bool) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || strings.Contains(u.Host, ",") || u.Fragment != "" {
		return false
	}
	database := strings.TrimPrefix(u.Path, "/")
	if strings.TrimSpace(database) == "" || strings.Contains(database, "/") {
		return false
	}
	params, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return false
	}
	var allowed []string
	switch {
	case isPostgresURI(raw):
		allowed = []string{"sslmode", "sslrootcert", "sslcert", "sslkey", "connect_timeout", "application_name"}
	case destination && u.Scheme == "snowflake":
		allowed = []string{"warehouse", "role", "authenticator", "token", "private_key", "private_key_passphrase"}
	default:
		return false
	}
	for name, values := range params {
		if len(values) != 1 || !slices.Contains(allowed, name) {
			return false
		}
	}
	return true
}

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
	if !xminTable(c.SourceTable) || !xminTable(c.DestTable) || len(c.SourceTables) != 0 {
		return invalid("requires a single schema.table for both source and destination")
	}
	if !validXminURI(c.SourceURI, false) || !validXminURI(c.DestURI, true) {
		return invalid("requires PostgreSQL to PostgreSQL or Snowflake, with one explicit host and database per URI and no connection overrides")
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
		if !xminIdentifier.MatchString(column) || seen[name] ||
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
