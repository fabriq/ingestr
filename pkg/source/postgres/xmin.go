package postgres

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync/atomic"

	"github.com/bruin-data/ingestr/internal/config"
	"github.com/bruin-data/ingestr/pkg/schema"
	"github.com/bruin-data/ingestr/pkg/source"
	"github.com/gofrs/flock"
	"github.com/jackc/pgx/v5"
)

type xminCheckpoint struct {
	Binding string `json:"binding"`
	Table   uint32 `json:"table_oid"`
	Lower   uint64 `json:"lower"`
}

type XminRun struct {
	lock      *flock.Flock
	path      string
	columns   []string
	keys      []string
	state     xminCheckpoint
	completed atomic.Uint64
}

func (s *PostgresSource) BeginXmin(cfg *config.IngestConfig) (*XminRun, error) {
	if err := cfg.ValidatePostgresXmin(); err != nil {
		return nil, err
	}
	if s.snapshot != "" || s.xmin != nil {
		return nil, fmt.Errorf("xmin requires a fresh PostgreSQL snapshot")
	}
	dest, err := url.Parse(cfg.DestURI)
	if err != nil {
		return nil, fmt.Errorf("invalid xmin destination URI")
	}
	host, port := dest.Hostname(), dest.Port()
	if dest.Scheme != "snowflake" {
		normalized := *dest
		normalized.Scheme = "postgres"
		target, err := pgx.ParseConfig(normalized.String())
		if err != nil {
			return nil, fmt.Errorf("invalid PostgreSQL xmin destination configuration")
		}
		host, port = target.Host, strconv.Itoa(int(target.Port))
	}
	conn := s.pool.Config().ConnConfig
	identity, err := json.Marshal([]any{
		"xmin-v2", conn.Host, conn.Port, conn.Database, cfg.SourceTable,
		dest.Scheme, host, port, dest.Path, cfg.DestTable,
		cfg.SQLIncludeColumns, cfg.PrimaryKeys, cfg.SchemaNaming, cfg.NoLoadTimestamp, cfg.NoRunID,
	})
	if err != nil {
		return nil, fmt.Errorf("encode xmin identity: %w", err)
	}
	run := &XminRun{
		path: cfg.PostgresXminState, columns: slices.Clone(cfg.SQLIncludeColumns), keys: slices.Clone(cfg.PrimaryKeys),
		lock: flock.New(cfg.PostgresXminState + ".lock"),
	}
	locked, err := run.lock.TryLock()
	if err != nil {
		return nil, fmt.Errorf("lock xmin checkpoint: %w", err)
	}
	if !locked {
		return nil, fmt.Errorf("xmin checkpoint already in use")
	}
	if err := run.load(fmt.Sprintf("%x", sha256.Sum256(identity))); err != nil {
		return nil, errors.Join(err, run.Close())
	}
	s.xmin = run
	return run, nil
}

func (r *XminRun) load(binding string) error {
	data, err := os.ReadFile(r.path)
	if errors.Is(err, os.ErrNotExist) {
		r.state.Binding = binding
		return nil
	}
	if err != nil {
		return fmt.Errorf("read xmin checkpoint: %w", err)
	}
	if err := json.Unmarshal(data, &r.state); err != nil || r.state.Lower < 3 || r.state.Table == 0 {
		return fmt.Errorf("invalid xmin checkpoint")
	}
	if r.state.Binding != binding {
		return fmt.Errorf("xmin checkpoint belongs to a different source, destination, key or projection")
	}
	return nil
}

func (r *XminRun) Close() error {
	return r.lock.Close()
}

// Commit is called only after a successful merge and a complete source read.
func (r *XminRun) Commit() error {
	horizon := r.completed.Load()
	if horizon == 0 {
		return fmt.Errorf("cannot checkpoint an incomplete xmin read")
	}
	next := r.state
	next.Lower = horizon
	dir := filepath.Dir(r.path)
	file, err := os.CreateTemp(dir, ".xmin-*")
	if err != nil {
		return fmt.Errorf("create xmin checkpoint: %w", err)
	}
	defer func() { _ = os.Remove(file.Name()) }()
	err = json.NewEncoder(file).Encode(next)
	if err == nil {
		err = file.Sync()
	}
	if err := errors.Join(err, file.Close()); err != nil {
		return fmt.Errorf("write xmin checkpoint: %w", err)
	}
	if err := os.Rename(file.Name(), r.path); err != nil {
		return fmt.Errorf("replace xmin checkpoint: %w", err)
	}
	parent, err := os.Open(dir)
	if err != nil {
		return fmt.Errorf("open xmin checkpoint directory: %w", err)
	}
	return errors.Join(parent.Sync(), parent.Close())
}

func (r *XminRun) project(table *schema.TableSchema) error {
	if !slices.Equal(table.PrimaryKeys, r.keys) {
		return fmt.Errorf("xmin requires the declared PostgreSQL primary key in constraint order")
	}
	byName := make(map[string]schema.Column, len(table.Columns))
	for _, column := range table.Columns {
		byName[column.Name] = column
	}
	selected := make([]schema.Column, len(r.columns))
	for i, name := range r.columns {
		column, ok := byName[name]
		if !ok {
			return fmt.Errorf("unknown xmin source column %q", name)
		}
		selected[i] = column
	}
	table.Columns = selected
	return nil
}

func (r *XminRun) selectQuery(ctx context.Context, tx pgx.Tx, table string, columns []schema.Column) (string, uint64, error) {
	if len(columns) != len(r.columns) {
		return "", 0, fmt.Errorf("incomplete xmin projection")
	}
	for i, column := range columns {
		if column.Name != r.columns[i] {
			return "", 0, fmt.Errorf("unexpected xmin projection")
		}
	}
	// A zero-row read holds AccessShareLock with only column-level SELECT grants.
	probe := "SELECT " + quoteIdentifier(r.keys[0]) + " FROM ONLY " + quoteTableName(table) + " LIMIT 0"
	if _, err := tx.Exec(ctx, "SET LOCAL row_security = off; SET LOCAL TIME ZONE 'UTC'; "+probe); err != nil {
		return "", 0, fmt.Errorf("prepare xmin snapshot: %w", err)
	}
	const snapshot = `
		SELECT c.oid, pg_snapshot_xmin(s)::text, pg_snapshot_xmax(s)::text
		FROM pg_catalog.pg_class c CROSS JOIN pg_current_snapshot() s
		WHERE c.oid = $1::regclass AND c.relkind = 'r' AND c.relpersistence = 'p'
		  AND NOT pg_is_in_recovery()
		  AND NOT EXISTS (SELECT 1 FROM pg_catalog.pg_inherits WHERE inhparent = c.oid)`
	var oid uint32
	var xmin, xmax string
	if err := tx.QueryRow(ctx, snapshot, quoteTableName(table)).Scan(&oid, &xmin, &xmax); err != nil {
		return "", 0, fmt.Errorf("xmin requires a regular permanent table on a primary: %w", err)
	}
	if r.state.Table != 0 && oid != r.state.Table {
		return "", 0, fmt.Errorf("xmin source table was replaced; reset the checkpoint")
	}
	r.state.Table = oid
	horizon, err := strconv.ParseUint(xmin, 10, 64)
	if err != nil {
		return "", 0, fmt.Errorf("parse snapshot xmin: %w", err)
	}
	upper, err := strconv.ParseUint(xmax, 10, 64)
	if err != nil {
		return "", 0, fmt.Errorf("parse snapshot xmax: %w", err)
	}
	predicate, err := xminPredicate(r.state.Lower, horizon, upper)
	if err != nil {
		return "", 0, err
	}
	return buildSelectQuery(table, columns, source.ReadOptions{}) + predicate, horizon, nil
}

func xminPredicate(lower, horizon, upper uint64) (string, error) {
	if horizon < 3 || horizon < lower || upper < horizon {
		return "", fmt.Errorf("PostgreSQL snapshot regressed; check source and reset xmin checkpoint")
	}
	if lower == 0 {
		return "", nil
	}
	// Tuple IDs are 32-bit. Measure forward from the last snapshot's oldest
	// active xid, including transactions that committed out of order. An old
	// frozen tuple with the same low bits can only cause a redundant upsert.
	const modulus = 1 << 32
	if upper-lower >= modulus/2 {
		return "", fmt.Errorf("xmin checkpoint too old; reset for a full snapshot")
	}
	return fmt.Sprintf(" WHERE (xmin::text::bigint + %d) %% %d < %d", modulus-lower%modulus, modulus, upper-lower), nil
}
