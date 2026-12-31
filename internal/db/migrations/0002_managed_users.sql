-- Tracks which Samba usernames have a Unix backing account that Sambly
-- itself created (useradd -M -s /usr/sbin/nologin), as opposed to an
-- existing Unix account a Samba user was linked to. Only a row present
-- here may ever have its Unix account removed by Sambly -- see
-- docs/SECURITY.md: "Samba user lifecycle."
CREATE TABLE samba_managed_users (
    username   TEXT PRIMARY KEY,
    created_at TEXT NOT NULL
);
