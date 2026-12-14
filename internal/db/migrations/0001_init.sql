-- Initial schema for CITtok. There is no users table: uploads are anonymous
-- and the only login is the admin passcode.

CREATE TABLE videos (
    id           TEXT PRIMARY KEY,            -- short random code, also shown to the uploader
    title        TEXT NOT NULL DEFAULT '',
    caption      TEXT NOT NULL DEFAULT '',
    nickname     TEXT NOT NULL DEFAULT '',    -- blank means anonymous
    status       TEXT NOT NULL DEFAULT 'processing'
                 CHECK (status IN ('processing','pending','approved','rejected','removed','failed')),
    duration_s   REAL NOT NULL DEFAULT 0,
    width        INTEGER NOT NULL DEFAULT 0,
    height       INTEGER NOT NULL DEFAULT 0,
    file_size    INTEGER NOT NULL DEFAULT 0,
    created_at   INTEGER NOT NULL,            -- unix seconds
    reviewed_at  INTEGER,
    edited_at    INTEGER
);
CREATE INDEX videos_status_created ON videos(status, created_at DESC);

CREATE TABLE reactions (
    video_id    TEXT NOT NULL REFERENCES videos(id) ON DELETE CASCADE,
    visitor_id  TEXT NOT NULL,                -- random browser cookie, not a login
    emoji       TEXT NOT NULL CHECK (emoji IN ('👍','❤️','😂','😮','🔥','👏')),
    created_at  INTEGER NOT NULL,
    PRIMARY KEY (video_id, visitor_id, emoji)
);

CREATE TABLE reports (
    id           INTEGER PRIMARY KEY,
    video_id     TEXT NOT NULL REFERENCES videos(id) ON DELETE CASCADE,
    visitor_id   TEXT NOT NULL,
    reason       TEXT NOT NULL DEFAULT '',
    created_at   INTEGER NOT NULL,
    resolved_at  INTEGER,
    UNIQUE (video_id, visitor_id)
);

CREATE TABLE admin_sessions (
    token_hash  TEXT PRIMARY KEY,             -- sha256 of the cookie token
    created_at  INTEGER NOT NULL,
    expires_at  INTEGER NOT NULL
);

CREATE TABLE settings (
    key    TEXT PRIMARY KEY,
    value  TEXT NOT NULL
);

CREATE TABLE audit_log (
    id          INTEGER PRIMARY KEY,
    action      TEXT NOT NULL,
    video_id    TEXT,
    detail      TEXT NOT NULL DEFAULT '',
    created_at  INTEGER NOT NULL
);

CREATE TABLE jobs (
    id          INTEGER PRIMARY KEY,
    video_id    TEXT NOT NULL REFERENCES videos(id) ON DELETE CASCADE,
    state       TEXT NOT NULL DEFAULT 'queued' CHECK (state IN ('queued','running','done','failed')),
    attempts    INTEGER NOT NULL DEFAULT 0,
    error       TEXT NOT NULL DEFAULT '',
    created_at  INTEGER NOT NULL,
    updated_at  INTEGER NOT NULL
);
CREATE INDEX jobs_state ON jobs(state, id);
