-- Yubeos-owned accounts (docs/AUTHENTICATION.md §9, docs/modules/access.md §6): users_meta becomes the source of truth for
-- the role and the enable switch instead of a mirror of the Linux account. An account may still be backed by a Linux
-- account -- the terminal and SMB need one -- and `linux_user` names it. `password_hash` is an argon2id PHC string and is
-- only set for accounts whose credentials live in Yubeos ('yubeos' source); Linux-backed accounts keep theirs in the OS.
ALTER TABLE users_meta ADD COLUMN source TEXT NOT NULL DEFAULT 'linux';
ALTER TABLE users_meta ADD COLUMN linux_user TEXT;
ALTER TABLE users_meta ADD COLUMN password_hash TEXT;

-- Accounts that existed before this migration are Linux accounts with the same name.
UPDATE users_meta SET linux_user = username;

CREATE UNIQUE INDEX idx_users_linux_user ON users_meta(linux_user) WHERE linux_user IS NOT NULL;
