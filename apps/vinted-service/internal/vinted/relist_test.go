package vinted

import (
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"strings"
	"testing"

	http "github.com/bogdanfinn/fhttp"
)

// Every listing, account and photo below is synthetic. No request leaves the
// process: the fake transport answers from a script.

const (
	relistAccount = int64(4242)
	relistItem    = int64(9001)
)

func relistDetailJSON(mutate func(item map[string]interface{})) string {
	item := map[string]interface{}{
		"id":                 relistItem,
		"title":              "Synthetic jacket",
		"description":        "Synthetic description",
		"brand_id":           14,
		"brand":              "Synthetic brand",
		"size_id":            103,
		"catalog_id":         1908,
		"status_id":          3,
		"is_unisex":          0,
		"price":              map[string]interface{}{"amount": "12.50", "currency_code": "EUR"},
		"package_size_id":    1,
		"color_ids":          []int64{1, 10},
		"item_attributes":    []map[string]interface{}{{"code": "condition", "ids": []int64{3}}},
		"measurement_length": nil,
		"photos": []map[string]interface{}{
			{"url": "https://images1.vinted.net/t/synthetic-1/f800/a.jpeg", "full_size_url": "https://images1.vinted.net/tc/synthetic-1/a.jpeg"},
			{"url": "https://images1.vinted.net/t/synthetic-2/f800/b.jpeg"},
		},
	}
	if mutate != nil {
		mutate(item)
	}
	body, _ := json.Marshal(map[string]interface{}{"item": item})
	return string(body)
}

// relistWardrobeJSON is the account's wardrobe page holding the listing.
func relistWardrobeJSON(flags string) string {
	return `{"items":[{"id":12,"title":"Other"},{"id":9001,"title":"Synthetic jacket"` + flags + `}],"pagination":{"current_page":1,"total_pages":1}}`
}

func relistTestClient(results ...fakeHTTPResult) (*Client, *fakeVintedHTTPClient) {
	client, transport := testClient(results...)
	client.session.Domain = "www.vinted.de"
	client.warmedUp = true
	return client, transport
}

func TestGetRelistSnapshotCopiesTheEditableFields(t *testing.T) {
	client, transport := relistTestClient(
		fakeHTTPResult{status: 200, body: relistWardrobeJSON("")},
		fakeHTTPResult{status: 200, body: relistDetailJSON(nil)},
	)
	snapshot, err := client.GetRelistSnapshot(relistItem, relistAccount)
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if got := transport.requests[0].URL.Path; got != "/api/v2/wardrobe/4242/items" {
		t.Fatalf("ownership check requested %s", got)
	}
	if got := transport.requests[1].URL.Path; got != "/api/v2/item_upload/items/9001" {
		t.Fatalf("snapshot requested %s", got)
	}
	if snapshot.Title != "Synthetic jacket" || snapshot.Price != "12.5" || snapshot.Currency != "EUR" ||
		snapshot.CatalogID != 1908 || snapshot.StatusID != 3 || snapshot.IsUnisex || len(snapshot.ColorIDs) != 2 {
		t.Fatalf("unexpected snapshot: %+v", snapshot)
	}
	want := []string{"https://images1.vinted.net/tc/synthetic-1/a.jpeg", "https://images1.vinted.net/t/synthetic-2/f800/b.jpeg"}
	if strings.Join(snapshot.PhotoURLs, " ") != strings.Join(want, " ") {
		t.Fatalf("photo URLs = %v", snapshot.PhotoURLs)
	}
	if snapshot.MeasurementLength != nil {
		t.Fatalf("null optional field was kept: %s", snapshot.MeasurementLength)
	}
}

func TestGetRelistSnapshotRefusesListingsThatCannotBeRelisted(t *testing.T) {
	wardrobeCases := map[string]string{
		"another member's listing": `{"items":[{"id":12,"title":"Other"}],"pagination":{"current_page":1,"total_pages":1}}`,
		"reserved":                 relistWardrobeJSON(`,"is_reserved":true`),
		"sold":                     relistWardrobeJSON(`,"is_closed":true`),
		"hidden":                   relistWardrobeJSON(`,"is_hidden":true`),
		"draft":                    relistWardrobeJSON(`,"is_draft":true`),
	}
	for name, wardrobe := range wardrobeCases {
		t.Run(name, func(t *testing.T) {
			client, transport := relistTestClient(fakeHTTPResult{status: 200, body: wardrobe})
			if _, err := client.GetRelistSnapshot(relistItem, relistAccount); !errors.Is(err, ErrListingNotRelistable) {
				t.Fatalf("err = %v, want ErrListingNotRelistable", err)
			}
			if len(transport.requests) != 1 {
				t.Fatalf("read the listing after the wardrobe refused it: %d requests", len(transport.requests))
			}
		})
	}

	detailCases := map[string]func(map[string]interface{}){
		"another id": func(item map[string]interface{}) { item["id"] = 7 },
		"draft":      func(item map[string]interface{}) { item["is_draft"] = true },
		"no photos":  func(item map[string]interface{}) { item["photos"] = []interface{}{} },
		"no condition": func(item map[string]interface{}) {
			delete(item, "status_id")
			delete(item, "item_attributes")
		},
	}
	for name, mutate := range detailCases {
		t.Run(name, func(t *testing.T) {
			client, _ := relistTestClient(
				fakeHTTPResult{status: 200, body: relistWardrobeJSON("")},
				fakeHTTPResult{status: 200, body: relistDetailJSON(mutate)},
			)
			if _, err := client.GetRelistSnapshot(relistItem, relistAccount); !errors.Is(err, ErrListingNotRelistable) {
				t.Fatalf("err = %v, want ErrListingNotRelistable", err)
			}
		})
	}
}

func TestGetRelistSnapshotReadsTheEditFormShape(t *testing.T) {
	// The edit form data has no status_id, color_ids or brand: condition and
	// size are item attributes, colors are color1_id/color2_id.
	client, _ := relistTestClient(
		fakeHTTPResult{status: 200, body: relistWardrobeJSON("")},
		fakeHTTPResult{status: 200, body: relistDetailJSON(func(item map[string]interface{}) {
			delete(item, "status_id")
			delete(item, "color_ids")
			delete(item, "brand")
			delete(item, "size_id")
			item["brand_dto"] = map[string]interface{}{"id": 14, "title": "Synthetic brand"}
			item["color1_id"] = 1
			item["color2_id"] = 10
			item["item_attributes"] = []map[string]interface{}{{"code": "condition", "ids": []int64{3}}, {"code": "size", "ids": []int64{207}}}
		})},
	)
	snapshot, err := client.GetRelistSnapshot(relistItem, relistAccount)
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if snapshot.Brand != "Synthetic brand" || len(snapshot.ColorIDs) != 2 || snapshot.ColorIDs[1] != 10 || len(snapshot.ItemAttributes) != 2 {
		t.Fatalf("unexpected snapshot: %+v", snapshot)
	}
	attributes := relistAttributes(snapshot)
	if len(attributes) != 2 || attributes[1].Code != "size" || attributes[1].IDs[0] != 207 {
		t.Fatalf("attributes sent = %+v", attributes)
	}
}

func TestGetRelistSnapshotReportsAChallenge(t *testing.T) {
	client, _ := relistTestClient(fakeHTTPResult{status: 403, body: `{"url":"https://geo.captcha-delivery.com/captcha/?x=synthetic"}`})
	_, err := client.GetRelistSnapshot(relistItem, relistAccount)
	var challenge *DataDomeChallengeError
	if !errors.As(err, &challenge) {
		t.Fatalf("err = %v, want a challenge", err)
	}
}

func TestRelistPriceAcceptsEveryShape(t *testing.T) {
	cases := map[string][2]string{
		`{"amount":"8.00","currency_code":"GBP"}`: {"8", "GBP"},
		`"15.9"`: {"15.9", ""},
		`7.25`:   {"7.25", ""},
		`"free"`: {"", ""},
		`0`:      {"", ""},
	}
	for raw, want := range cases {
		price, currency := relistPrice(json.RawMessage(raw))
		if price != want[0] || currency != want[1] {
			t.Errorf("relistPrice(%s) = %q %q, want %q %q", raw, price, currency, want[0], want[1])
		}
	}
}

func TestRelistPhotoURLsStayOnVintedImageHosts(t *testing.T) {
	allowed := []string{"https://images1.vinted.net/t/a.jpeg", "https://images.vinted.net/x.webp"}
	refused := []string{
		"http://images1.vinted.net/t/a.jpeg",
		"https://vinted.net.example.com/a.jpeg",
		"https://images1.vinted.net:8443/a.jpeg",
		"https://user:pass@images1.vinted.net/a.jpeg",
		"https://127.0.0.1/a.jpeg",
		"https://www.vinted.de/a.jpeg",
		"not a url",
	}
	for _, raw := range allowed {
		if !isRelistPhotoURL(raw) {
			t.Errorf("%s was refused", raw)
		}
	}
	for _, raw := range refused {
		if isRelistPhotoURL(raw) {
			t.Errorf("%s was allowed", raw)
		}
	}
}

func TestDownloadRelistPhotoChecksTypeAndRedirects(t *testing.T) {
	client, transport := relistTestClient(fakeHTTPResult{status: 200, body: "jpeg-bytes", headers: http.Header{"Content-Type": {"image/jpeg"}}})
	photo, err := client.DownloadRelistPhoto("https://images1.vinted.net/t/a.jpeg")
	if err != nil || photo.ContentType != "image/jpeg" || string(photo.Data) != "jpeg-bytes" {
		t.Fatalf("photo = %+v, err = %v", photo, err)
	}
	if !transport.followRedirect {
		t.Fatal("redirect setting was not restored")
	}

	client, _ = relistTestClient(fakeHTTPResult{status: 200, body: "<html>", headers: http.Header{"Content-Type": {"text/html"}}})
	if _, err := client.DownloadRelistPhoto("https://images1.vinted.net/t/a.jpeg"); err == nil {
		t.Fatal("an HTML answer was accepted as a photo")
	}
	client, _ = relistTestClient(fakeHTTPResult{status: 302, headers: http.Header{"Location": {"https://example.com/"}}})
	if _, err := client.DownloadRelistPhoto("https://images1.vinted.net/t/a.jpeg"); err == nil {
		t.Fatal("a redirect was accepted as a photo")
	}
	client, transport = relistTestClient()
	if _, err := client.DownloadRelistPhoto("https://example.com/a.jpeg"); err == nil || len(transport.requests) != 0 {
		t.Fatal("a foreign photo URL was requested")
	}
}

func TestDeleteListingTreatsAGoneListingAsDeleted(t *testing.T) {
	client, transport := relistTestClient(fakeHTTPResult{status: 200, body: `{"code":0}`})
	if err := client.DeleteListing(relistItem); err != nil {
		t.Fatalf("delete: %v", err)
	}
	request := transport.requests[0]
	if request.Method != "POST" || request.URL.Path != "/api/v2/items/9001/delete" {
		t.Fatalf("sent %s %s", request.Method, request.URL.Path)
	}

	client, _ = relistTestClient(fakeHTTPResult{status: 404, body: `{"code":104,"message_code":"not_found"}`})
	if err := client.DeleteListing(relistItem); err != nil {
		t.Fatalf("an already deleted listing failed: %v", err)
	}

	client, _ = relistTestClient(fakeHTTPResult{status: 404, body: `<html>not found</html>`})
	if err := client.DeleteListing(relistItem); err == nil {
		t.Fatal("an HTML 404 counted as deleted")
	}

	client, _ = relistTestClient(fakeHTTPResult{status: 403, body: `<html><iframe src="https://geo.captcha-delivery.com/captcha/"></iframe></html>`})
	var challenge *DataDomeChallengeError
	if err := client.DeleteListing(relistItem); !errors.As(err, &challenge) {
		t.Fatalf("err = %v, want a challenge", err)
	}
}

func relistSnapshotFixture() *RelistSnapshot {
	return &RelistSnapshot{
		SourceItemID: relistItem, Title: "Synthetic jacket", Description: "Synthetic description",
		BrandID: 14, Brand: "Synthetic brand", SizeID: 103, CatalogID: 1908, StatusID: 3,
		Price: "12.5", Currency: "EUR", PackageSizeID: 1, ColorIDs: []int64{1, 10},
		Manufacturer: json.RawMessage(`"Synthetic maker"`),
		PhotoURLs:    []string{"https://images1.vinted.net/a.jpeg", "https://images1.vinted.net/b.jpeg"},
	}
}

var relistPhotosFixture = []RelistPhoto{
	{ContentType: "image/jpeg", Data: []byte("first")},
	{ContentType: "image/webp", Data: []byte("second")},
}

var uuidV4 = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

func TestCreateListingUploadsPhotosThenTheListing(t *testing.T) {
	client, transport := relistTestClient(
		fakeHTTPResult{status: 200, body: `{"id":501}`},
		fakeHTTPResult{status: 200, body: `{"id":502}`},
		fakeHTTPResult{status: 200, body: `{"item":{"id":777}}`},
	)
	newID, err := client.CreateListing(relistSnapshotFixture(), relistPhotosFixture)
	if err != nil || newID != 777 {
		t.Fatalf("newID = %d, err = %v", newID, err)
	}
	var paths []string
	for _, request := range transport.requests {
		paths = append(paths, request.Method+" "+request.URL.Path)
	}
	want := "POST /api/v2/photos|POST /api/v2/photos|POST /api/v2/item_upload/items"
	if strings.Join(paths, "|") != want {
		t.Fatalf("requests = %v", paths)
	}
	if !strings.HasPrefix(transport.requests[0].Header.Get("Content-Type"), "multipart/form-data") {
		t.Fatal("photo upload is not multipart")
	}

	body, _ := io.ReadAll(transport.requests[2].Body)
	var payload struct {
		UploadSessionID string `json:"upload_session_id"`
		Item            struct {
			Title          string             `json:"title"`
			Price          json.Number        `json:"price"`
			Currency       string             `json:"currency"`
			CatalogID      int64              `json:"catalog_id"`
			StatusID       int64              `json:"status_id"`
			AssignedPhotos []map[string]int64 `json:"assigned_photos"`
			ItemAttributes []ItemAttribute    `json:"item_attributes"`
			Manufacturer   string             `json:"manufacturer"`
			ColorIDs       []int64            `json:"color_ids"`
		} `json:"item"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("payload: %v (%s)", err, body)
	}
	item := payload.Item
	if !uuidV4.MatchString(payload.UploadSessionID) || item.Title != "Synthetic jacket" || item.Price.String() != "12.5" ||
		item.Currency != "EUR" || item.CatalogID != 1908 || item.StatusID != 3 || item.Manufacturer != "Synthetic maker" {
		t.Fatalf("unexpected payload: %s", body)
	}
	if len(item.AssignedPhotos) != 2 || item.AssignedPhotos[0]["id"] != 501 || item.AssignedPhotos[1]["id"] != 502 {
		t.Fatalf("assigned photos = %v", item.AssignedPhotos)
	}
	if len(item.ItemAttributes) != 1 || item.ItemAttributes[0].Code != "condition" || item.ItemAttributes[0].IDs[0] != 3 {
		t.Fatalf("item attributes = %v", item.ItemAttributes)
	}
}

func TestCreateListingStopsAtAChallenge(t *testing.T) {
	client, transport := relistTestClient(
		fakeHTTPResult{status: 403, body: `{"url":"https://geo.captcha-delivery.com/captcha/?x=synthetic"}`},
	)
	_, err := client.CreateListing(relistSnapshotFixture(), relistPhotosFixture)
	var challenge *DataDomeChallengeError
	if !errors.As(err, &challenge) {
		t.Fatalf("err = %v, want a challenge", err)
	}
	if len(transport.requests) != 1 {
		t.Fatalf("sent %d requests after a challenge", len(transport.requests))
	}
}

func TestCreateListingWithoutAnAnswerIsUncertain(t *testing.T) {
	client, _ := relistTestClient(
		fakeHTTPResult{status: 200, body: `{"id":501}`},
		fakeHTTPResult{status: 200, body: `{"id":502}`},
		fakeHTTPResult{err: errors.New("synthetic connection reset")},
	)
	_, err := client.CreateListing(relistSnapshotFixture(), relistPhotosFixture)
	var transport *TransportError
	if !errors.As(err, &transport) || transport.BeforeSend {
		t.Fatalf("err = %v, want a transport error after sending", err)
	}

	client, _ = relistTestClient(
		fakeHTTPResult{status: 200, body: `{"id":501}`},
		fakeHTTPResult{status: 200, body: `{"id":502}`},
		fakeHTTPResult{status: 200, body: `{"code":0}`},
	)
	var unknown *RelistOutcomeUnknownError
	if _, err := client.CreateListing(relistSnapshotFixture(), relistPhotosFixture); !errors.As(err, &unknown) {
		t.Fatalf("err = %v, want an unknown outcome", err)
	}
}

func TestFindRecreatedListingMatchesTitleAndPrice(t *testing.T) {
	wardrobe := `{"items":[
		{"id":9001,"title":"Synthetic jacket","price":{"amount":"12.5","currency_code":"EUR"}},
		{"id":800,"title":"Synthetic jacket","price":{"amount":"13.00","currency_code":"EUR"}},
		{"id":801,"title":"Synthetic jacket","price":{"amount":"12.50","currency_code":"EUR"}}]}`
	client, transport := relistTestClient(fakeHTTPResult{status: 200, body: wardrobe})
	newID, err := client.FindRecreatedListing(relistAccount, relistSnapshotFixture())
	if err != nil || newID != 801 {
		t.Fatalf("newID = %d, err = %v", newID, err)
	}
	if path := transport.requests[0].URL.Path; path != "/api/v2/wardrobe/4242/items" {
		t.Fatalf("requested %s", path)
	}
}
