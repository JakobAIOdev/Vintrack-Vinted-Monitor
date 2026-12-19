package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"

	fhttp "github.com/bogdanfinn/fhttp"

	"vintrack-vinted/internal/session"
	"vintrack-vinted/internal/vinted"
)

func TestRelistErrorCodeKeepsFailureClassesApart(t *testing.T) {
	cases := []struct {
		name     string
		err      error
		creating bool
		want     string
	}{
		{"challenge", &vinted.DataDomeChallengeError{Step: "delete listing", StatusCode: 403}, false, relistCodeChallenge},
		{"not relistable", fmt.Errorf("%w: sold", vinted.ErrListingNotRelistable), false, relistCodeNotRelistable},
		{"auth", &vinted.AuthError{Step: "create listing", StatusCode: 401}, true, relistCodeSession},
		{"rate limit", &vinted.UpstreamHTTPError{StatusCode: 429}, false, relistCodeRateLimited},
		{"edge denial", &vinted.UpstreamHTTPError{StatusCode: 403}, false, relistCodeDenied},
		{"redirect", &vinted.WarmupRedirectError{Path: "/items/new", Reason: "off_domain"}, true, relistCodeDenied},
		{"unknown outcome", &vinted.RelistOutcomeUnknownError{Step: "create listing"}, true, relistCodeUncertain},
		{"no answer while creating", &vinted.TransportError{Step: "create listing", Kind: "timeout"}, true, relistCodeUncertain},
		{"proxy refused while creating", &vinted.TransportError{Step: "create listing", BeforeSend: true}, true, relistCodeNetwork},
		{"no answer while deleting", &vinted.TransportError{Step: "delete listing", Kind: "timeout"}, false, relistCodeNetwork},
		{"API refusal", &vinted.UpstreamHTTPError{StatusCode: 400, APIError: true}, true, relistCodeRejected},
		{"login required", &vinted.UpstreamHTTPError{StatusCode: 400, APIError: true, MessageCode: "user_login_required"}, true, relistCodeSession},
		{"missing listing", &vinted.UpstreamHTTPError{StatusCode: 404, APIError: true}, false, relistCodeNotRelistable},
		{"server error", &vinted.UpstreamHTTPError{StatusCode: 502}, false, relistCodeUpstream},
		{"plain error", errors.New("synthetic"), false, relistCodeUpstream},
	}
	for _, tc := range cases {
		if got := relistErrorCode(tc.err, tc.creating); got != tc.want {
			t.Errorf("%s: code = %q, want %q", tc.name, got, tc.want)
		}
	}
}

// The tests below drive the relist state machine against a disposable
// PostgreSQL database and an isolated Redis process. The Vinted side is a
// scripted in-memory transport: every listing, account and photo is synthetic
// and no request leaves the process.

type relistStep struct {
	request string
	status  int
	body    string
	header  fhttp.Header
	err     error
}

type relistTransport struct {
	mu       sync.Mutex
	t        *testing.T
	steps    []relistStep
	requests []string
	follow   bool
}

func (r *relistTransport) Do(req *fhttp.Request) (*fhttp.Response, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	sent := req.Method + " " + req.URL.Host + req.URL.Path
	r.requests = append(r.requests, sent)
	if len(r.steps) == 0 {
		r.t.Errorf("unscripted request %s", sent)
		return nil, errors.New("synthetic transport: unscripted request")
	}
	step := r.steps[0]
	r.steps = r.steps[1:]
	if step.request != sent {
		r.t.Errorf("request = %s, want %s", sent, step.request)
	}
	if step.err != nil {
		return nil, step.err
	}
	header := step.header
	if header == nil {
		header = fhttp.Header{"Content-Type": {"application/json"}}
	}
	return &fhttp.Response{StatusCode: step.status, Header: header, Body: io.NopCloser(strings.NewReader(step.body)), Request: req}, nil
}

func (r *relistTransport) GetCookies(*url.URL) []*fhttp.Cookie  { return nil }
func (r *relistTransport) SetCookies(*url.URL, []*fhttp.Cookie) {}
func (r *relistTransport) GetFollowRedirect() bool              { return r.follow }
func (r *relistTransport) SetFollowRedirect(follow bool)        { r.follow = follow }

func (r *relistTransport) script(steps ...relistStep) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.steps = append([]relistStep(nil), steps...)
}

func (r *relistTransport) count(request string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	total := 0
	for _, sent := range r.requests {
		if sent == request {
			total++
		}
	}
	return total
}

func (r *relistTransport) done() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.steps) != 0 {
		r.t.Errorf("%d scripted requests were never sent", len(r.steps))
	}
}

const (
	relistTestItem      = int64(9001)
	relistChallengeBody = `{"url":"https://geo.captcha-delivery.com/captcha/?initialCid=synthetic"}`
	relistDeleteRequest = "POST www.vinted.de/api/v2/items/9001/delete"
	relistCreateRequest = "POST www.vinted.de/api/v2/item_upload/items"
	relistPhotoRequest  = "POST www.vinted.de/api/v2/photos"
)

// relistDetail mirrors the edit form data shape: no owner, condition and size
// as item attributes, colors as color1_id.
const relistDetail = `{"item":{"id":9001,"title":"Synthetic jacket","description":"Synthetic description",
	"brand_id":14,"brand_dto":{"id":14,"title":"Synthetic brand"},"catalog_id":1908,
	"item_attributes":[{"code":"condition","ids":[3]},{"code":"size","ids":[207]}],
	"price":{"amount":"12.50","currency_code":"EUR"},"currency":"EUR","package_size_id":1,"color1_id":1,
	"photos":[{"url":"https://images1.vinted.net/t/synthetic-1.jpeg"},{"url":"https://images1.vinted.net/t/synthetic-2.jpeg"}]},
	"parcel":null,"code":0}`

func relistWardrobeStep(accountID int64, flags string) relistStep {
	return relistStep{
		request: fmt.Sprintf("GET www.vinted.de/api/v2/wardrobe/%d/items", accountID),
		status:  200,
		body:    `{"items":[{"id":9001,"title":"Synthetic jacket","price":{"amount":"12.50","currency_code":"EUR"}` + flags + `}],"pagination":{"current_page":1,"total_pages":1}}`,
	}
}

const relistEditRequest = "GET www.vinted.de/api/v2/item_upload/items/9001"

func relistSnapshotSteps(accountID int64) []relistStep {
	image := fhttp.Header{"Content-Type": {"image/jpeg"}}
	return []relistStep{
		relistWardrobeStep(accountID, ""),
		{request: relistEditRequest, status: 200, body: relistDetail},
		{request: "GET images1.vinted.net/t/synthetic-1.jpeg", status: 200, body: "synthetic-jpeg-1", header: image},
		{request: "GET images1.vinted.net/t/synthetic-2.jpeg", status: 200, body: "synthetic-jpeg-2", header: image},
	}
}

func relistCreateSteps(newID int64) []relistStep {
	return []relistStep{
		{request: relistPhotoRequest, status: 200, body: `{"id":501}`},
		{request: relistPhotoRequest, status: 200, body: `{"id":502}`},
		{request: relistCreateRequest, status: 200, body: fmt.Sprintf(`{"item":{"id":%d}}`, newID)},
	}
}

type relistEnv struct {
	t         *testing.T
	db        *sql.DB
	server    *Server
	manager   *session.Manager
	transport *relistTransport
	sess      *session.VintedSession
	client    *vinted.Client
}

func relistDatabase(t *testing.T) (string, *sql.DB) {
	t.Helper()
	databaseURL := os.Getenv("RELIST_INTEGRATION_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("RELIST_INTEGRATION_DATABASE_URL is not set")
	}
	parsed, err := url.Parse(databaseURL)
	if err != nil || !strings.HasPrefix(parsed.Path, "/vintrack_relist_test") {
		t.Fatal("requires a disposable vintrack_relist_test database")
	}
	db, err := sql.Open("postgres", databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return databaseURL, db
}

// newRelistEnv seeds one synthetic member per test, so the per-account start
// interval of one test never affects another.
func newRelistEnv(t *testing.T, member string, accountID int64) *relistEnv {
	t.Helper()
	databaseURL, db := relistDatabase(t)
	previousPause := relistPauseAfterDelete
	relistPauseAfterDelete = 0
	t.Cleanup(func() { relistPauseAfterDelete = previousPause })

	if _, err := db.Exec(`DELETE FROM "User" WHERE id = $1`, member); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO "User" (id, role) VALUES ($1, 'free')`, member); err != nil {
		t.Fatal(err)
	}
	manager, err := session.NewManager(serverCheckoutRedis(t), "", databaseURL, serverCheckoutKey)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = manager.Close() })
	sess := &session.VintedSession{
		UserID: member, AccessToken: "synthetic-never-live", VintedUserID: accountID, Domain: "www.vinted.de",
		Status: "active", BrowserLinked: true, CsrfToken: "synthetic-csrf", AnonID: "synthetic-anon",
		UserAgent:    "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/152.0.0.0 Safari/537.36",
		CookieHeader: "datadome=synthetic-dd; anon_id=synthetic-anon",
	}
	transport := &relistTransport{t: t, follow: true}
	client, err := vinted.NewClientWithTransport(sess, transport)
	if err != nil {
		t.Fatal(err)
	}
	return &relistEnv{t: t, db: db, server: &Server{sessions: manager}, manager: manager, transport: transport, sess: sess, client: client}
}

type relistAnswer struct {
	status int
	job    session.RelistJob
	code   string
}

func decodeRelistAnswer(t *testing.T, rec *httptest.ResponseRecorder) relistAnswer {
	t.Helper()
	var body struct {
		Job  session.RelistJob `json:"job"`
		Code string            `json:"code"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("answer is not JSON: %s", rec.Body.String())
	}
	return relistAnswer{status: rec.Code, job: body.Job, code: body.Code}
}

func (e *relistEnv) start(steps ...relistStep) relistAnswer {
	e.t.Helper()
	e.transport.script(steps...)
	rec := httptest.NewRecorder()
	e.server.startRelist(context.Background(), rec, e.sess, e.client, relistTestItem, "", false)
	e.transport.done()
	return decodeRelistAnswer(e.t, rec)
}

func (e *relistEnv) retry(jobID int64, steps ...relistStep) relistAnswer {
	e.t.Helper()
	job, err := e.manager.ClaimRelistJob(context.Background(), e.sess.UserID, jobID)
	if err != nil {
		e.t.Fatalf("claim: %v", err)
	}
	e.transport.script(steps...)
	rec := httptest.NewRecorder()
	e.server.runRelistJob(context.Background(), rec, e.sess, e.client, job)
	e.transport.done()
	return decodeRelistAnswer(e.t, rec)
}

func (e *relistEnv) storedPhotos(jobID int64) int {
	e.t.Helper()
	var count int
	if err := e.db.QueryRow(`SELECT COUNT(*) FROM listing_relist_photos WHERE job_id = $1`, jobID).Scan(&count); err != nil {
		e.t.Fatal(err)
	}
	return count
}

func TestRelistDeletesThenUploadsTheListingAgain(t *testing.T) {
	env := newRelistEnv(t, "synthetic-relist-happy", 610001)
	steps := append(relistSnapshotSteps(610001), relistStep{request: relistDeleteRequest, status: 200, body: `{"code":0}`})
	answer := env.start(append(steps, relistCreateSteps(777)...)...)
	if answer.status != http.StatusOK || answer.job.Stage != session.RelistStageCompleted || answer.job.NewItemID != 777 {
		t.Fatalf("answer = %+v", answer)
	}
	if answer.job.Running || answer.job.ErrorCode != "" {
		t.Fatalf("completed job still claimed or failed: %+v", answer.job)
	}
	if env.storedPhotos(answer.job.ID) != 0 {
		t.Fatal("photos were kept after the relist completed")
	}
	if strings.Join(env.transport.requests[4:6], "|") != relistDeleteRequest+"|"+relistPhotoRequest {
		t.Fatalf("the listing was not deleted before the upload: %v", env.transport.requests)
	}
}

func TestRelistKeepsTheSnapshotWhenTheUploadIsChallenged(t *testing.T) {
	env := newRelistEnv(t, "synthetic-relist-challenge", 610002)
	steps := append(relistSnapshotSteps(610002),
		relistStep{request: relistDeleteRequest, status: 200, body: `{"code":0}`},
		relistStep{request: relistPhotoRequest, status: 403, body: relistChallengeBody},
	)
	answer := env.start(steps...)
	if answer.job.Stage != session.RelistStageDeleted || answer.job.ErrorCode != relistCodeChallenge || answer.job.Running {
		t.Fatalf("answer = %+v", answer)
	}
	if env.storedPhotos(answer.job.ID) != 2 {
		t.Fatal("photos were not kept for the retry")
	}
	if err := env.manager.DiscardRelistJob(context.Background(), env.sess.UserID, answer.job.ID); !errors.Is(err, session.ErrRelistNotDiscardable) {
		t.Fatalf("discarding a deleted listing's relist: err = %v", err)
	}

	retried := env.retry(answer.job.ID, relistCreateSteps(778)...)
	if retried.job.Stage != session.RelistStageCompleted || retried.job.NewItemID != 778 || retried.job.Attempts != 2 {
		t.Fatalf("retry = %+v", retried)
	}
	if env.transport.count(relistDeleteRequest) != 1 {
		t.Fatal("the retry deleted again")
	}
}

func TestRelistLooksForTheListingAfterAnUncertainCreate(t *testing.T) {
	env := newRelistEnv(t, "synthetic-relist-uncertain", 610003)
	steps := append(relistSnapshotSteps(610003), relistStep{request: relistDeleteRequest, status: 200, body: `{"code":0}`})
	create := relistCreateSteps(0)
	create[2] = relistStep{request: relistCreateRequest, err: errors.New("synthetic connection reset")}
	answer := env.start(append(steps, create...)...)
	if answer.job.Stage != session.RelistStageDeleted || answer.job.ErrorCode != relistCodeUncertain {
		t.Fatalf("answer = %+v", answer)
	}

	wardrobe := `{"items":[{"id":779,"title":"Synthetic jacket","price":{"amount":"12.50","currency_code":"EUR"}}]}`
	retried := env.retry(answer.job.ID, relistStep{request: "GET www.vinted.de/api/v2/wardrobe/610003/items", status: 200, body: wardrobe})
	if retried.job.Stage != session.RelistStageCompleted || retried.job.NewItemID != 779 {
		t.Fatalf("retry = %+v", retried)
	}
	if env.transport.count(relistCreateRequest) != 1 {
		t.Fatal("the listing was uploaded twice")
	}
}

func TestRelistNothingIsDeletedWhenTheDeleteIsChallenged(t *testing.T) {
	env := newRelistEnv(t, "synthetic-relist-delete-challenge", 610004)
	steps := append(relistSnapshotSteps(610004), relistStep{request: relistDeleteRequest, status: 403, body: relistChallengeBody})
	answer := env.start(steps...)
	if answer.job.Stage != session.RelistStageSnapshotted || answer.job.ErrorCode != relistCodeChallenge {
		t.Fatalf("answer = %+v", answer)
	}

	// A repeat checks the listing again and stops when it has sold since.
	retried := env.retry(answer.job.ID, relistWardrobeStep(610004, `,"is_closed":true`))
	if retried.job.Stage != session.RelistStageSnapshotted || retried.job.ErrorCode != relistCodeNotRelistable {
		t.Fatalf("retry = %+v", retried)
	}
	if env.transport.count(relistDeleteRequest) != 1 {
		t.Fatal("a sold listing was deleted")
	}
	if err := env.manager.DiscardRelistJob(context.Background(), env.sess.UserID, answer.job.ID); err != nil {
		t.Fatalf("discard: %v", err)
	}
	if env.storedPhotos(answer.job.ID) != 0 {
		t.Fatal("photos were kept after discarding")
	}
}

func TestRelistRetryContinuesWhenTheListingIsAlreadyGone(t *testing.T) {
	env := newRelistEnv(t, "synthetic-relist-gone", 610009)
	answer := env.start(append(relistSnapshotSteps(610009), relistStep{request: relistDeleteRequest, err: errors.New("synthetic connection reset")})...)
	if answer.job.Stage != session.RelistStageSnapshotted || answer.job.ErrorCode != relistCodeNetwork {
		t.Fatalf("answer = %+v", answer)
	}
	// The delete went through without an answer: the listing is gone from the
	// wardrobe and a repeat delete finds nothing.
	steps := []relistStep{
		{request: "GET www.vinted.de/api/v2/wardrobe/610009/items", status: 200, body: `{"items":[],"pagination":{"current_page":1,"total_pages":1}}`},
		{request: relistDeleteRequest, status: 404, body: `{"code":104,"message_code":"not_found"}`},
	}
	retried := env.retry(answer.job.ID, append(steps, relistCreateSteps(780)...)...)
	if retried.job.Stage != session.RelistStageCompleted || retried.job.NewItemID != 780 {
		t.Fatalf("retry = %+v", retried)
	}
}

func TestRelistLimitsStartsPerAccount(t *testing.T) {
	env := newRelistEnv(t, "synthetic-relist-limits", 610005)
	first := env.start(append(relistSnapshotSteps(610005), relistStep{request: relistDeleteRequest, status: 403, body: relistChallengeBody})...)
	if first.job.Stage != session.RelistStageSnapshotted {
		t.Fatalf("first = %+v", first)
	}

	rec := httptest.NewRecorder()
	env.transport.script(relistSnapshotSteps(610005)...)
	env.server.startRelist(context.Background(), rec, env.sess, env.client, relistTestItem, "", false)
	if answer := decodeRelistAnswer(t, rec); answer.status != http.StatusConflict || answer.code != "RELIST_OPEN" {
		t.Fatalf("second start of the same listing = %d %s", answer.status, rec.Body.String())
	}
	if env.transport.count(relistDeleteRequest) != 1 {
		t.Fatal("a refused start deleted the listing")
	}

	if _, err := env.db.Exec(`UPDATE listing_relist_jobs SET stage = 'discarded' WHERE id = $1`, first.job.ID); err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	env.transport.script(relistSnapshotSteps(610005)...)
	env.server.startRelist(context.Background(), rec, env.sess, env.client, relistTestItem, "", false)
	if answer := decodeRelistAnswer(t, rec); answer.status != http.StatusTooManyRequests || answer.code != "RELIST_TOO_SOON" {
		t.Fatalf("start within a minute = %d %s", answer.status, rec.Body.String())
	}
}

func TestRelistRefusesAnotherMembersListing(t *testing.T) {
	env := newRelistEnv(t, "synthetic-relist-foreign", 610006)
	rec := httptest.NewRecorder()
	env.transport.script(relistStep{
		request: "GET www.vinted.de/api/v2/wardrobe/610006/items", status: 200,
		body: `{"items":[{"id":12,"title":"Other"}],"pagination":{"current_page":1,"total_pages":1}}`,
	})
	env.server.startRelist(context.Background(), rec, env.sess, env.client, relistTestItem, "", false)
	env.transport.done()
	if answer := decodeRelistAnswer(t, rec); answer.status != http.StatusUnprocessableEntity || answer.code != relistCodeNotRelistable {
		t.Fatalf("answer = %d %s", answer.status, rec.Body.String())
	}
	var jobs int
	if err := env.db.QueryRow(`SELECT COUNT(*) FROM listing_relist_jobs WHERE user_id = $1`, env.sess.UserID).Scan(&jobs); err != nil {
		t.Fatal(err)
	}
	if jobs != 0 {
		t.Fatal("a job was stored for another member's listing")
	}
}

func TestRelistRefusesAJobOfAnotherLinkedAccount(t *testing.T) {
	env := newRelistEnv(t, "synthetic-relist-account", 610007)
	answer := env.start(append(relistSnapshotSteps(610007), relistStep{request: relistDeleteRequest, status: 403, body: relistChallengeBody})...)
	env.sess.VintedUserID = 610008
	retried := env.retry(answer.job.ID)
	if retried.job.ErrorCode != relistCodeAccount || retried.job.Stage != session.RelistStageSnapshotted {
		t.Fatalf("retry = %+v", retried)
	}
}

func (e *relistEnv) claimBrowserStep(jobID int64, steps ...relistStep) relistBrowserStep {
	e.t.Helper()
	job, err := e.manager.ClaimRelistJob(context.Background(), e.sess.UserID, jobID)
	if err != nil {
		e.t.Fatalf("claim: %v", err)
	}
	e.transport.script(steps...)
	step := e.server.nextBrowserStep(context.Background(), e.sess, e.client, job)
	e.transport.done()
	return step
}

func (e *relistEnv) report(jobID int64, body string) (int, session.RelistJob) {
	e.t.Helper()
	req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/items/relist/%d/browser/report", jobID), strings.NewReader(body))
	req.SetPathValue("id", fmt.Sprint(jobID))
	req.Header.Set("X-User-ID", e.sess.UserID)
	rec := httptest.NewRecorder()
	e.server.handleRelistBrowserReport(rec, req)
	var answer struct {
		Job session.RelistJob `json:"job"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &answer)
	return rec.Code, answer.Job
}

func (e *relistEnv) startInBrowser() session.RelistJob {
	e.t.Helper()
	e.transport.script(relistSnapshotSteps(e.sess.VintedUserID)...)
	rec := httptest.NewRecorder()
	e.server.startRelist(context.Background(), rec, e.sess, e.client, relistTestItem, "", true)
	e.transport.done()
	answer := decodeRelistAnswer(e.t, rec)
	if answer.status != http.StatusOK {
		e.t.Fatalf("browser start = %d %s", answer.status, rec.Body.String())
	}
	return answer.job
}

func TestBrowserRelistRunsOneReportedStepAtATime(t *testing.T) {
	env := newRelistEnv(t, "synthetic-relist-browser", 620001)
	job := env.startInBrowser()
	if job.Stage != session.RelistStageSnapshotted || job.Running || env.transport.count(relistDeleteRequest) != 0 {
		t.Fatalf("browser start deleted or kept a claim: %+v", job)
	}

	if code, _ := env.report(job.ID, `{"step":"delete","ok":true}`); code != http.StatusConflict {
		t.Fatalf("an unclaimed step was accepted: %d", code)
	}

	step := env.claimBrowserStep(job.ID)
	if step.Step != relistStepDelete || step.SourceItemID != relistTestItem || step.AccountID != 620001 || step.Domain != "www.vinted.de" {
		t.Fatalf("first step = %+v", step)
	}
	if code, _ := env.report(job.ID, `{"step":"create","ok":true,"new_item_id":5}`); code != http.StatusConflict {
		t.Fatalf("a step other than the claimed one was accepted: %d", code)
	}
	code, current := env.report(job.ID, `{"step":"delete","ok":true}`)
	if code != http.StatusOK || current.Stage != session.RelistStageDeleted || current.Running {
		t.Fatalf("delete report = %d %+v", code, current)
	}

	step = env.claimBrowserStep(job.ID)
	if step.Step != relistStepCreate || len(step.Photos) != 2 || string(step.Photos[0].Data) != "synthetic-jpeg-1" || step.Photos[1].ContentType != "image/jpeg" {
		t.Fatalf("create step = %+v", step)
	}
	if step.Item["title"] != "Synthetic jacket" || step.Item["catalog_id"] != int64(1908) {
		t.Fatalf("create item = %v", step.Item)
	}
	if _, ok := step.Item["assigned_photos"]; ok {
		t.Fatal("the item names photos the browser has not uploaded yet")
	}
	code, current = env.report(job.ID, `{"step":"create","ok":false,"error_code":"challenge"}`)
	if code != http.StatusOK || current.Stage != session.RelistStageDeleted || current.ErrorCode != relistCodeChallenge || current.Running {
		t.Fatalf("challenge report = %d %+v", code, current)
	}

	env.claimBrowserStep(job.ID)
	code, current = env.report(job.ID, `{"step":"create","ok":true,"new_item_id":901}`)
	if code != http.StatusOK || current.Stage != session.RelistStageCompleted || current.NewItemID != 901 {
		t.Fatalf("create report = %d %+v", code, current)
	}
	if env.storedPhotos(job.ID) != 0 {
		t.Fatal("photos were kept after the relist completed")
	}
	if step := env.claimBrowserStep(job.ID); step.Step != relistStepDone {
		t.Fatalf("a completed relist offered step %s", step.Step)
	}
}

func TestBrowserRelistLooksForTheListingAfterAnUncertainUpload(t *testing.T) {
	env := newRelistEnv(t, "synthetic-relist-browser-uncertain", 620002)
	job := env.startInBrowser()
	env.claimBrowserStep(job.ID)
	env.report(job.ID, `{"step":"delete","ok":true}`)
	env.claimBrowserStep(job.ID)
	if _, current := env.report(job.ID, `{"step":"create","ok":false,"error_code":"uncertain"}`); current.ErrorCode != relistCodeUncertain {
		t.Fatalf("uncertain report = %+v", current)
	}

	wardrobe := `{"items":[{"id":902,"title":"Synthetic jacket","price":{"amount":"12.50","currency_code":"EUR"}}],"pagination":{"current_page":1,"total_pages":1}}`
	step := env.claimBrowserStep(job.ID, relistStep{request: "GET www.vinted.de/api/v2/wardrobe/620002/items", status: 200, body: wardrobe})
	if step.Step != relistStepDone {
		t.Fatalf("step after uncertain upload = %+v", step)
	}
	current, err := env.manager.RelistJob(context.Background(), env.sess.UserID, job.ID)
	if err != nil || current.Stage != session.RelistStageCompleted || current.NewItemID != 902 || current.Running {
		t.Fatalf("job after uncertain upload = %+v %v", current, err)
	}
	if env.transport.count("POST www.vinted.de/api/v2/photos") != 0 {
		t.Fatal("the service uploaded photos itself")
	}
}

func TestRelistPriceOverrideIsValidatedAndStored(t *testing.T) {
	for value, want := range map[string]string{"": "", " 9.5 ": "9.5", "10": "10", "10.00": "10", "0.99": "0.99"} {
		got, ok := relistPrice(value)
		if !ok || got != want {
			t.Fatalf("relistPrice(%q) = %q %v, want %q", value, got, ok, want)
		}
	}
	for _, value := range []string{"0", "0.00", "-1", "1,50", "1.234", "1e3", "1234567", "abc", "NaN"} {
		if _, ok := relistPrice(value); ok {
			t.Fatalf("relistPrice(%q) was accepted", value)
		}
	}

	env := newRelistEnv(t, "synthetic-relist-price", 620004)
	env.transport.script(relistSnapshotSteps(env.sess.VintedUserID)...)
	rec := httptest.NewRecorder()
	env.server.startRelist(context.Background(), rec, env.sess, env.client, relistTestItem, "9.99", true)
	env.transport.done()
	job := decodeRelistAnswer(t, rec).job
	env.claimBrowserStep(job.ID)
	env.report(job.ID, `{"step":"delete","ok":true}`)
	step := env.claimBrowserStep(job.ID)
	if step.Step != relistStepCreate || fmt.Sprint(step.Item["price"]) != "9.99" {
		t.Fatalf("create step price = %v (%+v)", step.Item["price"], step.Step)
	}
}

func TestBrowserRelistStoresUnknownCodesAsUpstream(t *testing.T) {
	env := newRelistEnv(t, "synthetic-relist-browser-codes", 620003)
	job := env.startInBrowser()
	env.claimBrowserStep(job.ID)
	if _, current := env.report(job.ID, `{"step":"delete","ok":false,"error_code":"<script>"}`); current.ErrorCode != relistCodeUpstream || current.Stage != session.RelistStageSnapshotted {
		t.Fatalf("report = %+v", current)
	}
}
