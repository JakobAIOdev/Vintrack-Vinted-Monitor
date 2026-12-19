package api

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"vintrack-vinted/internal/session"
	"vintrack-vinted/internal/vinted"
)

// relistPauseAfterDelete gives Vinted a moment to retire the deleted listing
// before the same listing is uploaded again. Tests shorten it.
var relistPauseAfterDelete = 3 * time.Second

// Error codes stored on a job and returned to the control center. They are
// fixed classes, never upstream text.
const (
	relistCodeChallenge     = "challenge"
	relistCodeSession       = "session"
	relistCodeRateLimited   = "rate_limited"
	relistCodeDenied        = "denied"
	relistCodeRejected      = "rejected"
	relistCodeNotRelistable = "not_relistable"
	relistCodeNetwork       = "network"
	relistCodeUncertain     = "uncertain"
	relistCodeAccount       = "account_changed"
	relistCodeUpstream      = "upstream"
	relistCodeStorage       = "storage"
)

type relistRequest struct {
	ItemID int64 `json:"item_id"`
	// Executor "browser" only stores the snapshot. The member's browser then
	// runs the delete and the upload through the extension, step by step.
	Executor string `json:"executor"`
	// Price optionally replaces the listing's price in the new listing.
	Price string `json:"price"`
}

var relistPricePattern = regexp.MustCompile(`^[0-9]{1,6}(\.[0-9]{1,2})?$`)

// relistPrice validates a price override. Empty keeps the listing's price.
func relistPrice(value string) (string, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", true
	}
	if !relistPricePattern.MatchString(value) {
		return "", false
	}
	normalized := vinted.NormalizeRelistPrice(value)
	return normalized, normalized != ""
}

func (s *Server) handleRelistList(w http.ResponseWriter, r *http.Request) {
	userID := getUserID(r)
	if userID == "" {
		writeError(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	jobs, err := s.sessions.ListRelistJobs(r.Context(), userID)
	if err != nil {
		log.Printf("[relist] list failed for user %s: %v", userID, err)
		writeError(w, "relists are unavailable", http.StatusServiceUnavailable)
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"jobs": jobs})
}

// handleRelistStart snapshots one of the member's listings, stores it with its
// photos, then deletes the listing and uploads it again.
func (s *Server) handleRelistStart(w http.ResponseWriter, r *http.Request) {
	var req relistRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)).Decode(&req); err != nil || req.ItemID <= 0 {
		writeError(w, "item_id is required", http.StatusBadRequest)
		return
	}
	if req.Executor != "" && req.Executor != "server" && req.Executor != "browser" {
		writeError(w, "executor must be server or browser", http.StatusBadRequest)
		return
	}
	price, ok := relistPrice(req.Price)
	if !ok {
		writeError(w, "price must be a positive amount with at most two decimals", http.StatusBadRequest)
		return
	}
	sess, client, ok := s.getSessionAndClient(r, w)
	if !ok {
		return
	}
	defer client.Close()
	if sess.VintedUserID <= 0 {
		writeError(w, "the linked Vinted account is not identified yet", http.StatusConflict)
		return
	}
	// The run continues if the caller disconnects: a deleted listing must
	// always reach durable state.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), session.RelistLease)
	defer cancel()
	s.startRelist(ctx, w, sess, client, req.ItemID, price, req.Executor == "browser")
}

// startRelist takes the snapshot, stores it with its photos and runs the job,
// or with browser hands it to the member's browser. Nothing is deleted unless
// the snapshot and every photo are stored.
func (s *Server) startRelist(ctx context.Context, w http.ResponseWriter, sess *session.VintedSession, client *vinted.Client, itemID int64, price string, browser bool) {
	snapshot, err := client.GetRelistSnapshot(itemID, sess.VintedUserID)
	if err != nil {
		s.persistIfRefreshed(sess, client)
		log.Printf("[relist] snapshot failed for user %s item %d: %v", sess.UserID, itemID, err)
		writeRelistFailure(w, relistErrorCode(err, false))
		return
	}
	// A new price is part of the stored snapshot, so a retry and the lookup
	// after an uncertain upload use it too.
	if price != "" {
		snapshot.Price = price
	}
	photos := make([]session.RelistPhotoRecord, 0, len(snapshot.PhotoURLs))
	for _, photoURL := range snapshot.PhotoURLs {
		photo, err := client.DownloadRelistPhoto(photoURL)
		if err != nil {
			s.persistIfRefreshed(sess, client)
			log.Printf("[relist] photo download failed for user %s item %d: %v", sess.UserID, itemID, err)
			writeRelistFailure(w, relistErrorCode(err, false))
			return
		}
		photos = append(photos, session.RelistPhotoRecord{ContentType: photo.ContentType, Data: photo.Data})
	}
	encoded, err := json.Marshal(snapshot)
	if err != nil {
		writeRelistFailure(w, relistCodeStorage)
		return
	}
	job, err := s.sessions.CreateRelistJob(ctx, session.NewRelistJob{
		UserID:       sess.UserID,
		AccountID:    sess.VintedUserID,
		Domain:       normalizeVintedDomain(sess.Domain),
		SourceItemID: itemID,
		Title:        snapshot.Title,
		Snapshot:     encoded,
		Photos:       photos,
	})
	if err != nil {
		s.persistIfRefreshed(sess, client)
		writeRelistCreateError(w, sess.UserID, err)
		return
	}
	if browser {
		s.persistIfRefreshed(sess, client)
		if err := s.sessions.ReleaseRelistJob(ctx, job.ID, ""); err != nil {
			log.Printf("[relist] release failed for job %d: %v", job.ID, err)
		}
		current, err := s.sessions.RelistJob(ctx, sess.UserID, job.ID)
		if err != nil {
			writeRelistFailure(w, relistCodeStorage)
			return
		}
		writeJSON(w, http.StatusOK, map[string]interface{}{"job": current})
		return
	}
	s.runRelistJob(ctx, w, sess, client, job)
}

func (s *Server) handleRelistRetry(w http.ResponseWriter, r *http.Request) {
	jobID, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || jobID <= 0 {
		writeError(w, "invalid relist id", http.StatusBadRequest)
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
		log.Printf("[relist] claim failed for user %s job %d: %v", sess.UserID, jobID, err)
		writeError(w, "relists are unavailable", http.StatusServiceUnavailable)
		return
	}
	if job.Stage != session.RelistStageSnapshotted && job.Stage != session.RelistStageDeleted {
		writeJSON(w, http.StatusOK, map[string]interface{}{"job": job})
		return
	}
	s.runRelistJob(ctx, w, sess, client, job)
}

func (s *Server) handleRelistDiscard(w http.ResponseWriter, r *http.Request) {
	userID := getUserID(r)
	if userID == "" {
		writeError(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	jobID, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || jobID <= 0 {
		writeError(w, "invalid relist id", http.StatusBadRequest)
		return
	}
	err = s.sessions.DiscardRelistJob(r.Context(), userID, jobID)
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, map[string]string{"status": "discarded"})
	case errors.Is(err, session.ErrRelistNotFound):
		writeError(w, "relist not found", http.StatusNotFound)
	case errors.Is(err, session.ErrRelistNotDiscardable):
		writeJSON(w, http.StatusConflict, map[string]string{
			"code":  "RELIST_NOT_DISCARDABLE",
			"error": "The original listing was already deleted. Retry the relist so it is uploaded again.",
		})
	default:
		log.Printf("[relist] discard failed for user %s job %d: %v", userID, jobID, err)
		writeError(w, "relists are unavailable", http.StatusServiceUnavailable)
	}
}

// runRelistJob advances a claimed job as far as it gets: delete the original,
// then upload it again. Every outcome is stored before the response.
func (s *Server) runRelistJob(ctx context.Context, w http.ResponseWriter, sess *session.VintedSession, client *vinted.Client, job *session.RelistJob) {
	defer s.persistIfRefreshed(sess, client)
	code := s.advanceRelistJob(ctx, sess, client, job)
	if code != "" {
		if err := s.sessions.ReleaseRelistJob(ctx, job.ID, code); err != nil {
			log.Printf("[relist] release failed for job %d: %v", job.ID, err)
		}
	}
	current, err := s.sessions.RelistJob(ctx, sess.UserID, job.ID)
	if err != nil {
		log.Printf("[relist] reload failed for job %d: %v", job.ID, err)
		writeRelistFailure(w, relistCodeStorage)
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"job": current})
}

// advanceRelistJob returns an error code, or "" when the job completed.
func (s *Server) advanceRelistJob(ctx context.Context, sess *session.VintedSession, client *vinted.Client, job *session.RelistJob) string {
	if job.AccountID != sess.VintedUserID || job.Domain != normalizeVintedDomain(sess.Domain) {
		return relistCodeAccount
	}
	var snapshot vinted.RelistSnapshot
	if err := json.Unmarshal(job.Snapshot, &snapshot); err != nil || snapshot.Validate() != nil {
		log.Printf("[relist] job %d has an invalid snapshot", job.ID)
		return relistCodeStorage
	}

	if job.Stage == session.RelistStageSnapshotted {
		// A repeat checks the listing again: it may have sold or been reserved
		// since. A listing missing from the wardrobe was this member's when the
		// job was stored, so an earlier run deleted it; the delete below then
		// confirms that.
		if job.Attempts > 1 {
			if _, err := client.GetRelistSnapshot(job.SourceItemID, sess.VintedUserID); err != nil && !errors.Is(err, vinted.ErrListingNotInWardrobe) {
				log.Printf("[relist] recheck failed for job %d: %v", job.ID, err)
				return relistErrorCode(err, false)
			}
		}
		if err := client.DeleteListing(job.SourceItemID); err != nil {
			log.Printf("[relist] delete failed for job %d: %v", job.ID, err)
			return relistErrorCode(err, false)
		}
		if err := s.sessions.MarkRelistDeleted(ctx, job.ID); err != nil {
			log.Printf("[relist] job %d: listing deleted but state not stored: %v", job.ID, err)
			return relistCodeStorage
		}
		job.Stage = session.RelistStageDeleted
		job.ErrorCode = ""
		if relistPauseAfterDelete > 0 {
			time.Sleep(relistPauseAfterDelete)
		}
	}

	if job.ErrorCode == relistCodeUncertain {
		// An earlier create may have succeeded without an answer. Uploading
		// again would duplicate the listing.
		newID, err := client.FindRecreatedListing(sess.VintedUserID, &snapshot)
		if err != nil {
			log.Printf("[relist] lookup after uncertain create failed for job %d: %v", job.ID, err)
			return relistCodeUncertain
		}
		if newID > 0 {
			return s.completeRelist(ctx, job.ID, newID)
		}
	}

	stored, err := s.sessions.RelistPhotos(ctx, job.ID)
	if err != nil || len(stored) == 0 {
		log.Printf("[relist] photos unavailable for job %d: %v", job.ID, err)
		return relistCodeStorage
	}
	photos := make([]vinted.RelistPhoto, len(stored))
	for index, photo := range stored {
		photos[index] = vinted.RelistPhoto{ContentType: photo.ContentType, Data: photo.Data}
	}
	newID, err := client.CreateListing(&snapshot, photos)
	if err != nil {
		log.Printf("[relist] create failed for job %d: %v", job.ID, err)
		return relistErrorCode(err, true)
	}
	return s.completeRelist(ctx, job.ID, newID)
}

func (s *Server) completeRelist(ctx context.Context, jobID, newItemID int64) string {
	if err := s.sessions.CompleteRelistJob(ctx, jobID, newItemID); err != nil {
		log.Printf("[relist] job %d: listing %d created but state not stored: %v", jobID, newItemID, err)
		return relistCodeUncertain
	}
	log.Printf("[relist] job %d completed", jobID)
	return ""
}

// relistErrorCode classifies a failure. creating marks the create step, where
// a request without an answer may still have created the listing.
func relistErrorCode(err error, creating bool) string {
	var challenge *vinted.DataDomeChallengeError
	var auth *vinted.AuthError
	var transport *vinted.TransportError
	var unknown *vinted.RelistOutcomeUnknownError
	var redirect *vinted.WarmupRedirectError
	var upstream *vinted.UpstreamHTTPError
	switch {
	case errors.As(err, &challenge):
		return relistCodeChallenge
	case errors.Is(err, vinted.ErrListingNotRelistable):
		return relistCodeNotRelistable
	case errors.As(err, &auth) || vinted.UpstreamStatus(err) == http.StatusUnauthorized ||
		(errors.As(err, &upstream) && upstream.MessageCode == "user_login_required"):
		return relistCodeSession
	case vinted.UpstreamStatus(err) == http.StatusTooManyRequests:
		return relistCodeRateLimited
	case vinted.ContextRejected(err) || errors.As(err, &redirect):
		return relistCodeDenied
	case errors.As(err, &unknown):
		return relistCodeUncertain
	case errors.As(err, &transport):
		if creating && !transport.BeforeSend {
			return relistCodeUncertain
		}
		return relistCodeNetwork
	case errors.As(err, &upstream) && upstream.APIError && upstream.StatusCode < 500:
		if upstream.StatusCode == http.StatusNotFound && !creating {
			return relistCodeNotRelistable
		}
		return relistCodeRejected
	}
	return relistCodeUpstream
}

func writeRelistFailure(w http.ResponseWriter, code string) {
	status := http.StatusBadGateway
	switch code {
	case relistCodeNotRelistable:
		status = http.StatusUnprocessableEntity
	case relistCodeChallenge, relistCodeDenied, relistCodeRateLimited:
		status = http.StatusServiceUnavailable
	case relistCodeSession:
		status = http.StatusForbidden
	case relistCodeStorage:
		status = http.StatusServiceUnavailable
	}
	writeJSON(w, status, map[string]string{"code": code, "error": relistFailureMessage(code)})
}

func relistFailureMessage(code string) string {
	switch code {
	case relistCodeChallenge:
		return "Vinted asked for a security check. Nothing was deleted. Try again later."
	case relistCodeNotRelistable:
		return "This listing cannot be relisted. Only your own live listings that are not reserved, hidden or drafts can be relisted."
	case relistCodeSession:
		return "The linked Vinted session needs to be refreshed."
	case relistCodeRateLimited:
		return "Vinted is rate limiting this account. Try again later."
	case relistCodeDenied:
		return "Vinted declined this request from the server."
	case relistCodeStorage:
		return "Relists are unavailable right now."
	}
	return "Vinted did not complete the request. Nothing was deleted."
}

func writeRelistCreateError(w http.ResponseWriter, userID string, err error) {
	switch {
	case errors.Is(err, session.ErrRelistAlreadyOpen):
		writeJSON(w, http.StatusConflict, map[string]string{"code": "RELIST_OPEN", "error": "This listing already has an unfinished relist. Retry or discard it first."})
	case errors.Is(err, session.ErrRelistTooManyOpen):
		writeJSON(w, http.StatusConflict, map[string]string{"code": "RELIST_TOO_MANY_OPEN", "error": "Finish or discard your unfinished relists first."})
	case errors.Is(err, session.ErrRelistDailyLimit):
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"code": "RELIST_DAILY_LIMIT", "error": "You reached the daily relist limit for this account."})
	case errors.Is(err, session.ErrRelistTooSoon):
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"code": "RELIST_TOO_SOON", "error": "Wait a minute between relists."})
	default:
		log.Printf("[relist] storing job failed for user %s: %v", userID, err)
		writeRelistFailure(w, relistCodeStorage)
	}
}
