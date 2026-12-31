# Sambly — Security

This document records security decisions and their rationale, so later
sessions don't have to re-derive them. It grows as later phases add
filesystem access, Samba integration, and file operations.

## Application authentication vs. Samba accounts

**Decision:** Sambly's own login (the `users` table) is a completely
separate identity system from the Samba user accounts Sambly manages.

**Why:** signing in with Samba accounts would mean
authenticating web-application sessions against `smbpasswd`/`pdbedit`
data, which:

- gives Sambly's own login no independent password policy or hashing
  control (Samba's own credential storage is tuned for SMB protocol
  compatibility, not password hashing best practice for a web session);
- conflates two authorization domains that have to
  stay separate: "Samba share permissions and Sambly filesystem
  permissions are separate security boundaries."

Sambly's application administrator is stored in SQLite with an Argon2id
password hash (see below) and is unrelated to any Samba user of the same
name. The ported login screen's copy was adjusted accordingly
(`locales/*/auth.json: no_shell_access`) without changing its layout or
visual design.

## Password storage

Argon2id via `golang.org/x/crypto/argon2` (`internal/auth/password.go`),
parameters `m=64MB, t=3, p=2`, 16-byte salt, 32-byte key, encoded in the
standard `$argon2id$v=19$m=...,t=...,p=...$salt$hash` form. No plaintext
or reversibly-encrypted password is ever stored.

The Sambly application account's password (`validPasswordStrength`,
`internal/httpserver/validate.go`) must be at least 8 characters and
contain an uppercase letter, a lowercase letter, and at least one
character that is neither a letter nor a digit (Unicode-aware -- an
accented uppercase letter or a non-Latin uppercase letter both count).
This single function is the only place the rule is defined, enforced
identically by first-run setup's admin account creation
(`handleSetupAdmin`) and the Profile screen's own password change
(`handleChangePassword`) -- deliberately one rule, not two that could
drift apart. Rejection returns
`password_too_weak` with a message stating the actual rule, rather than
the generic `validation_error` other malformed-request cases get. This is
a starting point, not a final policy — a configurable password policy is
a candidate for the Settings phase. This rule governs only the Sambly
application account; Samba/`smbpasswd` account passwords
(`POST /api/v1/samba/users`, `.../password`) have their own, separate,
length-only validation (`minPasswordLength`), unaffected by this change.

## Sessions

- Opaque **split tokens**: the cookie value is `<id>.<secret>`. `id` is
  the database lookup key; only `sha256(secret)` is stored
  (`sessions.token_hash`), so a database read alone cannot forge a
  session. Comparison uses `crypto/subtle.ConstantTimeCompare`.
- Cookie (`sambly_session`) is `HttpOnly`, `SameSite=Lax`, and `Secure`
  when `security.cookie_secure: true` (set this once Sambly is served
  over HTTPS, directly or via a TLS-terminating reverse proxy).
- Two expirations are enforced independently: an **idle timeout**
  (`security.session_idle_timeout`, default 30m) and an **absolute
  lifetime** (`security.session_absolute_timeout`, default 12h). Either
  one tripping deletes the session server-side. The idle timeout is also
  live-editable from Settings > Security ("Session timeout": 15m/30m/2h,
  the `session_timeout_minutes` setting) — `internal/auth.Manager` stores
  it in an `atomic.Int64` rather than a plain field so a change applies to
  every request (including already-open sessions) immediately, with no
  restart. The absolute lifetime has no UI and stays config.yaml-only.
- Login and first-run setup always **create a fresh session** rather than
  reusing any pre-existing one, which is session-fixation-safe by
  construction (there is nothing to fixate — no session exists before
  authentication in this design).
- Logout deletes the session row; there is no way to "log back in" with a
  cookie value after logout short of guessing another valid secret.
- No authentication token is ever placed in `localStorage`. The CSRF
  token is returned in JSON response bodies (login/setup/`/auth/me`) for
  the frontend to hold in memory and replay in a header — never in a
  second cookie, which would reintroduce the problem HttpOnly solves.
- `GET /api/v1/auth/me` is the one exception to "every session-guarded
  route 401s without a valid session": it's the frontend's own boot-time
  check for whether a session exists at all, called on every page load
  before that's known, so it always answers `200` with an
  `{"authenticated": bool}` flag instead — see `docs/API.md`.

## Self-service console password change

`POST /api/v1/account/password` (`internal/httpserver/auth_handlers.go:
handleChangePassword`) lets the signed-in administrator change their own
console (application) password -- distinct from every Samba-account
password endpoint elsewhere in this document, which only ever touch a
Samba account's `smbpasswd` entry, never the `users` table. The current
password is verified (`auth.VerifyPassword`) before anything is written;
the new one must clear the exact same `minPasswordLength` (8 characters)
first-run setup's own admin account enforces -- one shared constant, not
two separately-maintained rules that could drift apart. On success every
*other* session for this account is destroyed
(`auth.Manager.DestroyOthers`), so a credential someone else obtained
can't keep riding an already-open console session once the real owner
changes their password; the session making the request is left alone.
Both the success and the wrong-current-password failure are audited as
`account.password_changed`. Wrong-current-password guesses also share the
login endpoint's own `ratelimit.LoginLimiter` (username+IP, backed by the
same `login_attempts` table) -- found missing entirely during a security
pass: a stolen session cookie previously let an attacker guess the console
password with no rate limiting at all, unlike `/auth/login`. Reusing the
identical limiter is deliberate: both endpoints are really "prove you
know this account's password," so exhausting the shared budget on one
correctly locks the other too, rather than needing a second, separately-
tuned lockout policy for a second table.

## Updates

The interface can replace the program that runs as root, so a release counts
only with a valid Ed25519 signature by the maintainer's key, whose public
half is compiled in. TLS or a checksum from the same server wouldn't help
against a stolen GitHub account. The version is part of what is signed, and
only a later one is accepted, so an old release with a known hole can't be
offered again. The file name in the release can't contain a path. Details
and the rollback: `docs/RELEASE.md`. Checking tells GitHub this server's
address once a day; it can be switched off in Settings.

## A client that hangs up

Once a changing request has passed the session and CSRF checks it runs to
the end, even if the client closes the connection (`requireCSRF` detaches
the request's cancellation; every command has its own time limit), and
`audit.Log` writes regardless of it. Before 2026-12-30 a client could send a
delete, hang up at once and leave no audit entry: 17 of 60 went unrecorded.

## Open console sessions

The Profile screen lists every browser signed in to Sambly with the same
account (address, browser, last activity) and can end one or all others.
Before this, the only way was to change the password. Endpoints:
`/api/v1/account/sessions` in `docs/API.md`. They act only on the caller's
own account and never on the session that asks. The list carries the public
half of a session's token; the secret half is stored only as a hash, so the
list can't be used to take a session over. Audited as `auth.session_closed`.

## Personal appearance (Profile screen)

The Profile screen's Appearance card is entirely a per-browser
preference, like the existing theme toggle it absorbed -- nothing here is
read or written server-side. `frontend/src/theme.js` gained an optional
accent colour: `--brand`/`--brand-soft` are left at their CSS-file
defaults until an admin actually picks a swatch, at which point both are
overridden via `document.documentElement.style.setProperty`, computed
from the chosen hex and the resolved light/dark state with the same
RGB-lerp formula everywhere. A browser that never opens the picker sees zero
visual change from before this existed. The "Start with the sidebar
collapsed" default was similarly extracted from `AppShell.vue`'s own
local state into a small shared module (`frontend/src/layout.js`), so
Profile's toggle and the sidebar's own collapse button read and write the
literal same reactive state instead of two copies that could disagree.

## CSRF

State-changing endpoints require the session's CSRF token echoed back in
`X-CSRF-Token`, compared with `crypto/subtle.ConstantTimeCompare`
(`internal/httpserver/server.go: requireCSRF`). `SameSite=Lax` already
blocks the cookie from riding along on a cross-site `POST`, so this is a
second, independent layer rather than the only one — per the build
specification's instruction not to rely on `SameSite` alone.

Login and first-run setup are exempt: no session exists yet to hold a
CSRF token against, and `SameSite=Lax` already prevents a cross-site
`POST` from carrying the victim's *existing* cookie — the scenario CSRF
protection defends against. A cross-site login-CSRF (forcing a victim to
authenticate as an attacker-controlled account) is a lower-severity,
largely cosmetic issue for a single-admin local tool; if Sambly grows
multiple simultaneous accounts this should be revisited.

A rejected token is itself audited (`csrf.rejected`, `result: denied`) --
found missing during a live security pass: the request correctly got a
403, but left no trace at all in the audit log, unlike every other kind
of denial. It always lands under the Audit screen's "Denied" category
regardless of its own action name, matching every other action there.

Every other state-changing route is wrapped `requireSession(requireCSRF(...))`
in `server.go` — `POST /api/v1/samba/conf/validate` was the one
exception (it writes only to a throwaway temp file it deletes before
returning, never the real `smb.conf`, so it wasn't independently
exploitable, but it broke the otherwise 100%-consistent pattern and a
later change to that handler could easily have inherited a real gap
without anyone noticing). Now wrapped the same as everything else.

Every JSON-bodied route except upload is additionally capped at 4 MiB
(`limitBody` in `middleware.go`, `http.MaxBytesReader`) — before this,
a handler that decodes the whole body into memory (`PUT
/api/v1/samba/conf` holds the entire proposed file text) had no bound on
how much memory or temp-file disk a single request could consume. The
upload endpoint keeps its own, much larger, `filesystem.max_upload_mb`
limit, applied inside `handleUploadFile` itself.

## Brute-force / credential-stuffing protection

`internal/ratelimit` counts failed attempts in `login_attempts` within a
sliding window (`security.login_lockout_window`, default 15m), checked
**both** by username and by source IP (`internal/ratelimit/login.go`).
Either scope reaching `security.login_max_attempts` (default 5) locks
that scope for the remainder of the window — this bounds both
"one username, many source addresses" and "many usernames, one source
address" attacks without a single global lock an attacker could abuse to
deny service to every account at once. The lock is time-windowed, not
permanent, so that nobody can lock an administrator out for good.

An address the user has signed in from within the last 30 days is not
affected by the username lock (`knownAddress`), only by its own: otherwise
anyone who can open the login page could keep the administrator out with a
few wrong guesses.

Login attempts against a **non-existent username** still run a full
Argon2id verification against a precomputed dummy hash
(`internal/httpserver/auth_handlers.go: dummyHash`) before returning
`invalid_credentials`, so response timing does not reveal whether an
account exists.

`login_max_attempts`/`login_lockout_window` are also live-editable from
Settings > Security ("Failed login lockout": one closed choice bundling
both, e.g. `5:15` = 5 attempts / 15 minutes, the `login_lockout`
setting) — `internal/ratelimit.LoginLimiter` stores both as
`atomic.Int64`s for the same no-restart-required reason as the session
idle timeout above.

## Runtime-editable security settings

A handful of `internal/config.SecurityConfig` values that used to be
fixed for a process's entire lifetime are now also settable from
Settings > Security at runtime, persisted in the `settings` table
(`GET`/`PUT /api/v1/settings`) and pushed into the live component that
enforces them the moment they're saved
(`internal/httpserver/settings_handlers.go: applyLiveSetting`) — session
idle timeout and login lockout, above, plus:

- **`audit_enabled`** (default `true`): `internal/audit.Logger.Log`
  becomes a no-op while this is `false`. The write that turns it off is
  itself always recorded first — `applyLiveSetting` runs strictly after
  the `settings.updated` audit entry for that same request, never
  before — so disabling audit logging is never itself an unaudited
  action.
- **`confirm_dangerous_actions`** (default `true`): gates only the
  confirmation dialogs `frontend/src/confirm.js`'s `show()` is called
  with `dangerous: true` — file/user/group/share deletion, and a
  service stop/restart. An unsaved-changes discard guard (the Share
  wizard's accidental-close protection, the text editor's own) never
  passes this flag, so it always fires regardless of this setting; it
  isn't the kind of "dangerous action" the setting is about.

On startup, `cmd/sambly/main.go: applyStoredSettings` overrides
the `config.yaml`-derived constructor defaults with whatever's already
in the `settings` table, so a value chosen in a previous run survives a
restart the same way every other Settings default does; a fresh install
with no stored row yet just keeps running on `config.yaml`.

## `[global]` smb.conf directives from Settings

Settings > Service (server identity), Security (protocol/encryption,
network exposure) and Logging & audit each edit specific `[global]`
smb.conf directives via `GET`/`PUT /api/v1/samba/global`
(`internal/samba/smbconf.go: GlobalDirectives`/
`ApplySetGlobalDirectives`) — a byte-preserving rewrite of only the
named directive's own line, exactly like a share update never disturbing
another share's block or an admin's own hand-added `[global]` lines.
Every write goes through the identical safe-commit pipeline as a share
write (`samba.WriteShareConfig`: `testparm -s` → timestamped backup →
atomic replace → graceful `smbd` reload) — there is no separate
lower-validation path for `[global]` edits. An empty submitted value
removes the directive rather than writing an empty one, falling back to
Samba's own built-in default rather than a value Sambly invented.

This is deliberately distinct from two other, older config surfaces:
the raw-text `smb.conf` editor (`GET`/`PUT /api/v1/samba/conf`, whole-file
replace) and the generic `settings` KV store above (Sambly's own
app-level defaults, never written into smb.conf). All three can coexist
because each only ever touches what it specifically owns.

## Trusted proxies

`clientIP()` (`internal/httpserver/middleware.go`) uses the TCP peer
address by default. `X-Forwarded-For` is only consulted when the peer
address is in the configured `server.trusted_proxies` list — an empty
list (the default) means forwarded headers are never trusted. From
the header, the last address that is not itself a trusted proxy counts:
whatever stands further left was sent by the client. This
address is what audit entries, rate limiting, and (later) any IP-based
access decisions use.

## Security headers

Set on every response (`internal/httpserver/middleware.go:
securityHeaders`): `Content-Security-Policy`, `X-Content-Type-Options:
nosniff`, `X-Frame-Options: DENY`, `Referrer-Policy: same-origin`,
`Permissions-Policy` denying camera/microphone/geolocation/USB.

Current CSP: `script-src 'self'` (strict — no inline scripts, no CDNs),
but `style-src 'self' 'unsafe-inline'` because the frontend
still carries inline `style="..."` attributes.
**This is a known, temporary loosening**, not a final posture: as screens
are ported to external stylesheets, tighten `style-src` to `'self'` and
remove this note.

## Error handling

Errors never expose stack traces, SQL text, or shell command details to
the client — `internal/httpserver` handlers log the underlying Go error
via `slog` and return only `{code, message, request_id}`
(`internal/httpserver/respond.go`). A panic is recovered
(`internal/httpserver/middleware.go: recoverPanic`) and turned into a
generic `internal_error` response rather than crashing the process or
leaking a trace.

## Samba user lifecycle

**Decision (from the user, revised):** Sambly is a Samba management
tool, full stop — it edits and deletes any Samba account the host's
`smbstatus`/`pdbedit` shows it, regardless of who originally created
the Unix account behind it. An earlier revision of this document drew
a hard "Sambly-managed vs. externally managed" line that blocked
deleting a Unix account Sambly itself didn't create; that restriction
has been removed — being a Samba user is the only qualification that matters.

`internal/store`'s `samba_managed_users` table (`docs/DATABASE.md`)
still records which Unix accounts Sambly itself created via
`POST /api/v1/samba/users` — that bookkeeping is harmless to keep and
`handleListUsers`/`handleDeleteSambaAuth` still return a `managed`
field from it — but nothing reads that field to gate a request
anymore, and the UI no longer surfaces or badges the distinction. An
existing Unix account still blocks *creating* a new one with the same
name (`unix_account_exists`, 409) — that check is about not silently
adopting an ambiguous account at creation time, unrelated to deletion,
and is unaffected by this change.

### Creating a Sambly-managed user (`POST /api/v1/samba/users`)

1. Validate the username (`samba.ValidUnixName`) and confirm no Unix
   account with that name already exists
   (`samba.UnixUserExists` — `getent passwd`). If one exists, refuse
   (`unix_account_exists`, 409) rather than silently adopting it.
2. Create the Unix account, restricted and non-interactive:
   ```
   useradd -M -d /nonexistent -s /usr/sbin/nologin -c "Sambly-managed Samba account" <username>
   ```
   `-M` (no home directory), `/usr/sbin/nologin` (no interactive
   shell/SSH), no group added to `sudo`/`wheel`, no home directory to
   ever need cleaning up.
3. Create the Samba passdb entry with the administrator-supplied
   password (`smbpasswd -a -s`), fed over **stdin** (never a
   command-line argument — it never appears in `ps` or shell history),
   and leave the account **enabled**, since the password just set is a
   real, working one — see `internal/samba/unix_account.go:
   CreateSambaAuth`. **Sambly transmits the password from the browser
   over the authenticated session to this one call and nothing else
   happens to it**: it is never written to the database, never
   appears in a log line or audit entry, and is discarded the instant
   `CreateSambaAuth` returns. A Samba manager has to be able to *set*
   passwords from its own UI to be useful — the constraint that matters
   isn't "never touch it," it's "never retain or expose it after using
   it once." (An earlier draft of this document said Sambly should
   never set a Samba password at all; that turned out to conflict with
   the product's actual purpose and was revised.)
4. If step 3 fails, step 2's Unix account is rolled back
   (`DeleteUnixAccount`, best-effort) rather than left as an orphan with
   no working Samba entry.
5. Only on full success is the username recorded in
   `samba_managed_users`.

### Deleting a user — mandatory two-step, independently confirmed

**Step 1 — always available, for any account:**
`POST /api/v1/samba/users/{username}/delete-auth` runs
`smbpasswd -x <username>`, removing only the Samba passdb entry. The
user immediately can't authenticate to any share. **The Unix account is
never touched by this step**, regardless of managed status — safe to
call for an externally managed user too.

**Step 2 — optional, separately confirmed:**
`POST /api/v1/samba/users/{username}/delete-unix` runs `userdel
<username>` (**never** `userdel -r`: this command must never be
capable of deleting a filesystem user's data even by accident — a
Unix account's home directory or files, if it has any, are left in
place either way). Available for any ordinary Unix account (uid 1000 and
up), regardless of who created it (see "Samba user lifecycle" above);
root and service accounts are refused (`user_protected`). If this step is
declined for an account Sambly created, creating a user of the same name
later uses the leftover account again — the frontend offers this step after
every successful step 1, and still presents it as a distinct,
separately-confirmed action ("this step is separate and optional") so
a two-click accident can't remove the Unix account by surprise.

Both steps are audited independently (`user.deleted`,
`user.unix_account_removed`) whether they succeed or fail, so a partial
deletion (step 1 done, step 2 skipped or failed) is always visible in
the trail.

### Disable/suspend is not deletion

`SetUserEnabled` (`smbpasswd -e`/`-d`) only ever flips the Samba
account's enabled flag. It never deletes the Samba passdb entry or the
Unix account, and is fully reversible in either direction — this is the
recommended way to suspend access, distinct from the two-step deletion
above.

Disabling only blocks the *next* login by itself — Samba doesn't
retroactively revoke a session that authenticated before the passdb
entry changed, so a client already connected at the moment of disable
would otherwise keep reading/writing through their existing connection
indefinitely. `killUserSessions` therefore ends the smbd process serving
that user (`smbcontrol <pid> shutdown`, audited as
`session.disconnected`). Closing only the share connections
(`close-share`) is not enough: the session stays
logged in and can open the share again. The same happens when a user's
Samba entry is deleted or the user is taken out of a group.

**The same gap existed for a *share*, and was fixed the same way.**
Disabling a share (`POST /api/v1/samba/shares/{name}/disable`) previously
only flipped `available = no` in smb.conf, leaving a client already
mid-transfer on that share connected and unaffected until it disconnected
on its own. `killShareSessions` (`internal/httpserver/shares_handlers.go`)
now runs right after a successful disable, closing every live connection
to that share the same `smbcontrol <pid> close-share` way — confirmed
live by disabling a share during a real, large in-progress copy and
watching the client's connection drop immediately.

### Changing a password (`POST /api/v1/samba/users/{username}/password`)

`internal/samba.SetUserPassword` runs `smbpasswd -s <username>` (script
mode, no `-a`: the account must already exist), fed the new password
twice over stdin. Run as root — the same privilege Sambly already needs
for `useradd`/`userdel`/`pdbedit` — this needs no knowledge of the old
password, which is how every `smbpasswd`-based admin reset already
works. Safe to call for any Samba account: it only ever touches the
Samba passdb, never the Unix account. The audit entry (`user.password_changed`)
records the actor and target username only — never the password value,
in the entry or anywhere else. Sambly still never *displays* a Samba
password back to anyone, including the administrator who just set
it — the UI takes the new value once, sends it, and discards its own
copy on submit.

### Group membership — targeted commands only

`internal/samba.AddGroupMember` uses `usermod -aG <group> <user>`
(append) — **never** plain `usermod -G`, which replaces a user's entire
supplementary group list and would silently drop unrelated
memberships. `RemoveGroupMember` uses `gpasswd -d <user> <group>`,
which targets exactly that one membership. Neither function can affect
a group or user not named in the request. Group listing
(`internal/samba/groups.go`) is restricted to `gid >= 1000`, so system
groups (`sudo`, `adm`, ...) are never candidates for membership changes
through Sambly in the first place.

### Group creation/deletion

`internal/samba.CreateGroup` runs plain `groupadd <name>` with no
explicit GID — the system assigns the next available one, which lands
in the same `gid >= 1000` range group listing already filters to.
`DeleteGroup` re-verifies the target is a regular group (`gid >= 1000`)
via `ListGroups` itself before running `groupdel <name>`, rather than
trusting the caller — the same boundary the UI already can't see past,
enforced again server-side, so a system group can never reach
`groupdel` regardless of what a request names. `groupdel` never touches
any user account; it can refuse (surfaced as `samba_unavailable`) if
the group is still someone's *primary* group, which Sambly itself never
makes true for any Samba-relevant group.

### Internal groups are hidden from the GUI, not renamed

`ListGroups` (`internal/samba/groups.go`) additionally skips two kinds of
entry that pass the `gid >= 1000` filter above but were never meant to be
admin-facing: Debian/Ubuntu's own `nogroup` (a deliberately huge GID,
65534, specifically to stay out of any real allocation range — not
something an admin creates or manages), and any group whose name has the
`smbly_` prefix (`ForceGroupName`'s own per-share ownership groups, see
"Filesystem ownership must match `valid users`" above). This is a display
filter only — the underlying Unix group and its real membership are
completely untouched, so `EnsureShareGroup` keeps working exactly as
before. The practical effect reaches two screens for free: the Groups
list no longer shows hash-named `smbly_*` entries or `nogroup`, and every
user's own "member of" list (derived client-side from this same
`ListGroups` payload) no longer shows them either. A single-group lookup
(`lookupGroup` in `ownership.go`) bypasses this filter entirely and still
resolves an `smbly_*` group by name when needed internally.

Deleting a share now also deletes its own `smbly_*` group
(`samba.DeleteShareGroup`, called from `handleDeleteShare` right after
the config write succeeds, best-effort) — a real lifecycle gap in
earlier sessions left several orphaned groups behind from testing before
this existed. `ForceGroupName` being a pure function of the share's own
name means no "is this group used by another share" check is needed
before deleting it.

### What this does not yet cover

- Any of this running with Sambly under a non-root service account —
  `useradd`/`userdel`/`smbpasswd -a` need root today; see "Privilege
  note" above.

## Share management

Shares live entirely in `smb.conf` — Sambly keeps no separate database
record of them, the same live-read-from-the-system-of-record approach
already used for users (`pdbedit`) and groups (`getent group`).

### Reading and writing smb.conf without losing anything else

`internal/samba/smbconf.go` splits the file into an ordered list of
blocks: the preamble before the first `[section]` header (normally just
`[global]`) and one block per subsequent section. **A create, update,
or delete only ever touches the one block for the share being changed**
— every other block's original text survives byte-for-byte, including
`[global]`, `[homes]`, and any share Sambly was never asked to change.
This is what makes it safe to run Sambly's share editor against a
smb.conf that already has real, hand-configured content on it.

The exception is the top of the file, above the first section: every
write replaces the comments there with Sambly's own banner
(`samba.ApplySignature`, see `docs/DEPLOYMENT.md: smb.conf header
banner`). Settings found up there are kept.

**Editing a share changes only the lines of settings that differ** from
what the share has now, its comments included (`internal/samba/shareedit.go`).
What it takes over from `[global]`, a `copy =` or a second section of the same
name counts as its value but isn't written into it. New lines go in front of an
`include`, since what follows one may belong to the included file's last
section. Enabling or disabling a share changes the `available` line and nothing
else. Other spellings Samba accepts (`writeable`, `public`, `browsable`, ...),
quoted names and continuation lines are understood, and values Sambly wouldn't
write itself may stay as they are.

**Samba has the last word.** Before anything is changed, `testparm` reads the
present file and the new one (`samba.SideEffects`). If another share would
change too, the answer is `conf_side_effect`; if Samba wouldn't use the change
(an included file or the registry says otherwise), `conf_no_effect`. Nothing is
written then, and no folder is touched. A share edit must name the version it
is based on (`rev`).

Turning server-wide file auditing on and off again removes `full_audit` from
shares that had it without any `full_audit:` line of their own.

A text field that ends in a backslash is refused: smb.conf would take the
next line as its continuation, which once silently removed a `hosts
allow`.

**Losing access takes effect at once.** After a share is saved, deleted
or disabled, open connections of everyone whose access shrank are closed;
smbd itself checks only when a client opens the share.

**The share root.** `samba.PrepareShareRoot` walks the path inside its
allowed directory without following symlinks (`share_path_symlink`) and
changes only the directory it actually opened. If the path *is* an
allowed directory (`/home`) or belongs to the system (`samba.SystemDir`:
`/etc`, `/usr`, `/var/lib/...`), its owner and mode are left alone, because
others depend on them. The same goes for a folder that holds other shares, and
for every share that was set up by hand: its owner, group, mode and `force
group` stay as they are when it is edited. Two new shares can't use one path. If saving fails, a
directory or group created for the new share is removed again.

### Filesystem ownership must match `valid users`, or Samba's own ACL is a lie

`valid users`/`read list`/`write list` only control who Samba lets
*connect* and what it lets them do at the SMB protocol layer — the
underlying Unix directory still has its own owner/group/mode, and
smbd's actual file operations obey *that*, not smb.conf's ACL, once a
connection is established. A share whose directory ownership doesn't
line up with its `valid users` is a real, silent outage: Samba accepts
the connection, the OS refuses the operation, and the client sees a
vague, unhelpful error rather than a clean "access denied".

For the shares made with Sambly (their `force group` is the one Sambly names
after them), every create/update (`internal/httpserver/shares_handlers.go:
prepareShare`) therefore runs `samba.EnsureShareGroup`, then
`samba.PrepareShareRoot`:

1. **A dedicated Unix group is derived from the share's own name** —
   `samba.ForceGroupName(name)`, `smbly_` plus 10 hex characters of a
   SHA-256 of the lowercased name. This is a pure function with nothing
   to persist: `renderShare`'s `force group` line and
   `EnsureShareGroup`'s own group-management always agree because
   they compute the same value independently, every time.
2. **Its membership is resynced to exactly who's currently entitled** —
   the union of every individually-named entry across
   `ValidUsers`/`ReadUsers`/`WriteUsers`, plus the *current* members of
   any `@group` `ValidUsers` references. Members are added/removed via
   the same `usermod -aG`/`gpasswd -d` primitives Users & Groups already
   uses. **An admin's own existing group (e.g. one reused across several
   shares) is only ever read from here, never written to** — Sambly
   manages its own dedicated group per share, so syncing one share's
   access can never silently change what another share, or anything
   outside Sambly, relies on that admin-owned group for.
3. **The share's root directory is chowned to that group** (its owning
   user is left untouched) and carries the setgid bit (set
   unconditionally by `PrepareShareRoot`) plus a `force group` smb.conf
   directive — together, every file or folder created under the share
   afterward, whether through Samba or (as a backstop) by anything else
   with access to the path, inherits the correct group automatically,
   rather than the creating user's own primary group.

Any failure at this stage aborts the whole share save *before*
smb.conf is ever written — a share is never left half-created (config
present, filesystem wrong, or vice versa).

**A share written by hand is never taken over.** Its folder's rights are its
administrator's business; the interface says so after a save
(`root_untouched`). Only when it is moved to a folder that doesn't exist yet
does Sambly look after that one.

### Never applying an invalid configuration

Every mutating share endpoint (`internal/samba.WriteShareConfig`) commits
through the same sequence, matching the wizard's own "Review" step
promise word for word:

1. Write the proposed full file content to a temp file in the same
   directory as the real `smb.conf` (so the final replace is an atomic
   rename on the same filesystem).
2. Run `testparm -s` against the *temp* file. **If it fails, stop here
   — the real `smb.conf` is never touched**, and the endpoint returns
   `config_invalid` with testparm's own error text. An
   invalid configuration is never applied.
3. Only if testparm passes: before Sambly's very first change, copy the
   file to `smb.conf.before-sambly`, which is never replaced or pruned.
   Then copy the current real file to a backup
   (`smb.conf.sambly-<UTC HHMMSSmmm>.bak` -- a single joined, syslog-style
   digit string down to the millisecond, e.g. `...sambly-193832123.bak`
   -- same directory, same permission bits) and atomically rename the
   temp file over it. Millisecond precision exists specifically so two
   writes landing in the same second still never collide on the same
   backup filename. The date is deliberately left out of the name --
   it's already shown separately (formatted per the admin's own
   date/time setting) everywhere the name is listed.
4. Reload `smbd` (`systemctl reload smbd`) — graceful, existing SMB
   sessions are preserved, nothing is restarted.
5. Prune old backups: at most `conf_backup_keep` (a setting, default 20) of Sambly's own
   snapshots are kept next to the real file — the oldest is deleted the
   moment a new one is written (`pruneConfBackups`), so backups never
   accumulate forever. Ordering is by each backup's real filesystem
   mtime, never by its name -- since the name no longer carries a date,
   a lexical sort would get the order wrong for any pair of backups that
   straddle a UTC midnight. The same mtime-based ordering is used when
   listing backups for the UI. Pruning is best-effort: a failure never
   fails or rolls back the write it rides along with.

All five steps run under a single in-process mutex
(`Server.shareConfMu`) so two admins (or two browser tabs) saving a
share at the same instant can never race and corrupt the file or
silently drop one edit.

### Path and name validation

A share's `path` must resolve (after resolving `.`/`..` segments) inside
one of `config.Filesystem.AllowedDirs` (`samba.PathAllowed`) — the exact
same boundary the file browser enforces. This is
checked server-side independently of the wizard's own client-side hint;
a request can't bypass it by skipping the UI. A share's `name` is
validated against a more permissive pattern than a Unix account/group
name (`^[A-Za-z0-9_-]{1,32}$`, mixed case allowed — this is what Windows/
macOS/Linux clients see and mount) and can never collide with a reserved
smb.conf section name (`global`, `homes`, `printers`, `print$`,
`netlogon`, `profiles`).

`path` (after normalization) and `comment` are both rejected outright if
they contain an embedded `\r` or `\n` (`shareRequest.validate`). Without
this, a value ending up on the single-line `path = ...` or
`comment = ...` directive `renderShare` writes could instead close that
line, open a syntactically valid `[Injected]` section of its own, and
smuggle arbitrary directives — including a new anonymous share, or (since
`smbd` runs as root) a `preexec` line — straight into `smb.conf`.
`testparm -s` validates syntax, not intent, so a well-formed injected
block would otherwise sail through the commit pipeline above untouched.
`name`, `valid_users`, and `mode` are already locked to strict allowlist
regexes with no room for `[`, `]`, or a newline, so this check exists
only for the two free-text fields.

`read_users` and `write_users` (each optional, each rendered as smb.conf's
`read list`/`write list` when non-empty) must be a subset of
`valid_users` — every entry is checked against the same `ValidUnixName`
allowlist as `valid_users`, and additionally rejected if it names
someone who isn't already a member. An override for a non-member would
otherwise let the two lists silently disagree about who the share is
even for.

### The share root directory

Creating or updating a share also ensures its root directory exists
(creating it, non-recursively, if it doesn't) and applies the requested
permission mode to that directory only — never recursively into
existing contents. This is separate from, and happens alongside, the
`create mask`/`directory mask` smb.conf directives the same mode value
also drives, which only affect files Samba itself creates going
forward. If the path already exists but is a regular file rather than a
directory, this is refused (`share_path_is_file`) instead of silently
`chmod`-ing the file and writing a share smbd could never actually
serve — a real path a share's root would need to be a directory for
`smbd` to serve it.

### Disk usage, not a quota

The percentage shown on each share's card is real free/used space for
the filesystem the share's path lives on (`internal/diskstat`, a thin
`statfs` wrapper, Linux-only — the rest of the app still builds on other
platforms via a build-tag stub). **Sambly has no disk-quota system.**
An earlier draft of the design mocked up a per-share soft-quota field;
it was dropped rather than implemented against nothing real.

### The raw `smb.conf` editor (`/smbconf`)

`GET/PUT /api/v1/samba/conf` expose the running config as a whole for
one screen (`frontend/src/views/SmbConfView.vue`): so an admin can see
exactly what state the file is in after any Shares-screen change, and —
unlike every share endpoint above, which only ever touches one section's
own block — edit `[global]` or anything else directly. `PUT` commits
through the identical `WriteShareConfig` sequence described above
(`testparm -s` → backup → atomic replace → reload), under the same
`shareConfMu` mutex, so a raw edit and a share-wizard save can never race
each other either. `POST /api/v1/samba/conf/validate` runs `testparm -s`
against whatever content is in the request body — including edits never
saved — without ever writing to any real path, temp or otherwise, beyond
a throwaway file removed immediately after.

**No separate "restart Samba" step exists anywhere in the app.** Every
write path that can change `smb.conf` — this editor's Apply button, and
every share create/update/delete/enable/disable — already ends in a
graceful `smbd` reload the moment `testparm` passes, per the sequence
above. A UI prompt telling the admin to go restart the service separately
would be describing something Sambly already did automatically.

Restoring a backup (`POST /api/v1/samba/conf/backups/{name}/restore`)
goes through the same pipeline as a normal apply, which means restoring
one backup itself produces a new backup of whatever was running
immediately before — a restore is always itself reversible. The
requested backup name is only ever accepted if it's an exact match
against a real file `filepath.Glob` finds next to the real config, never
concatenated into a path, so it cannot be used to read or restore
anything outside Sambly's own `*.sambly-*.bak` files.

## Filesystem access (`internal/files`, the file browser)

**Samba share permissions and Sambly filesystem
permissions are separate security boundaries.** The file browser
(`/files`) has its own authorization and allowed-directory policy,
entirely independent of what a Samba client can or can't reach through a
share — a path being outside every share is not the file browser's
concern, and a path being inside a share doesn't give the file browser
any permission it wouldn't otherwise have.

### Allowed directories, always re-validated

Every single filesystem operation — list, stat, mkdir, delete, rename,
move, copy, upload, download — resolves and validates its path against
`config.Filesystem.AllowedDirs` itself; nothing is cached or trusted from
a previous check in the same request. A path is cleaned (`filepath.Clean`)
and must be absolute; it's accepted only if it equals one of the
allowed directories or is a descendant of one.

**`allowed_dirs: ["/"]` switches this boundary off**, on the operator's own
decision (user's request, 2026-12-30). An administrator session then equals
root on the machine: `/etc/shadow`, SSH keys, Sambly's own database. What
remains is the login, so the port must not be reachable from the internet.
Sambly logs a warning at start, the Files screen says so under the list, and
the installer asks for confirmation. Details: `docs/CONFIGURATION.md`,
"Opening the whole disk".

### Symlinks are never followed

Applied uniformly: Sambly never reads or writes
*through* a symlink.

- **Listing a directory** uses `os.Lstat` semantics throughout (via
  `os.ReadDir`'s own `DirEntry.Info()`), so a symlink never presents
  itself as the directory type it might point to — double-clicking one in
  the UI can't accidentally descend into it.
- **Every operation that resolves a directory** (`resolveDir`) additionally
  calls `filepath.EvalSymlinks` on it and re-validates the *resolved*
  path against the allowed directories too — catching a symlink
  anywhere in an ancestor chain, not just at the leaf (e.g.
  `/home/user/escape-link/subdir` where `escape-link` points outside
  every allowed directory).
- **Reading through a leaf** (opening a file's contents for download,
  copying it, or listing into it as a directory) is refused outright if
  that leaf itself is a symlink (`ErrIsSymlink`).
- **Deleting or renaming a symlink entry itself** is allowed — `os.Remove`/
  `os.Rename` on a symlink only ever touches the link, never its target,
  so this can't be used to reach outside an allowed directory.
- `resolveDir`'s ancestor-symlink check (`EvalSymlinks` + re-validate)
  runs *before* it inspects whether the resolved path is a directory.
  Ordering it the other way — as an earlier version did — meant a path
  reached through a symlinked ancestor but whose real target is a *file*
  (e.g. `/home/user/escape-link/passwd` where `escape-link` points at
  `/etc`) short-circuited on `ErrNotDir` before the ancestor check ever
  ran, while the same ancestor pointing at a real *directory* correctly
  got `ErrNotAllowed`. No content was ever served either way, but the
  two distinguishable error codes let an admin who can already plant a
  filesystem symlink use the API as an oracle for whether an arbitrary
  host path exists and, if so, whether it's a file or a directory. Found
  live (with the operator's own root SSH access, for this test only)
  during the September 2026 security pass; both cases now return the
  same error.

### Stat on an allowed root itself

`resolveEntry` (used by `Stat`/`Delete`/`Rename`/`Move`/`Copy`) validates
an ancestor-symlink check on its target's *parent* directory. An allowed
root's own parent is, by definition, never itself inside `AllowedDirs`,
so this unconditionally 403'd asking about the root directory itself
(e.g. `GET /api/v1/files/stat?path=/home`) even though the root is
exactly as allowed as anything under it — found in use once the share
wizard's path-exists check (added in the same pass as the read/write
list feature above) started calling that endpoint against a bare
allowed root. **`Stat` alone** now special-cases an exact match against
`AllowedDirs` and skips the parent check for that one case; `Delete`,
`Rename`, and `Move` deliberately keep the original behavior; unlike a
Stat, letting any of those operate on an allowed root itself would mean
a raw API call could `os.RemoveAll` or rename away an entire configured
share tree, and there's no legitimate reason to support that.

### File operations

`internal/files/files.go` implements list/stat/mkdir/delete/rename/move/copy
directly against the real filesystem (`os`/`path/filepath`, not a shell
command) with the checks above applied to every path first:

- **Delete** is recursive (`os.RemoveAll`) only for a real directory;
  otherwise a single entry (`os.Remove`). There is no recycle bin for the
  file browser's own delete — it's immediate and permanent, and the UI's
  confirmation dialog says so plainly, matching Samba's own
  `vfs_recycle` share option (a completely different, opt-in mechanism
  applied to files reaching a share over SMB) not being any kind of
  substitute here.
- **Rename** only ever changes a path's own leaf name — the design's
  inline, F2-triggered rename — never moving it to a different directory.
- **Move** falls back to a recursive copy-then-delete when the source and
  destination are on different filesystems (`os.Rename`'s cross-device
  error) — a realistic case here specifically, since `/home` and `/mnt`
  are commonly separate mounts.
- **Copy** and the upload path's directory creation
  (`ResolveUploadDir`) never silently overwrite an existing entry
  (`os.O_EXCL` on the destination file, an explicit existence check
  before creating a directory) — a naming collision is reported to the
  admin, never resolved by guessing.

### Archive compress / extract

`POST /api/v1/files/compress` and `POST /api/v1/files/extract`
(`internal/files/archive.go`) are `.zip`-only — chosen over also
supporting `.tar.gz` as the simplest option for both users and
implementation; Go's stdlib
`archive/zip` handles both directions equally easily, and Windows opens
`.zip` natively.

- **Compress** resolves every source path through the same
  allowed-directory + no-symlinks checks as Copy/Move, and refuses to
  overwrite an existing archive name (`ErrExists`) rather than silently
  replacing it.
- **Extract** always unpacks into the archive's own directory ("extract
  here" — there is no destination field to choose). Before writing
  anything, it walks every entry once to (a) reject the whole operation if
  any entry's cleaned destination would resolve outside that directory —
  a **zip slip**: a `../`-laden or absolute entry name crafted to escape
  the target directory (always fatal, no override) — and (b) report back
  which of the archive's own top-level entries, if any, collide with
  something already there, rather than partially overwriting. A
  collision is not a hard failure on its own: the caller may resupply the
  request with an explicit rename for each colliding name (validated
  through the same `validLeafName` every other new name in this package
  is), and nothing is written until every top-level entry either has no
  collision or an explicit rename — the file browser's own retry loop
  auto-suffixes `"(copy)"`/`"(copy 2)"` for this, the same
  collision-avoidance Paste already applies to Copy, closing a real gap
  where Extract alone had no way out of a collision short of manually
  moving or renaming the existing item first. An entry that is itself a
  symlink is skipped rather than recreated, since a symlink pointing
  outside the directory followed by a later entry writing "through" it
  would otherwise let one entry's restriction be undone by another's. If
  a later entry still fails mid-extraction, every top-level entry created
  by that call is removed rather than left half-written.
- **No extra wrapper folder.** `Compress` already puts a folder under its own
  name in the archive, so extracting reproduces the original layout
  (`TestExtractDoesNotDoubleNestASingleFolder`).

### Built-in text editor

`GET /api/v1/files/read` / `POST /api/v1/files/write`
(`internal/files/edit.go`) let the file browser open and save plain-text
files without leaving the app.

- **Text-vs-binary is decided by content, never by extension.** A NUL
  byte anywhere in the first 8000 bytes marks a file as binary (the same
  heuristic `git` itself uses) — deliberately extension-agnostic, since
  an extension alone is ambiguous (a `.ts` TypeScript source and a `.ts`
  MPEG transport stream video share an extension; only content tells them
  apart) and a hardcoded text-extension whitelist would need endless,
  ongoing maintenance for no real safety benefit. Reading is capped at
  5MB (`MaxEditableSize`) — unrelated to `filesystem.max_upload_mb`,
  since this loads the whole file into browser memory for editing rather
  than streaming it to disk.
- **Writability is probed, not assumed.** `ReadText` actually attempts
  `os.OpenFile(path, os.O_WRONLY, 0)` and closes it again rather than
  inferring from permission bits, so the editor can disable Save up front
  for a file Sambly can read but not modify (e.g. a root-owned config
  file) instead of the write attempt failing confusingly later.
- **This is an editor, not a file-creation tool.** `WriteText` requires
  the target to already exist (`resolveEntry` returns `ErrNotFound`
  otherwise) — there is no path here that creates a new file.
- `POST /api/v1/files/write`'s body is wrapped in `http.MaxBytesReader`
  (at three times `MaxEditableSize`, to allow for JSON-escaping
  overhead) before being decoded, so an oversized request can't be
  decoded into memory in full just to be rejected afterward.

### Per-file/directory permissions

`POST /api/v1/files/permissions` (`internal/files/perm.go`) lets the file
browser's "Permissions" context-menu row and the Properties panel's "Edit
permissions" button change an octal mode — and, optionally, an owner
and/or group — on one or more paths. This is distinct from the share-root
`chmod` the Share wizard's own Permissions step already sets (`Share
management` above): that one only ever touches a share's own root
directory as part of the safe-commit `testparm` pipeline; this one
reaches into arbitrary files and directories the admin has browsed to,
so it carries its own, stricter boundary:

- **World-writable is refused outright, no override.** A mode whose
  "other" class can write (`perm&0002 != 0`) is rejected before the path
  is even resolved. The Share wizard's ACL drawer is the only place in
  Sambly that permits a world-writable mode, and only after an explicit
  warning the admin must see and accept; this quicker per-file modal has
  no room for that same confirmation, so it declines rather than
  silently allowing something the flagship editor treats as dangerous.
- **Setuid, setgid and sticky can't be set.** A mode such as `4755` is
  refused (`invalid_mode`). A directory's existing setgid bit is kept: it
  is what keeps a share's new files in the share's group.
- **Recursion never follows a symlink.** Applying a mode to a directory
  walks every descendant, but a symlink — the target entry itself, or one
  found while descending — is left completely untouched: Linux has no
  real per-symlink mode, so touching one's path would silently reach
  through to whatever it points at, the same never-operate-through-a-
  symlink boundary as `Copy`/`Move`/`OpenForDownload` elsewhere in this
  package.
- **Owner changes are looked up, not trusted as-is.** `user:group` is
  resolved via `os/user` to a real uid/gid before `os.Chown` ever runs; an
  unresolvable half of it fails the whole request for that path
  (`invalid_owner`) rather than silently being skipped.
- Best-effort across a multi-selection, like `files/delete`: one path's
  failure never blocks the others in the same request.

### Upload

Multipart uploads (`POST /api/v1/files/upload`) are capped by
`filesystem.max_upload_mb` (`http.MaxBytesReader` on the whole request
body). A folder upload is just multiple files whose own `Filename`
header carries a relative path, exactly as a browser's folder picker or
a dropped folder reports it; each intermediate directory named in that
path is created one segment at a time, refusing to step through a
directory entry that already exists as something other than a real,
non-symlink directory. Uploaded files are never executed, and a file's
extension is never treated as a security boundary) — the
same "don't trust client-provided metadata" principle applied to a
share's `valid_users`/path fields elsewhere in this document.

## Command execution (`internal/samba`)

Every external command Sambly runs lives behind `internal/samba`'s `run()`
helper (`internal/samba/exec.go`):

- The executable is resolved via `exec.LookPath`, never invoked through
  a shell — there is no string concatenation building a command line, so
  there is nothing for shell metacharacters to exploit.
- Arguments come only from closed, validated sets: `ServiceName` and
  `ServiceAction` (`internal/samba/service.go`) are enums checked with
  `.Valid()` before anything runs, rejecting any other value as
  `validation_error` before it gets near `exec.Command`.
- Every call has a timeout (`defaultTimeout`, 10s) via
  `context.WithTimeout`, and output is capped at 1 MiB
  (`limitedWriter`) so a misbehaving or malicious binary can't hang a
  request or exhaust memory.
- `Testparm` and `Detect` only ever read `smb.conf` at a path Sambly
  itself discovered or was configured with (`samba.config_path`) — never
  a client-supplied path. There is no endpoint that runs `testparm`
  against an arbitrary file.
- Failures surface to the client as the generic `samba_unavailable`
  code; the real error (which may include command output) is logged
  server-side via `slog`, never returned in the response body — see
  "Error handling" above.
- There is deliberately no generic "run a command" endpoint anywhere —
  each capability (`Detect`, `Status`, `Control`, `Testparm`, `ListUsers`,
  `ListGroups`, `SetUserEnabled`) is its own narrow function with its own
  fixed executable and closed argument space.
- Where an argument *is* attacker-influenceable (a username in a URL
  path), it's validated against `ValidUnixName`
  (`internal/samba/validate.go`, useradd's own `NAME_REGEX`) before
  it's allowed anywhere near `exec.Command` — a leading `-` in
  particular would otherwise risk being parsed as a flag by the target
  program.

**Privilege note:** `systemctl start/stop/restart/reload` on system
units normally requires root or a polkit rule. Sambly runs as root, which is more than most of it needs; scoping this down (a dedicated service account plus a narrow polkit
rule or sudoers entry for just these four systemctl invocations on just
these three units) is possible later.

## Disk health (S.M.A.R.T.)

`GET /api/v1/samba/smart` (`internal/samba/smart.go`,
`internal/samba/smart_sampler.go`) reads S.M.A.R.T. disk health via
`smartctl` (the `smartmontools` package) rather than talking to
`/dev/sdX`/`/dev/nvmeX` directly — `smartctl` already resolves the real
protocol differences between SATA/ATA (an open-ended, vendor-specific
attribute table) and NVMe (a fixed-shape health log), and per-vendor
attribute naming, none of which would be worth reimplementing here.

- **Device discovery never touches client input.** `DiscoverBlockDevices`
  reads `/sys/block` directly (no `lsblk` shell-out, no extra binary
  dependency) and returns only real, whole physical disks — every
  loopback/RAM-disk/zram/device-mapper/software-RAID/CD-ROM/floppy
  pseudo-device is filtered by name prefix, and a partition is never a
  candidate in the first place (`/sys/block` only lists whole disks at
  its own top level). The frontend can only ever *select* one of the
  devices this discovery already found — it never supplies a device path
  of its own, so there is no path for a client-controlled string to reach
  `exec.Command`.
- **`smartctl`'s exit code is not authoritative.** A purely informational
  condition (e.g. "an attribute failed at some point in the past") can
  set a non-zero exit code even though stdout still carries perfectly
  usable JSON — the real decision is whether stdout parses as JSON at
  all (`parseSmartctlJSON`), exactly like `testparm`'s own output is
  read for content, not exit status, elsewhere in this document.
- **Every numeric field on a device is a pointer, all the way through
  the raw-JSON parse struct, not just the exposed model.** A disk that
  never reports a given value (a mechanical HDD has no wear-leveling
  concept at all; some SATA SSDs, including a real Samsung 860 EVO seen
  during development, never report `Total_LBAs_Read`, only `Written`;
  some USB-NVMe bridges omit `data_units_read`/`written` from the health
  log entirely) must show that field as absent, never a fabricated `0`
  — a silently-substituted zero would be indistinguishable from a real
  zero reading. This discipline has to start at the JSON-parsing struct
  itself: converting a pointer field to a plain `uint64` anywhere before
  the final response already throws away the "was it even reported"
  information that field pointer existed to preserve.
- **The health-percent heuristic matches by attribute *name*, never by
  numeric ID.** Different SATA/ATA vendors report a drive's remaining
  SSD life under different IDs (Samsung 177, Intel 233, Kingston/Toshiba
  231, SanDisk 202, ...) — `smartctl`'s own drive database already
  resolves the correct attribute name for each, so matching a
  case-insensitive substring against that name (`wear_leveling`,
  `ssd_life_left`, `media_wearout`, ...) means a disk model released
  after this code was written still works, as long as `smartctl` itself
  recognizes it. An ID table would need constant, never-quite-complete
  upkeep instead.
- **Byte-conversion multipliers are protocol-specific and easy to get
  wrong silently:** NVMe's own "data unit" is 512,000 bytes, not 512;
  SATA's `Total_LBAs_Written`/`Read` use 512 bytes per LBA. Mixing these
  up produces a plausible-looking but wrong number rather than an error
  — this exact pair of constants is covered by a dedicated regression
  test (`internal/samba/smart_test.go`).
- **A scan never runs synchronously against a request.** `SMARTSampler`
  scans in the background on its own 30-minute interval (SMART health
  changes slowly, unlike network throughput, so there is no benefit to a
  tighter loop) behind its own dedicated mutex — separate from the
  network traffic sampler's — so a slow scan (a spun-down disk can take
  real seconds to answer) can never block an unrelated request. The API
  always answers from the last completed scan.
- **Missing `smartctl` degrades quietly.** If the binary isn't on `PATH`,
  the response reports `reason: "smartctl_not_installed"` with an empty
  device list rather than an error — the rest of the Monitoring screen
  is unaffected. No `sudo` is ever added automatically; if raw block
  device access needs a privilege Sambly's own process doesn't have, the
  affected disk simply reports `status: "unavailable"`.
- **Every raw attribute name shown by the frontend is `smartctl`'s own,
  untranslated.** A fixed dictionary of vendor-specific SATA attribute
  names would never be fully complete, and showing some translated and
  some raw would be worse than showing all of them exactly as `smartctl`
  reports them — matching general-purpose SMART tooling's own
  convention. This is deliberately the one namespace in Sambly's UI that
  is never run through `docs/I18N.md`'s translation layer.

## Host metrics (CPU/memory/disk I/O/temperature/volumes)

`GET /api/v1/samba/hostmetrics` and `GET /api/v1/samba/volumes`
(`internal/hostmetrics`) have a smaller attack surface than every other
Samba-integration endpoint in this document: every reader is a plain file
read (`/proc/stat`, `/proc/meminfo`, `/proc/diskstats`, `/proc/mounts`,
`/sys/class/hwmon/.../temp*_input`) — no `exec.Command`, no external
binary, and no client input reaches a filesystem path at all (there is no
request parameter that selects which file gets read; every path is a
fixed constant, overridable only from Go tests, never from a request).
The `minutes` query param on `hostmetrics` is parsed and clamped to
`1`-`60` the same way `network`'s already is — an invalid value silently
falls back to the default rather than being used to compute anything.
Disk I/O deliberately reuses `internal/samba.DiscoverBlockDevices`'s
existing device allowlist (`/sys/block`, virtual devices already
excluded) rather than trusting `/proc/diskstats`' own device-name column
outright, so a device name that isn't a real, currently-present physical
disk can never contribute to the reported throughput.

## Races, special files and full disks (file browser)

- **Every disk operation goes through an `os.Root`** opened on the allowed
  directory, and works on the object that was opened, compared with what
  was checked. Swapping a path for a symlink in between leads nowhere;
  `internal/files/safety_test.go` tries it for real.
- **Regular files only.** Pipes, sockets and devices are refused
  (`not_a_regular_file`) instead of being waited on.
- **Saves and uploads are atomic**: temporary file (`.sambly-*.tmp`), then
  rename. Owner, mode, ACLs and DOS attributes of a replaced file are
  kept; hard links to it are not. A full disk gives `disk_full` (507) and
  leaves the old file.
- **Archives** are checked before anything is written (names, duplicates,
  encryption, claimed size against free space, 200,000 entries), unpacked
  into a temporary folder and moved into place only when complete.

## Sign-in and first-run setup

- An attempt is counted *before* the password is checked, in one step with
  the lockout test, so parallel requests can't get past the limit. At most
  two Argon2 hashes are computed at a time (64 MiB each).
- The first administrator is created by a single `INSERT ... WHERE NOT
  EXISTS`; of several simultaneous requests one wins. As there is no CSRF
  token yet, the endpoint requires JSON and refuses other sites.
- Without "keep this session signed in" the cookie has no expiry date and
  goes when the browser is closed.
- The database file is mode 0600.

## Raw configuration and stale saves

The smb.conf editor and the text editor send back a hash of what they
loaded. If the file has changed since, nothing is written (409).

## Release audit, 2026-12-30 (rules it added)

- **First-run setup needs a one-time code** (printed in the log) unless the
  page is opened as localhost on the server itself, without a proxy.
- **A stranger can't lock the administrator out:** the per-username lock is
  skipped for an address that signed in successfully in the last 30 days.
  The per-address lock always applies.
- **Sessions** get a new id at sign-in. Expired ones, idle ones included,
  are deleted hourly. A database error answers 503 and does not sign out.
- **Uploads** are streamed to disk; size is checked before and while reading.
- **Rewritten files lose setuid, setgid and file capabilities.**
- **Closing a share's connections** passes the name after `--`, and a share
  name can't start with `-`.
- **Share paths** can't contain a `%` that Samba would expand.
- **File operation records** are only read from the smbd binary's own journal
  entries, so another program can't forge them.
- **Password reset ends that user's SMB sessions**, as disabling does, and
  does not switch a disabled account back on.
- **Two people editing one share:** the later save is refused
  (`share_changed`), like the smb.conf editor's.
- **CSP** has no outside hosts; fonts are served by Sambly. `/api/` answers
  are `Cache-Control: no-store`.

Known limits: an administrator can point `log file` at any file through the
smb.conf editor and read it in Logs; SMB1/2 session details depend on what
`smbstatus` reports; the lockout is per process database, not shared between
servers.
