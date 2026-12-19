package vinted

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime/multipart"
	"net/textproto"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	http "github.com/bogdanfinn/fhttp"
)

// Relisting removes one of the member's own listings and uploads it again.
// The snapshot below is everything needed to recreate it; it is taken and
// stored before anything is deleted.
const (
	MaxRelistPhotos          = 20
	maxRelistPhotoBytes      = 10 * 1024 * 1024
	maxRelistTitleLength     = 200
	maxRelistDescriptionSize = 5000
)

var relistPhotoContentTypes = map[string]string{
	"image/jpeg": "jpg",
	"image/png":  "png",
	"image/webp": "webp",
}

var relistPricePattern = regexp.MustCompile(`^[0-9]{1,7}(\.[0-9]{1,2})?$`)

// ErrListingNotRelistable means the listing cannot be relisted as it stands:
// it belongs to someone else, is sold, reserved, hidden or a draft.
var ErrListingNotRelistable = errors.New("listing cannot be relisted")

// ErrListingNotInWardrobe means the listing is not among the account's
// listings: it is someone else's, or it was deleted. It is also an
// ErrListingNotRelistable.
var ErrListingNotInWardrobe = fmt.Errorf("%w: not in the account's wardrobe", ErrListingNotRelistable)

// RelistSnapshot holds the editable fields of a listing. Optional values Vinted
// returns as arbitrary JSON are kept verbatim so they round-trip unchanged.
type RelistSnapshot struct {
	SourceItemID          int64           `json:"source_item_id"`
	Title                 string          `json:"title"`
	Description           string          `json:"description"`
	BrandID               int64           `json:"brand_id"`
	Brand                 string          `json:"brand"`
	SizeID                int64           `json:"size_id"`
	CatalogID             int64           `json:"catalog_id"`
	StatusID              int64           `json:"status_id"`
	ISBN                  *string         `json:"isbn"`
	IsUnisex              bool            `json:"is_unisex"`
	Price                 string          `json:"price"`
	Currency              string          `json:"currency"`
	PackageSizeID         int64           `json:"package_size_id"`
	ColorIDs              []int64         `json:"color_ids"`
	ItemAttributes        []ItemAttribute `json:"item_attributes"`
	MeasurementLength     json.RawMessage `json:"measurement_length,omitempty"`
	MeasurementWidth      json.RawMessage `json:"measurement_width,omitempty"`
	Manufacturer          json.RawMessage `json:"manufacturer,omitempty"`
	ManufacturerLabelling json.RawMessage `json:"manufacturer_labelling,omitempty"`
	PhotoURLs             []string        `json:"photo_urls"`
}

// RelistPhoto is one stored photo of a snapshot, in listing order.
type RelistPhoto struct {
	ContentType string
	Data        []byte
}

// Validate checks that a snapshot is complete enough to recreate a listing.
func (s *RelistSnapshot) Validate() error {
	switch {
	case s == nil:
		return errors.New("snapshot is missing")
	case s.SourceItemID <= 0:
		return errors.New("snapshot has no source item")
	case strings.TrimSpace(s.Title) == "" || len(s.Title) > maxRelistTitleLength:
		return errors.New("snapshot title is invalid")
	case len(s.Description) > maxRelistDescriptionSize:
		return errors.New("snapshot description is too long")
	case s.CatalogID <= 0:
		return errors.New("snapshot has no category")
	case !relistPricePattern.MatchString(s.Price):
		return errors.New("snapshot price is invalid")
	case len(s.Currency) != 3:
		return errors.New("snapshot currency is invalid")
	case len(s.PhotoURLs) == 0 || len(s.PhotoURLs) > MaxRelistPhotos:
		return errors.New("snapshot photo count is invalid")
	case s.StatusID <= 0 && !hasConditionAttribute(s.ItemAttributes):
		return errors.New("snapshot has no condition")
	}
	return nil
}

func hasConditionAttribute(attributes []ItemAttribute) bool {
	for _, attribute := range attributes {
		if attribute.Code == "condition" && len(attribute.IDs) > 0 {
			return true
		}
	}
	return false
}

// relistItemDetail is the part of the edit form data a relist needs, from
// /api/v2/item_upload/items/{id}. Vinted serves it only for the account's own
// listings. It carries no owner or sale state; the wardrobe check supplies both.
type relistItemDetail struct {
	Item struct {
		ID          int64  `json:"id"`
		Title       string `json:"title"`
		Description string `json:"description"`
		BrandID     int64  `json:"brand_id"`
		Brand       string `json:"brand"`
		BrandDTO    struct {
			Title string `json:"title"`
		} `json:"brand_dto"`
		SizeID                int64           `json:"size_id"`
		CatalogID             int64           `json:"catalog_id"`
		StatusID              int64           `json:"status_id"`
		ISBN                  *string         `json:"isbn"`
		IsUnisex              json.RawMessage `json:"is_unisex"`
		Price                 json.RawMessage `json:"price"`
		Currency              string          `json:"currency"`
		PackageSizeID         int64           `json:"package_size_id"`
		ColorIDs              []int64         `json:"color_ids"`
		Color1ID              int64           `json:"color1_id"`
		Color2ID              int64           `json:"color2_id"`
		ItemAttributes        []ItemAttribute `json:"item_attributes"`
		MeasurementLength     json.RawMessage `json:"measurement_length"`
		MeasurementWidth      json.RawMessage `json:"measurement_width"`
		Manufacturer          json.RawMessage `json:"manufacturer"`
		ManufacturerLabelling json.RawMessage `json:"manufacturer_labelling"`
		IsDraft               bool            `json:"is_draft"`
		Photos                []VintedPhoto   `json:"photos"`
	} `json:"item"`
}

// relistAuthRetry repeats an operation once after a token refresh, and only
// after a definitive authentication failure.
func (c *Client) relistAuthRetry(operation string, run func() error) error {
	err := run()
	if err != nil && shouldAttemptTokenRefresh(err) && c.session.RefreshToken != "" {
		log.Printf("[vinted] %s got %v, attempting token refresh...", operation, err)
		if refreshErr := c.RefreshAccessToken(); refreshErr != nil {
			log.Printf("[vinted] token refresh failed: %v", refreshErr)
			return err
		}
		return run()
	}
	return err
}

// relistWardrobePages bounds the wardrobe scan that confirms a listing is the
// account's own and live: up to this many pages of relistWardrobePageSize.
const (
	relistWardrobePages    = 10
	relistWardrobePageSize = 100
)

// GetRelistSnapshot reads one listing and returns its snapshot. It refuses a
// listing that is not a live listing in accountID's wardrobe.
func (c *Client) GetRelistSnapshot(itemID, accountID int64) (*RelistSnapshot, error) {
	if itemID <= 0 || accountID <= 0 {
		return nil, ErrListingNotRelistable
	}
	listing, err := c.findOwnListing(accountID, relistWardrobePages, func(item *WardrobeItem) bool { return item.ID == itemID })
	if err != nil {
		return nil, err
	}
	if listing == nil {
		return nil, ErrListingNotInWardrobe
	}
	if listing.IsDraft || listing.IsClosed || listing.IsReserved || listing.IsHidden {
		return nil, ErrListingNotRelistable
	}
	var snapshot *RelistSnapshot
	err = c.relistAuthRetry("relist snapshot", func() error {
		var err error
		snapshot, err = c.doGetRelistSnapshot(itemID)
		return err
	})
	return snapshot, err
}

// findOwnListing scans the account's wardrobe, page by page, for the first
// listing that matches. Nil means none of the scanned pages had one.
func (c *Client) findOwnListing(accountID int64, maxPages int, match func(*WardrobeItem) bool) (*WardrobeItem, error) {
	for page := 1; page <= maxPages; page++ {
		wardrobe, err := c.GetWardrobe(accountID, page, relistWardrobePageSize, "relevance")
		if err != nil {
			return nil, err
		}
		for index := range wardrobe.Items {
			if match(&wardrobe.Items[index]) {
				return &wardrobe.Items[index], nil
			}
		}
		if len(wardrobe.Items) < relistWardrobePageSize ||
			(wardrobe.Pagination != nil && page >= wardrobe.Pagination.TotalPages) {
			return nil, nil
		}
	}
	return nil, nil
}

func (c *Client) doGetRelistSnapshot(itemID int64) (*RelistSnapshot, error) {
	if err := c.WarmUp(); err != nil {
		log.Printf("[vinted] warmup failed before relist snapshot: %v", err)
	}
	u := fmt.Sprintf("https://%s/api/v2/item_upload/items/%d", c.session.Domain, itemID)
	req, err := http.NewRequest("GET", u, nil)
	if err != nil {
		return nil, fmt.Errorf("create relist snapshot request: %w", err)
	}
	req.Header = c.apiHeaders()
	req.Header.Set("Referer", fmt.Sprintf("https://%s/items/%d/edit", c.session.Domain, itemID))
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, newTransportError("relist snapshot", err)
	}
	defer resp.Body.Close()
	body, err := readUpstreamBody(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read relist snapshot: %w", err)
	}
	log.Printf("[vinted] GET /api/v2/item_upload/items/%d (relist snapshot) -> %d", itemID, resp.StatusCode)
	if resp.StatusCode != http.StatusOK {
		return nil, withRetryAfter(vintedHTTPError("relist snapshot", resp.StatusCode, string(body)), resp.Header)
	}

	var detail relistItemDetail
	if err := json.Unmarshal(body, &detail); err != nil {
		return nil, errors.New("relist snapshot response is invalid")
	}
	return snapshotFromDetail(&detail, itemID)
}

func snapshotFromDetail(detail *relistItemDetail, itemID int64) (*RelistSnapshot, error) {
	item := detail.Item
	if item.ID != itemID || item.IsDraft {
		return nil, ErrListingNotRelistable
	}
	brand := item.Brand
	if brand == "" {
		brand = item.BrandDTO.Title
	}

	price, currency := relistPrice(item.Price)
	if currency == "" {
		currency = strings.ToUpper(strings.TrimSpace(item.Currency))
	}
	colorIDs := item.ColorIDs
	if len(colorIDs) == 0 {
		for _, id := range []int64{item.Color1ID, item.Color2ID} {
			if id > 0 {
				colorIDs = append(colorIDs, id)
			}
		}
	}
	photoURLs := make([]string, 0, len(item.Photos))
	for _, photo := range item.Photos {
		photoURL := strings.TrimSpace(photo.FullSizeURL)
		if photoURL == "" {
			photoURL = strings.TrimSpace(photo.Url)
		}
		if photoURL != "" {
			photoURLs = append(photoURLs, photoURL)
		}
	}

	snapshot := &RelistSnapshot{
		SourceItemID:          item.ID,
		Title:                 strings.TrimSpace(item.Title),
		Description:           item.Description,
		BrandID:               item.BrandID,
		Brand:                 brand,
		SizeID:                item.SizeID,
		CatalogID:             item.CatalogID,
		StatusID:              item.StatusID,
		ISBN:                  item.ISBN,
		IsUnisex:              relistBool(item.IsUnisex),
		Price:                 price,
		Currency:              currency,
		PackageSizeID:         item.PackageSizeID,
		ColorIDs:              colorIDs,
		ItemAttributes:        item.ItemAttributes,
		MeasurementLength:     relistOptional(item.MeasurementLength),
		MeasurementWidth:      relistOptional(item.MeasurementWidth),
		Manufacturer:          relistOptional(item.Manufacturer),
		ManufacturerLabelling: relistOptional(item.ManufacturerLabelling),
		PhotoURLs:             photoURLs,
	}
	if err := snapshot.Validate(); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrListingNotRelistable, err)
	}
	return snapshot, nil
}

// relistPrice accepts the price as an {amount, currency_code} object, a
// decimal string or a number.
func relistPrice(raw json.RawMessage) (string, string) {
	var object VintedPrice
	if json.Unmarshal(raw, &object) == nil && object.Amount != "" {
		return normalizeRelistPrice(object.Amount), strings.ToUpper(strings.TrimSpace(object.Currency))
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return normalizeRelistPrice(text), ""
	}
	var number json.Number
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if decoder.Decode(&number) == nil {
		return normalizeRelistPrice(number.String()), ""
	}
	return "", ""
}

// NormalizeRelistPrice returns a positive price in the snapshot's form, or
// empty if value is not one.
func NormalizeRelistPrice(value string) string { return normalizeRelistPrice(value) }

func normalizeRelistPrice(value string) string {
	value = strings.TrimSpace(value)
	parsed, err := strconv.ParseFloat(value, 64)
	if err != nil || parsed <= 0 {
		return ""
	}
	return strconv.FormatFloat(parsed, 'f', -1, 64)
}

func relistBool(raw json.RawMessage) bool {
	var value bool
	if json.Unmarshal(raw, &value) == nil {
		return value
	}
	var number int
	return json.Unmarshal(raw, &number) == nil && number == 1
}

func relistOptional(raw json.RawMessage) json.RawMessage {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	return append(json.RawMessage(nil), trimmed...)
}

// isRelistPhotoURL allows only HTTPS photos on Vinted's image hosts, so a
// snapshot can never make the service fetch an arbitrary address.
func isRelistPhotoURL(raw string) bool {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "https" || parsed.Port() != "" || parsed.User != nil {
		return false
	}
	host := strings.ToLower(parsed.Hostname())
	return strings.HasSuffix(host, ".vinted.net")
}

// DownloadRelistPhoto fetches one listing photo from Vinted's image host.
func (c *Client) DownloadRelistPhoto(photoURL string) (*RelistPhoto, error) {
	if !isRelistPhotoURL(photoURL) {
		return nil, errors.New("relist photo URL is not a Vinted image")
	}
	wasFollowing := c.httpClient.GetFollowRedirect()
	c.httpClient.SetFollowRedirect(false)
	defer c.httpClient.SetFollowRedirect(wasFollowing)

	req, err := http.NewRequest("GET", photoURL, nil)
	if err != nil {
		return nil, fmt.Errorf("create relist photo request: %w", err)
	}
	req.Header = http.Header{
		"User-Agent":      {c.userAgent()},
		"Accept":          {"image/avif,image/webp,image/png,image/jpeg,*/*;q=0.8"},
		"Accept-Language": {c.locale() + ",en;q=0.8"},
		"Referer":         {fmt.Sprintf("https://%s/", c.session.Domain)},
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, newTransportError("relist photo download", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64*1024))
		return nil, &UpstreamHTTPError{Operation: "relist photo download", StatusCode: resp.StatusCode}
	}
	contentType := strings.ToLower(strings.TrimSpace(strings.SplitN(resp.Header.Get("Content-Type"), ";", 2)[0]))
	if _, ok := relistPhotoContentTypes[contentType]; !ok {
		return nil, errors.New("relist photo has an unsupported content type")
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxRelistPhotoBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read relist photo: %w", err)
	}
	if len(data) == 0 || len(data) > maxRelistPhotoBytes {
		return nil, errors.New("relist photo size is invalid")
	}
	return &RelistPhoto{ContentType: contentType, Data: data}, nil
}

// DeleteListing removes the member's listing. A listing that is already gone
// counts as deleted, so a repeat after an uncertain outcome is safe.
func (c *Client) DeleteListing(itemID int64) error {
	if itemID <= 0 {
		return errors.New("item id is required")
	}
	return c.relistAuthRetry("delete listing", func() error { return c.doDeleteListing(itemID) })
}

func (c *Client) doDeleteListing(itemID int64) error {
	if err := c.WarmUp(); err != nil {
		log.Printf("[vinted] warmup failed before delete listing: %v", err)
	}
	u := fmt.Sprintf("https://%s/api/v2/items/%d/delete", c.session.Domain, itemID)
	req, err := http.NewRequest("POST", u, strings.NewReader("{}"))
	if err != nil {
		return fmt.Errorf("create delete listing request: %w", err)
	}
	req.Header = c.apiHeadersWithBody()
	req.Header.Set("Referer", fmt.Sprintf("https://%s/items/%d", c.session.Domain, itemID))
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return newTransportError("delete listing", err)
	}
	defer resp.Body.Close()
	body, _ := readUpstreamBody(resp.Body)
	log.Printf("[vinted] POST /api/v2/items/%d/delete -> %d", itemID, resp.StatusCode)
	switch {
	case resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusNoContent:
		return nil
	case resp.StatusCode == http.StatusNotFound && isVintedAPIError(string(body)):
		return nil
	}
	return withRetryAfter(vintedHTTPError("delete listing", resp.StatusCode, string(body)), resp.Header)
}

// CreateListing uploads the photos and creates a new listing from snapshot.
// It returns the id of the new listing.
func (c *Client) CreateListing(snapshot *RelistSnapshot, photos []RelistPhoto) (int64, error) {
	if err := snapshot.Validate(); err != nil {
		return 0, err
	}
	if len(photos) == 0 || len(photos) > MaxRelistPhotos {
		return 0, errors.New("relist photo count is invalid")
	}
	var itemID int64
	err := c.relistAuthRetry("create listing", func() error {
		var err error
		itemID, err = c.doCreateListing(snapshot, photos)
		return err
	})
	return itemID, err
}

func (c *Client) doCreateListing(snapshot *RelistSnapshot, photos []RelistPhoto) (int64, error) {
	if err := c.WarmUp(); err != nil {
		log.Printf("[vinted] warmup failed before create listing: %v", err)
	}
	// The new-listing page would assign this id, but a linked session only
	// authenticates API calls: Vinted answers that page with its sign-up page,
	// whose cookies would sign the client out. The id is a plain UUID v4.
	uploadSessionID := newRelistUUID()
	assigned := make([]map[string]int64, 0, len(photos))
	for index := range photos {
		photoID, err := c.uploadListingPhoto(&photos[index], index)
		if err != nil {
			return 0, err
		}
		assigned = append(assigned, map[string]int64{"id": photoID, "orientation": 0})
	}

	payload := map[string]interface{}{
		"item":              relistItemPayload(snapshot, assigned),
		"feedback_id":       nil,
		"push_up":           false,
		"parcel":            nil,
		"upload_session_id": uploadSessionID,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return 0, fmt.Errorf("encode listing: %w", err)
	}
	req, err := http.NewRequest("POST", fmt.Sprintf("https://%s/api/v2/item_upload/items", c.session.Domain), bytes.NewReader(body))
	if err != nil {
		return 0, fmt.Errorf("create listing request: %w", err)
	}
	req.Header = c.apiHeadersWithBody()
	req.Header.Set("Referer", fmt.Sprintf("https://%s/items/new", c.session.Domain))
	req.Header.Set("X-Upload-Form", "true")
	req.Header.Set("X-Enable-Dynamic-Attribute-Condition", "true")
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return 0, newTransportError("create listing", err)
	}
	defer resp.Body.Close()
	respBody, err := readUpstreamBody(resp.Body)
	if err != nil {
		return 0, fmt.Errorf("read create listing response: %w", err)
	}
	log.Printf("[vinted] POST /api/v2/item_upload/items -> %d", resp.StatusCode)
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		return 0, withRetryAfter(vintedHTTPError("create listing", resp.StatusCode, string(respBody)), resp.Header)
	}
	var parsed struct {
		Item struct {
			ID int64 `json:"id"`
		} `json:"item"`
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(respBody, &parsed); err != nil {
		return 0, &RelistOutcomeUnknownError{Step: "create listing"}
	}
	if parsed.Item.ID > 0 {
		return parsed.Item.ID, nil
	}
	if parsed.ID > 0 {
		return parsed.ID, nil
	}
	return 0, &RelistOutcomeUnknownError{Step: "create listing"}
}

// RelistOutcomeUnknownError means Vinted accepted a create request but its
// answer did not name the new listing. It may exist.
type RelistOutcomeUnknownError struct {
	Step string
}

func (e *RelistOutcomeUnknownError) Error() string {
	return e.Step + " outcome is unknown"
}

func relistItemPayload(snapshot *RelistSnapshot, assigned []map[string]int64) map[string]interface{} {
	item := map[string]interface{}{
		"id":                     nil,
		"currency":               snapshot.Currency,
		"temp_uuid":              newRelistUUID(),
		"title":                  snapshot.Title,
		"description":            snapshot.Description,
		"brand_id":               nullableID(snapshot.BrandID),
		"brand":                  snapshot.Brand,
		"size_id":                nullableID(snapshot.SizeID),
		"catalog_id":             snapshot.CatalogID,
		"isbn":                   snapshot.ISBN,
		"is_unisex":              snapshot.IsUnisex,
		"price":                  json.Number(snapshot.Price),
		"package_size_id":        nullableID(snapshot.PackageSizeID),
		"shipment_prices":        map[string]interface{}{"domestic": nil, "international": nil},
		"color_ids":              nonNilIDs(snapshot.ColorIDs),
		"assigned_photos":        assigned,
		"measurement_length":     rawOrNil(snapshot.MeasurementLength),
		"measurement_width":      rawOrNil(snapshot.MeasurementWidth),
		"item_attributes":        relistAttributes(snapshot),
		"manufacturer":           rawOrNil(snapshot.Manufacturer),
		"manufacturer_labelling": rawOrNil(snapshot.ManufacturerLabelling),
	}
	if snapshot.StatusID > 0 {
		item["status_id"] = snapshot.StatusID
	}
	return item
}

// RelistBrowserItem is the listing a browser uploads for snapshot. The browser
// adds assigned_photos once it has uploaded the photos.
func RelistBrowserItem(snapshot *RelistSnapshot) map[string]interface{} {
	item := relistItemPayload(snapshot, nil)
	delete(item, "assigned_photos")
	return item
}

func relistAttributes(snapshot *RelistSnapshot) []ItemAttribute {
	attributes := make([]ItemAttribute, 0, len(snapshot.ItemAttributes)+1)
	for _, attribute := range snapshot.ItemAttributes {
		if strings.TrimSpace(attribute.Code) != "" && len(attribute.IDs) > 0 {
			attributes = append(attributes, attribute)
		}
	}
	if !hasConditionAttribute(attributes) && snapshot.StatusID > 0 {
		attributes = append(attributes, ItemAttribute{Code: "condition", IDs: []int64{snapshot.StatusID}})
	}
	return attributes
}

func nullableID(id int64) interface{} {
	if id <= 0 {
		return nil
	}
	return id
}

func nonNilIDs(ids []int64) []int64 {
	if ids == nil {
		return []int64{}
	}
	return ids
}

func rawOrNil(raw json.RawMessage) interface{} {
	if len(raw) == 0 {
		return nil
	}
	return raw
}

func (c *Client) uploadListingPhoto(photo *RelistPhoto, index int) (int64, error) {
	extension, ok := relistPhotoContentTypes[photo.ContentType]
	if !ok || len(photo.Data) == 0 || len(photo.Data) > maxRelistPhotoBytes {
		return 0, errors.New("relist photo is invalid")
	}
	var buffer bytes.Buffer
	writer := multipart.NewWriter(&buffer)
	_ = writer.WriteField("photo[type]", "item")
	_ = writer.WriteField("photo[temp_uuid]", newRelistUUID())
	header := textproto.MIMEHeader{}
	header.Set("Content-Disposition", fmt.Sprintf(`form-data; name="photo[file]"; filename="photo-%d.%s"`, index+1, extension))
	header.Set("Content-Type", photo.ContentType)
	part, err := writer.CreatePart(header)
	if err != nil {
		return 0, fmt.Errorf("encode relist photo: %w", err)
	}
	if _, err := part.Write(photo.Data); err != nil {
		return 0, fmt.Errorf("encode relist photo: %w", err)
	}
	if err := writer.Close(); err != nil {
		return 0, fmt.Errorf("encode relist photo: %w", err)
	}

	req, err := http.NewRequest("POST", fmt.Sprintf("https://%s/api/v2/photos", c.session.Domain), &buffer)
	if err != nil {
		return 0, fmt.Errorf("create photo upload request: %w", err)
	}
	req.Header = c.apiHeaders()
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set("Referer", fmt.Sprintf("https://%s/items/new", c.session.Domain))
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return 0, newTransportError("upload photo", err)
	}
	defer resp.Body.Close()
	body, err := readUpstreamBody(resp.Body)
	if err != nil {
		return 0, fmt.Errorf("read photo upload response: %w", err)
	}
	log.Printf("[vinted] POST /api/v2/photos -> %d", resp.StatusCode)
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		return 0, withRetryAfter(vintedHTTPError("upload photo", resp.StatusCode, string(body)), resp.Header)
	}
	var parsed struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil || parsed.ID <= 0 {
		return 0, errors.New("photo upload response did not name the photo")
	}
	return parsed.ID, nil
}

// FindRecreatedListing looks for a listing created after an uncertain create
// request: a live listing of the account, other than the original, with the
// snapshot's title and price. Zero means none was found.
func (c *Client) FindRecreatedListing(accountID int64, snapshot *RelistSnapshot) (int64, error) {
	listing, err := c.findOwnListing(accountID, 2, func(item *WardrobeItem) bool {
		return item.ID != snapshot.SourceItemID && !item.IsDraft && !item.IsClosed &&
			strings.TrimSpace(item.Title) == snapshot.Title &&
			normalizeRelistPrice(item.Price.Amount) == snapshot.Price
	})
	if err != nil || listing == nil {
		return 0, err
	}
	return listing.ID, nil
}

func newRelistUUID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	h := hex.EncodeToString(b[:])
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}
