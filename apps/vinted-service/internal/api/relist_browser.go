package api

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strconv"

	"vintrack-vinted/internal/session"
	"vintrack-vinted/internal/vinted"
)

// A browser relist runs the delete and the upload in the member's own Vinted
// tab through the extension. The service keeps the snapshot and the job state:
// the browser claims one step at a time and reports its outcome before it is
// handed the next one.

const (
	relistStepDelete  = "delete"
	relistStepCreate  = "create"
	relistStepDone    = "done"
	relistStepBlocked = "blocked"
)

// Outcomes a browser may report. Anything else is stored as upstream.
var relistBrowserCodes = map[string]bool{
	relistCodeChallenge:   true,
	relistCodeSession:     true,
	relistCodeRateLimited: true,
	relistCodeRejected:    true,
	relistCodeNetwork:     true,
	relistCodeUncertain:   true,
	relistCodeAccount:     true,
	relistCodeUpstream:    true,
}

type relistBrowserPhoto struct {
	ContentType string `json:"content_type"`
	Data        []byte `json:"data"`
}

type relistBrowserStep struct {
	Step         string                 `json:"step"`
	Job          *session.RelistJob     `json:"job"`
	Domain       string                 `json:"domain,omitempty"`
	AccountID    int64                  `json:"account_id,omitempty"`
	SourceItemID int64                  `json:"source_item_id,omitempty"`
	Item         map[string]interface{} `json:"item,omitempty"`
	Photos       []relistBrowserPhoto   `json:"photos,omitempty"`
}

func relistJobID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	jobID, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || jobID <= 0 {
		writeError(w, "invalid relist id", http.StatusBadRequest)
		return 0, false
	}
	return jobID, true
}

// handleRelistBrowserClaim leases the job and returns the next step for the
// browser to run, with what it needs to run it.
func (s *Server) handleRelistBrowserClaim(w http.ResponseWriter, r *http.Request) {
	jobID, ok := relistJobID(w, r)
	if !ok {
		return
	}
	sess, client, ok := s.getSessionAndClient(r, w)
	if !ok {
		return
	}
	defer client.Close()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), session.RelistLease)
	defer cancel()

	job, err := s.sessions.ClaimRelistJob(ctx, sess.UserID, jobID)
	switch {
	case errors.Is(err, session.ErrRelistNotFound):
		writeError(w, "relist not found", http.StatusNotFound)
		return
	case errors.Is(err, session.ErrRelistBusy):
		writeJSON(w, http.StatusConflict, map[string]string{"code": "RELIST_RUNNING", "error": "This relist is already running."})
		return
	case err != nil:
		log.Printf("[relist] browser claim failed for user %s job %d: %v", sess.UserID, jobID, err)
		writeError(w, "relists are unavailable", http.StatusServiceUnavailable)
		return
	}
	defer s.persistIfRefreshed(sess, client)
	step := s.nextBrowserStep(ctx, sess, client, job)
	if step.Step == relistStepDone || step.Step == relistStepBlocked {
		current, err := s.sessions.RelistJob(ctx, sess.UserID, job.ID)
		if err != nil {
			writeRelistFailure(w, relistCodeStorage)
			return
		}
		step.Job = current
	}
	writeJSON(w, http.StatusOK, step)
}

// nextBrowserStep decides the step for a claimed job. A done or blocked step
// has already released the claim.
func (s *Server) nextBrowserStep(ctx context.Context, sess *session.VintedSession, client *vinted.Client, job *session.RelistJob) relistBrowserStep {
	block := func(code string) relistBrowserStep {
		if err := s.sessions.ReleaseRelistJob(ctx, job.ID, code); err != nil {
			log.Printf("[relist] release failed for job %d: %v", job.ID, err)
		}
		return relistBrowserStep{Step: relistStepBlocked}
	}
	switch job.Stage {
	case session.RelistStageSnapshotted, session.RelistStageDeleted:
	default:
		return relistBrowserStep{Step: relistStepDone}
	}
	if job.AccountID != sess.VintedUserID || job.Domain != normalizeVintedDomain(sess.Domain) {
		return block(relistCodeAccount)
	}
	var snapshot vinted.RelistSnapshot
	if err := json.Unmarshal(job.Snapshot, &snapshot); err != nil || snapshot.Validate() != nil {
		log.Printf("[relist] job %d has an invalid snapshot", job.ID)
		return block(relistCodeStorage)
	}

	if job.Stage == session.RelistStageSnapshotted {
		// After a failed step the listing is checked again: it may have been
		// sold or changed in the meantime.
		if job.ErrorCode != "" {
			if _, err := client.GetRelistSnapshot(job.SourceItemID, sess.VintedUserID); err != nil && !errors.Is(err, vinted.ErrListingNotInWardrobe) {
				log.Printf("[relist] recheck failed for job %d: %v", job.ID, err)
				return block(relistErrorCode(err, false))
			}
		}
		return relistBrowserStep{Step: relistStepDelete, Job: job, Domain: job.Domain, AccountID: job.AccountID, SourceItemID: job.SourceItemID}
	}

	if job.ErrorCode == relistCodeUncertain {
		newID, err := client.FindRecreatedListing(sess.VintedUserID, &snapshot)
		if err != nil {
			log.Printf("[relist] lookup after uncertain create failed for job %d: %v", job.ID, err)
			return block(relistCodeUncertain)
		}
		if newID > 0 {
			if code := s.completeRelist(ctx, job.ID, newID); code != "" {
				return block(code)
			}
			return relistBrowserStep{Step: relistStepDone}
		}
	}
	stored, err := s.sessions.RelistPhotos(ctx, job.ID)
	if err != nil || len(stored) == 0 {
		log.Printf("[relist] photos unavailable for job %d: %v", job.ID, err)
		return block(relistCodeStorage)
	}
	photos := make([]relistBrowserPhoto, len(stored))
	for index, photo := range stored {
		photos[index] = relistBrowserPhoto{ContentType: photo.ContentType, Data: photo.Data}
	}
	return relistBrowserStep{
		Step: relistStepCreate, Job: job, Domain: job.Domain, AccountID: job.AccountID,
		SourceItemID: job.SourceItemID, Item: vinted.RelistBrowserItem(&snapshot), Photos: photos,
	}
}

type relistBrowserReport struct {
	Step      string `json:"step"`
	OK        bool   `json:"ok"`
	NewItemID int64  `json:"new_item_id"`
	ErrorCode string `json:"error_code"`
}

// handleRelistBrowserReport records the outcome of the step the browser ran
// and releases the claim.
func (s *Server) handleRelistBrowserReport(w http.ResponseWriter, r *http.Request) {
	userID := getUserID(r)
	if userID == "" {
		writeError(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	jobID, ok := relistJobID(w, r)
	if !ok {
		return
	}
	var report relistBrowserReport
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)).Decode(&report); err != nil ||
		(report.Step != relistStepDelete && report.Step != relistStepCreate) ||
		(report.OK && report.Step == relistStepCreate && report.NewItemID <= 0) {
		writeError(w, "invalid relist report", http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), session.RelistLease)
	defer cancel()

	job, err := s.sessions.RelistJob(ctx, userID, jobID)
	if errors.Is(err, session.ErrRelistNotFound) {
		writeError(w, "relist not found", http.StatusNotFound)
		return
	}
	if err != nil {
		writeError(w, "relists are unavailable", http.StatusServiceUnavailable)
		return
	}
	expectedStage := session.RelistStageSnapshotted
	if report.Step == relistStepCreate {
		expectedStage = session.RelistStageDeleted
	}
	// Only the step that was claimed may be reported, and only once.
	if !job.Running || job.Stage != expectedStage {
		writeJSON(w, http.StatusConflict, map[string]string{"code": "RELIST_NOT_CLAIMED", "error": "This relist step is not running."})
		return
	}

	code := ""
	switch {
	case !report.OK:
		code = report.ErrorCode
		if !relistBrowserCodes[code] {
			code = relistCodeUpstream
		}
	case report.Step == relistStepDelete:
		if err := s.sessions.MarkRelistDeleted(ctx, job.ID); err != nil {
			log.Printf("[relist] job %d: browser deleted the listing but state not stored: %v", job.ID, err)
			code = relistCodeStorage
		}
	default:
		code = s.completeRelist(ctx, job.ID, report.NewItemID)
	}
	if code != "" || report.Step == relistStepDelete {
		if err := s.sessions.ReleaseRelistJob(ctx, job.ID, code); err != nil {
			log.Printf("[relist] release failed for job %d: %v", job.ID, err)
		}
	}
	log.Printf("[relist] job %d browser %s ok=%v code=%s", job.ID, report.Step, report.OK, code)
	current, err := s.sessions.RelistJob(ctx, userID, job.ID)
	if err != nil {
		writeRelistFailure(w, relistCodeStorage)
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"job": current})
}
