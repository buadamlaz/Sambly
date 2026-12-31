# Sambly — Database

SQLite, opened by `internal/db.Open` at the path in `database.path`
(default `./data/sambly.db`). Connection pragmas: `busy_timeout=5000`,
`foreign_keys=1`, `journal_mode=WAL`. The pool is capped at a single
connection (`SetMaxOpenConns(1)`) — SQLite serializes writers regardless,
so this makes that explicit rather than surfacing as intermittent
`SQLITE_BUSY` errors under concurrent handlers.

## Migrations

Plain `.sql` files under `internal/db/migrations/`, embedded via
`go:embed` and applied in filename order inside a transaction, tracked in
`schema_migrations (version, applied_at)`. Filenames are
`NNNN_description.sql`; `NNNN` is the version. There is no down-migration
mechanism — a schema change ships as a new forward migration.

To add a migration: create `internal/db/migrations/000N_description.sql`
with the next number, and it is picked up automatically on next startup.

## Schema

### `users`

Sambly's own application accounts — **not** Samba accounts (see
`docs/SECURITY.md: Application authentication vs. Samba accounts`).

| Column | Type | Notes |
|---|---|---|
| `id` | INTEGER PK | |
| `username` | TEXT UNIQUE | |
| `password_hash` | TEXT | Argon2id, see `internal/auth/password.go` |
| `role` | TEXT | `'admin'` only for now; `CHECK` constrains the value so adding a role is a migration, not a silent typo |
| `locale` | TEXT | e.g. `en`, `tr` — the user's stored UI language |
| `enabled` | INTEGER (0/1) | Disabling a user does not delete it |
| `created_at`, `updated_at` | TEXT (RFC 3339) | |

### `sessions`

| Column | Type | Notes |
|---|---|---|
| `id` | TEXT PK | Public half of the split session token |
| `user_id` | INTEGER FK → `users.id` | `ON DELETE CASCADE` |
| `token_hash` | BLOB | `sha256(secret)`; the secret itself is never stored |
| `csrf_token` | TEXT | Returned to the client, never stored in a second cookie |
| `created_at`, `last_seen_at`, `expires_at` | TEXT (RFC 3339) | Idle timeout uses `last_seen_at`; absolute lifetime uses `expires_at` |
| `ip`, `user_agent` | TEXT | Recorded at creation for audit/support, not re-validated per request |

### `login_attempts`

Append-only. One row per attempt, used by `internal/ratelimit` to compute
a sliding-window lock and to recognise addresses that signed in during the
last 30 days. Older rows are removed by the hourly housekeeping, as are
expired sessions.

| Column | Type | Notes |
|---|---|---|
| `id` | INTEGER PK | |
| `username`, `ip` | TEXT | Indexed together with `created_at` for the rate-limit query |
| `success` | INTEGER (0/1) | |
| `created_at` | TEXT (RFC 3339) | |

### `audit_log`

Append-only administrative trail. Written only by `internal/audit` —
never accepts client-supplied fields directly into the row (see
`docs/SECURITY.md`).

| Column | Type | Notes |
|---|---|---|
| `id` | INTEGER PK | |
| `ts` | TEXT (RFC 3339) | |
| `actor` | TEXT | Username, or `'system'` for server-initiated events (e.g. a failed login for an unknown user) |
| `action` | TEXT | Stable dotted code, e.g. `auth.login.success` |
| `target` | TEXT | What the action applied to |
| `result` | TEXT | `ok` \| `denied` \| `error` |
| `ip`, `request_id` | TEXT | Correlates to `X-Request-Id` / access log |
| `detail` | TEXT | Free-text context; never a password, token, or secret |

### `settings`

Generic key/value store for application-level settings that don't warrant
their own table (`key TEXT PRIMARY KEY, value TEXT NOT NULL`,
`internal/store.SettingsRepo`). Used by the General settings
tab for three site-wide *defaults* — `default_locale`, `date_format`,
`default_theme` (`GET`/`PUT /api/v1/settings`, `docs/API.md`) — each
applied by a client only when that browser has no preference of its own
already in a cookie; a personal choice always wins over whatever
is stored here. Still open to future unrelated keys the same way.

### `samba_managed_users`

Added in `0002_managed_users.sql`. Bookkeeping only: records whether a
Samba user's Unix backing account was created by Sambly itself. It no
longer gates anything -- Sambly offers deleting any Samba account's
Unix account regardless of who created it. See `docs/SECURITY.md:
Samba user lifecycle`.

| Column | Type | Notes |
|---|---|---|
| `username` | TEXT PK | The Samba/Unix username |
| `created_at` | TEXT (RFC 3339) | When Sambly created the backing account |

A row is removed only when the Unix account it describes is actually
deleted (`internal/store.ManagedUserRepo.Unmark`) — never when just the
Samba passdb entry is removed, since the Unix account may still exist.

### `schema_migrations`

Migration bookkeeping only; not part of the application data model.

## What is deliberately absent

- No Samba passwords or Samba account data — Samba's own `passdb` remains
  the source of truth for Samba accounts;
  Sambly reads and manages it via `smbpasswd`/`pdbedit`, not
  duplicate it into SQLite.
- No plaintext or reversibly-encrypted secret of any kind.
