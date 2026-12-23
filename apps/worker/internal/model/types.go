package model

import (
	"database/sql"
	"strings"
	"time"

	"vintrack-worker/internal/market"
)

// Runtime successes are sampled to bound database writes. Global transport
// decisions must allow a healthy sample to survive until the next write.
const (
	FreeProxyRuntimeSuccessInterval  = 5 * time.Minute
	FreeProxyRuntimeSuccessFreshness = FreeProxyRuntimeSuccessInterval + time.Minute
)

type NotificationMessageStyle string

const (
	NotificationMessageStyleRich    NotificationMessageStyle = "rich"
	NotificationMessageStyleCompact NotificationMessageStyle = "compact"
)

func NormalizeNotificationMessageStyle(style NotificationMessageStyle) NotificationMessageStyle {
	if style == NotificationMessageStyleCompact {
		return style
	}
	return NotificationMessageStyleRich
}

// Monitor represents a user-configured search monitor.
type Monitor struct {
	ID                    int
	UserID                string
	Name                  string
	Query                 string
	TitleOnly             bool
	AntiKeywords          *string
	QueryDelayMs          int
	QuietHoursEnabled     bool
	QuietHoursStartMinute int
	QuietHoursEndMinute   int
	QuietHoursMode        string
	QuietHoursDelayMs     int
	QuietHoursTimezone    string
	PriceMin              *int
	PriceMax              *int
	SizeID                *string
	CatalogIDs            *string
	BrandIDs              *string
	ColorIDs              *string
	StatusIDs             *string
	VideoGamePlatformIDs  *string
	VintedExtraParams     *string
	Region                string
	AllowedCountries      *string
	MinSellerRating       *float64
	MinSellerRatingCount  *int
	Status                string
	DiscordWebhook        sql.NullString
	WebhookActive         bool
	TelegramChatID        sql.NullString
	TelegramActive        bool
	PushActive            bool
	// PushDevices is true when the member has at least one push subscription.
	PushDevices          bool
	NotificationsEnabled bool
	DedupeMonitorAlerts  bool
	// MarketSignalsEnabled is the member's opt-in for market estimates and
	// risk hints on detected items.
	MarketSignalsEnabled bool
	// MinDealPercent limits alerts to listings at least this far below the
	// market median. AlertWithoutEstimate decides about listings that have no
	// estimate. Neither removes listings from the feed.
	MinDealPercent        *int
	AlertWithoutEstimate  bool
	TelegramMessageStyle  NotificationMessageStyle
	DiscordMessageStyle   NotificationMessageStyle
	BannedSellerIDs       []int64
	ProxyGroupID          *int
	ProxySource           string
	ProxyGroupName        sql.NullString
	ProxyGroupLimitBytes  *int64
	ProxyGroupRxBytes     int64
	ProxyGroupTxBytes     int64
	ProxyGroupResetAt     sql.NullTime
	Proxies               sql.NullString
	ServerProxyVersion    uint64
	FreeProxyVersion      uint64
	SuppressStartupNotice bool
	CreatedAt             time.Time
}

var regionDomains = map[string]string{
	"de": "www.vinted.de",
	"fr": "www.vinted.fr",
	"it": "www.vinted.it",
	"es": "www.vinted.es",
	"nl": "www.vinted.nl",
	"pl": "www.vinted.pl",
	"pt": "www.vinted.pt",
	"be": "www.vinted.be",
	"at": "www.vinted.at",
	"lu": "www.vinted.lu",
	"uk": "www.vinted.co.uk",
	"cz": "www.vinted.cz",
	"sk": "www.vinted.sk",
	"lt": "www.vinted.lt",
	"se": "www.vinted.se",
	"dk": "www.vinted.dk",
	"ro": "www.vinted.ro",
	"hu": "www.vinted.hu",
	"hr": "www.vinted.hr",
	"fi": "www.vinted.fi",
	"ie": "www.vinted.ie",
	"si": "www.vinted.si",
	"ee": "www.vinted.ee",
	"lv": "www.vinted.lv",
	"gr": "www.vinted.gr",
	"us": "www.vinted.com",
}

var regionCurrencies = map[string]string{
	"de": "EUR", "fr": "EUR", "it": "EUR", "es": "EUR", "nl": "EUR",
	"pl": "PLN", "pt": "EUR", "be": "EUR", "at": "EUR", "lu": "EUR",
	"uk": "GBP", "cz": "CZK", "sk": "EUR", "lt": "EUR", "se": "SEK",
	"dk": "DKK", "ro": "RON", "hu": "HUF", "hr": "EUR", "fi": "EUR",
	"ie": "EUR", "si": "EUR", "ee": "EUR", "lv": "EUR", "gr": "EUR",
	"us": "USD",
}

// IsRegionDomain reports whether host is one of the supported Vinted
// marketplaces, with or without the www prefix.
func IsRegionDomain(host string) bool {
	host = strings.ToLower(strings.TrimSpace(host))
	for _, domain := range regionDomains {
		if host == domain || "www."+host == domain {
			return true
		}
	}
	return false
}

func RegionDomain(region string) string {
	if d, ok := regionDomains[region]; ok {
		return d
	}
	return "www.vinted.de"
}

func RegionCurrency(region string) string {
	if currency, ok := regionCurrencies[region]; ok {
		return currency
	}
	return "EUR"
}

func DomainCurrency(domain string) string {
	for region, candidate := range regionDomains {
		if candidate == domain {
			return RegionCurrency(region)
		}
	}
	return ""
}

// Item represents a found Vinted listing stored in the database.
type Item struct {
	ID                    int64     `json:"id"`
	MonitorID             int       `json:"monitor_id"`
	Title                 string    `json:"title"`
	Brand                 string    `json:"brand,omitempty"`
	Price                 string    `json:"price"`
	TotalPrice            string    `json:"total_price,omitempty"`
	Size                  string    `json:"size"`
	Condition             string    `json:"condition"`
	URL                   string    `json:"url"`
	ImageURL              string    `json:"image_url"`
	ExtraImages           []string  `json:"extra_images,omitempty"`
	Location              string    `json:"location"`
	Rating                string    `json:"rating,omitempty"`
	SellerRating          float64   `json:"-"`
	SellerRatingCount     int       `json:"-"`
	SellerRatingAvailable bool      `json:"-"`
	SellerID              int64     `json:"seller_id,omitempty"`
	SellerLogin           string    `json:"seller_login,omitempty"`
	SellerURL             string    `json:"seller_profile_url,omitempty"`
	CheckoutStartURL      string    `json:"checkout_start_url,omitempty"`
	FoundAt               time.Time `json:"found_at"`
	// PriceMinor is the listing price in minor units of Currency; zero when the
	// catalog amount could not be parsed.
	PriceMinor int64  `json:"price_minor,omitempty"`
	Currency   string `json:"currency,omitempty"`
	// *MarketEstimate is embedded so its fields stay flat in the live-feed and
	// alert payloads, matching the items table columns.
	*MarketEstimate
	// RiskSignals are heuristic hints (RiskSignal* codes). They are never a
	// verdict about authenticity.
	RiskSignals []string `json:"risk_signals,omitempty"`
}

// MarketEstimate summarises the asking prices of comparable listings, already
// converted to this item's condition. It describes current offers, not sales.
type MarketEstimate struct {
	MedianMinor int64            `json:"market_median_minor"`
	P25Minor    int64            `json:"market_p25_minor"`
	P75Minor    int64            `json:"market_p75_minor"`
	SampleSize  int              `json:"market_sample_size"`
	Confidence  string           `json:"market_confidence"`
	Deal        bool             `json:"market_deal"`
	Comparables []market.Example `json:"market_comparables,omitempty"`
}

type MonitorHealth struct {
	MonitorID           int    `json:"monitor_id"`
	TotalChecks         int64  `json:"total_checks"`
	TotalErrors         int64  `json:"total_errors"`
	ConsecutiveErrs     int    `json:"consecutive_errors"`
	LastError           string `json:"last_error,omitempty"`
	LastErrorCode       string `json:"last_error_code,omitempty"`
	ProxyState          string `json:"proxy_state,omitempty"`
	RuntimeState        string `json:"runtime_state,omitempty"`
	StateSince          string `json:"state_since,omitempty"`
	LastSuccessAt       string `json:"last_success_at,omitempty"`
	EffectiveIntervalMS int    `json:"effective_interval_ms,omitempty"`
	RetryAt             string `json:"retry_at,omitempty"`
	ProxyLabel          string `json:"proxy_label,omitempty"`
	UpdatedAt           string `json:"updated_at"`
}

type MonitorRun struct {
	MonitorID    int
	Status       string
	StatusCode   int
	DurationMS   int
	ItemCount    int
	NewItemCount int
	ErrorMessage string
	ProxySource  string
	FetchSource  string
	Region       string
}

type MonitorItemDetection struct {
	MonitorID int
	ItemID    int64
	Source    string
	SeenAt    time.Time
}

type MonitorEvent struct {
	MonitorID int
	EventType string
	Severity  string
	Message   string
	Metadata  string
}

type AlertEvent struct {
	UserID           string
	MonitorID        int
	PriceWatchID     int64
	ItemID           int64
	NotificationID   int64
	DeliveryID       int64
	Channel          string
	Status           string
	NotificationKind string
	ReasonCode       string
	AttemptNumber    int
	FailureReason    string
	Metadata         string
}

type PriceDropAlert struct {
	WatchID            int64     `json:"watchId"`
	ItemID             int64     `json:"itemId"`
	Region             string    `json:"region"`
	Title              string    `json:"title"`
	URL                string    `json:"url"`
	ImageURL           string    `json:"imageUrl,omitempty"`
	PreviousPriceMinor int64     `json:"previousPriceMinor"`
	NewPriceMinor      int64     `json:"newPriceMinor"`
	CurrencyCode       string    `json:"currencyCode"`
	ObservedAt         time.Time `json:"observedAt"`
}

type AlertNotificationPayload struct {
	Version          int                      `json:"version"`
	Kind             string                   `json:"kind"`
	MonitorName      string                   `json:"monitorName"`
	ProxySource      string                   `json:"proxySource,omitempty"`
	DiscordStyle     NotificationMessageStyle `json:"discordStyle,omitempty"`
	TelegramStyle    NotificationMessageStyle `json:"telegramStyle,omitempty"`
	Title            string                   `json:"title,omitempty"`
	Message          string                   `json:"message,omitempty"`
	Region           string                   `json:"region,omitempty"`
	AffectedMonitors int                      `json:"affectedMonitors,omitempty"`
	Item             *Item                    `json:"item,omitempty"`
	PriceDrop        *PriceDropAlert          `json:"priceDrop,omitempty"`
}

type AlertNotificationRequest struct {
	UserID         string
	MonitorID      int
	PriceWatchID   int64
	ItemID         int64
	Kind           string
	IdempotencyKey string
	Payload        AlertNotificationPayload
	ExpiresAt      time.Time
	DedupeUserItem bool
	DiscordTarget  string
	TelegramTarget string
	// PushTarget is the member ID: push fans out to all of the member's devices.
	PushTarget string
}

type AlertDelivery struct {
	ID                     int64
	NotificationID         int64
	UserID                 string
	MonitorID              int
	PriceWatchID           int64
	ItemID                 int64
	Kind                   string
	Payload                AlertNotificationPayload
	ExpiresAt              time.Time
	Channel                string
	Destination            string
	DestinationFingerprint string
	CurrentFingerprint     string
	AttemptCount           int
	ClaimToken             string
	NotificationsEnabled   bool
	ChannelEnabled         bool
	CheckoutEnabled        bool
}

type PriceWatchTarget struct {
	ID                     int64
	TargetID               int64
	Region                 string
	ItemID                 int64
	CanonicalURL           string
	CurrentPriceMinor      sql.NullInt64
	CurrencyCode           sql.NullString
	Availability           string
	ConsecutiveUnavailable int
	ConsecutiveErrors      int
	ClaimToken             string
	TransportKind          string
	ProxyGroupID           *int
	ProxyGroupName         string
	Proxies                string
	WorkingProxyCount      int
	ProxyGroupLimitBytes   sql.NullInt64
	ProxyGroupRxBytes      int64
	ProxyGroupTxBytes      int64
	PollIntervalSeconds    int
}

type AlertDeliveryResult struct {
	Success         bool
	Retryable       bool
	ReasonCode      string
	Detail          string
	RetryAfter      time.Duration
	HTTPStatus      int
	RateLimitBucket string
	GlobalRateLimit bool
}

// --- Vinted API response types ---

type VintedResponse struct {
	Items []VintedItem `json:"items"`
}

type VintedItem struct {
	ID             int64         `json:"id"`
	Title          string        `json:"title"`
	Description    string        `json:"description,omitempty"`
	Price          VintedPrice   `json:"price"`
	TotalItemPrice *VintedPrice  `json:"total_item_price,omitempty"`
	Url            string        `json:"url"`
	Photo          VintedPhoto   `json:"photo"`
	Photos         []VintedPhoto `json:"photos,omitempty"`
	SizeTitle      string        `json:"size_title"`
	Size           string        `json:"size"`
	BrandTitle     string        `json:"brand_title,omitempty"`
	Condition      string        `json:"status"`
	User           VintedUser    `json:"user"`
	ItemBox        VintedItemBox `json:"item_box,omitempty"`
}

type VintedItemBox struct {
	FirstLine  string `json:"first_line"`
	SecondLine string `json:"second_line"`
}

type VintedUser struct {
	ID    int64  `json:"id"`
	Login string `json:"login"`
}

type VintedPrice struct {
	Amount   string `json:"amount"`
	Currency string `json:"currency_code"`
}

type VintedPhoto struct {
	Url string `json:"url"`
}

type VintedUserDetailResponse struct {
	User VintedUserDetail `json:"user"`
}

type VintedUserDetail struct {
	ID                 int64   `json:"id"`
	Login              string  `json:"login"`
	CountryTitle       string  `json:"country_title"`
	CountryCode        string  `json:"country_iso_code"`
	FeedbackCount      int     `json:"feedback_count"`
	FeedbackReputation float64 `json:"feedback_reputation"`
}
