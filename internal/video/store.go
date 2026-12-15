// Package video stores videos, runs the conversion queue and serves media.
package video

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/CITDrum/CITtok/internal/db"
)

// Statuses a video moves through. See the approval flow in the plan.
const (
	StatusProcessing = "processing"
	StatusPending    = "pending"
	StatusApproved   = "approved"
	StatusRejected   = "rejected"
	StatusRemoved    = "removed"
	StatusFailed     = "failed"
)

// Emojis are the only reactions allowed, in display order.
var Emojis = []string{"👍", "❤️", "😂", "😮", "🔥", "👏"}

// ErrNotFound means no video has the given id.
var ErrNotFound = errors.New("video not found")

// Video is one row of the videos table plus derived counts.
type Video struct {
	ID         string
	Title      string
	Caption    string
	Nickname   string
	Status     string
	DurationS  float64
	Width      int
	Height     int
	FileSize   int64
	MediaFile  string
	ThumbFile  string
	MimeType   string
	CreatedAt  time.Time
	ReviewedAt *time.Time
	EditedAt   *time.Time

	// Filled by list queries.
	Reactions   map[string]int  // emoji -> count
	Mine        map[string]bool // emoji -> this visitor reacted
	OpenReports int
}

// Store runs queries against the database.
type Store struct {
	DB *sql.DB
}

const videoCols = `id, title, caption, nickname, status, duration_s, width, height,
	file_size, media_file, thumb_file, mime_type, created_at, reviewed_at, edited_at`

func scanVideo(row interface{ Scan(...any) error }) (*Video, error) {
	var v Video
	var created int64
	var reviewed, edited sql.NullInt64
	err := row.Scan(&v.ID, &v.Title, &v.Caption, &v.Nickname, &v.Status, &v.DurationS,
		&v.Width, &v.Height, &v.FileSize, &v.MediaFile, &v.ThumbFile, &v.MimeType,
		&created, &reviewed, &edited)
	if err != nil {
		return nil, err
	}
	v.CreatedAt = time.Unix(created, 0)
	if reviewed.Valid {
		t := time.Unix(reviewed.Int64, 0)
		v.ReviewedAt = &t
	}
	if edited.Valid {
		t := time.Unix(edited.Int64, 0)
		v.EditedAt = &t
	}
	return &v, nil
}

// NewID returns a short, unambiguous random code such as "K7QM4XPA".
func NewID() string {
	const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789" // no 0/O, 1/I
	b := make([]byte, 8)
	rand.Read(b)
	for i := range b {
		b[i] = alphabet[int(b[i])%len(alphabet)]
	}
	return string(b)
}

// Create inserts a new video in the processing state and queues its job.
func (s *Store) Create(ctx context.Context, v *Video) error {
	now := time.Now().Unix()
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO videos (id, title, caption, nickname, status, file_size, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		v.ID, v.Title, v.Caption, v.Nickname, StatusProcessing, v.FileSize, now); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO jobs (video_id, created_at, updated_at) VALUES (?, ?, ?)`,
		v.ID, now, now); err != nil {
		return err
	}
	return tx.Commit()
}

// Get returns one video by id.
func (s *Store) Get(ctx context.Context, id string) (*Video, error) {
	v, err := scanVideo(s.DB.QueryRowContext(ctx,
		`SELECT `+videoCols+` FROM videos WHERE id = ?`, strings.ToUpper(id)))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return v, err
}

// List returns videos with the given status, newest first, created before
// the cursor (0 means from the newest). visitor marks the caller's reactions.
func (s *Store) List(ctx context.Context, status string, before int64, limit int, visitor string) ([]*Video, error) {
	if before <= 0 {
		before = 1<<62 - 1
	}
	rows, err := s.DB.QueryContext(ctx,
		`SELECT `+videoCols+` FROM videos WHERE status = ? AND created_at < ?
		 ORDER BY created_at DESC, id DESC LIMIT ?`, status, before, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Video
	for rows.Next() {
		v, err := scanVideo(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, s.FillCounts(ctx, out, visitor)
}

// ListForReview returns pending videos, oldest first.
func (s *Store) ListForReview(ctx context.Context) ([]*Video, error) {
	rows, err := s.DB.QueryContext(ctx,
		`SELECT `+videoCols+` FROM videos WHERE status = ? ORDER BY created_at ASC`, StatusPending)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Video
	for rows.Next() {
		v, err := scanVideo(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, s.FillCounts(ctx, out, "")
}

// CountByStatus returns how many videos are in each status.
func (s *Store) CountByStatus(ctx context.Context) (map[string]int, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT status, COUNT(*) FROM videos GROUP BY status`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var st string
		var n int
		if err := rows.Scan(&st, &n); err != nil {
			return nil, err
		}
		out[st] = n
	}
	return out, rows.Err()
}

// FillCounts loads reaction counts, the visitor's own reactions and open
// report counts for each video.
func (s *Store) FillCounts(ctx context.Context, vs []*Video, visitor string) error {
	for _, v := range vs {
		v.Reactions = map[string]int{}
		v.Mine = map[string]bool{}
		rows, err := s.DB.QueryContext(ctx,
			`SELECT emoji, COUNT(*), SUM(visitor_id = ?) FROM reactions WHERE video_id = ? GROUP BY emoji`,
			visitor, v.ID)
		if err != nil {
			return err
		}
		for rows.Next() {
			var e string
			var n, mine int
			if err := rows.Scan(&e, &n, &mine); err != nil {
				rows.Close()
				return err
			}
			v.Reactions[e] = n
			v.Mine[e] = mine > 0
		}
		rows.Close()
		if err := s.DB.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM reports WHERE video_id = ? AND resolved_at IS NULL`, v.ID).
			Scan(&v.OpenReports); err != nil {
			return err
		}
	}
	return nil
}

// SetStatus moves a video to a new status as an admin action and logs it.
// Approving, rejecting or removing a video resolves its open reports.
func (s *Store) SetStatus(ctx context.Context, id, status, note string) error {
	now := time.Now().Unix()
	res, err := s.DB.ExecContext(ctx,
		`UPDATE videos SET status = ?, reviewed_at = ? WHERE id = ? AND status NOT IN (?, ?)`,
		status, now, id, StatusProcessing, StatusFailed)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	if status != StatusPending {
		if _, err := s.DB.ExecContext(ctx,
			`UPDATE reports SET resolved_at = ? WHERE video_id = ? AND resolved_at IS NULL`, now, id); err != nil {
			return err
		}
	}
	return db.Audit(ctx, s.DB, "status_"+status, id, note)
}

// UpdateDetails edits the title, caption and nickname as an admin action.
func (s *Store) UpdateDetails(ctx context.Context, id, title, caption, nickname string) error {
	res, err := s.DB.ExecContext(ctx,
		`UPDATE videos SET title = ?, caption = ?, nickname = ?, edited_at = ? WHERE id = ?`,
		title, caption, nickname, time.Now().Unix(), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return db.Audit(ctx, s.DB, "edited", id, fmt.Sprintf("title=%q caption=%q nickname=%q", title, caption, nickname))
}

// ToggleReaction adds the visitor's emoji reaction, or removes it if present.
// It reports whether the reaction is now on.
func (s *Store) ToggleReaction(ctx context.Context, id, visitor, emoji string) (bool, error) {
	if !validEmoji(emoji) {
		return false, fmt.Errorf("emoji %q not allowed", emoji)
	}
	v, err := s.Get(ctx, id)
	if err != nil {
		return false, err
	}
	if v.Status != StatusApproved {
		return false, ErrNotFound
	}
	res, err := s.DB.ExecContext(ctx,
		`DELETE FROM reactions WHERE video_id = ? AND visitor_id = ? AND emoji = ?`, v.ID, visitor, emoji)
	if err != nil {
		return false, err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		return false, nil
	}
	_, err = s.DB.ExecContext(ctx,
		`INSERT INTO reactions (video_id, visitor_id, emoji, created_at) VALUES (?, ?, ?, ?)`,
		v.ID, visitor, emoji, time.Now().Unix())
	return err == nil, err
}

// ReactionCounts returns the current count for each emoji on a video.
func (s *Store) ReactionCounts(ctx context.Context, id string) (map[string]int, error) {
	rows, err := s.DB.QueryContext(ctx,
		`SELECT emoji, COUNT(*) FROM reactions WHERE video_id = ? GROUP BY emoji`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var e string
		var n int
		if err := rows.Scan(&e, &n); err != nil {
			return nil, err
		}
		out[e] = n
	}
	return out, rows.Err()
}

// Report records a visitor's report. Once open reports reach threshold,
// an approved video goes back to pending review. It reports whether the
// video was hidden by this report.
func (s *Store) Report(ctx context.Context, id, visitor, reason string, threshold int) (bool, error) {
	v, err := s.Get(ctx, id)
	if err != nil {
		return false, err
	}
	if v.Status != StatusApproved {
		return false, ErrNotFound
	}
	if _, err := s.DB.ExecContext(ctx,
		`INSERT INTO reports (video_id, visitor_id, reason, created_at) VALUES (?, ?, ?, ?)
		 ON CONFLICT(video_id, visitor_id) DO UPDATE SET resolved_at = NULL, reason = excluded.reason`,
		v.ID, visitor, reason, time.Now().Unix()); err != nil {
		return false, err
	}
	var open int
	if err := s.DB.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM reports WHERE video_id = ? AND resolved_at IS NULL`, v.ID).Scan(&open); err != nil {
		return false, err
	}
	if open < threshold {
		return false, nil
	}
	if _, err := s.DB.ExecContext(ctx,
		`UPDATE videos SET status = ? WHERE id = ? AND status = ?`, StatusPending, v.ID, StatusApproved); err != nil {
		return false, err
	}
	return true, db.Audit(ctx, s.DB, "hidden_by_reports", v.ID, fmt.Sprintf("%d reports", open))
}

func validEmoji(e string) bool {
	for _, x := range Emojis {
		if x == e {
			return true
		}
	}
	return false
}
