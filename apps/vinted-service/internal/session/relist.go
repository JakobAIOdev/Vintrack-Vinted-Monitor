package session

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Account-level backstops for relisting, across service replicas. A relist
// deletes a live listing, so the limits are deliberately conservative.
const (
	RelistDailyLimit       = 20
	RelistMinStartInterval = 60 * time.Second
	RelistMaxOpenJobs      = 5
	// RelistLease must exceed one complete run: photo downloads, the delete,
	// photo uploads and the create, each bounded by the client timeout.
	RelistLease = 15 * time.Minute
)

const (
	RelistStageSnapshotted = "snapshotted"
	RelistStageDeleted     = "deleted"
	RelistStageCompleted   = "completed"
	RelistStageDiscarded   = "discarded"
)

var (
	ErrRelistStoreUnavailable = errors.New("relist storage unavailable")
	ErrRelistDailyLimit       = errors.New("daily relist limit reached")
	ErrRelistTooSoon          = errors.New("another relist started moments ago")
	ErrRelistTooManyOpen      = errors.New("too many unfinished relists")
	ErrRelistAlreadyOpen      = errors.New("this listing already has an unfinished relist")
	ErrRelistNotFound         = errors.New("relist not found")
	ErrRelistBusy             = errors.New("relist is already running")
	ErrRelistNotDiscardable   = errors.New("relist can no longer be discarded")
)

type RelistJob struct {
	ID           int64      `json:"id"`
	AccountID    int64      `json:"account_id"`
	Domain       string     `json:"domain"`
	SourceItemID int64      `json:"source_item_id"`
	NewItemID    int64      `json:"new_item_id,omitempty"`
	Stage        string     `json:"stage"`
	ErrorCode    string     `json:"error_code,omitempty"`
	Title        string     `json:"title"`
	Attempts     int        `json:"attempts"`
	Running      bool       `json:"running"`
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
	DeletedAt    *time.Time `json:"deleted_at,omitempty"`
	CompletedAt  *time.Time `json:"completed_at,omitempty"`
	Snapshot     []byte     `json:"-"`
}

type RelistPhotoRecord struct {
	ContentType string
	Data        []byte
}

type NewRelistJob struct {
	UserID       string
	AccountID    int64
	Domain       string
	SourceItemID int64
	Title        string
	Snapshot     []byte
	Photos       []RelistPhotoRecord
}

const relistJobColumns = `id, account_id, domain, source_item_id, COALESCE(new_item_id, 0), stage,
	error_code, title, attempts, claimed_until IS NOT NULL AND claimed_until > NOW(),
	created_at, updated_at, deleted_at, completed_at, snapshot`

func scanRelistJob(row rowScanner) (*RelistJob, error) {
	var job RelistJob
	var deletedAt, completedAt sql.NullTime
	if err := row.Scan(&job.ID, &job.AccountID, &job.Domain, &job.SourceItemID, &job.NewItemID, &job.Stage,
		&job.ErrorCode, &job.Title, &job.Attempts, &job.Running,
		&job.CreatedAt, &job.UpdatedAt, &deletedAt, &completedAt, &job.Snapshot); err != nil {
		return nil, err
	}
	if deletedAt.Valid {
		job.DeletedAt = &deletedAt.Time
	}
	if completedAt.Valid {
		job.CompletedAt = &completedAt.Time
	}
	return &job, nil
}

// CreateRelistJob stores a snapshot and its photos and claims the new job for
// the caller. Nothing on Vinted has changed yet when it returns.
func (m *Manager) CreateRelistJob(ctx context.Context, input NewRelistJob) (*RelistJob, error) {
	if m.store == nil {
		return nil, ErrRelistStoreUnavailable
	}
	if input.UserID == "" || input.AccountID <= 0 || input.Domain == "" || input.SourceItemID <= 0 ||
		len(input.Snapshot) == 0 || len(input.Photos) == 0 || len(input.Photos) > 20 {
		return nil, errors.New("relist job is incomplete")
	}
	tx, err := m.store.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	// Serializes relist starts of one account across service replicas.
	if _, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`,
		fmt.Sprintf("relist:%s:%d:%s", input.UserID, input.AccountID, input.Domain)); err != nil {
		return nil, err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM listing_relist_jobs
		WHERE user_id = $1 AND stage IN ('completed', 'discarded') AND updated_at < NOW() - INTERVAL '90 days'`, input.UserID); err != nil {
		return nil, err
	}

	var open bool
	if err = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM listing_relist_jobs
		WHERE user_id = $1 AND account_id = $2 AND domain = $3 AND source_item_id = $4 AND stage IN ('snapshotted', 'deleted'))`,
		input.UserID, input.AccountID, input.Domain, input.SourceItemID).Scan(&open); err != nil {
		return nil, err
	}
	if open {
		return nil, ErrRelistAlreadyOpen
	}
	var openCount, dailyCount int
	var lastStart sql.NullTime
	if err = tx.QueryRowContext(ctx, `SELECT
			COUNT(*) FILTER (WHERE stage IN ('snapshotted', 'deleted')),
			COUNT(*) FILTER (WHERE stage <> 'discarded' AND created_at > NOW() - INTERVAL '24 hours'),
			MAX(created_at)
		FROM listing_relist_jobs WHERE user_id = $1 AND account_id = $2 AND domain = $3`,
		input.UserID, input.AccountID, input.Domain).Scan(&openCount, &dailyCount, &lastStart); err != nil {
		return nil, err
	}
	switch {
	case openCount >= RelistMaxOpenJobs:
		return nil, ErrRelistTooManyOpen
	case dailyCount >= RelistDailyLimit:
		return nil, ErrRelistDailyLimit
	}
	var tooSoon bool
	if lastStart.Valid {
		if err = tx.QueryRowContext(ctx, `SELECT $1::timestamp > NOW() - $2 * INTERVAL '1 second'`,
			lastStart.Time, int(RelistMinStartInterval/time.Second)).Scan(&tooSoon); err != nil {
			return nil, err
		}
	}
	if tooSoon {
		return nil, ErrRelistTooSoon
	}

	job, err := scanRelistJob(tx.QueryRowContext(ctx, `INSERT INTO listing_relist_jobs
			(user_id, account_id, domain, source_item_id, title, snapshot, attempts, claimed_until)
		VALUES ($1, $2, $3, $4, $5, $6::jsonb, 1, NOW() + $7 * INTERVAL '1 second')
		RETURNING `+relistJobColumns,
		input.UserID, input.AccountID, input.Domain, input.SourceItemID, truncateRunes(input.Title, 200),
		string(input.Snapshot), int(RelistLease/time.Second)))
	if err != nil {
		return nil, err
	}
	for position, photo := range input.Photos {
		if _, err = tx.ExecContext(ctx, `INSERT INTO listing_relist_photos (job_id, position, content_type, data)
			VALUES ($1, $2, $3, $4)`, job.ID, position, photo.ContentType, photo.Data); err != nil {
			return nil, err
		}
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return job, nil
}

// ClaimRelistJob leases an unfinished job of userID for one run.
func (m *Manager) ClaimRelistJob(ctx context.Context, userID string, jobID int64) (*RelistJob, error) {
	if m.store == nil {
		return nil, ErrRelistStoreUnavailable
	}
	job, err := scanRelistJob(m.store.db.QueryRowContext(ctx, `UPDATE listing_relist_jobs
		SET claimed_until = NOW() + $3 * INTERVAL '1 second', attempts = attempts + 1, updated_at = NOW()
		WHERE id = $1 AND user_id = $2 AND stage IN ('snapshotted', 'deleted')
		  AND (claimed_until IS NULL OR claimed_until <= NOW())
		RETURNING `+relistJobColumns, jobID, userID, int(RelistLease/time.Second)))
	if err == nil {
		return job, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	current, lookupErr := m.RelistJob(ctx, userID, jobID)
	if lookupErr != nil {
		return nil, lookupErr
	}
	if current.Running {
		return nil, ErrRelistBusy
	}
	return current, nil
}

// RelistJob returns one job of userID.
func (m *Manager) RelistJob(ctx context.Context, userID string, jobID int64) (*RelistJob, error) {
	if m.store == nil {
		return nil, ErrRelistStoreUnavailable
	}
	job, err := scanRelistJob(m.store.db.QueryRowContext(ctx, `SELECT `+relistJobColumns+`
		FROM listing_relist_jobs WHERE id = $1 AND user_id = $2`, jobID, userID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrRelistNotFound
	}
	return job, err
}

// ListRelistJobs returns the unfinished jobs of userID and those finished in
// the last day, newest first.
func (m *Manager) ListRelistJobs(ctx context.Context, userID string) ([]RelistJob, error) {
	if m.store == nil {
		return nil, ErrRelistStoreUnavailable
	}
	rows, err := m.store.db.QueryContext(ctx, `SELECT `+relistJobColumns+`
		FROM listing_relist_jobs
		WHERE user_id = $1 AND (stage IN ('snapshotted', 'deleted') OR updated_at > NOW() - INTERVAL '24 hours')
		ORDER BY created_at DESC LIMIT 50`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	jobs := []RelistJob{}
	for rows.Next() {
		job, err := scanRelistJob(rows)
		if err != nil {
			return nil, err
		}
		jobs = append(jobs, *job)
	}
	return jobs, rows.Err()
}

// RelistPhotos returns the stored photos of a job in listing order.
func (m *Manager) RelistPhotos(ctx context.Context, jobID int64) ([]RelistPhotoRecord, error) {
	if m.store == nil {
		return nil, ErrRelistStoreUnavailable
	}
	rows, err := m.store.db.QueryContext(ctx, `SELECT content_type, data FROM listing_relist_photos
		WHERE job_id = $1 ORDER BY position`, jobID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var photos []RelistPhotoRecord
	for rows.Next() {
		var photo RelistPhotoRecord
		if err := rows.Scan(&photo.ContentType, &photo.Data); err != nil {
			return nil, err
		}
		photos = append(photos, photo)
	}
	return photos, rows.Err()
}

// MarkRelistDeleted records that the original listing is gone.
func (m *Manager) MarkRelistDeleted(ctx context.Context, jobID int64) error {
	return m.execRelist(ctx, `UPDATE listing_relist_jobs
		SET stage = 'deleted', deleted_at = NOW(), error_code = '', updated_at = NOW()
		WHERE id = $1 AND stage = 'snapshotted'`, jobID)
}

// CompleteRelistJob records the new listing and drops the stored photos.
func (m *Manager) CompleteRelistJob(ctx context.Context, jobID, newItemID int64) error {
	if m.store == nil {
		return ErrRelistStoreUnavailable
	}
	tx, err := m.store.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `UPDATE listing_relist_jobs
		SET stage = 'completed', new_item_id = $2, error_code = '', claimed_until = NULL,
		    completed_at = NOW(), updated_at = NOW()
		WHERE id = $1 AND stage = 'deleted'`, jobID, newItemID); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM listing_relist_photos WHERE job_id = $1`, jobID); err != nil {
		return err
	}
	return tx.Commit()
}

// ReleaseRelistJob ends a run that did not finish and records why.
func (m *Manager) ReleaseRelistJob(ctx context.Context, jobID int64, errorCode string) error {
	return m.execRelist(ctx, `UPDATE listing_relist_jobs
		SET claimed_until = NULL, error_code = $2, updated_at = NOW()
		WHERE id = $1 AND stage IN ('snapshotted', 'deleted')`, jobID, truncateRunes(errorCode, 40))
}

// DiscardRelistJob drops a job whose original listing was never deleted.
func (m *Manager) DiscardRelistJob(ctx context.Context, userID string, jobID int64) error {
	if m.store == nil {
		return ErrRelistStoreUnavailable
	}
	tx, err := m.store.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `UPDATE listing_relist_jobs
		SET stage = 'discarded', claimed_until = NULL, updated_at = NOW()
		WHERE id = $1 AND user_id = $2 AND stage = 'snapshotted'
		  AND (claimed_until IS NULL OR claimed_until <= NOW())`, jobID, userID)
	if err != nil {
		return err
	}
	if affected, _ := result.RowsAffected(); affected == 0 {
		if _, lookupErr := m.RelistJob(ctx, userID, jobID); lookupErr != nil {
			return lookupErr
		}
		return ErrRelistNotDiscardable
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM listing_relist_photos WHERE job_id = $1`, jobID); err != nil {
		return err
	}
	return tx.Commit()
}

func (m *Manager) execRelist(ctx context.Context, query string, args ...interface{}) error {
	if m.store == nil {
		return ErrRelistStoreUnavailable
	}
	_, err := m.store.db.ExecContext(ctx, query, args...)
	return err
}

func truncateRunes(value string, limit int) string {
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	return string(runes[:limit])
}
