BEGIN IMMEDIATE;

CREATE TABLE trees (
    tree_id TEXT PRIMARY KEY,
    workspace_key TEXT NOT NULL,
    workspace_id TEXT NOT NULL,
    workspace TEXT NOT NULL,
    head_seq INTEGER NOT NULL CHECK (head_seq > 0),
    updated_at TEXT NOT NULL,
    archived_at TEXT,
    pinned_at TEXT,
    title TEXT NOT NULL,
    summary BLOB,
    deleting_at TEXT,
    cleanup BLOB,
    CHECK (archived_at IS NULL OR pinned_at IS NULL),
    CHECK (deleting_at IS NULL OR archived_at IS NOT NULL),
    CHECK ((deleting_at IS NULL) = (cleanup IS NULL))
) STRICT;

CREATE INDEX tree_page ON trees(workspace_key, (archived_at IS NOT NULL), tree_id)
    WHERE deleting_at IS NULL;
CREATE INDEX tree_recent ON trees(workspace_key, updated_at DESC, tree_id)
    WHERE deleting_at IS NULL AND archived_at IS NULL;
-- A pinned root ranks by pin time, then unpinned roots by last activity.
CREATE INDEX tree_pin ON trees(workspace_key, ((pinned_at IS NOT NULL) || coalesce(pinned_at, updated_at)) DESC, tree_id)
    WHERE deleting_at IS NULL AND archived_at IS NULL;
CREATE INDEX tree_expiry ON trees(archived_at, tree_id)
    WHERE deleting_at IS NULL AND archived_at IS NOT NULL;
CREATE INDEX tree_cleanup ON trees(deleting_at, tree_id) WHERE deleting_at IS NOT NULL;

CREATE TABLE runs (
    tree_id TEXT NOT NULL REFERENCES trees(tree_id) ON DELETE CASCADE,
    run_id TEXT NOT NULL,
    instance_id TEXT NOT NULL,
    start_seq INTEGER NOT NULL CHECK (start_seq > 0),
    end_seq INTEGER,
    started_at TEXT NOT NULL,
    ended_at TEXT,
    source TEXT NOT NULL,
    state TEXT NOT NULL CHECK (state IN ('running', 'completed', 'failed', 'cancelled')),
    summary BLOB,
    checkpoint_meta BLOB,
    PRIMARY KEY (tree_id, run_id),
    UNIQUE (tree_id, start_seq),
    CHECK ((state = 'running') = (end_seq IS NULL)),
    CHECK ((end_seq IS NULL) = (ended_at IS NULL)),
    CHECK (end_seq IS NULL OR end_seq > start_seq)
) STRICT;
CREATE UNIQUE INDEX live_run ON runs(tree_id) WHERE end_seq IS NULL;

CREATE TABLE turn_items (
    tree_id TEXT NOT NULL,
    run_id TEXT NOT NULL,
    section TEXT NOT NULL CHECK (section IN ('body', 'process')),
    item_index INTEGER NOT NULL CHECK (item_index >= 0),
    kind TEXT NOT NULL,
    first_seq INTEGER NOT NULL CHECK (first_seq > 0),
    last_seq INTEGER NOT NULL CHECK (last_seq >= first_seq),
    text_bytes INTEGER NOT NULL CHECK (text_bytes >= 0),
    meta BLOB,
    PRIMARY KEY (tree_id, run_id, section, item_index),
    FOREIGN KEY (tree_id, run_id) REFERENCES runs(tree_id, run_id) ON DELETE CASCADE
) STRICT;

CREATE TABLE events (
    id INTEGER PRIMARY KEY,
    tree_id TEXT REFERENCES trees(tree_id) ON DELETE CASCADE,
    seq INTEGER CHECK (seq > 0),
    at TEXT NOT NULL,
    kind TEXT NOT NULL,
    payload BLOB NOT NULL CHECK (length(payload) <= 262144),
    routing_call_id TEXT UNIQUE,
    UNIQUE (tree_id, seq),
    CHECK ((tree_id IS NOT NULL AND seq IS NOT NULL AND routing_call_id IS NULL AND kind <> 'routing')
        OR (tree_id IS NULL AND seq IS NULL AND routing_call_id IS NOT NULL AND routing_call_id <> '' AND kind = 'routing'))
) STRICT;
CREATE INDEX routing_time ON events(at, routing_call_id) WHERE routing_call_id IS NOT NULL;

CREATE TABLE backend_bindings (
    tree_id TEXT NOT NULL REFERENCES trees(tree_id) ON DELETE CASCADE,
    task_id TEXT NOT NULL,
    driver TEXT NOT NULL,
    provider TEXT NOT NULL,
    backend_ref TEXT NOT NULL,
    first_seq INTEGER NOT NULL CHECK (first_seq > 0),
    effective_seq INTEGER CHECK (effective_seq >= first_seq),
    evidence BLOB,
    PRIMARY KEY (tree_id, driver, provider, backend_ref),
    CHECK (backend_ref <> '' AND (driver <> 'native' OR provider = ''))
) STRICT;
CREATE UNIQUE INDEX native_owner ON backend_bindings(backend_ref) WHERE driver = 'native';

CREATE TABLE command_receipts (
    origin_instance TEXT NOT NULL,
    request_id TEXT NOT NULL,
    method TEXT NOT NULL,
    signature BLOB NOT NULL CHECK (length(signature) = 32),
    grants INTEGER NOT NULL CHECK (grants >= 0),
    state TEXT NOT NULL CHECK (state IN ('pending', 'done', 'unknown')),
    reply BLOB CHECK (length(reply) <= 1024),
    created_at TEXT NOT NULL,
    retire_at TEXT,
    PRIMARY KEY (origin_instance, request_id),
    CHECK ((state = 'done') = (reply IS NOT NULL)),
    CHECK ((state = 'done') = (retire_at IS NOT NULL))
) STRICT;
CREATE INDEX receipt_retire ON command_receipts(retire_at) WHERE state = 'done';

PRAGMA user_version = 1;
COMMIT;
