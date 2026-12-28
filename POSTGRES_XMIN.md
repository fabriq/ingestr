# PostgreSQL `xmin` to Snowflake or PostgreSQL

Build the native CLI from this checkout with `nix build .#default`. The flake
exposes `packages.<system>.default` for `x86_64-linux`, `aarch64-linux` and
`aarch64-darwin` and uses the pinned Go 1.26 toolchain and upstream connector
registry. The binary is `result/bin/ingestr`. The [upstream license](LICENSE)
applies. Building all connectors takes substantial CPU, RAM and disk space.

## One invocation per table

Schedule the following command at the desired time (for example 02:00 UTC
daily). Inject `INGESTR_SOURCE_URI` and `INGESTR_DESTINATION_URI` as secrets,
using the formats `postgres://user:password@host:5432/database?sslmode=verify-full`
and `snowflake://user:password@account/database?warehouse=compute&role=loader`.
For a PostgreSQL target, set `INGESTR_DESTINATION_URI` to
`postgres://writer:password@host:5432/warehouse?sslmode=verify-full` instead.
Use a separate target table and checkpoint for each destination.
Percent-encode credentials. Leave `SOURCE_URI` and `DESTINATION_URI` unset:
these take precedence. Create `/state` as a private writable directory on a
persistent volume. Only the CLI and the volume are needed between runs.

```sh
export TZ=UTC SF_DISABLE_MINICORE=true INGESTR_DISABLE_TELEMETRY=true
./result/bin/ingestr ingest \
  --source-table public.orders --dest-table raw.orders \
  --incremental-strategy merge --primary-key id \
  --sql-include-columns id,status,updated_at \
  --postgres-xmin-state /state/orders.json \
  --schema-naming direct --no-load-timestamp --no-run-id \
  --yes --progress log
```

Use the regular PostgreSQL source on a primary running PostgreSQL 13+.
The reader needs database access, schema usage and SELECT on just the
allowlisted columns plus the `xmin` system column. For example:

```sql
GRANT USAGE ON SCHEMA public TO reader;
GRANT SELECT (id, status, updated_at, xmin) ON public.orders TO reader;
```

Schema discovery uses the reader's visible columns. A zero-row primary-key
read holds an access share lock for the snapshot without requiring table-wide
SELECT. Row-level filtering must be disabled for the reader. The Snowflake
role needs warehouse and database access and permissions to create, load,
merge and drop staging tables in the target schema. Pre-create the schema
or grant schema creation. A PostgreSQL writer needs schema usage and creation
rights, target read/write access and ownership for any necessary DDL.
No replication slot or background process is used.

Both URIs must name a single host and an explicit `/database`. Put the schema
in the table flags. PostgreSQL accepts `sslmode`, `sslrootcert`, `sslcert`,
`sslkey`, `connect_timeout` and `application_name` as query parameters.
Snowflake accepts `warehouse`, `role`, `authenticator`, `token`, `private_key`
and `private_key_passphrase`. Duplicate parameters and overrides such as
`host`, `port`, `dbname`, `service`, `options` and `search_path` are rejected.

Specify the declared PostgreSQL primary key in constraint order (repeat
`--primary-key` for composite keys). Keep keys immutable and unique in the
target. Supply exact, case-sensitive source names. The reader checks the
allowlist against catalog metadata and explicitly selects only these columns.
`xmin` is used in the predicate only. Newly added columns stay excluded.
Use simple, schema-qualified identifiers (`schema.table`) for both tables,
with no case collisions after Snowflake uppercasing.
Use regular permanent source tables without inheritance
children. Queries, externally supplied snapshots, partitioned parents, stream
mode, limits, additional filters, column overrides and discard policies are
unsupported.

An unbounded PostgreSQL numeric defaults to DECIMAL(38,9). An xmin read
fails before forwarding a batch that would round a checked numeric value.
Resolve the precision mismatch before retrying. Use `--schema-contract freeze`
to reject unexpected destination schema changes.

## Progress and recovery

- With no checkpoint, the first invocation merges a complete visible snapshot,
  even into an existing target. Later runs use a read-only repeatable-read
  transaction with UTC session time. The saved inclusive lower bound is
  `pg_snapshot_xmin(pg_current_snapshot())` from the last successful read.
  The current snapshot's `xmax` is the exclusive upper bound. An open writer
  holds the lower bound back, so later commits can replay and the older writer
  is picked up once visible. No maximum row ID or timestamp drives progress.
- A complete read and successful merge, including an empty merge, allow the
  checkpoint to advance. The CLI writes a private temporary file, syncs it,
  renames it and syncs its directory. Failures before replacement leave the old
  checkpoint in place. A crash after a successful merge can cause replay; the
  keyed merge must be safe to repeat.
- Use one canonical checkpoint path per target, shared by every invocation.
  Keep the sibling `.lock` file in place. The filesystem must support advisory
  locks, atomic rename and fsync. Concurrent use of the same path fails.
  Different paths or independent volumes cannot coordinate writers.
- The file records the source table OID, a 64-bit transaction horizon and a
  fingerprint of the destination scheme, endpoints, databases, tables,
  projection, keys and naming options. URI credentials are excluded. The new
  binding rejects checkpoints from the earlier Snowflake-only version; move
  them aside for a fresh snapshot. Changing the binding or recreating a
  source table fails closed. For a deliberate reset, stop writers, verify the
  source and destination and move the checkpoint aside before restarting.
  Do this after a database restore, source replacement behind the same endpoint,
  lost/recreated target or change to visibility or mapping. The CLI cannot
  detect every such change. Rebuild the target separately for an exact mirror.
- Tuple `xmin` is 32-bit. The query compares forward modular distance from the
  previous lower bound using the full snapshot IDs. An old tuple may replay
  across wrap. A regressing horizon or gap of at least 2³¹ transactions fails
  closed and requires investigation and a fresh snapshot.
- This scans the source table. It copies current inserts and updates, skips
  intermediate versions and leaves deleted rows and old keys in Snowflake.
  It does not propagate hard deletes, truncations or rows made visible solely
  by changing policies or attaching existing data.

## Tests

Run `make generate` and `go test ./internal/config ./pkg/source/postgres ./pkg/pipeline ./cmd`.
For the optional integration tests, point `INGESTR_XMIN_TEST_URI` at a
disposable PostgreSQL database with permission to create roles, tables and
schemas. Use a TCP URI with an explicit database and permit password login
for the temporary reader:

```sh
go test -tags integration -run TestXmin -count=1 ./pkg/source/postgres ./pkg/pipeline
```

The pipeline test uses a reader with column grants only and a PostgreSQL
destination. Target check constraints exercise merge failure and replay.
