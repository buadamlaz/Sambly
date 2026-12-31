# Sambly — Architecture

## Overview

Sambly is a single Go binary that serves a JSON API and a static frontend,
backed by a local SQLite database. There is no separate application
server, message queue, or background worker process. This matches the
target deployment: a home server or small NAS, run under systemd, often
with no internet-facing exposure at all.

```
                 ┌─────────────────────────────┐
 browser  ─────► │  cmd/sambly (net/http)      │
                 │  ┌────────────────────────┐  │
                 │  │ middleware chain        │  │
                 │  │ (request id, security   │  │
                 │  │  headers, recover, log) │  │
                 │  └────────────────────────┘  │
                 │  ┌────────────┬─────────────┐│
                 │  │ /api/v1/*  │ static files ││
                 │  └────────────┴─────────────┘│
                 └───────────┬─────────────────┘
                             │
        ┌───────────┬────────┴────────┬─────────────┐
        ▼           ▼                 ▼             ▼
   internal/auth  internal/store  internal/audit  internal/ratelimit
   (sessions,      (users, later   (append-only    (login attempt
    passwords)      shares/etc.)    audit log)      throttling)
        │           │                 │             │
        └───────────┴────────┬────────┴─────────────┘
                              ▼
                        internal/db (SQLite)
```

## Module layout

| Path | Responsibility |
|---|---|
| `cmd/sambly` | Process entry point: loads config, wires dependencies, starts/stops the HTTP server. |
| `internal/config` | YAML configuration loading, defaults, validation. |
| `internal/db` | SQLite connection setup and embedded schema migrations. |
| `internal/store` | Database-backed repositories: `UserRepo` (Sambly's own application accounts), `SettingsRepo` (the generic `settings` key/value table Settings screens read/write), `ManagedUserRepo` (bookkeeping for which Samba accounts' Unix backing user Sambly itself created). No HTTP or Samba knowledge. |
| `internal/auth` | Password hashing (Argon2id) and server-side session management. |
| `internal/update` | Checks for a signed release, installs it, goes back if it does not work (`docs/RELEASE.md`). `cmd/sambly-release` makes the releases. |
| `internal/ratelimit` | Login/password-change attempt throttling, backed by the `login_attempts` table. |
| `internal/audit` | Writes to and queries the append-only `audit_log` table — category filtering, free-text search, offset pagination, and age-based retention pruning. |
| `internal/i18n` | Loads `locales/<lang>/<namespace>.json` and resolves translation keys with fallback. |
| `internal/samba` | Samba detection, systemd service control, `testparm`, the byte-preserving smb.conf block parser/writer, Samba user/group management (`pdbedit`/`smbpasswd`/`useradd`/`usermod`/`gpasswd`), `smbstatus`-derived sessions/open-files, log parsing, S.M.A.R.T. disk health (`smartctl`), and network throughput sampling (`ss`) — every `exec.Command` call in the project lives here, behind narrow, validated functions. |
| `internal/files` | Sambly's own filesystem access layer — a security boundary entirely separate from Samba's share permissions: allowed-directory enforcement, symlink-escape protection, list/stat/mkdir/delete/rename/move/copy/upload/download, per-file permissions (`perm.go`), `.zip` archive compress/extract (`archive.go`), and the built-in text editor's read/write (`edit.go`). |
| `internal/hostmetrics` | Hand-rolled `/proc`/`/sys` readers (CPU, memory, disk I/O, temperature, physical volumes) backing the Monitoring screen — deliberately not `gopsutil`, to keep the project's small dependency footprint. |
| `internal/diskstat` | A thin `statfs` wrapper for real (non-quota) filesystem usage, shared by the Shares screen's usage bars and the Volumes card. |
| `internal/sysinfo` | Read-only host facts (hostname, OS, kernel, uptime) for the dashboard's "Server" card. No exec, just filesystem reads. |
| `internal/httpserver` | Route table, middleware, and HTTP handlers. The only package that knows about HTTP. |
| `locales` | Translation resources (17 languages, see `docs/I18N.md`). Embedded via `go:embed`. |
| `frontend` | Vue 3 + Vite frontend **source**. Builds into `web/` — see "Frontend" below. |
| `web` | The **built** frontend Go actually serves (`http.FileServerFS`), committed to the repo — see "Frontend" below for why. |
| `configs` | Example configuration (`sambly.example.yaml`). |

## Why this shape

- **No web framework.** Go 1.22+'s `net/http.ServeMux` supports method and
  path-parameter routing natively, which covers everything Sambly's API
  needs. Adding a router dependency would buy nothing.
- **No ORM.** Repositories in `internal/store` use `database/sql` with
  parameterized queries directly. The schema is small and stable enough
  that a query builder or ORM would add indirection without solving a real
  problem.
- **SQLite via `modernc.org/sqlite`.** A pure-Go driver (no cgo) means
  Sambly cross-compiles to a single static binary — important for
  installing on a NAS or minimal Debian image without a C toolchain.
- **One DB connection (`SetMaxOpenConns(1)`).** SQLite serializes writers
  regardless; a single connection makes that explicit instead of
  discovering it via intermittent `SQLITE_BUSY` errors under load.
- **Sessions are opaque split tokens in SQLite**, not JWTs. This avoids a
  signing secret to manage entirely, makes server-side revocation trivial
  (delete the row), and keeps the whole auth story inside one dependency
  Sambly already needs (SQLite). See `docs/SECURITY.md`.

## Request flow

1. `requestID` middleware assigns a correlation id (`X-Request-Id`).
2. `securityHeaders` sets CSP and related headers on every response.
3. `recoverPanic` converts a panic into a safe 500 instead of a crash.
4. `accessLog` records method/path/status/duration.
5. The mux dispatches to a handler. Handlers that require authentication
   are wrapped with `requireSession`; state-changing ones are additionally
   wrapped with `requireCSRF`.
6. Handlers call into `internal/store`, `internal/auth`, etc. — never
   `database/sql` directly — and write an `internal/audit` entry for
   anything security-sensitive.

## Frontend

**Vue 3 + Vite** (`frontend/`), building into `web/`, which Go serves
as-is. See `docs/DEPLOYMENT.md` for why the *build
output* is committed rather than built on the deployment target.

### Layout

| Path | Responsibility |
|---|---|
| `frontend/index.html`, `frontend/vite.config.js` | Vite entry point and config. `build.outDir` points at `../web` — that's the only place this project's build output goes. |
| `frontend/src/main.js` | Creates the Vue app, installs the router, mounts once `router.isReady()`. |
| `frontend/src/App.vue` | Resolves initial auth state (setup-incomplete / needs-login / authenticated) on mount and renders `LoginView` / `SetupView` / `AppShell` accordingly. Always mounts the global `ConfirmModal` and `ToastStack`. |
| `frontend/src/router.js` | One real Vue Router route per sidebar item (`/dashboard`, `/users`, `/shares`, `/files`, `/sessions`, `/openfiles`, `/smbconf`, `/settings`, `/logs`, `/monitoring`, `/audit`, `/profile`, ...) plus a catch-all redirect. Each route's `meta.section`/`meta.title` drive the header breadcrumb.  |
| `frontend/src/api.js` | `fetch` wrapper: same-origin credentials, CSRF header injection, typed errors; a separate XHR-based `upload()` helper for real per-file upload progress events. |
| `frontend/src/i18n.js` | Loads a locale bundle from `GET /api/v1/i18n/{locale}` into a reactive `ref`; `t(key, vars)` is used directly in templates, so a locale switch re-renders everywhere automatically, with no navigation needed. |
| `frontend/src/theme.js`, `toast.js`, `confirm.js`, `auth.js`, `samba.js`, `settings.js`, `layout.js`, `contextmenu.js`, `format.js` | Small reactive singletons (`reactive()`/`ref()` at module scope — no Pinia; the app doesn't need a state library) for theme (incl. a personal accent color), toast queue, the shared confirmation modal, session/user state, Samba status shared between the sidebar and the dashboard, site-wide settings defaults, the sidebar's collapsed state, the app-wide right-click context menu, and shared display formatting (byte sizes, rates). |
| `frontend/src/components/` | `AppShell.vue` (sidebar/header/collapse — sidebar links are `<RouterLink>`, so active-state highlighting and navigation come from Vue Router, not manual class toggling), `ThemeLocaleSwitch.vue`, `ConfirmModal.vue`, `ToastStack.vue`, `ContextMenu.vue` (one shared right-click menu, mounted once), `ShareWizard.vue` (the 5-step share create/edit wizard), `TextEditorModal.vue` (CodeMirror-based file editor), `SmartDiskCard.vue` (Monitoring's disk-health card), `PasswordField.vue` (a show/hide-toggle input reused everywhere a password is entered). |
| `frontend/src/views/` | One file per sidebar screen — `LoginView`, `SetupView`, `DashboardView`, `FilesView`, `SharesView`, `SessionsView`, `OpenFilesView`, `UsersView`, `SmbConfView`, `SettingsView`, `LogsView`, `MonitoringView`, `AuditView`, `ProfileView`. |
| `frontend/src/styles/` | `tokens.css`, `app.css`, `shell.css` — plain CSS, framework-agnostic, including the metric-hue tokens `--cpu`/`--ram`/`--net`/`--stor`/`--temp`. |

### Why this shape

- **Real routing for free.** Vue Router's `createWebHistory()` handles
  `pushState`/`popstate`/deep-linking correctly by construction.
- **No state library.** `reactive()`/`ref()` work perfectly well as
  module-level singletons outside component `setup()`; Pinia would add
  a dependency for a problem this app's state (auth, theme, one shared
  Samba-status object) doesn't have.
- **CSS stayed plain CSS.** No CSS-in-JS, no Tailwind: token-based
  stylesheets.
