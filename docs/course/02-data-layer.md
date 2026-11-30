Title: The data layer: migrations, sqlc, pagination, tests
Part: Foundations
Time: 2 hours
Summary: Versioned schema, type-safe SQL with sqlc, keyset pagination, and integration tests against a real Postgres.

## Goal

A catalog `events` table managed by migrations, queried through generated Go code, listed with stable pagination, and covered by tests that run against a real throwaway Postgres.

## The idea

### Migrations: the schema has a history

A database schema is code. Put every change in a numbered file so any environment can be brought to the same state, and so you can roll back:

```
migrations/
  000001_create_events.up.sql
  000001_create_events.down.sql
  000002_add_poster_url.up.sql
  000002_add_poster_url.down.sql
```

Apply with `golang-migrate`:

```bash
migrate -path services/catalog/migrations \
  -database "postgres://eventx:eventx@localhost:5433/eventx?sslmode=disable" up
```

!!! warning "Never edit an applied migration"
    Once a migration has run anywhere other than your laptop, treat it as immutable. Fix mistakes with a *new* migration. Editing history gives you databases that look the same on paper and differ in reality.

### sqlc: write SQL, get Go

An ORM hides SQL. **sqlc** does the opposite: you write real SQL in `.sql` files, and it generates type-checked Go functions. You get full control of the query (indexes, locks, `RETURNING`) and compile-time safety.

`sqlc.yaml`:

```yaml
version: "2"
sql:
  - engine: postgresql
    schema: migrations
    queries: queries
    gen:
      go:
        package: db
        out: internal/db
        sql_package: pgx/v5
        emit_json_tags: true
        overrides:
          - db_type: uuid
            go_type: github.com/google/uuid.UUID
          - db_type: timestamptz
            go_type: time.Time
```

`queries/events.sql`:

```sql
-- name: GetEvent :one
SELECT * FROM events WHERE id = $1;

-- name: CreateEvent :one
INSERT INTO events (title, category, description, duration_min)
VALUES ($1, $2, $3, $4)
RETURNING *;
```

Run `sqlc generate` and you get `db.Queries.GetEvent(ctx, id) (Event, error)`. If the SQL does not match the schema, generation fails: your migrations and your queries cannot drift apart silently.

### Keyset pagination (never OFFSET at scale)

`OFFSET 10000 LIMIT 20` makes Postgres read and discard 10,000 rows, and results shift if rows are inserted while the user pages. **Keyset pagination** remembers where you stopped:

```sql
-- name: ListEvents :many
SELECT * FROM events
WHERE (created_at, id) < (@after_created_at, @after_id)
ORDER BY created_at DESC, id DESC
LIMIT $1;
```

The tuple comparison `(created_at, id)` gives a total order even when two rows share a timestamp. Back it with an index on exactly those columns, in the same order:

```sql
CREATE INDEX events_created_idx ON events (created_at DESC, id DESC);
```

The API returns an **opaque cursor** (base64 of the last row's `(created_at, id)`), never raw page numbers. Fetch `limit + 1` rows: if you got the extra one there is a next page, and you drop it before responding.

!!! try "Try it"
    Insert 100,000 rows. Compare `EXPLAIN ANALYZE` for `OFFSET 90000 LIMIT 20` against the keyset version. Look at "rows removed" and the execution time.

### Make the schema refuse bad data

Constraints are the last line of defence and they never have bugs in the app layer:

```sql
CREATE TABLE events (
    id           UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    title        TEXT NOT NULL,
    category     TEXT NOT NULL,
    duration_min INTEGER NOT NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT events_title_not_blank CHECK (length(trim(title)) > 0),
    CONSTRAINT events_duration_positive CHECK (duration_min > 0),
    CONSTRAINT events_category_valid CHECK (category IN
        ('movie','concert','comedy','sports','theatre','conference','other'))
);
```

## Build it

1. Write migration `000001` for `events`. Apply it. Run `\d events` in `psql` and read what you created.
2. Add `queries/events.sql` with Get, Create, List, Delete. Run `sqlc generate`; open `internal/db/events.sql.go` and read the generated code.
3. Add a thin HTTP layer: `GET /events`, `GET /events/{id}`, `POST /events`. Validate input in the handler (length limits, allowed category), map `pgx.ErrNoRows` to `404`, and unique/check violations to `409`/`422`.
4. Open the connection pool once in `main` with `pgxpool.New`, pass it down, and close it on shutdown.

!!! tip "Pool settings"
    Set `MaxConns` deliberately (start with 10 per service). Every service replica multiplies it, and Postgres has a hard connection limit. Too many connections is a common production outage.

## Prove it: tests against a real database

Mocks of the database tell you your mock works. Use **Testcontainers** to start a real Postgres per test run:

```go
func newDB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	ctx := context.Background()
	pg, err := postgres.Run(ctx, "postgres:17-alpine",
		postgres.WithDatabase("test"), postgres.WithUsername("u"), postgres.WithPassword("p"),
		postgres.BasicWaitStrategies())
	if err != nil { t.Fatal(err) }
	t.Cleanup(func() { _ = pg.Terminate(ctx) })

	dsn, _ := pg.ConnectionString(ctx, "sslmode=disable")
	applyMigrations(t, dsn)   // run the same .up.sql files
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil { t.Fatal(err) }
	t.Cleanup(pool.Close)
	return pool
}
```

Test the real behaviours:

- A bad category is rejected by the database even if you bypass the handler.
- Pagination returns every row exactly once, newest first, across pages, with ties on `created_at`.
- A deleted event is gone.

Mark them skippable so quick runs stay fast:

```go
if testing.Short() { t.Skip("needs Docker") }
```

```bash
go test -short ./...                                   # unit tests only
TESTCONTAINERS_RYUK_DISABLED=true go test -p 1 ./...   # everything
```

## Pitfalls

!!! warning "sqlc and `NULL`"
    Nullable columns generate `pgtype.Text`-style wrappers unless you override them. Decide early: either make columns `NOT NULL` with defaults, or keep the wrappers. Mixed styles make handlers noisy.

!!! warning "Counting the page, not the table"
    `COUNT(*)` over a big table on every list request is slow. Keyset pagination deliberately has no "total pages". If the UI really needs a total, cache it.

## Exercises

1. Add a `GET /events?category=movie` filter. Which index serves it, and does it still support keyset order?
2. Write a test that inserts two rows with the *same* `created_at` and proves the cursor does not skip or repeat either one.
3. Make the cursor tamper-proof enough: what happens when a client sends garbage? (Answer: `400`, never a panic or a SQL error.)
