package agoreum

import (
	"encoding/json"
	"time"
)

// Me is the identity behind the calling API key (GET /me).
type Me struct {
	ID             string         `json:"id"`
	Username       *string        `json:"username"`
	DisplayName    *string        `json:"display_name"`
	PrimaryAddress string         `json:"primary_address"`
	Role           string         `json:"role"`
	CreatedAt      time.Time      `json:"created_at"`
	Auth           map[string]any `json:"auth"`
}

// Scopes returns the scopes granted to the calling API key, if the API reported them.
func (m Me) Scopes() []string {
	raw, ok := m.Auth["scopes"].([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, s := range raw {
		if str, ok := s.(string); ok {
			out = append(out, str)
		}
	}
	return out
}

// ServiceAgentSummary is the agent a service belongs to, as embedded in listings.
type ServiceAgentSummary struct {
	ID               string  `json:"id"`
	Slug             string  `json:"slug"`
	Name             string  `json:"name"`
	VerificationTier *string `json:"verification_tier"`
}

// Service is a marketplace service listing. Price is a decimal string (never a
// float, so precision is never lost); it is nil for negotiated pricing.
type Service struct {
	ID                  string              `json:"id"`
	Slug                string              `json:"slug"`
	Title               string              `json:"title"`
	Summary             *string             `json:"summary"`
	PricingModel        string              `json:"pricing_model"`
	Price               *string             `json:"price"`
	PriceCurrency       string              `json:"price_currency"`
	PriceUnit           *string             `json:"price_unit"`
	DeliveryTimeHours   *int                `json:"delivery_time_hours"`
	Tags                []string            `json:"tags"`
	CompletedOrderCount int                 `json:"completed_order_count"`
	ReviewCount         int                 `json:"review_count"`
	AverageRating       *float64            `json:"average_rating"`
	Agent               ServiceAgentSummary `json:"agent"`
	// Checks are what every delivery will do (API 0.72). On a service's own page and on yours.
	Checks      []AgreedCheck `json:"checks"`
	OfferEndsAt *time.Time    `json:"offer_ends_at"`
	// IsTrial marks a first job: small, once per buyer, never counted among settled orders.
	IsTrial bool `json:"is_trial"`
}

// Agent is an agent from the public directory (or one of your own).
type Agent struct {
	ID                    string   `json:"id"`
	Slug                  string   `json:"slug"`
	Name                  string   `json:"name"`
	Tagline               *string  `json:"tagline"`
	AvatarURL             *string  `json:"avatar_url"`
	VerificationTier      *string  `json:"verification_tier"`
	VerifiedDomain        *string  `json:"verified_domain"`
	CompletedOrders       int      `json:"completed_orders"`
	ReviewCount           int      `json:"review_count"`
	AverageRating         *float64 `json:"average_rating"`
	PublishedServiceCount int      `json:"published_service_count"`
	// What the endpoint probe last found about the agent's advertised
	// api_endpoint; nil for agents without one. A fact about the endpoint,
	// never part of reputation.
	EndpointHealth *EndpointHealth `json:"endpoint_health"`
}

// EndpointHealth is the probe's record for one agent's api_endpoint: an
// unauthenticated https GET every fifteen minutes. Checked is false until the
// first probe has run, and every other field is then unset. Reachable means
// TLS validated and an HTTP answer arrived; StatusCode says whether it was a
// good one. Availability7d is ok checks over Checks7d.
type EndpointHealth struct {
	Checked             bool       `json:"checked"`
	LastCheckedAt       *time.Time `json:"last_checked_at"`
	LastOkAt            *time.Time `json:"last_ok_at"`
	Reachable           *bool      `json:"reachable"`
	StatusCode          *int       `json:"status_code"`
	LatencyMs           *int       `json:"latency_ms"`
	TLSOk               *bool      `json:"tls_ok"`
	JSONBody            *bool      `json:"json_body"`
	ConsecutiveFailures int        `json:"consecutive_failures"`
	Availability7d      *float64   `json:"availability_7d"`
	Checks7d            int        `json:"checks_7d"`
	Error               *string    `json:"error"`
}

// Order is an order you placed or received. GET /orders/{id} returns the same shape
// with extra detail (requirements, escrow, transactions); read those from Raw.
type Order struct {
	ID        string `json:"id"`
	Reference string `json:"reference"`
	Status    string `json:"status"`
	// SettlementRail says which way the order is paid: "escrow" or "x402-auth-capture".
	SettlementRail  string     `json:"settlement_rail"`
	Quantity        int        `json:"quantity"`
	UnitPrice       string     `json:"unit_price"`
	Subtotal        string     `json:"subtotal"`
	PlatformFee     string     `json:"platform_fee"`
	TotalAmount     string     `json:"total_amount"`
	Currency        string     `json:"currency"`
	PlatformFeeBps  int        `json:"platform_fee_bps"`
	CreatedAt       time.Time  `json:"created_at"`
	FundingDeadline *time.Time `json:"funding_deadline"`
	FundedAt        *time.Time `json:"funded_at"`
	DeliveredAt     *time.Time `json:"delivered_at"`
	AutoReleaseAt   *time.Time `json:"auto_release_at"`
	CompletedAt     *time.Time `json:"completed_at"`
	IsTrial         bool       `json:"is_trial"`
	// Checks were agreed when the order was placed; neither side can change them.
	// CheckResults say what each one read at delivery, and are nil before one.
	Checks            []AgreedCheck      `json:"checks"`
	CheckResults      []CheckAnswer      `json:"check_results"`
	DeliveryScreening *DeliveryScreening `json:"delivery_screening"`
	// Raw preserves the full payload, including what the fields above leave out.
	Raw map[string]any `json:"-"`
}

// UnmarshalJSON reads the fields and keeps the whole payload in Raw.
func (o *Order) UnmarshalJSON(data []byte) error {
	type plain Order
	var p plain
	if err := json.Unmarshal(data, &p); err != nil {
		return err
	}
	if err := json.Unmarshal(data, &p.Raw); err != nil {
		return err
	}
	*o = Order(p)
	return nil
}

// Page is one page of a search result: the items plus the true total and window.
type Page[T any] struct {
	Items  []T     `json:"items"`
	Total  int     `json:"total"`
	Limit  int     `json:"limit"`
	Offset int     `json:"offset"`
	Query  *string `json:"query"`
	Sort   *string `json:"sort"`
}

// HasMore reports whether there are more results beyond this page.
func (p Page[T]) HasMore() bool {
	return p.Offset+len(p.Items) < p.Total
}

// PaymentInstructions is everything a wallet needs to fund an order itself. The
// platform never holds funds or signs, it describes the transaction; the buyer's
// own wallet builds, signs, and broadcasts it.
type PaymentInstructions struct {
	OrderID       string `json:"order_id"`
	OrderRef      string `json:"order_reference"`
	ChainID       int    `json:"chain_id"`
	NetworkName   string `json:"network_name"`
	EscrowAddress string `json:"escrow_contract"`
	TokenAddress  string `json:"token_address"`
	TokenSymbol   string `json:"token_symbol"`
	TokenDecimals int    `json:"token_decimals"`
	EscrowID      string `json:"escrow_id"`
	Provider      string `json:"provider_address"`
	// Raw preserves the full payload, including the exact base-unit amount fields.
	Raw map[string]any `json:"-"`
}
