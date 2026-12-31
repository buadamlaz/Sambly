# Sambly — API Reference

All endpoints are under `/api/v1`. Responses are JSON. Errors always use
the shape:

```json
{
  "code": "invalid_credentials",
  "message": "The username or password is incorrect.",
  "request_id": "af45c14dcfe0adc6"
}
```

`code` is a stable, language-neutral identifier clients may branch on.
`message` is localized to the caller's resolved locale (see
`docs/I18N.md`). `request_id` matches the `X-Request-Id` response header
and the corresponding `internal/audit` / access-log entry, for support and
debugging.

Locale resolution order (`internal/httpserver/respond.go`): `?locale=`
query parameter → `sambly_lang` cookie (the language picked in this
browser) → the site's default (`default_locale`).

## Authentication model

Sambly uses HttpOnly, SameSite=Lax session cookies (`sambly_session`) —
never bearer tokens in `localStorage`. Every state-changing request
additionally requires the CSRF token issued at login/setup, echoed
back in the `X-CSRF-Token` header. See `docs/SECURITY.md`.

## Endpoints

### `GET /api/v1/setup/status`

- **Auth:** none.
- **Response `200`:** `{"setup_complete": bool, "code_required": bool}`.
  `code_required` tells whether this visitor must enter the one-time code
  from the log.

### `POST /api/v1/setup/admin`

Creates Sambly's first administrator account. Only reachable while zero
application users exist.

- **Auth:** none (but see the guard below — this is not a standing
  endpoint).
- **Body:** `{"username": string, "password": string, "locale": "en"|"tr", "code": string}`
- **Response `201`:** `{"username", "role", "locale", "csrf_token"}` and
  sets the session cookie — the new administrator is signed in
  immediately.
- **Errors:** `validation_error` (400, bad username), `password_too_weak`
  (400, see `docs/SECURITY.md: Password storage` for the exact rule),
  `setup_code_invalid` (403), `setup_already_complete` (409, once any user exists), `internal_error`
  (500).
- **Audit:** `setup.completed`.

### `POST /api/v1/account/password`

Lets the signed-in administrator change their own **console** password --
the Sambly application account in the `users` table, not a Samba/
`smbpasswd` account (see `docs/SECURITY.md: Application authentication
vs. Samba accounts`). The new password must meet the exact same rule as
first-run setup's own admin account (`minPasswordLength`, currently 8
characters) -- one shared constant, not two separate rules. On success,
every *other* session for this account is ended (`auth.DestroyOthers`),
so a credential someone else obtained can no longer keep using an
already-open console session; the session making this request is
untouched.

- **Auth:** required session + `X-CSRF-Token`.
- **Body:** `{"current_password": string, "new_password": string}`.
- **Response `200`:** `{"changed": true}`.
- **Errors:** `validation_error` (400, missing current password),
  `password_too_weak` (400, new password fails the strength rule -- see
  `docs/SECURITY.md: Password storage`), `password_unchanged` (400, new
  password identical to the current one), `current_password_incorrect`
  (401), `rate_limited` (429, wrong-current-password guesses share
  `/auth/login`'s own username+IP lockout -- see `docs/SECURITY.md`),
  `internal_error` (500).
- **Audit:** `account.password_changed`, including on a wrong-current-
  password failure (`result: denied`).

### `GET /api/v1/account/sessions`

The browsers signed in to Sambly with this account, latest activity first.
Sessions past their idle or absolute limit are left out.

- **Auth:** required session.
- **Response `200`:** `{"sessions": [{"id", "current": bool, "ip",
  "user_agent", "created_at", "last_seen_at"}]}`. `ip` is the address at
  sign-in; `user_agent` is cut at 300 bytes.
- **Errors:** `internal_error` (500).

### `DELETE /api/v1/account/sessions` and `DELETE /api/v1/account/sessions/{id}`

Ends all other sessions of this account, or one of them. Never the one that
asks: that is what `POST /api/v1/auth/logout` is for.

- **Auth:** required session + `X-CSRF-Token`.
- **Response `200`:** `{"closed": <number>}`.
- **Errors:** `not_found` (404, no such other session), `internal_error`
  (500).
- **Audit:** `auth.session_closed`, target: the closed session's address, or
  `all others`.

### `GET /api/v1/sambly`

- **Auth:** required session.
- **Response `200`:** `{"started_at", "config_path", "changed": ["filesystem.allowed_dirs", ...],
  "config_error"}`: Sambly's settings file, which settings in it differ from
  what Sambly started with, and why Sambly would not start with it as it is
  now ("" = it would).

### `POST /api/v1/sambly/restart`

- **Auth:** required session + CSRF header.
- Starts Sambly again, with the settings file as it is now. Samba goes on and
  sessions stay signed in.
- **Response `202`:** as above. Sambly is back when `started_at` has changed.
- **Errors:** `own_config_invalid` (409, see `config_error`),
  `restart_not_now` (409, an update is being installed or tried out).
- **Audit:** `service.restarted`, target `sambly`.

### `GET /api/v1/update`

- **Auth:** required session.
- **Response `200`:** `{"version", "unsupported": "" | "dev" | "no_key" |
  "custom_web", "latest", "available": bool, "notes_url", "checked_at":
  RFC3339 | null, "check_error", "installing": version or "",
  "install_error", "last": {"from", "to", "ok"} | null}`. The errors are ""
  or one of `unreachable`, `signature`, `checksum`, `platform`, `trial`,
  `failed`. `checked_at` is the last check that worked. `last` is the outcome of the last installation; `ok: false` means
  the old version came back.

### `POST /api/v1/update/check`

Asks the release server now; answers like the above, also if that failed.

- **Auth:** required session + `X-CSRF-Token`.

### `POST /api/v1/update/install`

- **Auth:** required session + `X-CSRF-Token`.
- **Body:** `{"version"}`, the `latest` of the last check.
- **Response `202`:** like `GET`, with `installing` set. Sambly restarts when
  it is ready; poll `GET` until `version` changes or `installing` is empty.
- **Errors:** `validation_error` (400), `update_not_possible` (409: another
  version than the one on offer, already installing, or not supported).
- **Audit:** `update.started`, then `update.installed`, `update.failed` or
  `update.rolled_back`.

### `GET /api/v1/i18n/{locale}`

Returns the full translation bundle for a locale (falling back per-key to
the default locale), for the static frontend to render from client-side
JavaScript.

- **Auth:** none.
- **Response `200`:** `{"locale": string, "strings": {"namespace.key": "..."}}`.

### `GET /api/v1/settings`

Site-wide defaults for language, date/time format, and theme
(`internal/store.SettingsRepo`, the `settings` key/value table) — see
`docs/DATABASE.md: settings`. Reachable without a session for the same
reason as `GET /api/v1/i18n/{locale}`: the login screen itself needs
these before anyone has authenticated.

- **Auth:** none.
- **Response `200`:** every key below, each filled from a hardcoded
  fallback if never written yet (never omitted):
  - `default_locale`: `"en"` \| `"tr"` (default `"en"`)
  - `date_format`: `"ymd_24h"` \| `"dmy_24h"` \| `"mdy_12h"` (default `"ymd_24h"`)
  - `default_theme`: `"light"` \| `"dark"` \| `"system"` (default `"light"`)
  - `disk_alert_threshold`, `update_check`, `audit_retention_days`: see Settings; values outside the offered ones are refused
    and `default_accent`: `"#00BBAB"` \| `"#4F63FF"` \| `"#7C3AED"` \|
    `"#D97706"` \| `"#475569"` — the look until a browser picks its own.
    Told without a session, like `default_locale` and `date_format`.
  - `default_view`: `"list"` \| `"grid"` (default `"list"`) — Files
    browser's own default view.
  - `show_hidden`: `"true"` \| `"false"` (default `"false"`) — whether
    dot-prefixed entries show by default in the file browser.
  - `session_timeout_minutes`: `"15"` \| `"30"` \| `"120"` (default
    `"30"`) — live-applied to `internal/auth.Manager`'s idle timeout the
    moment it's saved, no restart required.
  - `login_lockout`: `"3:15"` \| `"5:15"` \| `"10:60"` (default `"5:15"`,
    `<max attempts>:<window minutes>`) — live-applied to
    `internal/ratelimit.LoginLimiter`.
  - `audit_enabled`: `"true"` \| `"false"` (default `"true"`) — when
    `"false"`, `internal/audit.Logger.Log` is a no-op; the write that
    disables it is itself always logged first (see the handler).
  - `confirm_dangerous_actions`: `"true"` \| `"false"` (default
    `"true"`) — gates only the confirm dialogs `frontend/src/confirm.js`
    marks `dangerous: true` (deletions, service stop/restart); an
    unsaved-changes discard guard (Share wizard, text editor) always
    fires regardless of this setting.
  - `share_default_create_mask` / `share_default_dir_mask`: 3-4 digit
    octal strings (defaults `"0660"` / `"0770"`) — pre-fill the Share
    wizard for a *new* share only; never touch an existing share.
  - `share_default_recycle` / `share_default_veto`: `"true"` \|
    `"false"` (both default `"true"`) — same pre-fill-only scope.
  - `conf_backup_keep`: `"10"` \| `"20"` \| `"50"` \| `"100"` (default
    `"20"`) — how many smb.conf backups are kept, live-applied to
    `samba.SetConfBackupKeep`. Lowering it deletes nothing by itself; the
    extra ones go when the next backup is written.

### `PUT /api/v1/settings`

Updates one or more of the keys above. Each client applies a returned
value only as a *default* — it never overrides a preference a particular
browser has already stored for itself in `localStorage`
(`frontend/src/theme.js`, `frontend/src/i18n.js`,
`frontend/src/views/FilesView.vue`'s own view/hidden-files preference).

- **Auth:** required session + `X-CSRF-Token`.
- **Body:** a partial object with any subset of the keys above — each
  value must be one of its closed set (`share_default_create_mask`/
  `share_default_dir_mask` instead match a `^[0-7]{3,4}$` pattern). Every
  key in the request is validated before any of them are written, so one
  bad key changes nothing.
- **Response `200`:** `{"updated": true}`.
- **Errors:** `validation_error` (400, unknown key or out-of-set value),
  `internal_error` (500).
- **Audit:** `settings.updated`, once per key, including on failure.

### `POST /api/v1/auth/login`

- **Auth:** none.
- **Body:** `{"username": string, "password": string, "remember": bool}`.
  Without `remember` the cookie ends with the browser session.
- **Response `200`:** `{"username", "role", "locale", "csrf_token"}` and
  sets the session cookie.
- **Errors:** `validation_error` (400), `invalid_credentials` (401),
  `account_disabled` (403), `rate_limited` (429, includes a `{minutes}`
  placeholder in the message), `internal_error` (500).
- **Audit:** `auth.login.success` or `auth.login.failed`.
- **Rate limiting:** see `internal/ratelimit` and `docs/SECURITY.md`.
  Failed attempts against an unknown username still take a
  password-verification-shaped amount of time, to avoid a timing signal
  for account enumeration.

### `POST /api/v1/auth/logout`

- **Auth:** required session + `X-CSRF-Token` header matching the
  session's token.
- **Response `200`:** `{"signed_out": true}`. Clears the session cookie
  and deletes the session row server-side.
- **Errors:** `unauthorized` (401), `csrf_invalid` (403).
- **Audit:** `auth.logout`.

### `GET /api/v1/auth/me`

Used by the frontend on every page load, before it's known whether a
session even exists yet, to detect one and obtain that page load's CSRF
token. Deliberately **not** guarded by `requireSession` and never
returns 401 — a missing/invalid session here is the expected, common
boot-time case (first visit, logged out, an expired session), not an
error, so it always answers `200` with an `authenticated` flag instead.
This is the one exception to every other session-guarded route's normal
401 behavior, made specifically so the browser's own console doesn't log
a "failed to load resource" for something the frontend already handles
correctly either way.

- **Auth:** none required (the request itself is always accepted; the
  response reflects whether a valid session was found).
- **Response `200`, authenticated:** `{"authenticated": true, "username", "role", "locale", "csrf_token", "ip", "idle_timeout_minutes", "session_expires_at"}`.
  `ip` is this request's own client address (`clientIP`), not the address
  the session was originally created from -- always current, never
  stale. `idle_timeout_minutes` and `session_expires_at` (the absolute
  lifetime, RFC3339) feed the Profile screen's "session expires in"
  readout -- a best-effort estimate computed client-side from whichever
  is sooner, since every authenticated request (this one included)
  refreshes the idle timer server-side (`docs/SECURITY.md`).
- **Response `200`, not authenticated:** `{"authenticated": false}`.

### `GET /api/v1/samba/status`

- **Auth:** required session.
- **Response `200`:**
  ```json
  {
    "installed": true,
    "version": "4.19.5-Debian",
    "config_path": "/etc/samba/smb.conf",
    "sambly_version": "1.0.0",
    "allowed_dirs": ["/home", "/mnt"],
    "services": {"smbd": "running", "nmbd": "running"},
    "enabled": {"smbd": true, "nmbd": true},
    "restart_needed": [],
    "file_audit_all": false,
    "netbios": true,
    "server": {"hostname": "nova", "os": "Debian GNU/Linux 12 (bookworm)", "kernel": "6.1.0-13-amd64", "uptime_seconds": 12345}
  }
  ```
  `services` values are one of `running`, `stopped`, `error`,
  `not_installed` (Sambly's own vocabulary, not systemd's). `enabled` is
  whether each service starts on boot (`systemctl is-enabled`) —
  Settings > Service's "Start on boot" toggle reads/writes it.
  `restart_needed` names the services still running with older values of
  settings they read only at start (interfaces, ports; for nmbd also the
  workgroup and NetBIOS name). It outlives a restart of Sambly, clears when
  the service restarts by any means, and when the change is taken back.
  `file_audit_all` is `[global]`'s file auditing. `netbios` is false while
  smb.conf says `disable netbios = yes`; `nmbd` is then stopped on purpose.
  `version` is Samba's, `sambly_version` Sambly's own (`dev` unless built as a
  release). The login page never learns it.
  `allowed_dirs` is `config.Filesystem.AllowedDirs` verbatim -- the root
  directories a share's path (and the file browser)
  may resolve into; used to hint/validate the Shares wizard's path field
  client-side (the server enforces the same rule independently, see
  `POST /api/v1/samba/shares` below).
- Detection and service status checks run live on every call (`smbd
  --version`, `smbd -b`, `systemctl is-active ...`) — there is no
  polling loop or cache, so this only costs anything when a human loads
  the dashboard. See `internal/samba`.

### `POST /api/v1/samba/services/{name}/{action}`

- **Auth:** required session + `X-CSRF-Token`.
- `name` ∈ `smbd`, `nmbd` (`winbind` is a valid, controllable service
  name in `internal/samba` but is not surfaced anywhere -- this
  deployment has no domain/AD use for it); `action` ∈ `start`, `stop`,
  `restart`, `reload`, `enable`, `disable` — anything else is
  `validation_error` (400) without ever reaching a shell. `enable`/
  `disable` control autostart (`systemctl enable`/`disable`) and don't
  change whether the service is currently running.
- **Response `200`:** `{"service": "smbd", "state": "running", "enabled": true}`
  (both re-checked after the action, regardless of which one it changed).
- **Errors:** `validation_error` (400), `samba_unavailable` (503, e.g.
  `systemctl` not present or the unit doesn't exist — check server logs
  for the real command output), `unauthorized`/`csrf_invalid`.
- **Audit:** `service.started` / `.stopped` / `.restarted` / `.reloaded`
  / `.enabled` / `.disabled`, recorded with `result: error` (and the
  underlying error in `detail`, never sent to the client) when the
  command itself fails.

### `POST /api/v1/samba/testparm`

- **Auth:** required session + `X-CSRF-Token`.
- Always validates the server's own detected/configured `smb.conf` —
  there is no way to point it at an arbitrary path from the request.
- **Response `200`:** `{"ok": bool, "warnings": [...], "errors": [...]}`.
- **Errors:** `samba_unavailable` (503).
- Used by the smb.conf editor's Validate button.

### `GET /api/v1/samba/global`

Reads specific `[global]` smb.conf directives — Settings > Service
(server identity), Security (protocol/encryption, network exposure) and
Logging & audit's own real fields, distinct from the generic
`GET /api/v1/settings` KV store and from the raw-text `smb.conf` editor
(`GET/PUT /api/v1/samba/conf`). An admin's own hand-added directives
outside this list are never touched or shown here — see
`samba.ApplySetGlobalDirectives`'s byte-preservation guarantee.

- **Auth:** required session.
- **Response `200`:**
  ```json
  {
    "workgroup": "NOVA", "netbios_name": "", "server_string": "", "netbios": true,
    "min_protocol": "", "server_signing": "", "smb_encrypt": "",
    "restrict_anonymous": false,
    "interfaces": "", "hosts_allow": "", "bind_interfaces_only": false,
    "log_level": "", "max_log_size": "", "full_audit": false,
    "available_interfaces": [
      {"name": "eth0", "kind": "lan", "network": "192.168.1.0/24",
       "addresses": ["192.168.1.5/24"], "matched_by": []}
    ]
  }
  ```
  `available_interfaces` lists the server's interfaces that are up
  (`kind`: `lan`, `vpn`, `docker`, `loopback`, by name);
  `matched_by` holds the entries of `interfaces` that select each one.
  Another spelling of an offered value is returned as the offered one
  (`SMB2_10` as `SMB2`, `required` signing as `mandatory`); a hand-written
  value without a counterpart is returned as it is.
  An empty string (or `false`) means the directive isn't set in
  smb.conf — Samba's own built-in default applies, not a value Sambly
  invented.
- **Errors:** `samba_unavailable` (503).

### `PUT /api/v1/samba/global`

Partial update: a field left out of the body leaves that directive
untouched, so Settings' three tabs can each save their own fields
without clobbering the others'. Goes through the exact same safe-commit
pipeline as every share write (`testparm -s` → timestamped backup →
atomic replace → `smbd` reload) — see `docs/SECURITY.md`.

- **Auth:** required session + `X-CSRF-Token`.
- **Body:** any subset of the fields `GET` returns. `min_protocol` ∈
  `""`, `SMB2`, `SMB3_00`, `SMB3_11`; `server_signing` ∈ `""`, `mandatory` (for SMB2
  and later `auto` and `desired` do what the default does); `smb_encrypt` ∈ `""`, `off`, `desired`,
  `required`; `log_level` ∈ `""`, `0`, `1`, `2`, `3`; `max_log_size` is
  digits only or `""`; `workgroup`/`netbios_name` must match
  `^[A-Za-z0-9][A-Za-z0-9._-]{0,14}$` (NetBIOS's own charset/length
  limit); `interfaces`/`hosts_allow` must match
  `^[A-Za-z0-9.:*?](?:[A-Za-z0-9 ,._:/*?-])*$` (rejects
  shell-metacharacter-looking input before it ever reaches testparm). A
  new `interfaces` entry must match an interface of this server the way
  smbd matches it (name with wildcards, address, or network), a
  `hosts_allow` entry with digits or a slash must be a real address or
  network, and `bind_interfaces_only` is refused while no entry matches; `server_string`
  rejects embedded newlines and caps at 200 characters (free text, no
  further charset restriction). An empty string removes the directive
  (falls back to Samba's default). Real syntax validity beyond these
  filters is still testparm's job, not hand-rolled here.
- **Response `200`:** the same shape as `GET`, re-read after the write.
- **Errors:** `validation_error`, `interface_unknown`, `interface_not_own`,
  `interfaces_unreachable`, `hosts_entry_invalid` (400), `samba_unavailable` (503),
  `config_invalid` (422, testparm rejected the result — `{"detail": "..."}`).
- **Audit:** `global_config.updated`, `target` is the comma-joined list
  of directive keys the request touched.

### `GET /api/v1/samba/shares`

Lists every non-reserved section in smb.conf as a share -- including one
an admin hand-configured outside Sambly, exactly like `GET
/api/v1/samba/users` shows accounts Sambly didn't create. See
`docs/SECURITY.md: Share management`.

- **Auth:** required session.
- **Response `200`:** `{"shares": [Share, ...], "others": ["name", ...]}`; `others`
  are shares from an included file or the registry, not editable here. A
  `Share` is the following, plus `rev` (its version), `managed` (made with
  Sambly), and what is only shown: `extra` (other settings, as written),
  `kept` and `vfs_other`:
  ```json
  {
    "name": "Projects", "path": "/mnt/storage/projects", "comment": "Code and scratch work",
    "enabled": true, "browseable": true, "read_only": false, "guest": false,
    "valid_users": ["emma", "@family"], "read_users": [], "write_users": [],
    "mode": "0770", "recycle": true, "audit": true, "veto": true,
    "disk_used_percent": 42
  }
  ```
  `read_users`/`write_users` are each a subset of `valid_users` that
  overrides the share's blanket `read_only` default for just those
  members (smb.conf's `read list`/`write list`) -- e.g. one read-only
  member on an otherwise writable share, or one writable exception on an
  otherwise read-only share. Normally both are empty: a member who
  merely matches the blanket default needs no override. See
  `docs/SECURITY.md`.
  `disk_used_percent` is real filesystem usage for the share's path
  (`internal/diskstat`, `statfs`) -- `null` if it can't be read (path
  missing, platform unsupported). Sambly has no disk-quota system, so
  this is never a quota percentage.
- **Errors:** `samba_unavailable` (503, smb.conf unreadable).

### `POST /api/v1/samba/shares`

Creates a share: ensures the share's root directory exists with the
requested mode (creating it if necessary -- never recursive, never
touches existing contents beyond that one directory's own permission
bits), appends a new section to smb.conf, and commits it via the same
validate-backup-reload sequence every mutating share endpoint below
uses.

- **Auth:** required session + `X-CSRF-Token`.
- **Body:** `{"name", "path", "comment", "browseable", "read_only", "guest", "valid_users": [...], "read_users": [...], "write_users": [...], "mode", "create_mask", "recycle", "audit", "veto"}`.
  `name` must match `^[A-Za-z0-9_-]{1,32}$` (more permissive than a Unix
  account/group name -- this is what clients see and mount) and not
  collide with a reserved smb.conf section (`global`, `homes`,
  `printers`, `print$`, `netlogon`, `profiles`) or an existing share.
  `path` must resolve inside one of `config.Filesystem.AllowedDirs`.
  `mode` is 3-4 octal digits. `create_mask` (optional) limits new files
  and is cut down to what `mode` allows. `valid_users` must list at least
  one entry (a bare name or `@group`) unless `guest` is on. `read_users` and
  `write_users` are each optional and, if present, every entry must
  also appear in `valid_users` (an override for a non-member is
  rejected rather than silently accepted).
- **Response `201`:** the created `Share` (see above), plus
  `root_untouched` (true if the folder's owner and mode were left alone:
  the path is an allowed directory itself, other shares lie in it, or the
  share was set up by hand), `reopen` (true if connected clients get the
  change only when they open the share again), `inside` (the share whose
  folder this one lies in, or `""`) and, if smb.conf was saved but smbd did
  not reload it, a localized `warning`. Every endpoint that writes
  smb.conf can return `warning`.
- **Errors:** `validation_error` (400), `text_invalid` (400, trailing
  backslash or control character), `share_path_symlink` (400),
  `share_path_in_use` (409), `share_path_not_allowed` (400),
  `share_access_required` (400, empty `valid_users`),
  `share_name_exists` (409), `share_path_is_file` (409, `path` already
  exists but is a regular file, not a directory), `config_invalid` (422,
  `testparm` rejected the proposed file -- left completely untouched),
  `samba_unavailable` (503).
- **Audit:** `share.created`, including on failure.

### `PUT /api/v1/samba/shares/{name}`

Updates every field above except `name` and `enabled` (its own endpoints
below). Only the lines of settings that change are rewritten. For a share made
with Sambly the folder gets its group and mode again; the folder of one set up
by hand is left alone (`docs/SECURITY.md: Share management`).

- **Auth:** required session + `X-CSRF-Token`.
- **Body:** same shape as create, minus `name`, plus `rev`: the version being
  edited, from the last `GET` or save. Values the share has already are
  accepted even where create would refuse them.
- **Response `200`:** the updated `Share` with its new `rev`, plus
  `root_untouched` (see create).
- **Errors:** `validation_error` (400), `share_path_not_allowed` (400),
  `share_access_required` (400), `share_member_unknown` (400),
  `share_not_found` (404), `share_changed` (409, `rev` missing or old),
  `share_path_is_file` (409), `config_invalid` (422),
  `samba_unavailable` (503).
- **Audit:** `share.updated`, including on failure.

Every endpoint that changes a share or `[global]` can also answer
`conf_side_effect` (409: another share would change too) or `conf_no_effect`
(409: Samba would not use the change). Nothing has been written then.

### `DELETE /api/v1/samba/shares/{name}`

Removes the share's section from smb.conf entirely. Never touches the
filesystem -- files on disk are untouched, exactly like deleting a
Samba user never deletes their files. Also deletes the share's own
per-share ownership group (`samba.DeleteShareGroup`, best-effort, logged
but not fatal to the request on failure) -- see `docs/SECURITY.md:
Internal groups are hidden from the GUI, not renamed`.

- **Auth:** required session + `X-CSRF-Token`.
- **Response `200`:** `{"name", "deleted": true}`.
- **Errors:** `share_not_found` (404), `config_invalid` (422),
  `samba_unavailable` (503).
- **Audit:** `share.deleted`, including on failure.

### `POST /api/v1/samba/shares/{name}/enable` / `.../disable`

Toggles the section's `available` directive without touching any other
field -- reversible either direction, same pattern as the user
enable/disable endpoints.

- **Auth:** required session + `X-CSRF-Token`.
- **Response `200`:** the updated `Share`.
- **Errors:** `share_not_found` (404), `config_invalid` (422),
  `samba_unavailable` (503).
- **Audit:** `share.enabled` / `share.disabled`, including on failure.
- Disabling also force-closes every live connection already open to this
  share (`killShareSessions`, the same `smbcontrol <pid> close-share`
  primitive the Sessions screen's own Disconnect button and user-disable
  use -- one `session.disconnected` audit entry per connection closed,
  best-effort), so a client mid-transfer is actually cut off rather than
  merely blocked from reconnecting -- see `docs/SECURITY.md:
  Disable/suspend is not deletion`.

### `GET /api/v1/samba/sessions`

One row per (client, share) tree connection, joined from a single live
`smbstatus` run (`internal/samba/status.go` parses its plain-text
output -- no `--json` dependency). All KPIs, the legacy-protocol
banner, and search/filter are computed client-side from this list.

- **Auth:** required session.
- **Response `200`:** `{"sessions": [{"pid", "user", "group", "machine",
  "protocol", "encryption", "signing", "share", "connected_at",
  "connected_at_raw", "network"}, ...]}`. `connected_at` is RFC3339 and
  omitted if the timestamp didn't parse (`connected_at_raw` is always
  present, straight from `smbstatus`). `network` is `"lan"` or
  `"tailscale"` (classified from `machine` falling inside Tailscale's
  own 100.64.0.0/10 CGNAT range), or `""` if unparseable.
- **Errors:** `samba_unavailable` (503) if `smbstatus` itself is
  missing or fails to run (an empty result set, e.g. no connected
  clients, is a normal `200` with `"sessions": []`).

### `POST /api/v1/samba/sessions/disconnect`

Disconnects one client's connection to one share, via
`smbcontrol <pid> close-share <service>` -- the closest real primitive
Samba offers to "disconnect this client." There is no message type
narrower than a whole share connection, so this is also what
`POST /api/v1/samba/openfiles/close` calls underneath (see below); both
say so plainly in their own confirmation copy rather than implying a
more surgical action.

- **Auth:** required session + `X-CSRF-Token`.
- **Body:** `{"pid", "service"}` -- `pid` must be `^[0-9]{1,10}$` (never
  smbcontrol's own broadcast destinations like `"smbd"` or `"all"` --
  this must always be one specific process); `service` must be
  non-empty, ≤255 characters, no embedded newlines.
- **Response `200`:** `{"ok": true}`.
- **Errors:** `validation_error` (400), `samba_unavailable` (503, the
  smbcontrol call itself failed or the PID no longer exists).
- **Audit:** `session.disconnected`, target `"<service> (pid <pid>)"`,
  including on failure.

### `GET /api/v1/samba/openfiles`

`smbstatus`'s locked-files table. Samba has no primitive to release a
single open file handle without closing the whole share connection
that opened it (see `POST .../openfiles/close` below) -- this endpoint
itself is read-only.

- **Auth:** required session.
- **Response `200`:** `{"files": [{"pid", "user", "share", "share_path",
  "name", "deny_mode", "access", "rw", "oplock", "opened_at",
  "opened_at_raw"}, ...]}`. `user` is the numeric UID resolved to a
  username via `os/user.LookupId` (falls back to the raw UID string if
  that fails). `share` is the configured share name if `share_path`
  matches one of `GET /api/v1/samba/shares`' own paths, else the raw
  path. `opened_at` is RFC3339 and omitted if unparsed (`opened_at_raw`
  always present).
- **Errors:** `samba_unavailable` (503) if `smbstatus` fails to run (no
  open handles is a normal `200` with `"files": []`).

### `POST /api/v1/samba/openfiles/close`

Force-closes a file handle -- in reality, the same
`smbcontrol <pid> close-share <service>` call
`POST /api/v1/samba/sessions/disconnect` makes, since Samba has no
narrower primitive. A single-handle close doesn't exist: this closes every
other file that client also has open on the same share.

- **Auth:** required session + `X-CSRF-Token`.
- **Body:** `{"pid", "service"}`, same validation as
  `.../sessions/disconnect`.
- **Response `200`:** `{"ok": true}`.
- **Errors:** `validation_error` (400), `samba_unavailable` (503).
- **Audit:** `file.handle_closed`, target `"<service> (pid <pid>)"`,
  including on failure.

### `GET /api/v1/samba/network`

Feeds the Dashboard's Network throughput card, and will feed the future
Monitoring screen's own look-back picker. Samba itself exposes no byte
counters (`smbstatus` reports connections and locks, not bytes), so this
reads the kernel's own TCP accounting instead -- `ss -tni` (no state/port
filter -- see `internal/samba/nettraffic.go`'s doc comment for why a
filter silently breaks this), narrowed to smbd's ports (445/139) in Go,
diffed every 2s by a background sampler
(`internal/samba/nettraffic_sampler.go`) into a rolling **1-hour** window
-- ~1800 small structs, well under 100KB of RAM, nothing persisted (history
resets on restart). The sampler runs continuously regardless of how often
this endpoint is polled; it's read-only and never mutates anything. Needs
`iproute2` installed and (today) root -- see `docs/DEPLOYMENT.md`:
"System dependencies."

- **Auth:** required session.
- **Query:** `minutes` (optional, `1`-`60`, default `60`) -- how much of
  the retained hour to return in `history`. The Dashboard's card asks for
  `minutes=10` for its compact sparkline; an out-of-range or non-numeric
  value is ignored and falls back to the default rather than erroring.
- **Response `200`:** `{"now_rx_bps", "now_tx_bps", "peak_bps",
  "history": [{"at", "rx_bps", "tx_bps"}, ...], "sample_count",
  "total_established", "sampler_error"}`. `peak_bps` is the highest
  combined (rx+tx) point across the **full retained hour, regardless of
  `minutes`** -- the Dashboard shows only a 10-minute line but a 1-hour
  peak in its corner readout on purpose. `history` holds at most
  `minutes` worth of points (up to 60 minutes at the sampler's 2s tick,
  i.e. up to ~1800). The rest are diagnostics,
  not display data: `sampler_error` is present only when the most
  recent tick's `ss` call failed outright (e.g. missing from PATH).
  Otherwise read `total_established` (every established TCP socket `ss`
  reported, SMB or not) against `sample_count` (the subset on ports
  445/139): `total_established == 0` means `ss` itself isn't seeing any
  connections at all; `total_established > 0` but `sample_count == 0`
  means `ss` works but nothing matched the SMB ports; `sample_count > 0`
  with a history stuck at zero means `ss` finds the SMB connections but
  isn't reporting their byte counters (commonly a privilege restriction
  on another process's socket info).
- **Errors:** none of its own -- if `ss` is missing or fails, the
  sampler just records a zero point for that tick rather than failing
  the request (see `sampler_error` above).
- **Audit:** none (read-only, informational).

### `GET /api/v1/samba/smart`

Feeds the Monitoring screen's "Disk health" card: S.M.A.R.T. data for every
physical disk on the host, read via `smartctl` (`smartmontools`) rather
than talking to `/dev/sdX`/`/dev/nvmeX` directly -- see
`docs/SECURITY.md: Disk health (S.M.A.R.T.)`. Always answers from a
background sampler's cache (`internal/samba.SMARTSampler`, one scan every
30 minutes) -- never runs `smartctl` synchronously against a request,
since probing a spun-down disk can take real seconds.

- **Auth:** required session.
- **Response `200`:**
  ```json
  {
    "available": true,
    "loading": false,
    "scanned_at": "2026-09-22T22:10:00Z",
    "devices": [
      {
        "device": "/dev/nvme0n1", "type": "nvme",
        "model": "Samsung SSD 970 EVO Plus 1TB", "serial": "S123456",
        "firmware_version": "2B2QEXM7", "interface": "NVMe", "drive_kind": "nvme",
        "capacity_bytes": 1000204886016,
        "status": "available", "health": "PASSED",
        "temperature_c": 38, "power_on_hours": 5000, "power_cycles": 120,
        "health_percent": 97,
        "total_written_bytes": 1024000000000, "total_read_bytes": 512000000000,
        "nvme": { "critical_warning": 0, "percentage_used": 3, "data_units_read": 1000000, "data_units_written": 2000000, "...": "..." }
      },
      {
        "device": "/dev/sda", "type": "sata",
        "model": "Samsung SSD 860 EVO 500GB", "serial": "S987654",
        "firmware_version": "RVT03B6Q", "interface": "6.0 Gb/s", "drive_kind": "ssd",
        "capacity_bytes": 500107862016,
        "status": "available", "health": "PASSED",
        "temperature_c": 34, "power_on_hours": 8760, "power_cycles": 45,
        "health_percent": 87,
        "total_written_bytes": 63209876,
        "attributes": [{"id": 9, "name": "Power_On_Hours", "value": 97, "worst": 97, "threshold": 0, "raw": "8760", "when_failed": ""}]
      }
    ]
  }
  ```
  `firmware_version`/`interface`/`drive_kind` are best-effort facts, empty
  (`drive_kind`: `""`) when `smartctl` itself didn't report them -- never
  guessed. `drive_kind` is `"ssd"` \| `"hdd"` \| `"nvme"`, derived from the
  real `rotation_rate` field (`0` means solid-state, a real RPM value means
  spinning media), not a lookup by model name. `interface` never invents a
  PCIe lane count/speed for NVMe (`smartctl` doesn't reliably report one
  across versions) -- it's always exactly `"NVMe"` for that protocol,
  never a fabricated `"PCIe 4.0 x4"`-style string.
  `available` is `false` only while `loading` is `true` (the very first
  scan since process start hasn't finished yet) or when `reason` is
  present. `reason: "smartctl_not_installed"` means the `smartctl` binary
  itself isn't on `PATH` -- the feature degrades quietly rather than
  erroring, and `devices` is always `[]` in that case. `scanned_at` is
  omitted until at least one scan has completed.

  Each device's `status` is exactly one of `available` (a real read
  succeeded), `unsupported` (the disk exists but doesn't support SMART at
  all -- still listed, never dropped), `unavailable` (SMART is supported
  but couldn't be read right now -- a sleeping disk, a permissions
  issue), or `error` (`smartctl` ran but its own output didn't parse as
  JSON). Every numeric field is omitted from the JSON entirely, not sent
  as `0`, when the disk simply never reported it -- a mechanical HDD's
  `health_percent`, for instance, is always absent, never a fabricated
  number. `total_written_bytes`/`total_read_bytes` use the correct
  protocol-specific unit internally (NVMe: 512,000 bytes per "data unit";
  SATA: 512 bytes per LBA) before converting to a plain byte count, and
  each is independently omittable (some SATA SSDs genuinely never report
  `Total_LBAs_Read`, only `Written`). `nvme` and `attributes` are mutually
  exclusive -- exactly one is present, matching `type`, never both.
- **Errors:** none of its own -- a missing `smartctl`, a disk that can't
  be read, or unparsable `smartctl` output all degrade into the response
  shape above (`reason`, or a device's own `status`) rather than an HTTP
  error.
- **Audit:** none (read-only, informational).

### `GET /api/v1/samba/hostmetrics`

Feeds the Monitoring screen's CPU, Memory, Disk I/O, Sessions, and
Temperature cards. Every value is a real read from `/proc` or `/sys`
(`internal/hostmetrics`) -- CPU from `/proc/stat` tick deltas, memory from
`/proc/meminfo`'s `MemAvailable`, disk I/O from `/proc/diskstats` summed
across the same real physical block devices the SMART feature discovers
(`internal/samba.DiscoverBlockDevices`, `/sys/block`), and session count
from the same live `smbstatus` run the Sessions screen uses. Temperature
is three fixed, named categories rather than an arbitrary sensor list --
see the response shape below. Deliberately hand-rolled rather than
`github.com/shirou/gopsutil/v3` --
this project keeps a small
dependency footprint everywhere else, and every value here already has a
well-known plain-text kernel interface. A background sampler
(`internal/hostmetrics.Sampler`) ticks every 2s and keeps a rolling
**1-hour** window, same retention and shape as
`GET /api/v1/samba/network`; this endpoint never touches `/proc`/`/sys`
synchronously against a request.

- **Auth:** required session.
- **Query:** `minutes` (optional, `1`-`60`, default `60`), same contract as
  `GET /api/v1/samba/network`'s own `minutes` param. Unlike that endpoint,
  `peak`/`avg` here are computed over the **returned, already-windowed**
  history, not the full retained hour -- there is no Dashboard counterpart
  pinning a fixed 1-hour pedestal for these metrics.
- **Response `200`:**
  ```json
  {
    "cpu": {"now_percent": 34.2, "peak_percent": 78.1, "avg_percent": 41.0, "history": [0, 12.5, "..."]},
    "memory": {"now_percent": 61.4, "peak_percent": 70.2, "avg_percent": 58.0, "history": ["..."], "total_bytes": 17179869184},
    "disk_io": {"now_bps": 5500000, "peak_bps": 22000000, "avg_bps": 4000000, "history": ["..."], "now_read_bps": 3000000, "now_write_bps": 2500000},
    "sessions": {"now": 3, "peak": 6, "avg": 2.1, "history": [1, 2, 3, "..."]},
    "temperatures": {
      "cpu": {"available": true, "now": 46.0, "history": [40.1, 41.0, "..."]},
      "chipset": {"available": false},
      "main_disk": {"available": true, "now": 38.0, "history": [37.0, 37.5, "..."]}
    }
  }
  ```
  `disk_io.history` (and `now_bps`/`peak_bps`/`avg_bps`) is the combined
  read+write rate, same "one line, two directions summed" convention the
  Network card already uses for rx+tx. `temperatures` is always exactly
  these three fixed categories, never an arbitrary sensor list -- each is
  `{"available": false}` on a host that doesn't expose that category, or
  `{"available": true, "now", "history"}` when it does:
  - `cpu`: the real CPU package/die temperature, matched by hwmon driver
    name (`coretemp`, `k10temp`, `zenpower`, `cpu_thermal`) -- reliable on
    every mainstream x86/ARM host.
  - `chipset`: the real PCH (Platform Controller Hub) temperature, matched
    only against Linux's own `pch_*` hwmon drivers. Deliberately narrow:
    there is no universal "motherboard chipset" sensor the way there is
    for CPU, and a generic super-I/O chip's own board-level sensor (e.g.
    `nct6775`'s "SYSTIN") can't be reliably identified as "the chipset"
    without guessing -- most consumer/NAS motherboards will report
    `available: false` here, which is the honest answer, not a bug.
  - `main_disk`: the real temperature of the disk backing the `/` mount
    (from `internal/samba`'s SMART data, matched via
    `internal/hostmetrics.RootDiskDevice`) -- sourced from SMART rather
    than hwmon because SATA/NVMe temperature isn't reliably exposed via
    hwmon without the right kernel module loaded, whereas `smartctl`
    already reads it directly. `false` if `smartmontools` isn't installed
    or the root disk isn't in SMART's device list.
  Each category's `history` only contains ticks where a reading actually
  existed (never a fabricated value for a gap) -- in practice a category
  is either present on every tick or absent on every tick, since none of
  these three can start or stop existing mid-session on a running host.
- **Errors:** none of its own -- any one reader failing (e.g. no `/proc` on
  a non-Linux host) just means that tick contributes a zero/held-over
  point, same degrade-quietly contract as the network sampler.
- **Audit:** none (read-only, informational).

### `GET /api/v1/samba/volumes`

Feeds the Monitoring screen's Volumes card: real, physical filesystem
mount usage. Parses `/proc/mounts`, keeps only mounts whose device path
starts with `/dev/` and whose fstype isn't a virtual/pseudo one (`tmpfs`,
`overlay`, `proc`, `cgroup2`, ...) -- the same "real disk-backed mount"
distinction `gopsutil`'s `PartitionsWithContext(ctx, false)` makes for the
way gopsutil does it, done here against the kernel's own
mount table. A device already counted at one mount point is not counted
again at a second one (a bind mount reuses the same device, and would
otherwise double the reported usage). Each kept mount's total/free bytes
come from `internal/diskstat.Stat` -- the same `statfs`-based reader the
Shares screen's own per-share usage bar already uses. A live read each
request (cheap; no sampler, since mounts don't change from one poll to the
next the way throughput does).

- **Auth:** required session.
- **Response `200`:** `{"available": true, "volumes": [{"mount_point",
  "device", "fs_type", "total_bytes", "free_bytes", "used_bytes",
  "used_percent", "read_only"}, ...]}`. `read_only` is true for an `ro` mount,
  which the UI never warns about being full. `available` is `false` (with `volumes: []`) only
  if `/proc/mounts` itself couldn't be read (e.g. this project's own
  Windows dev machine) -- a host with genuinely zero real mounts still
  returns `available: true` with an empty list, since that's a real,
  distinct answer.
- **Errors:** none of its own -- degrades to the empty-list shape above.
- **Audit:** none (read-only, informational).

### `GET /api/v1/samba/logs`

Feeds the Logs screen: a filtered, searched view of smbd's or nmbd's own log file.
The path is resolved from smb.conf's own `log file` directive when set
(Sambly itself never sets one), else Samba's Debian/Ubuntu default
(`/var/log/samba/log.smbd`) -- never a client-supplied path. Reads are
capped to the last 5MB of the file, matching Samba's own real default
`max log size` (5000 KB). See `internal/samba/logs.go`'s doc comment
for the real two-line-per-record format this parses (verified against a
production capture) and how level/bucket classification works (smbd has
no built-in info/warn/error/auth severity, only a numeric verbosity
level -- the bucket is a documented best-effort heuristic).

- **Auth:** required session.
- **Query:** `service` (`smbd`, the default, or `nmbd`), `level` (`all`/`info`/`warn`/`error`/`auth`, default `all`),
  `query` (free-text, matched against the message and the derived
  service/module name, case-insensitive), `limit` (1-500, default 500).
- **Response `200`:** `{"path", "size_bytes", "total", "counts": {"all",
  "info", "warn", "error", "auth"}, "lines": [{"ts", "lvl", "level_num",
  "svc", "func", "msg"}, ...]}`. `counts` always reflects every parsed
  entry regardless of the current `level`/`query` filter (so the filter
  pills' own counts stay stable as you type a search). `lines` is
  newest-first and bounded by `limit`. If the log file doesn't exist yet,
  this returns a normal `200` with everything zeroed/empty rather than
  an error.
- **Errors:** `samba_unavailable` (503) if the file exists but can't be
  read (e.g. a permissions problem).
- **Audit:** none (read-only, informational).

### `GET /api/v1/samba/logs/files`

The Logs screen's File operations tab: what shares with file auditing on
recorded. vfs_full_audit can only write to syslog, so this reads the system
journal (`journalctl -t smbd_audit`, the newest 3000 records), not a file.

- **Auth:** required session.
- **Query:** `op` (`all`/`write`/`delete`/`rename`/`mkdir`/`other`).
- **Response `200`:** `{"enabled", "total", "counts", "lines": [{"ts",
  "op", "raw", "user", "ip", "path", "to", "count"}, ...]}`, newest first,
  500 at most. A run of identical operations is one line with a `count`; a
  rename into `.recycle` is a `delete`. `enabled` is false when neither
  `[global]` nor any share records anything.
- **Errors:** `journal_unavailable` (503).
- **Audit:** none (read-only, informational).

### `GET /api/v1/samba/logs/download`

Downloads the complete, real log file (not the parsed/bounded view
`GET .../logs` returns) as `smbd.log` or `nmbd.log`, by the same `service` query. Served via a plain `io.Copy`
with an explicit `Cache-Control: no-store` rather than
`http.ServeContent` -- the latter enables conditional-GET/`Last-Modified`
caching, which once left a browser showing a stale filename from an
earlier version of this handler even though the server's own response
headers were already correct.

- **Auth:** required session.
- **Response `200`:** the raw file, `Content-Disposition: attachment`.
- **Errors:** `samba_unavailable` (503) if the file can't be opened.
- **Audit:** `logs.downloaded`, target the resolved log path.

### `GET /api/v1/samba/conf`

Returns the raw content of the running smb.conf, for the `/smbconf` raw
editor screen -- lets an admin see exactly what state the file is in
after any change made through the Shares screen or this editor itself.

- **Auth:** required session.
- **Response `200`:**
  ```json
  {
    "content": "[global]\n   workgroup = WORKGROUP\n...",
    "hash": "<sha256 of content>", "path": "/etc/samba/smb.conf",
    "exists": true, "other_path": "",
    "line_count": 42, "section_count": 3,
    "modified_at": "2026-09-10T11:31:00Z", "modified_by": "emma"
  }
  ```
  `exists` is false while there is no such file (`content` is then empty).
  `other_path` is the file smbd uses when `samba.config_path` pins a
  different one, else empty.
  `modified_at`/`modified_by` are best-effort: the file's own mtime, and
  the actor from the most recent successful audit entry that could have
  changed it (`share.created/updated/deleted/enabled/disabled`,
  `conf.applied`, `conf.restored`) -- `null`/`""` if neither is known
  (e.g. a config nothing in Sambly has ever touched).
- **Errors:** `samba_unavailable` (503).

### `POST /api/v1/samba/conf/validate`

Runs `testparm -s` against arbitrary content from the request body --
never the real file -- so the editor's "Validate" button always reflects
exactly what's typed, dirty or not, without ever touching the config
Samba is actually running on.

- **Auth:** required session + CSRF token.
- **Body:** `{"content": "..."}`.
- **Response `200`:** `{"ok": bool, "shares": int, "errors": [...], "warnings": [...]}`.
  `shares` is `len(samba.ListShares(content))` on the submitted text, not
  testparm's own summary line.
- **Errors:** `validation_error` (400, bad JSON), `samba_unavailable` (503).

### `POST /api/v1/samba/conf/clean`

Returns the posted text without comments and extra blank lines, with the
Sambly banner in place (restored if missing). Writes nothing.

- **Auth:** required session + `X-CSRF-Token`.
- **Body:** `{"content": "..."}`. **Response `200`:** `{"content": "..."}`.
- **Errors:** `validation_error` (400).

### `PUT /api/v1/samba/conf`

Replaces the entire file with the request body's content, through the
exact same safe-commit sequence every share write already uses
(`samba.WriteShareConfig`: `testparm -s` first, and only if that passes,
a timestamped backup then an atomic replace, then a graceful `smbd`
reload) -- see `docs/SECURITY.md: Share management`. This is the only
endpoint in Sambly that can touch `[global]` or any other section a
share write never goes near, so it exists for the one screen built
specifically for that (`/smbconf`), guarded the same way as every other
mutating config endpoint.

- **Auth:** required session + `X-CSRF-Token`.
- **Body:** `{"content": "...", "hash": "..."}`. `hash` is optional: when
  given, a file that changed since is refused.
- **Response `200`:** `{"ok": true, "shares": int, "content", "hash", "errors": [], "warnings": [...]}`
  (`content` as written, banner included).
- **Errors:** `conf_empty` (400, no section at all), `conf_changed` (409),
  `config_invalid` (422, `testparm` rejected the proposed
  file -- the real file is left completely untouched), `samba_unavailable`
  (503).
- **Audit:** `conf.applied`, including on failure.

### `GET /api/v1/samba/conf/backups`

Lists every backup Sambly currently has next to the real config
(`<config path>.sambly-<UTC HHMMSSmmm>.bak`, a single joined digit
string down to the millisecond -- deliberately no date, since the
`when` field below already carries one, formatted per the admin's
date/time setting -- the same files `WriteShareConfig` creates before
every replace), ordered by real file mtime (not the name) newest first.
At most `conf_backup_keep` (default 20) are kept -- the oldest by mtime is deleted automatically
the moment a new one is written (`samba.pruneConfBackups`).

- **Auth:** required session.
- **Response `200`:** `{"backups": [{"name", "when", "size"}, ...]}`.
- **Errors:** `samba_unavailable` (503).

### `POST /api/v1/samba/conf/backups/{name}/restore`

Rewrites smb.conf from one of its own backups, through the identical
safe-commit pipeline as every other config write -- including a fresh
backup of whatever was running immediately before the restore, so a
restore is itself always reversible. `{name}` is only ever accepted if
it exactly matches one of this config's own backup files actually
present on disk (a real `filepath.Glob` result compared by exact
basename, never joined onto a path) -- it cannot be used to read or
restore anything else.

- **Auth:** required session + `X-CSRF-Token`.
- **Response `200`:** `{"ok": true, "content": "..."}` -- the content now
  running.
- **Errors:** `not_found` (404, no such backup), `config_invalid` (422),
  `samba_unavailable` (503).
- **Audit:** `conf.restored`, including on failure.

### `GET /api/v1/files`

Lists a directory, or -- when `path` is empty or `/`, unless `/` itself is
allowed -- a synthetic
listing of every configured allowed directory (`config.Filesystem.AllowedDirs`)
as its own "folder" entry, since the design's file browser assumes one
root but Sambly's config allows a list.

- **Auth:** required session.
- **Query:** `path` (the directory to list; omit or `/` for the virtual root).
- **Response `200`:**
  ```json
  {
    "path": "/home/emma", "parent": "/home",
    "share_name": "", "is_list": false,
    "entries": [
      {"name": "Documents", "path": "/home/emma/Documents", "is_dir": true, "is_link": false,
       "size": null, "modified_at": "2026-09-12T00:10:00Z", "mode": "0770", "owner": "emma", "share_name": ""},
      {"name": "notes.txt", "path": "/home/emma/notes.txt", "is_dir": false, "is_link": false,
       "size": 16, "modified_at": "2026-09-12T00:10:00Z", "mode": "0664", "owner": "emma", "share_name": ""}
    ]
  }
  ```
  Every entry always carries its own full `path` -- never just a name --
  so the frontend never reconstructs one itself (a virtual root entry
  like `/mnt/storage` can't be reconstructed from its bare name
  `storage`). `is_list` is true for the synthetic listing: nothing can be
  created in it. `parent` is `null` only at `/`; from a
  top-level allowed directory it's `/`, matching the "up" boundary. A
  directory's `size` is always `null` (not a meaningful number to show).
  `share_name` is set, on the response itself and on any entry, when that
  path is an existing share's root -- purely informational (Sambly
  filesystem access and Samba share access are separate boundaries,
 .
- **Errors:** `path_not_allowed` (403), `not_found` (404),
  `symlink_not_allowed` (403, the path itself or an ancestor directory is
  a symlink), `path_not_directory` (400).

### `GET /api/v1/files/stat`

Returns one entry's info (the Properties panel). Same shape as one item
of `GET /api/v1/files`'s `entries` array, without the wrapper, plus
`system_dir`: a share on it leaves its owner and mode alone.

- **Auth:** required session.
- **Query:** `path`.
- **Errors:** same as `GET /api/v1/files`.

### `POST /api/v1/files/mkdir`

- **Auth:** required session + `X-CSRF-Token`.
- **Body:** `{"dir", "name"}` -- `name` must be a single path segment (no
  `/`, not `.`/`..`).
- **Response `201`:** `{"path": "..."}`.
- **Errors:** `path_not_allowed`, `not_found`, `symlink_not_allowed`,
  `path_exists` (409), `invalid_name` (400).
- **Audit:** `file.mkdir`, including on failure.

### `POST /api/v1/files/touch`

Creates a new, empty file -- the Files screen's own "New file" toolbar
action. Same shape and validation as `mkdir` above; the only difference
is what gets created.

- **Auth:** required session + `X-CSRF-Token`.
- **Body:** `{"dir", "name"}` -- `name` must be a single path segment (no
  `/`, not `.`/`..`).
- **Response `201`:** `{"path": "..."}`.
- **Errors:** `path_not_allowed`, `not_found`, `symlink_not_allowed`,
  `path_exists` (409), `invalid_name` (400).
- **Audit:** `file.created`, including on failure.

### `POST /api/v1/files/rename`

Renames a path's own leaf name in place -- never moves it to a different
directory (see `.../move` for that); this is the design's inline,
F2-triggered rename.

- **Auth:** required session + `X-CSRF-Token`.
- **Body:** `{"path", "name"}` (the new leaf name).
- **Response `200`:** `{"path": "..."}` (the new full path).
- **Errors:** `path_not_allowed`, `not_found`, `symlink_not_allowed`,
  `path_exists`, `invalid_name`.
- **Audit:** `file.renamed`, including on failure.

### `POST /api/v1/files/copy` / `POST /api/v1/files/move`

Duplicates (`copy`) or relocates (`move`, the design's Cut→Paste) `src`
as a new child of `dst_dir`, keeping its own base name. `move` falls back
to a recursive copy+delete when `src` and `dst_dir` are on different
filesystems. Both refuse to read through a symlink.

- **Auth:** required session + `X-CSRF-Token`.
- **Body:** `{"src", "dst_dir"}`.
- **Response `200`:** `{"path": "..."}` (the new full path).
- **Errors:** `path_not_allowed`, `not_found`, `symlink_not_allowed`,
  `path_exists`.
- **Audit:** `file.copied` / `file.moved`, including on failure.

### `POST /api/v1/files/delete`

Deletes one or more paths -- best-effort: a failure on one path never
blocks the others. Recursive for a real directory; a single entry for a
file or a symlink (the link itself, never its target).

- **Auth:** required session + `X-CSRF-Token`.
- **Body:** `{"paths": ["...", ...]}`.
- **Response `200`:** `{"deleted": ["...", ...], "failed": [{"path", "code"}, ...]}`.
- **Audit:** `file.deleted` per path, including on failure.

### `POST /api/v1/files/upload`

Accepts one or more files under the `files` multipart field. A folder
upload) sends each file's relative path
(`sub/dir/name.ext`, as a browser's folder picker or drag-and-drop
reports it) as a same-indexed value in a parallel `paths` field --
**not** in the file part's own `Filename`, which RFC 7578 forbids
carrying directory components in, and which Go's `mime/multipart`
enforces by reducing it to `filepath.Base(Filename)` before the handler
ever sees it. A plain (non-folder) upload may omit `paths` entirely, or
send the same bare name it used as the filename. Each intermediate
directory in a `paths` entry is created one validated segment at a
time, refusing to step through a pre-existing symlink at any level.

- **Auth:** required session + `X-CSRF-Token`.
- **Query:** `dir` (the target directory), `overwrite=1` (optional --
  replaces an existing same-name file instead of failing with
  `path_exists`; still refuses to overwrite through a directory or a
  symlink). The browser's own upload flow calls this endpoint twice on a
  conflict: once without `overwrite`, then -- only for the files that
  came back with `path_exists`, and only once the admin confirms -- a
  second time with `overwrite=1`.
- **Body:** `multipart/form-data`, one or more `files` parts, plus a
  same-indexed `paths` value per file (its intended relative path).
- **Response `200`:** `{"uploaded": ["...", ...], "failed": [{"name", "code"}, ...]}`.
- **Errors:** `upload_too_large` (413, the whole request exceeds
  `filesystem.max_upload_mb`); per-file failures are reported in the
  `failed` array rather than failing the whole request.
- **Audit:** `file.uploaded` per file, including on failure.

### `POST /api/v1/files/compress`

Creates a new `.zip` archive named `name` inside `dir`, containing each of
`paths` as a top-level entry -- a directory is added recursively under its
own base name. `.zip` only (chosen over `.tar.gz` as the least friction
for both users, since Windows Explorer opens it natively, and Go's stdlib
handles reading and writing it equally easily). Refuses to read through a
symlink anywhere in the tree, and refuses to overwrite an existing name
rather than silently replacing it.

- **Auth:** required session + `X-CSRF-Token`.
- **Body:** `{"paths": ["...", ...], "dir", "name"}` (`name` must end in
  `.zip`; the frontend derives it -- the source item's own name for a
  single selection, otherwise a generic "Archive.zip").
- **Response `201`:** `{"path": "..."}` (the new archive's full path).
- **Errors:** `path_not_allowed`, `not_found`, `symlink_not_allowed`,
  `path_exists`, `invalid_name`.
- **Audit:** `file.compressed`.

### `POST /api/v1/files/extract`

Unpacks a `.zip` archive directly into its own directory ("extract here",
matching the context menu's own label -- there is no destination to
choose). Any entry whose name would resolve outside that directory (a
"zip slip" -- `../` segments or an absolute path smuggled into an
entry's name) is rejected outright and nothing is written. An entry
that is itself a symlink is skipped rather than recreated.

A top-level entry colliding with something already in the destination
does **not** fail the request outright -- the response instead reports
which top-level name(s) collided (`conflicts`, a `409`), and the
frontend retries with an auto-suffixed `"(copy)"`/`"(copy 2)"` name for
each one via `renames`, the same collision-avoidance the file browser's
own Paste already applies to Copy -- rather than the dead-end error this
used to be. Nothing is written while any conflict remains unresolved.

- **Auth:** required session + `X-CSRF-Token`.
- **Body:** `{"path": "...", "renames": {"OriginalTopName": "New name"}}`
  (`renames` optional -- omit it, or leave a colliding name out of it, to
  have that collision reported back instead of resolved).
- **Response `201`:** `{"path": "..."}` (the directory extracted into --
  the archive's own parent directory).
- **Response `409`:** `{"code": "archive_top_level_exists", "conflicts": ["Name", ...], "message": "...", "request_id": "..."}`
  -- one or more top-level names collided and have no entry in `renames`;
  nothing was written.
- **Errors:** `path_not_allowed`, `not_found`, `symlink_not_allowed`,
  `path_is_directory`, `not_a_zip_archive`, `invalid_name` (a `renames`
  value isn't a valid single leaf name), `archive_path_unsafe` (a
  zip-slip entry), `archive_damaged`, `archive_encrypted`,
  `archive_too_big` (413), `disk_full` (507).
- **Audit:** `file.extracted`.

### `GET /api/v1/files/read`

Loads a file's content for the file browser's built-in text editor.
Whether the file even *is* text is decided purely by content -- a NUL
byte anywhere in the first 8000 bytes (the same heuristic `git` itself
uses), never by extension. This deliberately handles the case where an
extension is ambiguous (a `.ts` TypeScript source and a `.ts` MPEG
transport stream video share an extension; only a content check tells
them apart) without maintaining a text-extension whitelist. Refuses a
directory or symlink, and a file over 5MB (the editor's own practical
size cap, unrelated to `filesystem.max_upload_mb`).

- **Auth:** required session.
- **Query:** `path`.
- **Response `200`:** `{"path", "content", "size", "mode", "writable"}` --
  `writable` is probed directly (the server actually attempts to open the
  file for writing and closes it again), not inferred from permission
  bits, so the editor can disable Save up front for e.g. a root-owned
  config file Sambly can read but not modify.
- **Errors:** `path_not_allowed`, `not_found`, `symlink_not_allowed`,
  `path_is_directory`, `not_a_text_file` (400, content looks binary),
  `file_too_large_to_edit` (413).

### `POST /api/v1/files/write`

`GET .../read` also returns `encoding` (`utf-8` or `windows-1254`) and
`hash`. Send `hash` back here to be refused (`file_changed`, 409) if the
file changed meanwhile; the response carries the new one. The file keeps
its encoding, byte order mark and line endings; `encoding_unsupported`
(400) means a typed character doesn't exist in Windows-1254.

Overwrites an existing text file's content in place. This is an editor,
not a way to create files -- the target must already exist, or the
request fails with `not_found`.

- **Auth:** required session + `X-CSRF-Token`.
- **Body:** `{"path", "content"}`.
- **Response `200`:** `{"path": "..."}`.
- **Errors:** `path_not_allowed`, `not_found`, `symlink_not_allowed`,
  `path_is_directory`, `file_too_large_to_edit` (413, checked against the
  posted content's length).
- **Audit:** `file.edited`.

### `POST /api/v1/files/permissions`

Applies an octal `mode` -- and, when `owner` is non-empty, an owner and/or
group change -- to each of `paths`. For a directory this recurses into
every descendant, matching the file browser's own "changes apply
recursively to directories" note; a symlink -- the target entry itself,
or any encountered while descending -- is left untouched entirely (Linux
has no real per-symlink mode, so touching one would silently reach
through to whatever it points at). Distinct from the share-root `chmod`
the Share wizard's own Permissions step sets (`docs/SECURITY.md: Share
management`) -- this is per-file/directory, reachable from the file
browser's own "Permissions" context menu row and the Properties panel's
"Edit permissions" button.

Refuses a mode whose "other" class can write, unconditionally -- the
Share wizard's ACL drawer is the only place world-writable is ever
allowed, and only after an explicit warning; this quicker modal has no
room for that same confirmation. A 4th leading mode digit (setuid/setgid/
sticky) is refused (`invalid_mode`), so this endpoint can
never be used to plant a setuid bit.

- **Auth:** required session + `X-CSRF-Token`.
- **Body:** `{"paths": ["...", ...], "mode": "0770", "owner": "user:group"}`
  (`owner` optional; either half of `user:group` may be empty to leave
  that half unchanged, and the whole field may be omitted to leave both
  unchanged).
- **Response `200`:** `{"updated": ["...", ...], "failed": [{"path", "code"}, ...]}`
  -- best-effort, like `files/delete`: a failure on one path never blocks
  the others.
- **Errors (per path, in `failed`):** `path_not_allowed`, `not_found`,
  `symlink_not_allowed`, `invalid_mode` (not 1-4 octal digits),
  `invalid_owner` (the named user or group doesn't exist),
  `world_writable_refused`.
- **Audit:** `file.permissions_changed` per path, including on failure.

### `GET /api/v1/files/download`

Streams a file's bytes with `Content-Disposition: attachment`. Refuses a
directory or a symlink.

- **Auth:** required session.
- **Query:** `path`.
- **Errors:** `path_not_allowed`, `not_found`, `symlink_not_allowed`,
  `path_is_directory` (400).
- **Audit:** `file.downloaded`.

### `GET /api/v1/audit/recent`

- **Auth:** required session.
- **Query:**
  - `limit` (default 4, max 200). The Dashboard's small widget uses the
    default; the Audit screen's own pager offers 50/100/200.
  - `offset` (default 0) — row offset into the current `category`/`q`
    result set (`page * limit`). Offset rather than a keyset cursor: the
    Audit screen's pager lets an admin jump straight to an arbitrary
    page number, which a cursor can't do without walking every page in
    between. A row could in principle shift by one page if new entries
    are inserted between two page loads — acceptable for a historical
    log with a numbered pager, not a live feed.
  - `category` (default `all`) — one of `all`/`security`/`config`/
    `files`/`denied`, applied server-side (`internal/audit.Filter`,
    mirrors the Audit screen's own category split exactly).
  - `q` (optional) — free-text, matched against actor/action/target/
    detail, also applied server-side.
- **Response `200`:** `{"entries": [{"id", "timestamp", "actor", "action", "target", "result", "ip", "detail"}, ...], "counts": {"all", "security", "config", "files", "denied"}, "matched": <n>}`,
  newest first. `counts` is the true count per category across the
  *whole* retained table, independent of `category`/`q` — it drives the
  filter tabs' badges, which have never reflected the search box.
  `matched` is the total row count for the current `category`/`q`
  combination — what the pager's "of {n}" and page-count math are
  computed from.
- Audit-log retention: `audit_retention_days` setting (`7`/`30`/`60`/
  `90`, default `30`, Settings > Security) — an hourly background prune
  (`cmd/sambly/main.go: runAuditRetention`) plus an immediate prune the
  moment the setting is changed (`internal/audit.Logger.PruneOlderThan`).
  The Audit screen's own banner text still does not claim a specific
  retention period (kept general on purpose).

### `GET /api/v1/audit/export`

Downloads the audit trail as `sambly-audit.csv` -- a real file, not the
design's original fake toast. Honors the same `category`/`q` filter as
`.../audit/recent` (an internal security review caught this being
silently ignored at first -- fixed to reuse the identical
`internal/audit.Filter`, so it can never drift from the on-screen
table's own filtering again); omit both for the whole trail. Unlike
`.../audit/recent`'s page-sized working set for the on-screen table,
this queries up to `maxAuditExportRows` (50,000) matching rows -- meant
to be the whole filtered result, not whatever page the UI happens to be
showing, though still bounded rather than truly unlimited. Columns:
`timestamp, actor, action, target, result, ip, detail`, written with
`encoding/csv` for correct quoting. Served with `Cache-Control: no-store`
(see `.../logs/download` above for why conditional-GET caching is
avoided on every "always fresh" download in Sambly).

- **Auth:** required session.
- **Query:** `category` (default `all`, same closed set as
  `.../audit/recent`), `q` (optional, same free-text match).
- **Response `200`:** the CSV file, `Content-Disposition: attachment`.
- **Errors:** `internal_error` (500).
- **Audit:** `audit.exported`, detail `rows=<n>` -- exporting the entire
  trail is itself worth a record of who did it.

### `GET /api/v1/samba/users`

- **Auth:** required session.
- **Response `200`:** `{"users": [{"username", "enabled", "password_last_set", "managed"}]}` — the account fields are read from `pdbedit -L -v`. `password_last_set` is that command's own "Password last set:" value, parsed out of its fixed English text format into a real timestamp and re-emitted as RFC3339 UTC (or `null` if pdbedit reported none, or its output didn't parse) — never a value Sambly computed or a substitute for a real last-login time it doesn't have, but re-emitted as a normal timestamp specifically so the frontend renders it in whatever date/time format the admin chose in Settings, rather than pdbedit's own fixed English wording. `managed` is `true` only if `internal/store.ManagedUserRepo` recorded Sambly creating this account's Unix backing user — see `docs/SECURITY.md: Samba user lifecycle`.
- **Errors:** `samba_unavailable` (503).

### `GET /api/v1/samba/groups`

- **Auth:** required session.
- **Response `200`:** `{"groups": [{"name", "gid", "members": [...]}]}` — Unix groups with `gid >= 1000` (`getent group`), since this deployment has no AD/domain and normal Samba `@group` entries resolve to plain Unix groups. System groups (`adm`, `sudo`, ...) are filtered out as noise, along with `nogroup` and every `smbly_`-prefixed internal per-share ownership group — see `docs/SECURITY.md: Internal groups are hidden from the GUI, not renamed`. Real OS group membership is untouched either way; only this listing (and, downstream, every user's own "member of" list, which is derived from it client-side) omits them.
- **Errors:** `samba_unavailable` (503).

### `POST /api/v1/samba/users/{username}/enable` / `.../disable`

- **Auth:** required session + `X-CSRF-Token`.
- `username` must match a conservative Unix account name pattern
  (`internal/samba/validate.go`) or the request is rejected as
  `validation_error` (400) before it reaches `smbpasswd`.
- **Response `200`:** `{"username", "enabled"}`.
- **Errors:** `validation_error` (400), `samba_unavailable` (503).
- **Audit:** `user.enabled` / `user.disabled`, including on failure.
- Never touches a password. Fully reversible either direction, and
  distinct from deletion below.
- Disabling (`enabled: false`) also closes any live share connection
  this user already has open (`session.disconnected`, one audit entry
  per connection closed, best-effort) — see `docs/SECURITY.md:
  Disable/suspend is not deletion`.

### `POST /api/v1/samba/users`

Creates a Sambly-managed Samba user: a restricted Unix backing account
plus a Samba passdb entry set to the given password and left enabled.
See `docs/SECURITY.md: Samba user lifecycle` for the full flow.

- **Auth:** required session + `X-CSRF-Token`.
- **Body:** `{"username": string, "password": string}` — password must
  be at least 8 characters (same floor as an application account's
  password); held only for the duration of this request, never logged
  or stored.
- **Response `201`:** `{"username", "enabled": true, "managed": true}`.
- **Errors:** `validation_error` (400, includes a too-short password),
  `unix_account_exists` (409, a Unix account with that name already
  exists — choose a different username), `samba_unavailable` (503).
- **Audit:** `user.created`, including on failure. The password itself
  never appears in the audit entry.

### `POST /api/v1/samba/users/{username}/password`

Resets an existing Samba user's passdb password (`smbpasswd -s`). Works
for any Samba account — it only ever touches the Samba passdb, never
the Unix account.

- **Auth:** required session + `X-CSRF-Token`.
- **Body:** `{"password": string}` — at least 8 characters, held only
  for the duration of this request, never logged or stored.
- **Response `200`:** `{"username", "password_changed": true}`.
- **Errors:** `validation_error` (400), `samba_unavailable` (503).
- **Audit:** `user.password_changed`, including on failure. The
  password itself never appears in the audit entry.

### `POST /api/v1/samba/users/{username}/delete-auth`

Step 1 of deletion: removes the Samba passdb entry only
(`smbpasswd -x`). Never touches the Unix account.

- **Auth:** required session + `X-CSRF-Token`.
- **Response `200`:** `{"username", "auth_deleted": true, "managed": bool}` — `managed` reflects `internal/store.ManagedUserRepo`'s bookkeeping only (whether Sambly itself created this account's Unix user); it no longer gates step 2, which is always offerable.
- **Errors:** `validation_error` (400), `samba_unavailable` (503).
- **Audit:** `user.deleted`, including on failure.

### `POST /api/v1/samba/users/{username}/delete-unix`

Step 2, optional and independently confirmed: removes the Unix backing
account (`userdel`, never `userdel -r`). Available for any Samba
account this screen lists, regardless of who created the underlying
Unix account — see `docs/SECURITY.md: Samba user lifecycle`.

- **Auth:** required session + `X-CSRF-Token`.
- **Response `200`:** `{"username", "unix_account_removed": true}`.
- **Errors:** `validation_error` (400), `samba_unavailable` (503).
- **Audit:** `user.unix_account_removed`, including on failure.

### `POST /api/v1/samba/groups`

Creates a plain Unix group (`groupadd`, no explicit GID).

- **Auth:** required session + `X-CSRF-Token`.
- **Body:** `{"name": string}`.
- **Response `201`:** `{"name", "gid"}` — `gid` is read back via `getent
  group` right after `groupadd`, so the caller has it immediately
  without a follow-up `GET /api/v1/samba/groups`.
- **Errors:** `validation_error` (400), `samba_unavailable` (503).
- **Audit:** `group.created`, including on failure.

### `DELETE /api/v1/samba/groups/{group}`

Removes a Unix group (`groupdel`). Re-verifies server-side that the
group is a regular one (`gid >= 1000`, the same boundary `GET
/api/v1/samba/groups` filters to) before running `groupdel`, regardless
of what the request names — a system group can never reach this
command. Never touches any user account.

- **Auth:** required session + `X-CSRF-Token`.
- **Response `200`:** `{"name", "deleted": true}`.
- **Errors:** `validation_error` (400), `samba_unavailable` (503, also
  covers `groupdel` refusing because the group is still someone's
  primary group).
- **Audit:** `group.deleted`, including on failure.

### `POST /api/v1/samba/groups/{group}/members/{username}` / `DELETE .../members/{username}`

Adds/removes exactly one membership — `usermod -aG` (append; never
plain `-G`, which replaces the whole list) to add, `gpasswd -d` to
remove. Neither can affect any other group or user.

- **Auth:** required session + `X-CSRF-Token`.
- **Response `200`:** `{"group", "username", "member": bool}`.
- **Errors:** `validation_error` (400), `samba_unavailable` (503).
- **Audit:** `group.member.added` / `group.member.removed`, including on failure.

### `POST /api/v1/samba/conf/backups`

Snapshots the live smb.conf immediately (Settings > Logging & audit's
"Back up configuration now"), independent of any write — for an admin
about to edit the file by hand outside Sambly. Shares the same rotation
(`internal/samba.CreateBackupNow`, capped by `conf_backup_keep`, oldest pruned first) as
every backup a share/global-config write creates on its own via
`samba.WriteShareConfig`; see `GET /api/v1/samba/conf/backups` (listing)
and `.../conf/backups/{name}/restore` for the rest of the backup surface.

- **Auth:** required session + `X-CSRF-Token`.
- **Response `200`:** `{"name": "smb.conf.sambly-153045123.bak"}`.
- **Errors:** `samba_unavailable` (503).
- **Audit:** `config.backup.created`.

### `GET /api/v1/samba/conf/backups/{name}/download`

Downloads one backup's raw content as a file attachment (`smb.conf`'s
"Recent backups" panel, filename itself is the download link). `name`
is matched the same exact-basename-only way as `.../restore` -- never
joined onto a path.

- **Auth:** required session (no CSRF -- a plain browser navigation via
  `window.location.href`, like `GET /api/v1/files/download`).
- **Response `200`:** the backup file's bytes, `Content-Disposition:
  attachment; filename="..."`.
- **Errors:** `not_found` (404, no backup with that exact name exists
  right now), `samba_unavailable` (503).
- **Audit:** `config.backup.downloaded`.

## Error codes

Every `code` has its text in `locales/en/errors.json`; that file is the
complete list. Those most worth handling in a client: `rate_limited`,
`unauthorized`, `csrf_invalid`, `cross_origin`, `path_exists`,
`share_changed` (reload, then repeat the edit), `samba_unavailable`,
`service_did_not_start`, `netbios_disabled`.

## Coverage

Every route in `internal/httpserver/server.go` is documented here. A new one
is added in the same change.
