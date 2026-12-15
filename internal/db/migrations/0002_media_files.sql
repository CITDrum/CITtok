-- File names of the processed video and its poster, relative to media/ and thumbs/.
ALTER TABLE videos ADD COLUMN media_file TEXT NOT NULL DEFAULT '';
ALTER TABLE videos ADD COLUMN thumb_file TEXT NOT NULL DEFAULT '';
ALTER TABLE videos ADD COLUMN mime_type TEXT NOT NULL DEFAULT 'video/mp4';
CREATE INDEX reports_open ON reports(video_id) WHERE resolved_at IS NULL;
