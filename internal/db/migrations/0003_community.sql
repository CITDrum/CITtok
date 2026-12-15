-- Phase 2: remember which browser uploaded a video (the same random visitor
-- cookie used for reactions, not an account) so students can see and remove
-- their own uploads, and index the audit log by video.
ALTER TABLE videos ADD COLUMN uploader_id TEXT NOT NULL DEFAULT '';
CREATE INDEX videos_uploader ON videos(uploader_id, created_at DESC) WHERE uploader_id <> '';
CREATE INDEX audit_log_video ON audit_log(video_id, id DESC);
