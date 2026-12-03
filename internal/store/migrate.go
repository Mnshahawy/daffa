package store

import (
	"context"
	"database/sql"
	"fmt"
)

// Migrations are ordered and applied once. The SQL below is the common subset of
// SQLite and Postgres: TEXT/INTEGER only, no SERIAL, no dialect functions. Where a
// dialect genuinely differs we branch — but the goal is that this list stays shared.
//
// Append-only: once a migration has run anywhere, never edit it. A dropped database is
// somebody's history; the next shape change is migration 0002, never an edit to 0001.
//
// pg is Postgres-only SQL, applied after sql in the same transaction — the seam for the
// day the dialects disagree about something that cannot be papered over: SQLite's INTEGER
// is 64-bit, Postgres's is 32.
//
// fn is a Go step, run after sql and pg in the SAME transaction — the seam for a data
// transform common-subset SQL cannot express (splitting a delimited string: SQLite spells
// position instr(), Postgres spells it strpos(), and neither has the other's). A fn is
// held to the migration rules like the SQL is — append-only, deterministic, and it must
// produce the identical end schema on a fresh database and a migrated one.
var migrations = []struct {
	name string
	sql  string
	pg   string
	fn   func(ctx context.Context, tx *sql.Tx, s *Store) error
}{
	{name: "0001_init", sql: `
-- ── hosts ─────────────────────────────────────────────────────────────────────────

-- An environment is WHERE THINGS RUN, and it is what you select, scope a grant to, and deploy
-- to. It is one of two shapes:
--
--   standalone — one node, not in a Swarm. Every environment was this, before nodes existed.
--   swarm      — a Swarm cluster: one or more nodes, one or more of them managers.
--
-- There is deliberately no kind column. An environment is a swarm exactly when it has a
-- swarm_id, so a kind would be a second copy of a fact already in the row — and a copy that can
-- disagree with its original is a bug waiting for a migration to fix it. See Environment.IsSwarm.
--
-- The environment is the RBAC scope (role_members.scope_id), which is the reason a Swarm gets a
-- row at all rather than being derived per request: a grant needs a stable id to hang on. It is
-- also why a Swarm cluster cannot be modelled as N environments — any manager drives the whole
-- cluster, so a grant on one machine of it would confer the run of all of them.
CREATE TABLE environments (
    id          TEXT PRIMARY KEY,
    name        TEXT NOT NULL UNIQUE,
    -- Info().Swarm.Cluster.ID, as the daemon reports it. '' means standalone.
    swarm_id    TEXT NOT NULL DEFAULT '',
    status      TEXT NOT NULL DEFAULT 'unknown',
    created_at  TEXT NOT NULL
);

-- Two environments cannot be the same Swarm. If two of them ever claim to be, that is a conflict
-- a person has to resolve — merging them would silently merge two sets of grants — so the index
-- makes the bad state unrepresentable rather than merely discouraged.
CREATE UNIQUE INDEX idx_env_swarm ON environments (swarm_id) WHERE swarm_id != '';

-- A node is ONE DOCKER DAEMON — i.e. one machine. It is not a thing you select or scope to; it
-- is what an environment is made OF. A standalone environment has exactly one.
--
-- The local/agent distinction lives here, not on the environment, because it was always a
-- property of a daemon: how Daffa dials it. That is the whole of dockerx's founding idea.
CREATE TABLE nodes (
    id          TEXT PRIMARY KEY,
    env_id      TEXT NOT NULL REFERENCES environments (id) ON DELETE CASCADE,
    name        TEXT NOT NULL,
    kind        TEXT NOT NULL,             -- local | agent
    docker_host TEXT NOT NULL DEFAULT '',  -- local: unix:///var/run/docker.sock
    agent_id    TEXT,                      -- agent: FK-by-convention (M2)

    -- Swarm's own view of this daemon, reconciled from Info().Swarm on connect and on every
    -- liveness ping. The DAEMON is authoritative; these columns are a cache with a name on it.
    -- swarm_node_id is the join key that turns a task's NodeID into the client that can exec
    -- into it — which is how cross-node exec falls out of the model rather than needing an
    -- agent mesh to route it.
    swarm_node_id TEXT NOT NULL DEFAULT '',
    swarm_role    TEXT NOT NULL DEFAULT 'none', -- none | worker | manager
    is_leader     INTEGER NOT NULL DEFAULT 0,

    status       TEXT NOT NULL DEFAULT 'unknown',
    last_seen_at TEXT
);

CREATE INDEX idx_nodes_env ON nodes (env_id);
CREATE UNIQUE INDEX idx_nodes_agent ON nodes (agent_id) WHERE agent_id IS NOT NULL;

-- An agent is a remote host that dials US. Its environment row is created when it
-- first connects; the agent row exists from the moment an admin declares it, so a
-- join token can be minted before the machine is even provisioned.
CREATE TABLE agents (
    id           TEXT PRIMARY KEY,
    name         TEXT NOT NULL UNIQUE,
    token_hash   TEXT,                    -- long-lived agent token; NULL until enrolled
    version      TEXT NOT NULL DEFAULT '',
    last_seen_at TEXT,
    created_at   TEXT NOT NULL,
    created_by   TEXT
);

-- Join tokens are single-use and short-lived: they buy exactly one enrollment, after
-- which the agent authenticates with its own long-lived token. Only the hash is kept.
CREATE TABLE join_tokens (
    id         TEXT PRIMARY KEY,          -- hash of the token
    agent_id   TEXT NOT NULL REFERENCES agents (id) ON DELETE CASCADE,
    created_at TEXT NOT NULL,
    expires_at TEXT NOT NULL
);

-- ── identity and authorization ────────────────────────────────────────────────────

-- Capabilities are the only authority — there is no rank ladder. See docs/rbac.md.
CREATE TABLE roles (
    id          TEXT PRIMARY KEY,
    name        TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    -- is_admin resolves to EVERY capability at runtime rather than to a stored all-ones
    -- set. Otherwise the day we add a capability, every existing admin silently would not
    -- have it.
    is_admin    INTEGER NOT NULL DEFAULT 0,
    builtin     INTEGER NOT NULL DEFAULT 0,   -- cannot be deleted
    created_at  TEXT NOT NULL
);
CREATE UNIQUE INDEX roles_name_uq ON roles (name);

-- A role's capabilities: ONE MASK PER FUNCTIONAL AREA, one row each.
--
-- A ROW per area rather than a COLUMN per area, deliberately. Both store "one int per
-- namespace"; only this one lets a new area be added with a single line in
-- internal/caps/caps.go and no migration, no new column, and no edit to the scan and insert
-- lists that a future namespace would otherwise have to be threaded through.
--
-- INTEGER, on purpose, and the ceiling is real: Postgres's INTEGER is 32-bit and SIGNED, so
-- the highest bit a mask may carry is 30. That is caps.MaxBit, TestCeiling holds the registry
-- under it, and TestAMaskColumnHoldsAHighBitOnPostgres holds this column to it. The masks are
-- cached in memory for every user and no area is anywhere near 31 bits — an area that ever
-- fills up becomes two areas, not a wider column.
--
-- ns is not constrained to a fixed list. An area Daffa does not recognise is DROPPED on read by
-- caps.Normalize rather than rejected on write, which is what makes a downgrade safe: a newer
-- Daffa's rows survive in the database and grant nothing to the older one, instead of being
-- resolved against a registry where the same bit numbers mean different things.
CREATE TABLE role_caps (
    role_id TEXT NOT NULL REFERENCES roles (id) ON DELETE CASCADE,
    ns      TEXT NOT NULL,               -- docker | deploy | data | observe | … see caps.Namespaces
    mask    INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (role_id, ns)
);

-- Seeded roles. Admin is builtin and undeletable; Operator and Viewer are ordinary
-- editable presets, not sacred.
--
-- Admin carries NO role_caps rows at all: is_admin resolves to the whole registry at runtime,
-- and a stored set would leave every administrator one capability short the day we add one.
INSERT INTO roles (id, name, description, is_admin, builtin, created_at) VALUES
    ('role_admin', 'Admin',
     'Every capability, including any added in future versions.',
     1, 1, '2026-07-12T00:00:00Z'),
    ('role_operator', 'Operator',
     'Run the fleet: deploy stacks, manage containers, run backups. No shell, no prune, no restore.',
     0, 0, '2026-07-12T00:00:00Z'),
    ('role_viewer', 'Viewer',
     'Read-only across containers, stacks, backups and the audit log.',
     0, 0, '2026-07-12T00:00:00Z');

-- The seeded masks, per area. These are opaque numbers in SQL and that is a hazard, so
-- TestSeededRolesGrantWhatTheyClaim decodes them back into capability NAMES and pins the list —
-- a seed that quietly drifts is a role that hands out something nobody chose.
--
-- Operator deliberately holds NONE of containers.exec, system.prune, backups.restore or
-- backups.download. That is the entire point of those bits: being trusted to restart a container
-- is not the same as being trusted with a root shell on the host.
INSERT INTO role_caps (role_id, ns, mask) VALUES
    -- containers.view/edit, images.view/edit, networks.view/edit, volumes.view/edit
    ('role_operator', 'docker',  507),
    -- stacks.view/edit, registries.view, gitcreds.view
    ('role_operator', 'deploy',   23),
    -- backups.view/edit, storage.view
    ('role_operator', 'data',     19),
    -- monitors.view/edit, audit.view
    ('role_operator', 'observe',   7),
    -- hosts.view
    ('role_operator', 'admin',    64),

    -- containers.view, images.view, networks.view, volumes.view
    ('role_viewer',   'docker',  169),
    -- stacks.view
    ('role_viewer',   'deploy',    1),
    -- backups.view, storage.view
    ('role_viewer',   'data',     17),
    -- monitors.view, audit.view
    ('role_viewer',   'observe',   5),
    -- hosts.view
    ('role_viewer',   'admin',    64);

-- Identity providers live in the database, and there may be more than one. The client
-- secret is sealed with the master key, like every other secret.
CREATE TABLE oidc_providers (
    id                TEXT PRIMARY KEY,
    -- slug keys the callback URL, so the redirect is stable and knowable BEFORE the row
    -- exists: https://<host>/api/auth/callback/<slug>. An id would not be.
    slug              TEXT NOT NULL,
    name              TEXT NOT NULL,
    issuer            TEXT NOT NULL,
    client_id         TEXT NOT NULL,
    client_secret_enc TEXT NOT NULL DEFAULT '',
    redirect_url      TEXT NOT NULL,
    scopes            TEXT NOT NULL DEFAULT 'openid profile email',
    roles_claim       TEXT NOT NULL DEFAULT '',
    -- NULL means a user whose claims map to no role is REFUSED at login. Handing them a
    -- session with an empty capability mask would render an empty application and read as
    -- a bug rather than as a decision.
    default_role_id   TEXT REFERENCES roles (id),
    enabled           INTEGER NOT NULL DEFAULT 1,
    created_at        TEXT NOT NULL
);
CREATE UNIQUE INDEX oidc_providers_slug_uq ON oidc_providers (slug);

-- An identity provider's group maps to a role AT A SCOPE: "sre" → Operator on staging.
-- Without the scope columns, an SSO-only deployment could not use scoping at all — the
-- feature would exist and be unreachable from the only way anybody signs in. The same
-- claim may map to the same role at two different scopes, so the scope is in the key.
CREATE TABLE oidc_role_mappings (
    id          TEXT PRIMARY KEY,
    provider_id TEXT NOT NULL REFERENCES oidc_providers (id) ON DELETE CASCADE,
    claim_value TEXT NOT NULL,
    role_id     TEXT NOT NULL REFERENCES roles (id) ON DELETE CASCADE,
    scope_kind  TEXT NOT NULL DEFAULT 'global',   -- global | env
    scope_id    TEXT NOT NULL DEFAULT ''          -- env id when scope_kind = 'env'
);
CREATE UNIQUE INDEX oidc_map_uq ON oidc_role_mappings (provider_id, claim_value, role_id, scope_kind, scope_id);
CREATE INDEX oidc_map_provider_idx ON oidc_role_mappings (provider_id);

CREATE TABLE users (
    id            TEXT PRIMARY KEY,
    kind          TEXT NOT NULL,           -- local | oidc
    username      TEXT,                    -- local only
    password_hash TEXT,                    -- local only, argon2id
    sub           TEXT,                    -- oidc only
    -- A sub is only unique WITHIN an issuer: two IdPs can legitimately issue the same
    -- subject, and the loser of a global collision would be logged in as the winner.
    -- Hence the provider joins the unique key below.
    oidc_provider_id TEXT REFERENCES oidc_providers (id),
    email         TEXT NOT NULL DEFAULT '',
    disabled      INTEGER NOT NULL DEFAULT 0,
    created_at    TEXT NOT NULL,
    last_login_at TEXT
);
CREATE UNIQUE INDEX users_username_uq     ON users (username);
CREATE UNIQUE INDEX users_provider_sub_uq ON users (oidc_provider_id, sub);

CREATE TABLE sessions (
    id          TEXT PRIMARY KEY,          -- hash of the cookie token, never the token
    user_id     TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    break_glass INTEGER NOT NULL DEFAULT 0,
    created_at  TEXT NOT NULL,
    expires_at  TEXT NOT NULL
);
CREATE INDEX sessions_user_idx ON sessions (user_id);

-- A grant is a role AT A SCOPE: "Sara is Operator ON staging". See docs/scoping.md.
--
-- The scope is on the BINDING, not the role, so roles stay small and reusable — there is no
-- "Operator (staging)" role sitting next to "Operator (prod)" waiting to drift apart. The
-- same role may be held more than once by the same person (Viewer everywhere, Operator on
-- staging), which is why the scope is part of the primary key.
--
-- source records who granted the membership. On each OIDC login Daffa replaces that
-- user's 'oidc' rows from the claim and leaves 'local' rows alone: the identity provider
-- is authoritative for what it manages, and a role granted inside Daffa survives the next
-- login instead of being silently wiped.
CREATE TABLE role_members (
    user_id    TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    role_id    TEXT NOT NULL REFERENCES roles (id) ON DELETE CASCADE,
    source     TEXT NOT NULL DEFAULT 'local',    -- local | oidc
    -- 'global' means everywhere; 'env' means one host, named by scope_id.
    --
    -- A role holding any global-only capability (users.*, roles.*, settings.*, hosts.edit,
    -- and the credential-store edits) can only ever be granted 'global' — enforced in the
    -- store, not here, because it depends on the capability registry. That rule is what
    -- keeps "Admin on staging" from existing, and therefore keeps the admin short-circuit
    -- in EffectiveMask from silently promoting a scoped grant to the whole fleet.
    scope_kind TEXT NOT NULL DEFAULT 'global',   -- global | env
    scope_id   TEXT NOT NULL DEFAULT '',         -- env id when scope_kind = 'env'
    PRIMARY KEY (user_id, role_id, scope_kind, scope_id)
);
CREATE INDEX role_members_role_idx  ON role_members (role_id);
CREATE INDEX role_members_scope_idx ON role_members (scope_kind, scope_id);

-- API tokens: automation without a browser. See docs/tokens.md.
--
-- A token is a way to BE a user without a session — no parallel principal type, no second
-- grants table. The row stores only the SHA-256 of the secret (the session-cookie
-- treatment: a dump of this table cannot be replayed as a credential) plus a display
-- prefix so the UI can say WHICH daffa_3fJk… this is. ON DELETE CASCADE: a deleted user's
-- tokens die with them, and a DISABLED user's tokens are refused at resolve time.
CREATE TABLE api_tokens (
    id           TEXT PRIMARY KEY,
    user_id      TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    name         TEXT NOT NULL,
    prefix       TEXT NOT NULL,           -- first chars of the secret, for display only
    hash         TEXT NOT NULL UNIQUE,    -- sha256(secret); the secret itself is never stored
    expires_at   TEXT,                    -- NULL = does not expire (stated, not smuggled)
    created_at   TEXT NOT NULL,
    last_used_at TEXT                     -- throttled to one write per minute per token
);
-- Two tokens with one name under one user would make "revoke the forgejo token" ambiguous.
CREATE UNIQUE INDEX api_tokens_user_name_uq ON api_tokens (user_id, name);

CREATE TABLE audit_log (
    id         TEXT PRIMARY KEY,
    at         TEXT NOT NULL,
    user_id    TEXT,
    user_label TEXT NOT NULL DEFAULT '',   -- denormalized: audit outlives the user row
    env_id     TEXT,
    action     TEXT NOT NULL,
    target     TEXT NOT NULL DEFAULT '',
    outcome    TEXT NOT NULL,              -- ok | error | denied
    detail     TEXT NOT NULL DEFAULT ''
);
CREATE INDEX audit_at_idx ON audit_log (at);

CREATE TABLE settings (
    k TEXT PRIMARY KEY,
    v TEXT NOT NULL
);

-- Break-glass tokens are minted by the CLI (which has shell on the box) and
-- redeemed once, in the browser. Only the hash is stored, so a dump of this table
-- cannot be replayed; rows are deleted on redemption and swept when expired.
CREATE TABLE break_glass_tokens (
    id         TEXT PRIMARY KEY,          -- hash of the token, never the token
    created_at TEXT NOT NULL,
    expires_at TEXT NOT NULL
);

-- ── deploy ────────────────────────────────────────────────────────────────────────

-- A registry credential. The password is sealed with the master key; it is written
-- into an ephemeral docker config inside the runner and never touches disk here.
CREATE TABLE registries (
    id            TEXT PRIMARY KEY,
    name          TEXT NOT NULL UNIQUE,
    url           TEXT NOT NULL,          -- e.g. ghcr.io
    username      TEXT NOT NULL DEFAULT '',
    password_enc  TEXT NOT NULL DEFAULT '',
    created_at    TEXT NOT NULL
);

-- A git credential is the same shape of thing as a registry or a bucket: configured once,
-- used by several stacks. Pasting an access token into each stack that needs it is how one
-- of them ends up stale, and how a rotation turns into an archaeology exercise.
CREATE TABLE git_credentials (
    id             TEXT PRIMARY KEY,
    name           TEXT NOT NULL UNIQUE,
    kind           TEXT NOT NULL,             -- token | ssh
    username       TEXT NOT NULL DEFAULT '',  -- token: any non-empty value works for most forges
    token_enc      TEXT NOT NULL DEFAULT '',
    ssh_key_enc    TEXT NOT NULL DEFAULT '',  -- PEM private key
    passphrase_enc TEXT NOT NULL DEFAULT '',
    -- Optional: the server's SSH host key (one line of ssh-keyscan output). When set, the
    -- host is pinned and a substituted server is refused. When empty, it is not.
    host_key       TEXT NOT NULL DEFAULT '',
    created_at     TEXT NOT NULL,
    created_by     TEXT
);

-- A stack is a set of services deployed together from one compose file, on one host, under
-- one project name. Git is the recommended source: the repo stays the source of truth and
-- Daffa is only the executor.
CREATE TABLE stacks (
    id          TEXT PRIMARY KEY,
    env_id      TEXT NOT NULL REFERENCES environments (id) ON DELETE CASCADE,
    -- Placement: which NODE the containers land on. Engine and placement are different
    -- questions — "how is the file applied" and "where does it run" — and collapsing them
    -- would re-create the implicitness the engine column exists to remove.
    --
    -- Empty means "the environment decides": a standalone environment has exactly one node, and
    -- a swarm stack is placed by the SCHEDULER, which is the entire point of Swarm. It is
    -- required only for a compose stack on a swarm environment with more than one node — that
    -- is, exactly when there is more than one possible answer.
    node_id     TEXT NOT NULL DEFAULT '',
    name        TEXT NOT NULL,            -- the compose project name
    -- Which engine applies the file. It used to be implicit — the entity was called a stack
    -- while only ever running 'docker compose', and you had to read the source to find that
    -- out. It is now stored, shown, and it decides which actions the stack even has.
    engine      TEXT NOT NULL DEFAULT 'compose',  -- compose | swarm
    -- A label, not a hierarchy. The list collapses under it; nothing else reads it.
    group_name  TEXT NOT NULL DEFAULT '',
    source_kind TEXT NOT NULL,            -- git | inline
    git_url     TEXT NOT NULL DEFAULT '',
    git_ref     TEXT NOT NULL DEFAULT '',
    git_path    TEXT NOT NULL DEFAULT '', -- path to the compose file within the repo
    git_credential_id TEXT REFERENCES git_credentials (id),
    inline_yaml TEXT NOT NULL DEFAULT '',
    registry_id TEXT,                     -- optional: creds for pulling

    -- Auto-deploy is opt-in per stack. "The compose file changed" and "put this in production
    -- right now" are different statements, and a tool that conflates them eventually deploys
    -- someone's half-finished branch at 2am.
    auto_deploy        INTEGER NOT NULL DEFAULT 0,
    webhook_secret_enc TEXT NOT NULL DEFAULT '',
    -- Newline-separated globs. Empty means "the compose file itself", which is the only
    -- default that cannot surprise anyone.
    watch_paths        TEXT NOT NULL DEFAULT '',

    -- What is LIVE, as of the last SUCCESSFUL deploy. The hash answers "has the source changed
    -- since?" without pretending to reproduce compose's own config-hash; the commit answers
    -- "which commit is running?", which a hash cannot.
    deployed_hash   TEXT NOT NULL DEFAULT '',
    deployed_commit TEXT NOT NULL DEFAULT '',
    deployed_at     TEXT,
    created_at  TEXT NOT NULL,
    created_by  TEXT
);
CREATE UNIQUE INDEX stacks_env_name_uq ON stacks (env_id, name);

CREATE TABLE stack_envs (
    stack_id  TEXT NOT NULL REFERENCES stacks (id) ON DELETE CASCADE,
    k         TEXT NOT NULL,
    v_enc     TEXT NOT NULL,
    is_secret INTEGER NOT NULL DEFAULT 0, -- write-only in the UI once saved
    PRIMARY KEY (stack_id, k)
);

-- A stack secret is the file-shaped twin of a stack env var: sealed material a stack
-- carries, delivered as a file the deploy writes into the bundle (daffa-secrets/<name>)
-- for the compose secrets: primitive to mount at /run/secrets/<name>. See docs/secrets.md.
--
-- content_enc is sealed under the master key, exactly like stack_envs.v_enc — the plaintext
-- exists only in the runner bundle, never in a deployment row. ON DELETE CASCADE, so a
-- deleted stack takes its secrets with it: the stack_envs precedent verbatim.
CREATE TABLE stack_secrets (
    stack_id    TEXT NOT NULL REFERENCES stacks (id) ON DELETE CASCADE,
    name        TEXT NOT NULL,
    content_enc TEXT NOT NULL,
    PRIMARY KEY (stack_id, name)
);

-- One row per deploy ATTEMPT — including the ones that never reach a container. A compose
-- file that will not parse and a container that exits 1 are both just a failed deployment
-- with a log, and they belong in the same list, read the same way.
--
-- status='running' is also the LOCK: a stack with a running deployment refuses a second one,
-- which is why the claim is a conditional insert rather than a mutex in the server (a mutex
-- would not survive a restart, and the runner container does).
CREATE TABLE deployments (
    id            TEXT PRIMARY KEY,
    stack_id      TEXT NOT NULL REFERENCES stacks (id) ON DELETE CASCADE,
    action        TEXT NOT NULL,          -- up | pull | stop | restart | down | down+volumes
    status        TEXT NOT NULL,          -- running | ok | failed | cancelled
    engine        TEXT NOT NULL DEFAULT 'compose',
    -- 'trigger' is a reserved word in Postgres and would need quoting everywhere it appeared.
    trigger_kind  TEXT NOT NULL DEFAULT 'manual', -- manual | webhook | rollback
    started_by    TEXT,                   -- the user; empty for a webhook
    runner_ctr_id TEXT NOT NULL DEFAULT '',
    exit_code     INTEGER,
    log           TEXT NOT NULL DEFAULT '',
    log_truncated INTEGER NOT NULL DEFAULT 0,
    -- Set by a cancel request, read when the runner exits: it is what tells a killed runner
    -- apart from a failed one, so a deploy somebody stopped on purpose is not reported as a
    -- failure and does not page anyone.
    cancel_requested INTEGER NOT NULL DEFAULT 0,
    bundle_hash   TEXT NOT NULL DEFAULT '',
    commit_sha     TEXT NOT NULL DEFAULT '',  -- empty for inline sources
    commit_subject TEXT NOT NULL DEFAULT '',
    -- The RESOLVED compose file. This is what a rollback re-applies, and storing it is what
    -- makes a rollback independent of git: a moved branch, a deleted tag or an unreachable
    -- repo cannot stop you putting back the thing that worked. Secrets are not in here —
    -- they live in stack_envs and in the .env rendered inside the runner.
    compose_yaml  TEXT NOT NULL DEFAULT '',
    rollback_of   TEXT,                   -- the deployment this one re-applied
    started_at    TEXT NOT NULL,
    ended_at      TEXT
);
CREATE INDEX deployments_stack_idx  ON deployments (stack_id, started_at);
-- The cross-stack feed: "something broke and I do not yet know where".
CREATE INDEX deployments_recent_idx ON deployments (started_at);
-- "One running deployment per stack", made true in the database itself rather than by a
-- COUNT-then-INSERT. On Postgres the SQLite write lock that used to serialize the claim is a
-- no-op, and READ COMMITTED lets two concurrent claims both read zero and both insert — two
-- runners applying the same compose project at once. The same trick as idx_env_swarm.
CREATE UNIQUE INDEX idx_deploy_one_running ON deployments (stack_id) WHERE status = 'running';

-- Volume sources: "this volume's contents come from this git subtree" — config-shaped,
-- reproducible, freely overwritten. See docs/volumes.md.
--
-- There is deliberately no volume_type column anywhere: a Docker volume stays a Docker
-- volume, and intent is declared by ATTACHMENTS, never inferred from a name. A volume
-- backup job (engine='volume') says the opposite of a source: the contents are precious.
CREATE TABLE volume_sources (
    id                 TEXT PRIMARY KEY,
    env_id             TEXT NOT NULL REFERENCES environments (id) ON DELETE CASCADE,
    volume             TEXT NOT NULL,
    git_url            TEXT NOT NULL,
    git_ref            TEXT NOT NULL DEFAULT '',
    git_path           TEXT NOT NULL DEFAULT '',  -- the subtree; empty = repository root
    git_credential_id  TEXT REFERENCES git_credentials (id),
    uid                INTEGER NOT NULL DEFAULT 0,
    gid                INTEGER NOT NULL DEFAULT 0,
    -- Linked ⇒ that stack's deploys sync this source first and fail loudly if the sync
    -- fails: a stack must not come up against config Daffa knows is stale. ON DELETE SET
    -- NULL, not CASCADE: deleting the stack unlinks the source, it does not delete it —
    -- the volume (and whatever mounts it next) may outlive the stack that introduced it.
    stack_id           TEXT REFERENCES stacks (id) ON DELETE SET NULL,
    restart_targets    TEXT NOT NULL DEFAULT '',  -- space-separated containers bounced after a CHANGED sync
    auto_sync          INTEGER NOT NULL DEFAULT 0,
    webhook_secret_enc TEXT NOT NULL DEFAULT '',
    synced_hash        TEXT NOT NULL DEFAULT '',
    synced_commit      TEXT NOT NULL DEFAULT '',  -- answers "which commit's config is live?"
    synced_at          TEXT,
    status             TEXT NOT NULL DEFAULT 'pending', -- pending | ok | error
    last_error         TEXT NOT NULL DEFAULT '',
    warnings           TEXT NOT NULL DEFAULT '',  -- newline-separated say-so (e.g. key material in the repo)
    created_at         TEXT NOT NULL,
    created_by         TEXT
);
-- Two sources fighting over one volume would take turns mirror-deleting each other's
-- files. A configuration error, refused at create time.
CREATE UNIQUE INDEX volume_sources_env_volume_uq ON volume_sources (env_id, volume);
CREATE INDEX volume_sources_stack_idx ON volume_sources (stack_id);

-- ── backups ───────────────────────────────────────────────────────────────────────

-- Object storage is a thing you configure once and point several backup jobs at, not a
-- pile of fields you retype (and get subtly wrong) for every database you back up.
CREATE TABLE storage_targets (
    id          TEXT PRIMARY KEY,
    name        TEXT NOT NULL UNIQUE,
    endpoint    TEXT NOT NULL,
    region      TEXT NOT NULL DEFAULT 'auto',
    bucket      TEXT NOT NULL,
    key_id      TEXT NOT NULL,
    secret_enc  TEXT NOT NULL,
    created_at  TEXT NOT NULL,
    created_by  TEXT
);

-- A backup job dumps a database out of a running container — or archives a volume
-- (engine='volume', where "container" is unused and "volume" names the subject) — and
-- streams it to object storage. Encryption is to named age keys via backup_job_keys; the
-- server holds only public recipients, so the box can write backups it cannot read.
CREATE TABLE backup_jobs (
    id              TEXT PRIMARY KEY,
    env_id          TEXT NOT NULL REFERENCES environments (id) ON DELETE CASCADE,
    name            TEXT NOT NULL UNIQUE,
    container       TEXT NOT NULL,          -- container name or id on that env
    engine          TEXT NOT NULL,          -- postgres | mysql | mongodb | volume
    databases       TEXT NOT NULL DEFAULT '', -- empty = whole cluster/server
    db_user         TEXT NOT NULL DEFAULT '',
    db_password_enc TEXT NOT NULL DEFAULT '', -- mysql/mongo need it; postgres usually does not
    schedule        TEXT NOT NULL DEFAULT '', -- cron; empty = manual only

    storage_id      TEXT NOT NULL REFERENCES storage_targets (id),
    prefix          TEXT NOT NULL DEFAULT '',   -- where in the bucket this job's snapshots live

    encryption      TEXT NOT NULL DEFAULT 'age', -- age (to public recipients) | none

    -- engine='volume' only: the subject, and which containers to stop for the copy.
    -- stop_containers trades downtime for consistency, per job, in writing — a file-level
    -- snapshot of a live database is torn, and the form says so.
    volume          TEXT NOT NULL DEFAULT '',
    stop_containers TEXT NOT NULL DEFAULT '',

    enabled         INTEGER NOT NULL DEFAULT 1,
    created_at      TEXT NOT NULL,
    created_by      TEXT
);

CREATE TABLE backup_runs (
    id          TEXT PRIMARY KEY,
    job_id      TEXT NOT NULL REFERENCES backup_jobs (id) ON DELETE CASCADE,
    status      TEXT NOT NULL,              -- running | ok | failed
    trigger     TEXT NOT NULL DEFAULT 'manual', -- manual | schedule
    bytes       INTEGER NOT NULL DEFAULT 0,
    object_key  TEXT NOT NULL DEFAULT '',
    error       TEXT NOT NULL DEFAULT '',
    started_at  TEXT NOT NULL,
    ended_at    TEXT,
    started_by  TEXT
);
CREATE INDEX backup_runs_job_idx ON backup_runs (job_id, started_at);

-- ── certificates and keys ─────────────────────────────────────────────────────────

-- The certificate manager. See docs/certs.md.
--
-- Three kinds of private key, three deliberately different answers:
--   * leaf keys    — key_enc, sealed: Traefik must present them to serve TLS.
--   * CA keys      — key_enc, sealed: the signer stays online so renewal is automatic.
--   * age keys     — NOT HERE. encryption_keys holds only the public recipient; the private
--                    half is downloaded once at generation and never stored. The box can
--                    encrypt backups it cannot read.
CREATE TABLE cert_authorities (
    id            TEXT PRIMARY KEY,
    name          TEXT NOT NULL UNIQUE,
    subject       TEXT NOT NULL,
    cert_pem      TEXT NOT NULL,              -- public material, plaintext
    key_enc       TEXT NOT NULL DEFAULT '',   -- sealed; empty = trust-only anchor (cannot sign)
    key_algo      TEXT NOT NULL DEFAULT '',
    not_before    TEXT NOT NULL,
    not_after     TEXT NOT NULL,
    status        TEXT NOT NULL DEFAULT 'active', -- active | next | retired
    rotates_id    TEXT,                        -- on a NEXT CA: the active CA it will replace
    overlap_until TEXT,                        -- while a rotation is in flight: when the announced overlap window ends
    warn_days     INTEGER NOT NULL DEFAULT 180, -- when "rotate me" notifications start
    created_at    TEXT NOT NULL,
    created_by    TEXT
);

-- No ON DELETE on ca_id: deleting a CA out from under live certificates is refused in the
-- handler (CertAuthorityInUse), the storage-target precedent — not silently cascaded.
CREATE TABLE certificates (
    id                TEXT PRIMARY KEY,
    name              TEXT NOT NULL UNIQUE,   -- also the filename deliveries write
    ca_id             TEXT REFERENCES cert_authorities (id), -- NULL = uploaded; tracked, not renewable
    sans              TEXT NOT NULL DEFAULT '', -- space-separated; first is the CN
    key_algo          TEXT NOT NULL DEFAULT '',
    cert_pem          TEXT NOT NULL,
    chain_pem         TEXT NOT NULL DEFAULT '',
    key_enc           TEXT NOT NULL,           -- sealed
    not_before        TEXT NOT NULL,
    not_after         TEXT NOT NULL,
    validity_days     INTEGER NOT NULL DEFAULT 398,
    renew_before_days INTEGER NOT NULL DEFAULT 30,
    status            TEXT NOT NULL DEFAULT 'ok', -- ok | error
    last_error        TEXT NOT NULL DEFAULT '',
    created_at        TEXT NOT NULL,
    created_by        TEXT
);

CREATE TABLE encryption_keys (
    id         TEXT PRIMARY KEY,
    name       TEXT NOT NULL UNIQUE,
    recipient  TEXT NOT NULL,                 -- one age PUBLIC key; plaintext is the point
    source     TEXT NOT NULL DEFAULT 'imported', -- generated | imported
    created_at TEXT NOT NULL,
    created_by TEXT
);

-- A delivery keeps cert material current inside a named volume on one host, where a
-- container (Traefik) mounts it read-only. ON DELETE CASCADE from both parents: a delivery
-- of a deleted cert or onto a deleted host delivers nothing and means nothing.
CREATE TABLE cert_deliveries (
    id              TEXT PRIMARY KEY,
    env_id          TEXT NOT NULL REFERENCES environments (id) ON DELETE CASCADE,
    cert_id         TEXT REFERENCES certificates (id) ON DELETE CASCADE, -- NULL = trust-bundle-only
    volume          TEXT NOT NULL DEFAULT 'daffa-certs',
    uid             INTEGER NOT NULL DEFAULT 0,
    gid             INTEGER NOT NULL DEFAULT 0,
    traefik         INTEGER NOT NULL DEFAULT 0, -- also render a file-provider tls.yml
    restart_targets TEXT NOT NULL DEFAULT '',   -- space-separated container names; empty = consumer hot-reloads
    synced_hash     TEXT NOT NULL DEFAULT '',
    synced_at       TEXT,
    status          TEXT NOT NULL DEFAULT 'pending', -- pending | ok | error
    last_error      TEXT NOT NULL DEFAULT '',
    created_at      TEXT NOT NULL,
    created_by      TEXT
);
CREATE INDEX cert_deliveries_env_idx ON cert_deliveries (env_id);

-- Backup jobs encrypt to NAMED keys, never raw recipient strings.
-- No ON DELETE on key_id: deleting a key that a job still encrypts to is refused in the
-- handler — silently dropping a recipient narrows who can restore, which is exactly the
-- kind of surprise a backup system must not spring.
CREATE TABLE backup_job_keys (
    job_id TEXT NOT NULL REFERENCES backup_jobs (id) ON DELETE CASCADE,
    key_id TEXT NOT NULL REFERENCES encryption_keys (id),
    PRIMARY KEY (job_id, key_id)
);

-- Keyrings: rotatable application encryption keys. See docs/keyrings.md.
--
-- A keyring is a stable name over an append-only set of versions, so "rotate" can mean
-- "new data uses the new key" instead of "all old data is now unreadable". The material is
-- GENERATED, which breaks the usual sealing promise: unlike a registry password, a keyring
-- version has no off-box source of truth to re-enter — the sealed row is the only durable
-- copy in existence. The database and master.key backups are what make keyrings durable.
CREATE TABLE keyrings (
    id          TEXT PRIMARY KEY,
    name        TEXT NOT NULL UNIQUE,           -- also the filename prefix deliveries write
    rotate_days INTEGER NOT NULL DEFAULT 0,     -- 0 = manual rotation only
    created_at  TEXT NOT NULL,
    created_by  TEXT
);

-- The version id (krv_…) is the kid applications store beside their ciphertext. Rows are
-- never deleted, only moved through active → decrypt_only → retired: a retired version's
-- row is the audit trail of what existed, and at ~300 bytes there is no pressure to reap.
CREATE TABLE keyring_versions (
    id           TEXT PRIMARY KEY,
    keyring_id   TEXT NOT NULL REFERENCES keyrings (id) ON DELETE CASCADE,
    material_enc TEXT NOT NULL,                 -- sealed 32 bytes; write-only forever
    state        TEXT NOT NULL,                 -- active | decrypt_only | retired
    created_at   TEXT NOT NULL
);
CREATE INDEX keyring_versions_ring_idx ON keyring_versions (keyring_id);

-- No ON DELETE on keyring_id: deleting a keyring out from under a live delivery is refused
-- in the handler (KeyringInUse), the storage-target precedent — retiring versions is the
-- graduated alternative. ON DELETE CASCADE from the environment: a delivery onto a deleted
-- host delivers nothing and means nothing (the cert_deliveries reasoning).
CREATE TABLE keyring_deliveries (
    id              TEXT PRIMARY KEY,
    keyring_id      TEXT NOT NULL REFERENCES keyrings (id),
    env_id          TEXT NOT NULL REFERENCES environments (id) ON DELETE CASCADE,
    volume          TEXT NOT NULL DEFAULT 'daffa-keys',
    uid             INTEGER NOT NULL DEFAULT 0,
    gid             INTEGER NOT NULL DEFAULT 0,
    restart_targets TEXT NOT NULL DEFAULT '',   -- space-separated container names; empty = consumer re-reads
    synced_hash     TEXT NOT NULL DEFAULT '',
    synced_at       TEXT,
    status          TEXT NOT NULL DEFAULT 'pending', -- pending | ok | error
    last_error      TEXT NOT NULL DEFAULT '',
    created_at      TEXT NOT NULL,
    created_by      TEXT
);
CREATE INDEX keyring_deliveries_env_idx ON keyring_deliveries (env_id);

-- ── notifications ─────────────────────────────────────────────────────────────────

-- Email notifications. See docs/notifications.md.
--
-- One SMTP server, one row. The id is fixed so there can only ever be one — a settings
-- table that could hold two rows is a settings table that eventually does, and then which
-- one wins is decided by ORDER BY.
CREATE TABLE smtp_settings (
    id           TEXT PRIMARY KEY,     -- always 'smtp'
    host         TEXT NOT NULL DEFAULT '',
    port         INTEGER NOT NULL DEFAULT 587,
    username     TEXT NOT NULL DEFAULT '',
    -- Sealed with the master key, like every other secret. WRITE-ONLY: no endpoint reads it
    -- back, so there is nothing to leak.
    password_enc TEXT NOT NULL DEFAULT '',
    from_addr    TEXT NOT NULL DEFAULT '',
    from_name    TEXT NOT NULL DEFAULT 'Daffa',
    -- base_url makes the "Open in Daffa" link work. Daffa cannot know its own public URL —
    -- it sits behind a proxy — so somebody has to say. Empty just omits the button.
    base_url     TEXT NOT NULL DEFAULT '',
    enabled      INTEGER NOT NULL DEFAULT 0,
    updated_at   TEXT NOT NULL
);

-- Chat channels: a place a notification can go that is not an email. Slack, Discord, or a
-- generic webhook that gets the raw JSON.
--
-- A channel is a URL and nothing else worth a schema. The URL is the whole secret — a Slack
-- incoming-webhook URL is a bearer credential, anyone holding it can post to that channel — so
-- it is SEALED with the master key exactly like an SMTP password, and no endpoint reads it back.
CREATE TABLE notification_channels (
    id         TEXT PRIMARY KEY,
    kind       TEXT NOT NULL,               -- slack | discord | webhook
    name       TEXT NOT NULL,
    url_enc    TEXT NOT NULL,               -- sealed; write-only, never returned
    enabled    INTEGER NOT NULL DEFAULT 1,
    created_at TEXT NOT NULL
);

-- A rule is an event and a recipient — exactly ONE of three (enforced in Go, in
-- CreateNotificationRule): a ROLE (resolved at send time, so the list tracks membership by
-- itself), a literal address (for a shared inbox or a pager that is not a Daffa user), or a
-- channel.
--
-- ON DELETE CASCADE from the channel, the same way deleting a role cascades: a rule pointing
-- at a channel that no longer exists is a rule that silently drops the alert it was written
-- to deliver.
CREATE TABLE notification_rules (
    id         TEXT PRIMARY KEY,
    event      TEXT NOT NULL,
    role_id    TEXT REFERENCES roles (id) ON DELETE CASCADE,
    address    TEXT NOT NULL DEFAULT '',
    channel_id TEXT REFERENCES notification_channels (id) ON DELETE CASCADE,
    created_at TEXT NOT NULL
);
CREATE INDEX notification_rules_event_idx ON notification_rules (event);

-- The outbox. Rows are inserted in the SAME transaction as the thing they are about, and
-- drained by a worker OUTSIDE any transaction.
--
-- Both halves matter. Sending inside a transaction holds a database lock for as long as a
-- slow SMTP server feels like taking, and a transaction that then rolls back has already
-- sent an email about an event that did not happen. Enqueuing outside one loses the
-- notification entirely if the process dies in between — which is precisely the moment you
-- most wanted it.
--
-- kind='email' rows carry to_addr and both bodies. A channel row sets kind and channel_id,
-- leaves to_addr empty, and puts the provider-shaped JSON payload in body_text (body_html
-- stays empty — a webhook has no HTML part). channel_id is a plain column, NOT a foreign
-- key: the outbox is a firehose and holds no FKs, so a message whose channel was deleted
-- before it drained simply fails to a dead letter, which is the honest outcome.
CREATE TABLE notification_outbox (
    id           TEXT PRIMARY KEY,
    event        TEXT NOT NULL,
    kind         TEXT NOT NULL DEFAULT 'email',  -- email | channel
    channel_id   TEXT NOT NULL DEFAULT '',
    to_addr      TEXT NOT NULL,
    subject      TEXT NOT NULL,
    body_html    TEXT NOT NULL,
    body_text    TEXT NOT NULL,
    status       TEXT NOT NULL DEFAULT 'pending',  -- pending | sent | failed
    attempts     INTEGER NOT NULL DEFAULT 0,
    next_try_at  TEXT NOT NULL,
    last_error   TEXT NOT NULL DEFAULT '',
    created_at   TEXT NOT NULL,
    sent_at      TEXT
);
-- The worker's query: what is due?
CREATE INDEX notification_outbox_due_idx ON notification_outbox (status, next_try_at);

-- ── monitoring ────────────────────────────────────────────────────────────────────

-- Resource monitors. See docs/monitoring.md.
--
-- NOTE: the table that holds the actual samples, metric_samples, is NOT created here, and
-- you have not missed it. It is partitioned by day, its partitions are created and dropped
-- on a schedule, and its DDL is dialect-specific (Postgres has declarative partitioning;
-- SQLite has nothing and gets day tables unioned at read time). All of that lives together
-- in store/metrics.go, because the thing that rewrites a schema every day should own the
-- whole of it rather than have half in a migration and half in a goroutine.

-- How often we sample and how long we keep it. One row, fixed id, for the same reason
-- smtp_settings has one: a settings table that CAN hold two rows eventually does.
CREATE TABLE monitor_settings (
    id             TEXT PRIMARY KEY,               -- always 'monitoring'
    enabled        INTEGER NOT NULL DEFAULT 1,
    interval_secs  INTEGER NOT NULL DEFAULT 30,
    -- Capped at 90 days by validation, not by a CHECK, so the reason can be a sentence
    -- rather than a constraint violation. See store/monitors.go.
    retention_days INTEGER NOT NULL DEFAULT 7,
    updated_at     TEXT NOT NULL
);

-- A rule: a metric, a comparison, a threshold, and how long it has to hold.
--
-- env_id / stack / container are filters, ANDed. A monitor with no env_id watches the whole
-- fleet — which is why creating one requires monitors.edit GLOBALLY, while a host-scoped
-- holder may only create monitors pinned to their host.
--
-- env_id is NULL for "every host", and not the empty string, for two reasons that both bite.
-- A '' would have to satisfy the foreign key, and there is no environment called '' — so a
-- fleet-wide monitor simply could not be created. And NULL is what makes the scoped list
-- filter correct for free: "env_id IN (staging)" evaluates to NULL — not true — for a
-- fleet-wide row, so a staging-scoped holder is not shown the rule that watches production.
-- The FK still earns its place: deleting a host takes its monitors with it, and leaves the
-- fleet-wide ones alone.
CREATE TABLE resource_monitors (
    id            TEXT PRIMARY KEY,
    name          TEXT NOT NULL,
    enabled       INTEGER NOT NULL DEFAULT 1,
    metric        TEXT NOT NULL,                   -- cpu_pct | mem_pct | mem_bytes
    op            TEXT NOT NULL,                   -- '>' | '<'
    threshold     REAL NOT NULL,
    duration_secs INTEGER NOT NULL,
    env_id        TEXT REFERENCES environments (id) ON DELETE CASCADE,  -- NULL = every host
    stack         TEXT NOT NULL DEFAULT '',
    container     TEXT NOT NULL DEFAULT '',
    created_at    TEXT NOT NULL,
    updated_at    TEXT NOT NULL
);
CREATE INDEX resource_monitors_enabled_idx ON resource_monitors (enabled);

-- What is firing, and what fired. Keyed on container_NAME, not container_id: a compose name
-- (billing-api-1) survives a redeploy and an id does not, and an alert whose clock resets on
-- every deploy is an alert that never reaches ten minutes.
--
-- Resolved rows are kept: "it was in trouble for an hour last night and recovered" is the
-- thing you most want to find in the morning.
CREATE TABLE monitor_alerts (
    id             TEXT PRIMARY KEY,
    monitor_id     TEXT NOT NULL REFERENCES resource_monitors (id) ON DELETE CASCADE,
    env_id         TEXT NOT NULL,
    container_name TEXT NOT NULL,
    container_id   TEXT NOT NULL DEFAULT '',
    stack          TEXT NOT NULL DEFAULT '',
    state          TEXT NOT NULL,                  -- firing | resolved
    value          REAL NOT NULL DEFAULT 0,
    started_at     TEXT NOT NULL,
    last_seen_at   TEXT NOT NULL,
    resolved_at    TEXT,
    resolve_reason TEXT NOT NULL DEFAULT ''
);
-- The evaluator's question every round: is this monitor already firing on this container?
CREATE INDEX monitor_alerts_firing_idx ON monitor_alerts (monitor_id, container_name, state);
CREATE INDEX monitor_alerts_state_idx ON monitor_alerts (state, started_at);

-- ── logging defaults ──────────────────────────────────────────────────────────────

-- Default container logging for deployed stacks. Daffa cannot edit a host's daemon.json
-- (agents only proxy the Docker API), so retention here IS Docker's own rotation — a
-- json-file/local driver with max-size/max-file — injected as a logging: block into every
-- deployed service that does not declare its own. See docs/stacks.md.
--
-- Two tables, not one with a magic scope id. The global default is a fixed-id singleton
-- (the monitor_settings pattern), and the per-host override keys on env_id so the FK can
-- cascade — a 'global' pseudo-id could never satisfy that FK, and a nullable-unique env_id
-- is not unique under NULL in either dialect, so the singleton would not stay single.
CREATE TABLE log_settings (
    id         TEXT PRIMARY KEY,           -- always 'logging'
    driver     TEXT NOT NULL,
    opts       TEXT NOT NULL DEFAULT '{}', -- JSON object, string -> string
    updated_at TEXT NOT NULL
);

CREATE TABLE env_log_configs (
    env_id     TEXT PRIMARY KEY REFERENCES environments (id) ON DELETE CASCADE,
    driver     TEXT NOT NULL,
    opts       TEXT NOT NULL DEFAULT '{}',
    updated_at TEXT NOT NULL
);
`},

	// A CA, certificate or delivery the deployment provisions for its own edge (the console's
	// TLS) is marked protected, so deleting it from the UI is refused — the same posture as a
	// system network or volume. Default 0: every existing row is unprotected, and only the
	// edge-cert bootstrap (`daffa edge init`) ever sets it. Common-subset ALTER: SQLite and
	// Postgres both take ADD COLUMN … NOT NULL DEFAULT.
	{name: "0002_protected_certs", sql: `
ALTER TABLE cert_authorities ADD COLUMN protected INTEGER NOT NULL DEFAULT 0;
ALTER TABLE certificates     ADD COLUMN protected INTEGER NOT NULL DEFAULT 0;
ALTER TABLE cert_deliveries  ADD COLUMN protected INTEGER NOT NULL DEFAULT 0;
`},

	// A volume source can now be inline — a set of files authored in Daffa — as well as
	// git-backed. This is what an inline stack (no repo) needs to manage config it delivers
	// into a volume: Traefik's static config and dynamic middlewares, editable in the UI.
	// source_kind defaults to 'git' so every existing source keeps its meaning. The files
	// are plaintext on purpose — the point is to view and edit them; sealed material belongs
	// in stack secrets. path is unique per source (it is the file's name in the volume).
	{name: "0003_inline_volume_sources", sql: `
ALTER TABLE volume_sources ADD COLUMN source_kind TEXT NOT NULL DEFAULT 'git';

CREATE TABLE volsource_files (
    source_id  TEXT NOT NULL REFERENCES volume_sources (id) ON DELETE CASCADE,
    path       TEXT NOT NULL,
    content    TEXT NOT NULL DEFAULT '',
    mode       INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (source_id, path)
);
`},

	// A volume backup job can now drop paths from its snapshot — regenerable junk (caches,
	// logs, session temp) that bloats every backup for no restore value. The value is a
	// newline-separated list of paths relative to the volume root; empty (the default for
	// every existing job) means "snapshot everything", the prior behaviour. Common-subset
	// ALTER, mirroring the volume/stop_containers columns it sits beside.
	{name: "0004_backup_exclude_paths", sql: `
ALTER TABLE backup_jobs ADD COLUMN exclude_paths TEXT NOT NULL DEFAULT '';
`},

	// An SSH key is how Daffa dials OUT to a machine it does not run on — a remote cluster's
	// manager, or a node reached over SSH rather than an agent (docs/clusters.md §6). Same shape
	// of shared, configured-once credential as a registry or a git credential.
	//
	// The split of what is sealed and what is not is deliberate and is the whole point:
	//   public_key   — plaintext, ON PURPOSE. It is meant to be read and pasted into the target's
	//                  authorized_keys; it is not a secret, and hiding it would only make the
	//                  store harder to use for no gain.
	//   fingerprint  — plaintext, shown so a human can tell two keys apart at a glance.
	//   *_enc        — the private half and its passphrase, AES-256-GCM under master.key. WRITE-ONLY
	//                  through the API: sealed at rest and never returned, only opened in memory
	//                  when Daffa actually dials out. This is sealed-not-absent on purpose — unlike
	//                  an age backup key ("the box cannot read its own backups"), Daffa MUST hold
	//                  these to use them, so the posture is sealing, not exile. See clusters.md §6.
	{name: "0005_ssh_keys", sql: `
CREATE TABLE ssh_keys (
    id              TEXT PRIMARY KEY,
    name            TEXT NOT NULL UNIQUE,
    algo            TEXT NOT NULL,             -- ed25519 | rsa
    public_key      TEXT NOT NULL,             -- one authorized_keys line
    fingerprint     TEXT NOT NULL,             -- SHA256:…
    private_key_enc TEXT NOT NULL,             -- sealed OpenSSH private key
    passphrase_enc  TEXT NOT NULL DEFAULT '',  -- sealed; empty for a generated key
    created_at      TEXT NOT NULL,
    created_by      TEXT
);
`},

	// A node reached over SSH is the third transport, after the local socket and the agent tunnel
	// (docs/clusters.md §2). The daemon it points at is managed identically to any other — these
	// columns only say how Daffa DIALS it. They are empty on a local or agent node; kind gains the
	// value 'ssh'.
	//
	// ssh_host_key is the pinned host-key line: empty until the first successful dial records it
	// (trust on first use), and thereafter a changed key is refused, not re-pinned silently
	// (docs/clusters.md §7). ssh_key_id is an FK-by-convention to ssh_keys — no ON DELETE, because
	// the SSH-key store refuses to delete a key a node still references (store.SSHKeyInUse).
	{name: "0006_ssh_nodes", sql: `
ALTER TABLE nodes ADD COLUMN ssh_host     TEXT NOT NULL DEFAULT '';
ALTER TABLE nodes ADD COLUMN ssh_port     INTEGER NOT NULL DEFAULT 22;
ALTER TABLE nodes ADD COLUMN ssh_user     TEXT NOT NULL DEFAULT '';
ALTER TABLE nodes ADD COLUMN ssh_key_id   TEXT NOT NULL DEFAULT '';
ALTER TABLE nodes ADD COLUMN ssh_endpoint TEXT NOT NULL DEFAULT '';
ALTER TABLE nodes ADD COLUMN ssh_host_key TEXT NOT NULL DEFAULT '';
`},

	// An SSH git credential now REFERENCES a key in the shared SSH-key store rather than carrying
	// its own copy: one place to generate, rotate and audit keys, and a git deploy key that is the
	// same object as a cluster key. ssh_key_id is an FK-by-convention to ssh_keys (the store's
	// SSHKeyInUse refuses to delete a key a credential still points at).
	//
	// The inline key columns are dropped unconditionally — a git credential holds no key material
	// of its own anymore, and openGitCred reads it from the key store instead. DROP COLUMN is
	// common-subset (SQLite ≥ 3.35, Postgres).
	{name: "0007_gitcred_ssh_key_ref", sql: `
ALTER TABLE git_credentials ADD COLUMN ssh_key_id TEXT NOT NULL DEFAULT '';
ALTER TABLE git_credentials DROP COLUMN ssh_key_enc;
ALTER TABLE git_credentials DROP COLUMN passphrase_enc;
`},

	// An agent is enrolled TO a cluster: when it connects, Daffa joins its daemon to that cluster's
	// Swarm over the tunnel — no `docker swarm join` by hand (docs/clusters.md §5, §14.2). An agent
	// adds a NODE, never a cluster (§1), so every new agent names its target; the create handler
	// enforces that. join_env_id is a real foreign key so a removed cluster takes its agents with it
	// (ON DELETE CASCADE, the same rule nodes.env_id follows) rather than leaving one dialling a
	// ghost Swarm. It is nullable only because SQLite cannot add a NOT NULL foreign key by ALTER —
	// pre-existing agents keep a NULL target and stay standalone. join_role is worker or manager;
	// join_advertise_addr is the node's reachable overlay address ('' ⇒ Docker auto-detects).
	{name: "0008_agent_join_target", sql: `
ALTER TABLE agents ADD COLUMN join_env_id         TEXT REFERENCES environments (id) ON DELETE CASCADE;
ALTER TABLE agents ADD COLUMN join_role           TEXT NOT NULL DEFAULT 'worker';
ALTER TABLE agents ADD COLUMN join_advertise_addr TEXT NOT NULL DEFAULT '';
`},

	// A certificate now belongs to an environment — or to none, which means SHARED: visible
	// and deliverable everywhere, the meaning every pre-existing row keeps. Name uniqueness
	// becomes per-env (staging and prod each get their own `cellauth`, same filename in the
	// volume, different key), which is why the change cannot be a plain ADD COLUMN: the
	// inline UNIQUE on name has to go, and SQLite cannot drop a constraint without
	// rebuilding the table. See cert-trust-domains.md for the full reasoning.
	//
	// The rebuild is the delicate part. SQLite runs with foreign_keys(1), and DROP TABLE
	// performs an implicit DELETE FROM first — so dropping `certificates` while
	// cert_deliveries still references it would fire cert_id's ON DELETE CASCADE and
	// silently destroy every delivery row. The fn therefore renames the old parent aside,
	// rebuilds the CHILD first (dropping a child fires no cascades), and only then drops
	// the orphaned old parent, which by that point nothing references. Postgres needs none
	// of that: ADD COLUMN + DROP CONSTRAINT.
	//
	// Uniqueness is an expression index rather than UNIQUE(env_id, name), because both
	// dialects treat NULLs as distinct — two SHARED certs could otherwise share a name.
	{name: "0009_cert_env_scope", fn: migrateCertEnvScope},

	// What a leaf may be used AS: 'server', 'client', or 'server client' — space-separated
	// like sans. Every existing cert keeps 'server', the only thing issuance ever produced.
	// The column, not the issue request, is the source of truth: renewals and rotation
	// re-signs read it, so an mTLS cert cannot silently lose clientAuth at its first
	// hourly renewal. For uploaded certs it is derived from the PEM and display-only.
	{name: "0010_cert_usages", sql: `
ALTER TABLE certificates ADD COLUMN usages TEXT NOT NULL DEFAULT 'server';
`},

	// Which roots a delivery's ca-bundle.crt carries: space-separated CA ids, empty = every
	// managed CA (the prior behaviour, which every existing delivery keeps). Selection is by
	// lineage anchor — a staged successor rides along via rotates_id, activation rewrites
	// selections to the promoted id — so an explicitly-selected bundle survives a CA
	// rotation exactly like the full one. See cert-trust-domains.md.
	{name: "0011_delivery_bundle_cas", sql: `
ALTER TABLE cert_deliveries ADD COLUMN bundle_cas TEXT NOT NULL DEFAULT '';
`},

	// Whether Daffa's OWN outbound TLS (registry reach-out, git clones) trusts this CA
	// beyond the system roots. Default 1 is the prior behaviour — every managed CA was
	// trusted. 0 is for a CA that exists only to be bundled into deliveries (someone
	// else's trust anchor), which should not widen what the console itself accepts.
	{name: "0012_ca_outbound_trust", sql: `
ALTER TABLE cert_authorities ADD COLUMN outbound_trust INTEGER NOT NULL DEFAULT 1;
`},

	// A delivery stops being "this certificate, into this volume" and becomes "the
	// Daffa-managed contents of this volume": many certificates through a join table, and a
	// declared mount_path instead of a compiled-in constant. That reframe is what lets ONE
	// Traefik dynamic directory hold Daffa's certificates and a git-sourced volume source at
	// the same time — Traefik reads exactly one directory, and its file provider ignores
	// anything that is not .toml/.yaml/.yml, so the PEMs and both manifests coexist beside
	// the config fragments. See mixed-config-volumes.md.
	{name: "0013_delivery_multi_cert", fn: migrateDeliveryMultiCert},

	// A backup job's name becomes unique PER HOST rather than globally. Every other
	// host-scoped table already reads this way — stacks_env_name_uq, volume_sources_env_volume_uq,
	// and certificates_env_name after 0009 — and backup_jobs was the one that did not, so two
	// clusters could not each run the obvious `postgres-nightly`. The second one got a 409 that
	// blamed a name the operator could not see, because the colliding job lives on a host their
	// Backups page does not show.
	//
	// This LOOSENS a constraint, so unlike a tightening it cannot fail on existing data: every
	// row that satisfied global uniqueness satisfies per-env uniqueness. That is what makes the
	// rebuild safe to run unconditionally.
	//
	// Same SQLite trap as 0009, doubled: backup_jobs has TWO children (backup_runs,
	// backup_job_keys) and DROP TABLE performs an implicit DELETE FROM, so dropping the old
	// parent while either still referenced it would fire job_id's ON DELETE CASCADE and destroy
	// every run record and key grant. Rename the parent aside, rebuild both children onto the new
	// one, and only then drop the orphan.
	{name: "0014_backup_job_env_name", fn: migrateBackupJobEnvName},

	// Fleet deliveries: a SEPARATE delivery entity that composes certificates from ANY
	// environment — plus per-group trust bundles — into one volume on a consumer's cluster
	// (see fleet-deliveries.md; a fleet console is the worked example). Deliberately not more columns
	// on cert_deliveries: that entity's contract is "material stays inside its own
	// environment", and the fleet case is the sanctioned exception, behind its own
	// capability (fleet.edit), its own routes and its own volume manifest.
	//
	// A GROUP is one subdirectory of the volume ('' = the volume root): the certificates
	// that land there and the roots its ca-bundle.crt carries. bundle_cas '' means DERIVED
	// from the group's certificates' issuing CAs — not "all managed CAs" as it does on
	// cert_deliveries: a fleet volume aggregates many trust domains, and the full-bundle
	// default would hand every consumer every root precisely where trust is being kept
	// apart on purpose.
	//
	// No ON DELETE CASCADE surprises here: all three tables are new, and the certificates
	// FK cascade is wanted — an entry for a deleted certificate delivers nothing and means
	// nothing (deletion of a still-carried cert is refused in the handler via
	// CertificateInUse; the cascade is for env deletion taking its certs with it).
	{name: "0015_fleet_deliveries", sql: `
CREATE TABLE fleet_deliveries (
    id              TEXT PRIMARY KEY,
    env_id          TEXT NOT NULL REFERENCES environments (id) ON DELETE CASCADE,
    volume          TEXT NOT NULL DEFAULT 'daffa-fleet-certs',
    uid             INTEGER NOT NULL DEFAULT 0,
    gid             INTEGER NOT NULL DEFAULT 0,
    restart_targets TEXT NOT NULL DEFAULT '',   -- space-separated container names; empty = consumer hot-reloads
    synced_hash     TEXT NOT NULL DEFAULT '',
    synced_at       TEXT,
    status          TEXT NOT NULL DEFAULT 'pending', -- pending | ok | error
    last_error      TEXT NOT NULL DEFAULT '',
    created_at      TEXT NOT NULL,
    created_by      TEXT
);
CREATE INDEX fleet_deliveries_env_idx ON fleet_deliveries (env_id);

CREATE TABLE fleet_delivery_groups (
    delivery_id TEXT NOT NULL REFERENCES fleet_deliveries (id) ON DELETE CASCADE,
    subdir      TEXT NOT NULL,                  -- '' = the volume root; else one slug-safe path level
    bundle_cas  TEXT NOT NULL DEFAULT '',       -- space-separated CA ids; '' = derived from the group's issuers
    PRIMARY KEY (delivery_id, subdir)
);

CREATE TABLE fleet_delivery_certs (
    delivery_id TEXT NOT NULL REFERENCES fleet_deliveries (id) ON DELETE CASCADE,
    cert_id     TEXT NOT NULL REFERENCES certificates (id) ON DELETE CASCADE,
    subdir      TEXT NOT NULL,
    PRIMARY KEY (delivery_id, cert_id)          -- a certificate appears once per delivery, in one subdir
);
`},

	// Automatic disk cleanup: a cron that prunes what Docker leaves behind. Deploying
	// forever on a host that never prunes is a disk that only grows — the superseded image
	// of every release stays tagged, and swarm keeps the stopped task containers of the
	// last few deployments, writable layers and all. See .ai/cleanup.md.
	//
	// The two-table shape is log_settings/env_log_configs, for the same reasons written
	// there: a fixed-id singleton for the fleet default, an env_id-keyed row for the
	// per-host override so the FK can cascade.
	//
	// keep_hours is the whole difference between this and `docker system prune -a`: only
	// artifacts OLDER than it are eligible, so the previous release survives long enough
	// to roll back to. Default 168 (a week) rather than 0 — an installation that turns
	// this on without thinking gets the safe version.
	//
	// env_cleanup_runs holds the LAST run per host, not a history: the question it answers
	// is "is this still running, and did it work?" — and a cleanup that silently stopped
	// looks exactly like one with nothing to do. Per-run detail is in the audit log.
	{name: "0016_cleanup_policies", sql: `
CREATE TABLE cleanup_settings (
    id         TEXT PRIMARY KEY,             -- always 'cleanup'
    enabled    INTEGER NOT NULL DEFAULT 0,
    schedule   TEXT NOT NULL DEFAULT '',     -- cron, UTC
    targets    TEXT NOT NULL DEFAULT '',     -- space-separated: images containers networks build-cache
    keep_hours INTEGER NOT NULL DEFAULT 168, -- only prune artifacts older than this
    updated_at TEXT NOT NULL
);

CREATE TABLE env_cleanup_policies (
    env_id     TEXT PRIMARY KEY REFERENCES environments (id) ON DELETE CASCADE,
    enabled    INTEGER NOT NULL DEFAULT 0,
    schedule   TEXT NOT NULL DEFAULT '',
    targets    TEXT NOT NULL DEFAULT '',
    keep_hours INTEGER NOT NULL DEFAULT 168,
    updated_at TEXT NOT NULL
);

CREATE TABLE env_cleanup_runs (
    env_id     TEXT PRIMARY KEY REFERENCES environments (id) ON DELETE CASCADE,
    trigger    TEXT NOT NULL DEFAULT 'schedule', -- schedule | manual
    started_at TEXT NOT NULL,
    ended_at   TEXT,
    -- BIGINT, not INTEGER: this is a byte count, and Postgres's INTEGER is a signed 32-bit
    -- int4 that stops at 2GB. A single sweep of a deploy host reclaims more than that
    -- routinely — the first 3GB of images pruned would have failed the write, losing the
    -- outcome of a run that had already deleted everything. Same trap as role_caps.mask.
    freed      BIGINT NOT NULL DEFAULT 0,
    deleted    INTEGER NOT NULL DEFAULT 0,
    error      TEXT NOT NULL DEFAULT ''
);
`},

	// backup_runs.bytes has been INTEGER since 0001, which is 64-bit on SQLite and a signed
	// 32-bit int4 on Postgres. The Go field is an int64 holding the size of the artifact that
	// was just uploaded, so on Postgres every backup over 2GiB failed its FinishBackupRun
	// UPDATE — AFTER the upload had succeeded. The object was in the bucket and the run row
	// still said "running": the worst shape a failure can take, because the thing that broke
	// is the record of the thing that worked.
	//
	// Found by the sibling bug in env_cleanup_runs.freed (0016), which was caught by a test
	// before it shipped. This one shipped. Nothing widens on SQLite — its INTEGER already
	// held these values, and the rows written there need no repair.
	{name: "0017_backup_run_bytes_bigint", sql: `
-- Nothing to do on SQLite: INTEGER is already 64-bit there, so the column and every row
-- in it are correct. The widening is Postgres-only, below.
`, pg: `ALTER TABLE backup_runs ALTER COLUMN bytes TYPE BIGINT;`},

	// Applied manifests, for history and drift-diffing (docs/provisioning.md). The document
	// is stored VERBATIM: the format cannot carry a secret by construction — a secret field
	// only decodes as a value_from_env mapping (internal/manifest.SecretRef), and resolved
	// values travel beside the document, never inside it — so what was submitted is safe to
	// keep and byte-identical to what the operator wrote. Plans are recorded too (dry_run),
	// because "what drifted, when" is worth as much as "what was applied, when".
	{name: "0018_manifest_applies", sql: `
CREATE TABLE manifest_applies (
    id         TEXT PRIMARY KEY,
    name       TEXT NOT NULL,               -- the document's name: label, not an identity
    doc_hash   TEXT NOT NULL,               -- sha256 of the submitted bytes
    document   TEXT NOT NULL,               -- verbatim; carries no secrets by construction
    report     TEXT NOT NULL,               -- the per-resource verdict report, JSON
    applied_by TEXT NOT NULL,
    applied_at TEXT NOT NULL,
    dry_run    INTEGER NOT NULL DEFAULT 0   -- 1 = a plan; nothing was executed
);
CREATE INDEX manifest_applies_name_idx ON manifest_applies (name, applied_at);
`},

	// Generated secrets: values Daffa mints at first manifest apply and injects into
	// every slot that references them. One row per name, sealed under the master key —
	// the same at-rest posture as every other secret. format/length are recorded so a
	// later apply that declares different parameters reads as drift instead of being
	// silently ignored; the value itself is NEVER regenerated by apply.
	{name: "0019_secret_values", sql: `
CREATE TABLE secret_values (
    id         TEXT PRIMARY KEY,
    name       TEXT NOT NULL UNIQUE,         -- global, like the credential stores
    value_enc  TEXT NOT NULL,                -- sealed; write-only through the API
    format     TEXT NOT NULL,                -- alphanumeric | hex | base64
    length     INTEGER NOT NULL,
    created_at TEXT NOT NULL,
    created_by TEXT NOT NULL
);
`},

	// The scheduled image sweep learns "except these". Newline-separated patterns (see
	// dockerx.parseKeepRules), on both the fleet default and the per-host override, empty
	// by default so every existing policy sweeps exactly as it did. See .ai/cleanup.md.
	{name: "0020_cleanup_keep_images", sql: `
ALTER TABLE cleanup_settings ADD COLUMN keep_images TEXT NOT NULL DEFAULT '';
ALTER TABLE env_cleanup_policies ADD COLUMN keep_images TEXT NOT NULL DEFAULT '';
`},

	// Webhooks become objects of their own, linkable to any number of stacks and volume
	// sources — one hook for a repository that feeds five stacks, or one org-level hook for
	// every repository. See .ai/webhooks.md.
	//
	// env_id NULL is a fleet-wide webhook (and needs webhooks.edit globally, the monitor
	// rule). Names are global, like the credential stores: a manifest refers to one by name.
	// last_delivery is the JSON of the most recent delivery's per-target verdicts — the
	// answer to "why did my push not deploy?", which otherwise lives only in an audit trail
	// split across every target.
	//
	// The link columns carry no ON DELETE: deleting a webhook something still uses is
	// refused (the InUse rule), not cascaded into silently-dead auto-deploys.
	//
	// The role grants keep auto-deploy working for everyone who had it: webhooks.view to
	// every role with stacks.view, webhooks.edit to every role with stacks.edit (bits 0/1 →
	// 9/10 of the deploy mask). Scope lives on the grant, so a cluster-scoped operator stays
	// cluster-scoped. The Go step then turns each per-target secret into its own webhook.
	{name: "0021_webhooks", sql: `
CREATE TABLE webhooks (
    id               TEXT PRIMARY KEY,
    name             TEXT NOT NULL UNIQUE,
    env_id           TEXT REFERENCES environments (id) ON DELETE CASCADE, -- NULL = fleet-wide
    secret_enc       TEXT NOT NULL,              -- sealed; shown once, at mint or rotation
    last_delivery_at TEXT,
    last_delivery    TEXT NOT NULL DEFAULT '',   -- JSON: the last delivery's per-target verdicts
    created_at       TEXT NOT NULL,
    created_by       TEXT
);
ALTER TABLE stacks ADD COLUMN webhook_id TEXT REFERENCES webhooks (id);
ALTER TABLE volume_sources ADD COLUMN webhook_id TEXT REFERENCES webhooks (id);
UPDATE role_caps SET mask = mask | 512 WHERE ns = 'deploy' AND (mask & 1) <> 0;
UPDATE role_caps SET mask = mask | 1024 WHERE ns = 'deploy' AND (mask & 2) <> 0;
`, fn: migrateWebhooks},

	// Actions on alerts: a firing monitor can restart, exec, scale or call out, not only tell
	// someone. See .ai/monitor-actions.md. The actions are a JSON column rather than a table —
	// an ordered list of at most five, read and written whole with their monitor, never queried
	// by their contents. action_cooldown_secs defaults to fifteen minutes, the floor between
	// two runs on one target that keeps restart → resolve → refire from becoming a loop.
	//
	// On the alert: actions_at is when its actions started (the cooldown's clock), and
	// actions_log what each one did.
	{name: "0022_monitor_actions", sql: `
ALTER TABLE resource_monitors ADD COLUMN actions TEXT NOT NULL DEFAULT '';
ALTER TABLE resource_monitors ADD COLUMN action_cooldown_secs INTEGER NOT NULL DEFAULT 900;
ALTER TABLE monitor_alerts ADD COLUMN actions_at TEXT;
ALTER TABLE monitor_alerts ADD COLUMN actions_log TEXT NOT NULL DEFAULT '';
`},

	// ACME: publicly trusted certificates from an ACME CA (Let's Encrypt, Google Trust
	// Services, any RFC 8555 directory), validated over DNS. See .ai/acme.md.
	//
	// dns_providers is its own resource rather than a field of the issuer: one credential can
	// serve many certificates, and the zones it may write are declared on it, so the blast
	// radius of the token is visible in one place. secret_enc is the sealed JSON of the
	// provider's secrets; config is the non-secret rest.
	//
	// acme_issuers holds an ACCOUNT at a CA: its sealed key and the account URL the CA
	// assigned. The external-account-binding HMAC is used once, at registration, and never
	// stored.
	//
	// A certificate issued over ACME names its issuer in issuer_id (ca_id stays NULL — that
	// column means "a Daffa CA signs this"). renew_at is when the next renewal is due, from
	// the CA's renewal information or a third of the lifetime; retry_at and failures are the
	// backoff after a failed attempt, so a broken DNS token is not retried into the CA's rate
	// limits.
	//
	// The role grants follow the certs capabilities they sit next to: dnsproviders.view (bit
	// 6) to every role with certs.view, dnsproviders.edit (bit 7) to every role with certs.edit.
	{name: "0023_acme", sql: `
CREATE TABLE dns_providers (
    id          TEXT PRIMARY KEY,
    name        TEXT NOT NULL UNIQUE,
    kind        TEXT NOT NULL,
    config      TEXT NOT NULL DEFAULT '',
    secret_enc  TEXT NOT NULL DEFAULT '',
    zones       TEXT NOT NULL DEFAULT '',
    created_at  TEXT NOT NULL,
    created_by  TEXT
);
CREATE TABLE acme_issuers (
    id              TEXT PRIMARY KEY,
    name            TEXT NOT NULL UNIQUE,
    directory_url   TEXT NOT NULL,
    email           TEXT NOT NULL DEFAULT '',
    account_uri     TEXT NOT NULL,
    account_key_enc TEXT NOT NULL,
    profile         TEXT NOT NULL DEFAULT '',
    created_at      TEXT NOT NULL,
    created_by      TEXT
);
ALTER TABLE certificates ADD COLUMN issuer_id TEXT REFERENCES acme_issuers (id);
ALTER TABLE certificates ADD COLUMN dns_provider_id TEXT REFERENCES dns_providers (id);
ALTER TABLE certificates ADD COLUMN challenge TEXT NOT NULL DEFAULT '';
ALTER TABLE certificates ADD COLUMN reuse_key INTEGER NOT NULL DEFAULT 0;
ALTER TABLE certificates ADD COLUMN renew_at TEXT;
ALTER TABLE certificates ADD COLUMN renew_checked_at TEXT;
ALTER TABLE certificates ADD COLUMN retry_at TEXT;
ALTER TABLE certificates ADD COLUMN failures INTEGER NOT NULL DEFAULT 0;
UPDATE role_caps SET mask = mask | 64 WHERE ns = 'certs' AND (mask & 1) <> 0;
UPDATE role_caps SET mask = mask | 128 WHERE ns = 'certs' AND (mask & 2) <> 0;
`},
}

// migrateWebhooks is 0021's Go step: every stack and volume source that had a webhook secret
// gets a webhook of its own, holding the SAME sealed secret (the sealer binds no context, so
// the ciphertext moves as-is), on the target's cluster, and linked to it. Hooks already
// configured on forges keep verifying, and the legacy /webhooks/stacks/{id} URL resolves
// through the link. The old column is cleared rather than dropped — the schema is
// append-only, and a secret living in two places is one that rotation would miss.
func migrateWebhooks(ctx context.Context, tx *sql.Tx, s *Store) error {
	type legacy struct {
		table, id, envID, name, sealed string
	}
	var todo []legacy
	// Read everything before writing anything: a write on the transaction while its own
	// rows are still open is "conn busy" on Postgres.
	for _, q := range []struct{ table, sql string }{
		{"stacks", `SELECT s.id, s.env_id, s.name, s.webhook_secret_enc FROM stacks s
            WHERE s.webhook_secret_enc <> '' ORDER BY s.created_at`},
		{"volume_sources", `SELECT v.id, v.env_id, 'volume-' || v.volume, v.webhook_secret_enc
            FROM volume_sources v WHERE v.webhook_secret_enc <> '' ORDER BY v.created_at`},
	} {
		rows, err := tx.QueryContext(ctx, q.sql)
		if err != nil {
			return err
		}
		for rows.Next() {
			l := legacy{table: q.table}
			if err := rows.Scan(&l.id, &l.envID, &l.name, &l.sealed); err != nil {
				rows.Close()
				return err
			}
			todo = append(todo, l)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
	}
	if len(todo) == 0 {
		return nil
	}

	envNames := map[string]string{}
	rows, err := tx.QueryContext(ctx, `SELECT id, name FROM environments`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			rows.Close()
			return err
		}
		envNames[id] = name
	}
	rows.Close()

	// Stack names are unique per cluster, webhook names fleet-wide: "api" on staging and
	// "api" on prod become "api" and "api-prod". The id is the last resort that cannot collide.
	used := map[string]bool{}
	nameFor := func(l legacy) string {
		for _, n := range []string{l.name, l.name + "-" + envNames[l.envID], l.name + "-" + l.id} {
			if !used[n] {
				used[n] = true
				return n
			}
		}
		return "" // unreachable: ids are unique
	}

	stamp := ts(now())
	for _, l := range todo {
		id := "whk_" + NewID()
		if _, err := tx.ExecContext(ctx, s.rebind(`INSERT INTO webhooks
            (id, name, env_id, secret_enc, created_at) VALUES (?, ?, ?, ?, ?)`),
			id, nameFor(l), l.envID, l.sealed, stamp); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, s.rebind(`UPDATE `+l.table+`
            SET webhook_id = ?, webhook_secret_enc = '' WHERE id = ?`), id, l.id); err != nil {
			return err
		}
	}
	return nil
}

// migrateCertEnvScope is 0009: certificates gain a nullable env_id and lose global name
// uniqueness in favour of per-env uniqueness. Dialects genuinely diverge here — see the
// migration's comment for why SQLite must rebuild both cert tables child-first.
func migrateCertEnvScope(ctx context.Context, tx *sql.Tx, s *Store) error {
	if s.dialect == Postgres {
		for _, stmt := range []string{
			`ALTER TABLE certificates ADD COLUMN env_id TEXT REFERENCES environments (id) ON DELETE CASCADE`,
			`ALTER TABLE certificates DROP CONSTRAINT certificates_name_key`,
			`CREATE UNIQUE INDEX certificates_env_name ON certificates (COALESCE(env_id,''), name)`,
		} {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				return err
			}
		}
		return nil
	}

	for _, stmt := range []string{
		// Rename the parent aside; SQLite rewrites cert_deliveries' FK clause to follow.
		`ALTER TABLE certificates RENAME TO certificates_old`,
		// The new parent: 0001's shape + env_id, minus the inline UNIQUE on name.
		`CREATE TABLE certificates (
    id                TEXT PRIMARY KEY,
    name              TEXT NOT NULL,
    env_id            TEXT REFERENCES environments (id) ON DELETE CASCADE, -- NULL = shared
    ca_id             TEXT REFERENCES cert_authorities (id),
    sans              TEXT NOT NULL DEFAULT '',
    key_algo          TEXT NOT NULL DEFAULT '',
    cert_pem          TEXT NOT NULL,
    chain_pem         TEXT NOT NULL DEFAULT '',
    key_enc           TEXT NOT NULL,
    not_before        TEXT NOT NULL,
    not_after         TEXT NOT NULL,
    validity_days     INTEGER NOT NULL DEFAULT 398,
    renew_before_days INTEGER NOT NULL DEFAULT 30,
    status            TEXT NOT NULL DEFAULT 'ok',
    last_error        TEXT NOT NULL DEFAULT '',
    created_at        TEXT NOT NULL,
    created_by        TEXT,
    protected         INTEGER NOT NULL DEFAULT 0
)`,
		`INSERT INTO certificates (id, name, ca_id, sans, key_algo, cert_pem, chain_pem, key_enc,
    not_before, not_after, validity_days, renew_before_days, status, last_error,
    created_at, created_by, protected)
    SELECT id, name, ca_id, sans, key_algo, cert_pem, chain_pem, key_enc,
    not_before, not_after, validity_days, renew_before_days, status, last_error,
    created_at, created_by, protected FROM certificates_old`,
		// Rebuild the child so its FK points at the new parent, then drop child-first:
		// dropping a child fires no cascades, and the old parent is unreferenced after.
		`ALTER TABLE cert_deliveries RENAME TO cert_deliveries_old`,
		`CREATE TABLE cert_deliveries (
    id              TEXT PRIMARY KEY,
    env_id          TEXT NOT NULL REFERENCES environments (id) ON DELETE CASCADE,
    cert_id         TEXT REFERENCES certificates (id) ON DELETE CASCADE,
    volume          TEXT NOT NULL DEFAULT 'daffa-certs',
    uid             INTEGER NOT NULL DEFAULT 0,
    gid             INTEGER NOT NULL DEFAULT 0,
    traefik         INTEGER NOT NULL DEFAULT 0,
    restart_targets TEXT NOT NULL DEFAULT '',
    synced_hash     TEXT NOT NULL DEFAULT '',
    synced_at       TEXT,
    status          TEXT NOT NULL DEFAULT 'pending',
    last_error      TEXT NOT NULL DEFAULT '',
    created_at      TEXT NOT NULL,
    created_by      TEXT,
    protected       INTEGER NOT NULL DEFAULT 0
)`,
		`INSERT INTO cert_deliveries SELECT * FROM cert_deliveries_old`,
		`DROP TABLE cert_deliveries_old`,
		`DROP TABLE certificates_old`,
		`CREATE UNIQUE INDEX certificates_env_name ON certificates (COALESCE(env_id,''), name)`,
	} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}

// migrateDeliveryMultiCert is 0013: a delivery carries MANY certificates through a join
// table and declares where its volume is mounted, so the rendered tls.yml can point at a
// directory Daffa does not choose. cert_id goes away rather than staying as a "primary"
// certificate beside the join table — two sources of truth for the same question is the
// thing this project keeps refusing to build.
//
// The SQLite order is the reverse of 0009's trap and just as load-bearing. There, dropping
// a parent fired a child's ON DELETE CASCADE; here the new join table would BE the child,
// so it must not exist while cert_deliveries is rebuilt. Hence: capture the pairs into a
// plain FK-free table, rebuild the parent, create the join table, refill it.
func migrateDeliveryMultiCert(ctx context.Context, tx *sql.Tx, s *Store) error {
	const joinTable = `CREATE TABLE cert_delivery_certs (
    delivery_id TEXT NOT NULL REFERENCES cert_deliveries (id) ON DELETE CASCADE,
    cert_id     TEXT NOT NULL REFERENCES certificates (id) ON DELETE CASCADE,
    is_default  INTEGER NOT NULL DEFAULT 0, -- at most one per delivery: tls.yml's stores.default
    PRIMARY KEY (delivery_id, cert_id)
)`
	// A pre-existing single-cert Traefik delivery meant "this IS the default certificate" —
	// its rendered fragment said so — so the backfill keeps saying it.
	const backfill = `INSERT INTO cert_delivery_certs (delivery_id, cert_id, is_default)
        SELECT delivery_id, cert_id, 1 FROM cert_delivery_pairs_tmp`

	var stmts []string
	if s.dialect == Postgres {
		stmts = []string{
			`ALTER TABLE cert_deliveries ADD COLUMN mount_path TEXT NOT NULL DEFAULT '/etc/traefik/dynamic-certs'`,
			`CREATE TABLE cert_delivery_pairs_tmp AS
                SELECT id AS delivery_id, cert_id FROM cert_deliveries
                WHERE cert_id IS NOT NULL AND cert_id <> ''`,
			`ALTER TABLE cert_deliveries DROP COLUMN cert_id`,
			joinTable,
			backfill,
			`DROP TABLE cert_delivery_pairs_tmp`,
		}
	} else {
		stmts = []string{
			`CREATE TABLE cert_delivery_pairs_tmp AS
                SELECT id AS delivery_id, cert_id FROM cert_deliveries
                WHERE cert_id IS NOT NULL AND cert_id <> ''`,
			`ALTER TABLE cert_deliveries RENAME TO cert_deliveries_old`,
			// The 0009 shape + bundle_cas + mount_path, minus cert_id. Nothing references
			// cert_deliveries at this point, so dropping the old table fires no cascade.
			`CREATE TABLE cert_deliveries (
    id              TEXT PRIMARY KEY,
    env_id          TEXT NOT NULL REFERENCES environments (id) ON DELETE CASCADE,
    volume          TEXT NOT NULL DEFAULT 'daffa-certs',
    uid             INTEGER NOT NULL DEFAULT 0,
    gid             INTEGER NOT NULL DEFAULT 0,
    traefik         INTEGER NOT NULL DEFAULT 0,
    restart_targets TEXT NOT NULL DEFAULT '',
    synced_hash     TEXT NOT NULL DEFAULT '',
    synced_at       TEXT,
    status          TEXT NOT NULL DEFAULT 'pending',
    last_error      TEXT NOT NULL DEFAULT '',
    created_at      TEXT NOT NULL,
    created_by      TEXT,
    protected       INTEGER NOT NULL DEFAULT 0,
    bundle_cas      TEXT NOT NULL DEFAULT '',
    mount_path      TEXT NOT NULL DEFAULT '/etc/traefik/dynamic-certs'
)`,
			`INSERT INTO cert_deliveries (id, env_id, volume, uid, gid, traefik, restart_targets,
                synced_hash, synced_at, status, last_error, created_at, created_by, protected, bundle_cas)
             SELECT id, env_id, volume, uid, gid, traefik, restart_targets,
                synced_hash, synced_at, status, last_error, created_at, created_by, protected, bundle_cas
             FROM cert_deliveries_old`,
			`DROP TABLE cert_deliveries_old`,
			`CREATE INDEX cert_deliveries_env_idx ON cert_deliveries (env_id)`,
			joinTable,
			backfill,
			`DROP TABLE cert_delivery_pairs_tmp`,
		}
	}
	for _, stmt := range stmts {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}

	if err := demoteDuplicateTraefikDeliveries(ctx, tx, s); err != nil {
		return err
	}
	// Partial, because several NON-Traefik deliveries into one volume are legitimate: they
	// write disjoint PEMs and no fragment. Keyed on the volume rather than on a stack
	// because the thing being protected is one file in one directory.
	_, err := tx.ExecContext(ctx,
		`CREATE UNIQUE INDEX cert_deliveries_traefik_volume_uq
             ON cert_deliveries (env_id, volume) WHERE traefik = 1`)
	return err
}

// migrateBackupJobEnvName is 0014: backup job names go from globally unique to unique per
// host. See the migration's comment for the SQLite ordering and why loosening cannot fail.
//
// No COALESCE in the index, unlike certificates_env_name: backup_jobs.env_id is NOT NULL, so
// there is no shared-across-hosts row whose NULLs the two dialects would treat as distinct.
func migrateBackupJobEnvName(ctx context.Context, tx *sql.Tx, s *Store) error {
	var stmts []string
	if s.dialect == Postgres {
		stmts = []string{
			`ALTER TABLE backup_jobs DROP CONSTRAINT backup_jobs_name_key`,
		}
	} else {
		stmts = []string{
			// Rename the parent aside; SQLite rewrites both children's FK clauses to follow.
			`ALTER TABLE backup_jobs RENAME TO backup_jobs_old`,
			// 0001's shape + 0004's exclude_paths, minus the inline UNIQUE on name.
			`CREATE TABLE backup_jobs (
    id              TEXT PRIMARY KEY,
    env_id          TEXT NOT NULL REFERENCES environments (id) ON DELETE CASCADE,
    name            TEXT NOT NULL,
    container       TEXT NOT NULL,
    engine          TEXT NOT NULL,
    databases       TEXT NOT NULL DEFAULT '',
    db_user         TEXT NOT NULL DEFAULT '',
    db_password_enc TEXT NOT NULL DEFAULT '',
    schedule        TEXT NOT NULL DEFAULT '',
    storage_id      TEXT NOT NULL REFERENCES storage_targets (id),
    prefix          TEXT NOT NULL DEFAULT '',
    encryption      TEXT NOT NULL DEFAULT 'age',
    volume          TEXT NOT NULL DEFAULT '',
    stop_containers TEXT NOT NULL DEFAULT '',
    enabled         INTEGER NOT NULL DEFAULT 1,
    created_at      TEXT NOT NULL,
    created_by      TEXT,
    exclude_paths   TEXT NOT NULL DEFAULT ''
)`,
			`INSERT INTO backup_jobs (id, env_id, name, container, engine, databases, db_user,
    db_password_enc, schedule, storage_id, prefix, encryption, volume, stop_containers,
    enabled, created_at, created_by, exclude_paths)
    SELECT id, env_id, name, container, engine, databases, db_user,
    db_password_enc, schedule, storage_id, prefix, encryption, volume, stop_containers,
    enabled, created_at, created_by, exclude_paths FROM backup_jobs_old`,

			// Rebuild both children so their FKs point at the new parent. Each is dropped only
			// after its replacement is filled, and dropping a child fires no cascades. The index
			// is recreated after the drop because it followed backup_runs_old through the rename
			// and would otherwise collide on the name.
			`ALTER TABLE backup_runs RENAME TO backup_runs_old`,
			`CREATE TABLE backup_runs (
    id          TEXT PRIMARY KEY,
    job_id      TEXT NOT NULL REFERENCES backup_jobs (id) ON DELETE CASCADE,
    status      TEXT NOT NULL,
    trigger     TEXT NOT NULL DEFAULT 'manual',
    bytes       INTEGER NOT NULL DEFAULT 0,
    object_key  TEXT NOT NULL DEFAULT '',
    error       TEXT NOT NULL DEFAULT '',
    started_at  TEXT NOT NULL,
    ended_at    TEXT,
    started_by  TEXT
)`,
			`INSERT INTO backup_runs SELECT * FROM backup_runs_old`,
			`DROP TABLE backup_runs_old`,
			`CREATE INDEX backup_runs_job_idx ON backup_runs (job_id, started_at)`,

			`ALTER TABLE backup_job_keys RENAME TO backup_job_keys_old`,
			`CREATE TABLE backup_job_keys (
    job_id TEXT NOT NULL REFERENCES backup_jobs (id) ON DELETE CASCADE,
    key_id TEXT NOT NULL REFERENCES encryption_keys (id),
    PRIMARY KEY (job_id, key_id)
)`,
			`INSERT INTO backup_job_keys SELECT * FROM backup_job_keys_old`,
			`DROP TABLE backup_job_keys_old`,

			// Nothing references it now, so the implicit DELETE FROM cascades to nothing.
			`DROP TABLE backup_jobs_old`,
		}
	}

	stmts = append(stmts,
		`CREATE UNIQUE INDEX backup_jobs_env_name_uq ON backup_jobs (env_id, name)`)

	for _, stmt := range stmts {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}

// demoteDuplicateTraefikDeliveries clears the way for 0013's unique index without taking
// the box down. Two Traefik deliveries on one volume are possible in existing data, and
// both have been writing tls.yml over each other — each reporting ok forever, because a
// delivery's synced_hash covers only its OWN desired state. Creating the index on that
// data would abort the migration, and a Daffa that will not start is a Daffa the operator
// cannot use to fix the problem.
//
// So the newest row per (env_id, volume) keeps the fragment and the rest are demoted to
// traefik = 0 with a red status naming the winner. The box comes up, the silent overwrite
// stops, and the operator is told what happened — which is more than they were getting.
func demoteDuplicateTraefikDeliveries(ctx context.Context, tx *sql.Tx, s *Store) error {
	// protected first: the delivery that keeps the console's own edge volume current is the
	// one that must not lose its fragment, whatever an operator added later.
	rows, err := tx.QueryContext(ctx, `SELECT id, env_id, volume FROM cert_deliveries
        WHERE traefik = 1 ORDER BY env_id, volume, protected DESC, created_at DESC, id DESC`)
	if err != nil {
		return err
	}
	type row struct{ id, env, volume string }
	var all []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.id, &r.env, &r.volume); err != nil {
			rows.Close()
			return err
		}
		all = append(all, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	// Grouping in Go rather than in SQL: the window function that would express "all but
	// the first per group" is not in the common subset, and the set is tiny.
	winner := map[string]string{}
	for _, r := range all {
		key := r.env + "\x00" + r.volume
		if _, taken := winner[key]; !taken {
			winner[key] = r.id // first in order = newest
			continue
		}
		msg := fmt.Sprintf("Traefik rendering was turned off here: delivery %s already writes "+
			"tls.yml into volume %q, and the two were overwriting each other. Move these "+
			"certificates onto that delivery, or give this one its own volume.",
			winner[key], r.volume)
		if _, err := tx.ExecContext(ctx, s.rebind(
			`UPDATE cert_deliveries SET traefik = 0, status = 'error', last_error = ? WHERE id = ?`),
			msg, r.id); err != nil {
			return err
		}
	}
	return nil
}

// stopAfter lets a test bring the schema up to a PARTICULAR migration and no further, so
// it can build a database that looks like a real older deployment and then migrate it
// forward for real. Empty means "apply everything", which is what production does.
//
// A migration is only interesting against data that predates it, and a fresh schema
// proves nothing about that. When migration 0002 lands, its test builds the 0001 world
// with this seam, populates it, and migrates forward for real.
var stopAfter string

func (s *Store) migrate(ctx context.Context) error {
	if s.dialect == Postgres {
		if _, err := s.db.ExecContext(ctx, fmt.Sprintf("CREATE SCHEMA IF NOT EXISTS %s", quoteIdent(s.pgSchema))); err != nil {
			return fmt.Errorf("store: creating schema %s (does the role have CREATE on the database?): %w", s.pgSchema, err)
		}
		// Serialize concurrent starts (multiple replicas, or a restart racing itself).
		if _, err := s.db.ExecContext(ctx, "SELECT pg_advisory_lock(4826141)"); err != nil {
			return fmt.Errorf("store: acquiring migration lock: %w", err)
		}
		defer func() { _, _ = s.db.ExecContext(ctx, "SELECT pg_advisory_unlock(4826141)") }()
	}

	if _, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
        name       TEXT PRIMARY KEY,
        applied_at TEXT NOT NULL
    )`); err != nil {
		return fmt.Errorf("store: creating schema_migrations: %w", err)
	}

	applied := map[string]bool{}
	rows, err := s.db.QueryContext(ctx, "SELECT name FROM schema_migrations")
	if err != nil {
		return fmt.Errorf("store: reading schema_migrations: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return err
		}
		applied[name] = true
	}
	if err := rows.Err(); err != nil {
		return err
	}
	rows.Close()

	for _, m := range migrations {
		if applied[m.name] {
			continue
		}
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return fmt.Errorf("store: begin migration %s: %w", m.name, err)
		}
		if _, err := tx.ExecContext(ctx, m.sql); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("store: applying migration %s: %w", m.name, err)
		}
		if m.pg != "" && s.dialect == Postgres {
			if _, err := tx.ExecContext(ctx, m.pg); err != nil {
				_ = tx.Rollback()
				return fmt.Errorf("store: applying migration %s (postgres): %w", m.name, err)
			}
		}
		if m.fn != nil {
			if err := m.fn(ctx, tx, s); err != nil {
				_ = tx.Rollback()
				return fmt.Errorf("store: applying migration %s (fn): %w", m.name, err)
			}
		}
		if _, err := tx.ExecContext(ctx, s.rebind("INSERT INTO schema_migrations (name, applied_at) VALUES (?, ?)"), m.name, ts(now())); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("store: recording migration %s: %w", m.name, err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("store: commit migration %s: %w", m.name, err)
		}
		if stopAfter != "" && m.name == stopAfter {
			return nil
		}
	}
	return nil
}

func quoteIdent(s string) string {
	out := make([]rune, 0, len(s)+2)
	out = append(out, '"')
	for _, r := range s {
		if r == '"' {
			out = append(out, '"')
		}
		out = append(out, r)
	}
	return string(append(out, '"'))
}
