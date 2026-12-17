package vinted

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	http "github.com/bogdanfinn/fhttp"
)

// Vinted retired /api/v2/inbox and /api/v2/conversations/<id> for reading in
// December 2026. The web app now reads and answers conversations through
// https://api.<market>/messaging/main/... with string UUID conversation ids.
// This file maps that API to the stable contract vinted-service returns to
// the control center. Message content is mapped in memory and never logged.

const (
	messagingAPIBasePath      = "/messaging/main"
	maxMessagingResponseBytes = 2 * 1024 * 1024
	defaultInboxPerPage       = 20
	maxInboxPerPage           = 100
	maxMessagePhotos          = 10
)

var (
	conversationUUIDPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

	// ErrInvalidConversationID is returned before any request is built for an
	// id that is not a conversation UUID.
	ErrInvalidConversationID = errors.New("invalid conversation id")
)

// ValidConversationID reports whether id is a Vinted messaging conversation
// UUID. Only such ids are ever placed in a request path.
func ValidConversationID(id string) bool {
	return conversationUUIDPattern.MatchString(id)
}

// messagingAPIHost is the host the marketplace web app calls for messaging.
// It is derived only from an allowlisted marketplace domain, so session
// credentials can never be attached to a host Vinted does not own.
func messagingAPIHost(domain string) (string, error) {
	if !IsSupportedAccountDomain(domain) {
		return "", errors.New("unsupported Vinted domain")
	}
	return filterServiceHost(domain), nil
}

// coreAPIHost is the host the marketplace web app now sends core account API
// calls to (transactions, offers, checkout build): core.<market>. It is
// derived only from an allowlisted marketplace domain. The US site keeps its
// www label on the API host (api.www.vinted.com); its core host was not
// observed, so US core calls stay on the marketplace host, where they were
// served before.
func coreAPIHost(domain string) (string, error) {
	if !IsSupportedAccountDomain(domain) {
		return "", errors.New("unsupported Vinted domain")
	}
	base := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(domain)), "www.")
	if base == "vinted.com" {
		return "www.vinted.com", nil
	}
	return "core." + base, nil
}

// InboxUserPhoto, InboxUser, InboxItemPhoto, InboxConversation and
// InboxResponse are the service contract for GET /api/messages/inbox.
type InboxUserPhoto struct {
	URL string `json:"url"`
}

type InboxUser struct {
	ID    int64           `json:"id,omitempty"`
	Login string          `json:"login"`
	Photo *InboxUserPhoto `json:"photo,omitempty"`
}

type InboxItemPhoto struct {
	URL string `json:"url"`
}

type InboxConversation struct {
	ID           string           `json:"id"`
	ItemCount    int              `json:"item_count"`
	Description  string           `json:"description"`
	Unread       bool             `json:"unread"`
	UpdatedAt    string           `json:"updated_at"`
	OppositeUser InboxUser        `json:"opposite_user"`
	ItemPhotos   []InboxItemPhoto `json:"item_photos"`
}

// InboxPagination reports whether Vinted has older conversations and the
// opaque cursor that loads them. NextCursor is set only with HasNext and only
// when it passes ValidInboxCursor.
type InboxPagination struct {
	HasNext    bool   `json:"has_next"`
	NextCursor string `json:"next_cursor,omitempty"`
	PerPage    int    `json:"per_page"`
}

const maxInboxCursorLength = 512

var inboxCursorPattern = regexp.MustCompile(`^[A-Za-z0-9+/=._-]{1,512}$`)

// ValidInboxCursor reports whether cursor is an opaque inbox cursor of a
// conservative shape: bounded base64/base64url text with = . - _ only.
func ValidInboxCursor(cursor string) bool {
	return len(cursor) <= maxInboxCursorLength && inboxCursorPattern.MatchString(cursor)
}

// ErrInvalidInboxCursor is returned before any request for a malformed cursor.
var ErrInvalidInboxCursor = errors.New("invalid inbox cursor")

type InboxResponse struct {
	Conversations []InboxConversation `json:"conversations"`
	Pagination    InboxPagination     `json:"pagination"`
}

// ConversationDetail is the service contract for
// GET /api/messages/conversations/{id}.
type ConversationDetail struct {
	Conversation    ConversationSummary   `json:"conversation"`
	Messages        []ConversationMessage `json:"messages"`
	HasMoreMessages bool                  `json:"has_more_messages"`
	CurrentUserID   int64                 `json:"current_user_id"`
}

type ConversationSummary struct {
	ID string `json:"id"`
	// LegacyID is Vinted's former numeric conversation id (core_id_deprecated).
	LegacyID     int64      `json:"legacy_id,omitempty"`
	AllowReply   bool       `json:"allow_reply"`
	OppositeUser *InboxUser `json:"opposite_user,omitempty"`
}

const (
	MessageKindMessage = "message"
	MessageKindOffer   = "offer"
	MessageKindStatus  = "status"
)

type ConversationMessage struct {
	ID        string             `json:"id"`
	Kind      string             `json:"kind"`
	Body      string             `json:"body"`
	UserID    int64              `json:"user_id,omitempty"`
	CreatedAt string             `json:"created_at,omitempty"`
	IsSystem  bool               `json:"is_system"`
	IsHidden  bool               `json:"is_hidden,omitempty"`
	Photos    []InboxItemPhoto   `json:"photos,omitempty"`
	Offer     *ConversationOffer `json:"offer,omitempty"`
}

type ConversationOffer struct {
	Price         string `json:"price,omitempty"`
	OriginalPrice string `json:"original_price,omitempty"`
	Status        string `json:"status,omitempty"`
	StatusTitle   string `json:"status_title,omitempty"`
	Title         string `json:"title,omitempty"`
}

// Upstream shapes. Only field names were observed, not value types, so leaf
// values are decoded leniently from json.RawMessage.

type messagingUser struct {
	Type string `json:"type"`
	Data struct {
		ID        json.RawMessage `json:"id"`
		LoginName json.RawMessage `json:"login_name"`
		Photo     json.RawMessage `json:"photo"`
	} `json:"data"`
}

type messagingInboxPayload struct {
	Conversations []struct {
		ID        json.RawMessage `json:"id"`
		CreatedAt json.RawMessage `json:"created_at"`
		IsUnread  json.RawMessage `json:"is_unread_by_current_user"`
		Data      struct {
			InventoryItems []struct {
				Title  json.RawMessage `json:"title"`
				Photos json.RawMessage `json:"photos"`
			} `json:"inventory_items"`
		} `json:"data"`
		LastMessage *struct {
			CreatedAt json.RawMessage `json:"created_at"`
			Data      struct {
				Content  json.RawMessage `json:"content"`
				IsHidden json.RawMessage `json:"is_message_content_hidden"`
			} `json:"data"`
		} `json:"last_message"`
		OppositeUsers []messagingUser `json:"opposite_users"`
	} `json:"conversations"`
	Pagination struct {
		HasNext    json.RawMessage `json:"has_next"`
		NextCursor json.RawMessage `json:"next_cursor"`
	} `json:"pagination"`
}

type messagingConversationPayload struct {
	ID               json.RawMessage `json:"id"`
	CoreIDDeprecated json.RawMessage `json:"core_id_deprecated"`
	AllowReply       json.RawMessage `json:"allow_reply"`
	OppositeUsers    []messagingUser `json:"opposite_users"`
	Messages         []struct {
		ID          json.RawMessage `json:"id"`
		CreatedAt   json.RawMessage `json:"created_at"`
		MessageType json.RawMessage `json:"message_type"`
		SenderID    json.RawMessage `json:"sender_id"`
		Data        struct {
			EntityType json.RawMessage `json:"entity_type"`
			Entity     json.RawMessage `json:"entity"`
		} `json:"data"`
	} `json:"messages"`
	Pagination struct {
		HasNext json.RawMessage `json:"has_next"`
	} `json:"pagination"`
}

type messagingEntity struct {
	ID                 json.RawMessage `json:"id"`
	Body               json.RawMessage `json:"body"`
	UserID             json.RawMessage `json:"user_id"`
	IsHidden           json.RawMessage `json:"is_hidden"`
	Photos             json.RawMessage `json:"photos"`
	Title              json.RawMessage `json:"title"`
	Template           json.RawMessage `json:"template"`
	Price              json.RawMessage `json:"price"`
	PriceLabel         json.RawMessage `json:"price_label"`
	Currency           json.RawMessage `json:"currency"`
	OriginalPrice      json.RawMessage `json:"original_price"`
	OriginalPriceLabel json.RawMessage `json:"original_price_label"`
	Status             json.RawMessage `json:"status"`
	StatusTitle        json.RawMessage `json:"status_title"`
}

func mapInbox(body []byte, perPage int) (*InboxResponse, error) {
	var payload messagingInboxPayload
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, errors.New("parse inbox response: unexpected shape")
	}

	inbox := &InboxResponse{
		Conversations: make([]InboxConversation, 0, len(payload.Conversations)),
		Pagination:    InboxPagination{HasNext: rawBool(payload.Pagination.HasNext), PerPage: perPage},
	}
	if inbox.Pagination.HasNext {
		var cursor string
		if json.Unmarshal(payload.Pagination.NextCursor, &cursor) == nil && ValidInboxCursor(cursor) {
			inbox.Pagination.NextCursor = cursor
		}
	}
	for _, raw := range payload.Conversations {
		id := rawText(raw.ID)
		if !ValidConversationID(id) {
			continue
		}
		conversation := InboxConversation{
			ID:         id,
			ItemCount:  len(raw.Data.InventoryItems),
			Unread:     rawBool(raw.IsUnread),
			UpdatedAt:  rawText(raw.CreatedAt),
			ItemPhotos: []InboxItemPhoto{},
		}
		if raw.LastMessage != nil {
			if !rawBool(raw.LastMessage.Data.IsHidden) {
				conversation.Description = rawText(raw.LastMessage.Data.Content)
			}
			if at := rawText(raw.LastMessage.CreatedAt); at != "" {
				conversation.UpdatedAt = at
			}
		}
		for _, item := range raw.Data.InventoryItems {
			if conversation.Description == "" {
				conversation.Description = rawText(item.Title)
			}
			for _, photo := range photoURLs(item.Photos, 1) {
				conversation.ItemPhotos = append(conversation.ItemPhotos, InboxItemPhoto{URL: photo})
			}
		}
		if user := firstMember(raw.OppositeUsers); user != nil {
			conversation.OppositeUser = *user
		}
		inbox.Conversations = append(inbox.Conversations, conversation)
	}
	return inbox, nil
}

func mapConversation(body []byte, requestedID string) (*ConversationDetail, error) {
	var payload messagingConversationPayload
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, errors.New("parse conversation response: unexpected shape")
	}

	id := rawText(payload.ID)
	if id == "" {
		id = requestedID
	}
	if !strings.EqualFold(id, requestedID) {
		return nil, errors.New("conversation response names another conversation")
	}

	detail := &ConversationDetail{
		Conversation: ConversationSummary{
			ID:           requestedID,
			LegacyID:     rawInt64(payload.CoreIDDeprecated),
			AllowReply:   len(bytes.TrimSpace(payload.AllowReply)) == 0 || rawBool(payload.AllowReply),
			OppositeUser: firstMember(payload.OppositeUsers),
		},
		Messages:        make([]ConversationMessage, 0, len(payload.Messages)),
		HasMoreMessages: rawBool(payload.Pagination.HasNext),
	}

	for _, raw := range payload.Messages {
		var entity messagingEntity
		if len(bytes.TrimSpace(raw.Data.Entity)) > 0 && json.Unmarshal(raw.Data.Entity, &entity) != nil {
			continue
		}
		message := ConversationMessage{
			ID:        rawText(raw.ID),
			CreatedAt: rawText(raw.CreatedAt),
		}
		if message.ID == "" {
			message.ID = rawText(entity.ID)
		}

		switch rawText(raw.MessageType) {
		case "legacy_reply":
			message.Kind = MessageKindMessage
			message.UserID = firstPositive(rawInt64(entity.UserID), rawInt64(raw.SenderID))
			if rawBool(entity.IsHidden) {
				message.IsHidden = true
			} else {
				message.Body = rawText(entity.Body)
				for _, photo := range photoURLs(entity.Photos, maxMessagePhotos) {
					message.Photos = append(message.Photos, InboxItemPhoto{URL: photo})
				}
			}
			if message.Body == "" && len(message.Photos) == 0 && !message.IsHidden {
				continue
			}
		case "legacy_offer_request":
			message.Kind = MessageKindOffer
			message.UserID = firstPositive(rawInt64(entity.UserID), rawInt64(raw.SenderID))
			message.Body = rawText(entity.Body)
			message.Offer = &ConversationOffer{
				Price:         priceText(entity.PriceLabel, entity.Price, entity.Currency),
				OriginalPrice: priceText(entity.OriginalPriceLabel, entity.OriginalPrice, entity.Currency),
				Status:        rawText(entity.Status),
				StatusTitle:   rawText(entity.StatusTitle),
				Title:         rawText(entity.Title),
			}
		case "legacy_status", "legacy_action":
			message.Kind = MessageKindStatus
			message.IsSystem = true
			message.Body = firstNonEmptyString(rawText(entity.Title), rawText(entity.Template))
			if message.Body == "" {
				continue
			}
		default:
			// Unknown message types carry no content this contract can show.
			continue
		}
		if message.ID == "" {
			message.ID = fmt.Sprintf("%s-%d", message.Kind, len(detail.Messages))
		}
		detail.Messages = append(detail.Messages, message)
	}
	return detail, nil
}

func firstMember(users []messagingUser) *InboxUser {
	for _, user := range users {
		if user.Type != "" && user.Type != "member" {
			continue
		}
		mapped := &InboxUser{
			ID:    rawInt64(user.Data.ID),
			Login: rawText(user.Data.LoginName),
		}
		if photo := photoURL(user.Data.Photo); photo != "" {
			mapped.Photo = &InboxUserPhoto{URL: photo}
		}
		return mapped
	}
	return nil
}

func firstPositive(values ...int64) int64 {
	for _, value := range values {
		if value > 0 {
			return value
		}
	}
	return 0
}

// rawText returns a JSON string, or the literal of a JSON number, trimmed.
func rawText(raw json.RawMessage) string {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return ""
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return strings.TrimSpace(text)
	}
	var number json.Number
	if json.Unmarshal(raw, &number) == nil {
		return number.String()
	}
	return ""
}

// rawInt64 returns a positive integer from a JSON number or numeric string.
func rawInt64(raw json.RawMessage) int64 {
	value, err := strconv.ParseInt(rawText(raw), 10, 64)
	if err != nil || value <= 0 {
		return 0
	}
	return value
}

func rawBool(raw json.RawMessage) bool {
	var value bool
	return json.Unmarshal(bytes.TrimSpace(raw), &value) == nil && value
}

// priceText prefers Vinted's formatted label, then an amount with currency.
func priceText(label, amount, currency json.RawMessage) string {
	if text := rawText(label); text != "" {
		return text
	}
	var price struct {
		Amount       json.RawMessage `json:"amount"`
		CurrencyCode json.RawMessage `json:"currency_code"`
	}
	value, code := rawText(amount), rawText(currency)
	if value == "" && json.Unmarshal(bytes.TrimSpace(amount), &price) == nil {
		value, code = rawText(price.Amount), firstNonEmptyString(rawText(price.CurrencyCode), code)
	}
	if value == "" {
		return ""
	}
	return strings.TrimSpace(value + " " + code)
}

// photoURL extracts an https image URL from a photo that is a URL string, an
// object with url/full_size_url/thumbnails, or a list of those.
func photoURL(raw json.RawMessage) string {
	urls := photoURLs(raw, 1)
	if len(urls) == 0 {
		return ""
	}
	return urls[0]
}

func photoURLs(raw json.RawMessage, limit int) []string {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || limit <= 0 {
		return nil
	}
	switch raw[0] {
	case '"':
		if url := safeImageURL(rawText(raw)); url != "" {
			return []string{url}
		}
	case '[':
		var list []json.RawMessage
		if json.Unmarshal(raw, &list) != nil {
			return nil
		}
		urls := make([]string, 0, minInt(len(list), limit))
		for _, entry := range list {
			if len(urls) >= limit {
				break
			}
			if url := photoURL(entry); url != "" {
				urls = append(urls, url)
			}
		}
		return urls
	case '{':
		var photo struct {
			URL         json.RawMessage   `json:"url"`
			FullSizeURL json.RawMessage   `json:"full_size_url"`
			Thumbnails  []json.RawMessage `json:"thumbnails"`
		}
		if json.Unmarshal(raw, &photo) != nil {
			return nil
		}
		for _, candidate := range []string{rawText(photo.URL), rawText(photo.FullSizeURL)} {
			if url := safeImageURL(candidate); url != "" {
				return []string{url}
			}
		}
		for _, thumbnail := range photo.Thumbnails {
			if url := photoURL(thumbnail); url != "" {
				return []string{url}
			}
		}
	}
	return nil
}

func safeImageURL(candidate string) string {
	if strings.HasPrefix(candidate, "https://") && !strings.ContainsAny(candidate, " \t\r\n\"'<>") {
		return candidate
	}
	return ""
}

// siteAPIHeaders describes the request as the marketplace page calling a
// Vinted API host: a different origin on the same site, or the marketplace
// origin itself where the API is still served there.
func (c *Client) siteAPIHeaders(host, referPath string) http.Header {
	marketplace := authCookieHost(c.session.Domain)
	origin := "https://" + marketplace
	headers := c.apiHeaders()
	headers.Set("Origin", origin)
	headers.Set("Referer", origin+referPath)
	if strings.EqualFold(host, marketplace) {
		headers.Set("Sec-Fetch-Site", "same-origin")
	} else {
		headers.Set("Sec-Fetch-Site", "same-site")
	}
	return headers
}

// ConversationCreatedError reports that the conversation about an item was
// started but the first message was not sent. The send is never retried
// automatically; Err keeps the typed cause for status mapping.
type ConversationCreatedError struct {
	ConversationID string
	Err            error
}

func (e *ConversationCreatedError) Error() string {
	return fmt.Sprintf("conversation was created but the message was not sent: %v", e.Err)
}

func (e *ConversationCreatedError) Unwrap() error {
	return e.Err
}

// OfferNotConfirmedError reports that the conversation about an item was
// opened but Vinted did not confirm the offer request. The request is never
// retried automatically; Err keeps the typed cause for status mapping.
type OfferNotConfirmedError struct {
	ConversationID string
	Err            error
}

func (e *OfferNotConfirmedError) Error() string {
	return fmt.Sprintf("no offer was confirmed by Vinted: %v", e.Err)
}

func (e *OfferNotConfirmedError) Unwrap() error {
	return e.Err
}

// ErrInvalidOffer is returned before any request for an offer whose target,
// price or currency is malformed.
var ErrInvalidOffer = errors.New("invalid offer")

var (
	offerPricePattern    = regexp.MustCompile(`^[0-9]{1,7}(\.[0-9]{1,2})?$`)
	offerCurrencyPattern = regexp.MustCompile(`^[A-Z]{3}$`)
)

func validateOffer(itemID, sellerID int64, price, currency string) error {
	if !validInquiryTarget(itemID, sellerID) || !offerPricePattern.MatchString(price) || !offerCurrencyPattern.MatchString(currency) {
		return ErrInvalidOffer
	}
	return nil
}

// ValidOffer reports whether an offer price and currency have the shape the
// offer request accepts: a plain decimal with at most two fraction digits and
// an ISO currency code.
func ValidOffer(price, currency string) bool {
	return offerPricePattern.MatchString(price) && offerCurrencyPattern.MatchString(currency)
}

func validInquiryTarget(itemID, sellerID int64) bool {
	return itemID > 0 && sellerID > 0 && itemID <= maxCheckoutSafeID && sellerID <= maxCheckoutSafeID
}

// inquiryResult holds the validated ids of an inquiry answer. An id that is
// missing or malformed stays empty or zero; callers require what they use.
type inquiryResult struct {
	ConversationID string
	TransactionID  int64
}

// postInquiry asks the messaging API for the conversation about one item with
// its seller (POST /messaging/main/inquiries). Vinted answers with the
// existing conversation when there is one, so repeating it is safe. The ids
// are sent as strings, as the web app does.
func (c *Client) postInquiry(step string, itemID, sellerID int64) (inquiryResult, error) {
	if !validInquiryTarget(itemID, sellerID) {
		return inquiryResult{}, errors.New("invalid message target")
	}
	host, err := messagingAPIHost(c.session.Domain)
	if err != nil {
		return inquiryResult{}, err
	}
	payload, err := json.Marshal(map[string]interface{}{
		"item_ids":    []string{strconv.FormatInt(itemID, 10)},
		"receiver_id": strconv.FormatInt(sellerID, 10),
	})
	if err != nil {
		return inquiryResult{}, fmt.Errorf("encode inquiry: %w", err)
	}
	body, err := c.doSiteAPIRequest(host, "POST", step, messagingAPIBasePath+"/inquiries", fmt.Sprintf("/items/%d", itemID), payload, nil)
	if err != nil {
		return inquiryResult{}, err
	}
	var answer struct {
		ConversationID json.RawMessage `json:"conversation_id"`
		TransactionID  json.RawMessage `json:"transaction_id"`
	}
	if json.Unmarshal(body, &answer) != nil {
		return inquiryResult{}, errors.New("parse inquiry response: unexpected shape")
	}
	result := inquiryResult{TransactionID: parseSafeID(answer.TransactionID)}
	if id := rawText(answer.ConversationID); ValidConversationID(id) {
		result.ConversationID = id
	}
	return result, nil
}

// startTransaction runs the inquiry and requires its transaction id.
func (c *Client) startTransaction(step string, itemID, sellerID int64) (inquiryResult, error) {
	inquiry, err := c.postInquiry(step, itemID, sellerID)
	if err != nil {
		return inquiryResult{}, err
	}
	if inquiry.TransactionID == 0 {
		return inquiryResult{}, errors.New("inquiry response has no valid transaction id")
	}
	return inquiry, nil
}

// parseSafeID reads a positive id sent as a JSON string or number. Only the
// canonical decimal form up to 2^53-1 is accepted; anything else is zero.
func parseSafeID(raw json.RawMessage) int64 {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return 0
	}
	text := string(raw)
	if raw[0] == '"' {
		if json.Unmarshal(raw, &text) != nil {
			return 0
		}
	}
	value, err := strconv.ParseInt(text, 10, 64)
	if err != nil || value <= 0 || value > maxCheckoutSafeID || strconv.FormatInt(value, 10) != text {
		return 0
	}
	return value
}
