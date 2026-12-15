-- Phase 3: resumable uploads. Each row is an upload in progress; its bytes
-- are appended to uploads/<token>.resume until they reach size, then the
-- file becomes a normal upload and the row is deleted.
CREATE TABLE upload_sessions (
    token      TEXT PRIMARY KEY,
    visitor_id TEXT NOT NULL,
    ext        TEXT NOT NULL,
    size       INTEGER NOT NULL,
    title      TEXT NOT NULL DEFAULT '',
    caption    TEXT NOT NULL DEFAULT '',
    nickname   TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
);
CREATE INDEX upload_sessions_updated ON upload_sessions(updated_at);
