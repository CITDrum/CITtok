-- Phase 4: subtitles and automatic screening.
-- subtitle_file is a WebVTT file in subs/ ('' when the video has none).
-- hold_reason says why a video is waiting for the admin when no report put
-- it there, for example 'Flagged by automatic screening'.
ALTER TABLE videos ADD COLUMN subtitle_file TEXT NOT NULL DEFAULT '';
ALTER TABLE videos ADD COLUMN hold_reason TEXT NOT NULL DEFAULT '';
