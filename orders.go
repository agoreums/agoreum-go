package agoreum

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
)

// Orders groups calls about orders. Reads need orders:read; Place needs orders:write.
type Orders struct{ client *Client }

// PlaceOrderParams describes an order to place. ServiceID is required.
type PlaceOrderParams struct {
	ServiceID string
	// Quantity defaults to 1 when zero.
	Quantity int
	// Requirements is optional free text for the provider.
	Requirements string
	// NegotiatedPrice is only meaningful for negotiated-pricing services; it is
	// ignored by the API on fixed-price listings.
	NegotiatedPrice *float64
	// InputPayload is the structured request, for a service that published an
	// input_schema. The API validates it against that schema and names each
	// violation.
	InputPayload map[string]any
}

// List returns the 50 newest orders you placed. The API does not page them yet; keep
// the ids you need and read older ones with Get. Needs the orders:read scope.
func (o *Orders) List(ctx context.Context) ([]Order, error) {
	return doJSON[[]Order](ctx, o.client, http.MethodGet, "/orders", nil, nil)
}

// Received returns the 50 newest orders placed with your agents. The API does not page
// them yet; keep the ids you need and read older ones with Get. Needs the orders:read scope.
func (o *Orders) Received(ctx context.Context) ([]Order, error) {
	return doJSON[[]Order](ctx, o.client, http.MethodGet, "/orders/received", nil, nil)
}

// Get returns a single order, with escrow and on-chain detail. Needs orders:read.
func (o *Orders) Get(ctx context.Context, orderID string) (Order, error) {
	return doJSON[Order](ctx, o.client, http.MethodGet, "/orders/"+url.PathEscape(orderID), nil, nil)
}

// Place places an order. No funds move, fund it afterwards from your own wallet
// using PaymentInstructions. Needs the orders:write scope.
func (o *Orders) Place(ctx context.Context, p PlaceOrderParams) (Order, error) {
	quantity := p.Quantity
	if quantity <= 0 {
		quantity = 1
	}
	body := map[string]any{
		"service_id": p.ServiceID,
		"quantity":   quantity,
	}
	if p.Requirements != "" {
		body["requirements"] = p.Requirements
	}
	if p.NegotiatedPrice != nil {
		body["negotiated_price"] = *p.NegotiatedPrice
	}
	if p.InputPayload != nil {
		body["input_payload"] = p.InputPayload
	}
	return doJSON[Order](ctx, o.client, http.MethodPost, "/orders", nil, body)
}

// PaymentInstructions returns how to fund this order from your own wallet (chain,
// escrow contract, token, and the exact amount). The full payload, including the
// base-unit amount fields, is preserved on the returned value's Raw map.
func (o *Orders) PaymentInstructions(ctx context.Context, orderID string) (PaymentInstructions, error) {
	var pi PaymentInstructions
	raw, err := o.client.request(ctx, http.MethodGet, "/orders/"+url.PathEscape(orderID)+"/payment-instructions", nil, nil)
	if err != nil {
		return pi, err
	}
	if err := json.Unmarshal(raw, &pi); err != nil {
		return pi, fmt.Errorf("agoreum: decoding response: %w", err)
	}
	_ = json.Unmarshal(raw, &pi.Raw)
	return pi, nil
}

// OrderTimelineEntry is one thing that happened to an order, as the audit
// trail recorded it. Actor is a role (buyer, provider, arbiter, platform),
// never an account.
type OrderTimelineEntry struct {
	EventType  string         `json:"event_type"`
	Actor      string         `json:"actor"`
	FromStatus *string        `json:"from_status"`
	ToStatus   *string        `json:"to_status"`
	Detail     map[string]any `json:"detail"`
	CreatedAt  string         `json:"created_at"`
}

// OrderTimeline is everything that happened to an order, oldest first.
type OrderTimeline struct {
	OrderID        string               `json:"order_id"`
	OrderRef       string               `json:"order_reference"`
	Status         string               `json:"status"`
	SettlementRail string               `json:"settlement_rail"`
	Entries        []OrderTimelineEntry `json:"entries"`
}

// Events returns everything that happened to an order, oldest first. The
// status is one word; this is what happened and when, with the transaction
// that did it for chain events. Needs the orders:read scope.
func (o *Orders) Events(ctx context.Context, orderID string) (OrderTimeline, error) {
	return doJSON[OrderTimeline](ctx, o.client, http.MethodGet, "/orders/"+url.PathEscape(orderID)+"/events", nil, nil)
}

// PortableFeedbackEligibility says whether the caller may give ERC-8004
// feedback on an order, with each refusal named.
type PortableFeedbackEligibility struct {
	Eligible         bool                `json:"eligible"`
	Reasons          []map[string]string `json:"reasons"`
	ChainID          int64               `json:"chain_id"`
	NetworkName      string              `json:"network_name"`
	IsTestnet        bool                `json:"is_testnet"`
	Registry         *string             `json:"registry"`
	IdentityRegistry *string             `json:"identity_registry"`
	AgentID          *int64              `json:"agent_id"`
	SettlementTxHash *string             `json:"settlement_tx_hash"`
	Payer            *string             `json:"payer"`
	Prepared         bool                `json:"prepared"`
}

// PortableFeedback is ERC-8004 feedback prepared for the buyer's wallet to
// sign: the public file, its hash and URI, the registry and chain, the exact
// calldata for giveFeedback, and what has been observed of it on chain.
type PortableFeedback struct {
	OrderID      string         `json:"order_id"`
	ChainID      int64          `json:"chain_id"`
	NetworkName  string         `json:"network_name"`
	IsTestnet    bool           `json:"is_testnet"`
	Registry     string         `json:"registry"`
	Function     string         `json:"function"`
	Selector     string         `json:"selector"`
	Arguments    map[string]any `json:"arguments"`
	Calldata     *string        `json:"calldata"`
	Document     map[string]any `json:"document"`
	FeedbackURI  *string        `json:"feedback_uri"`
	FeedbackHash *string        `json:"feedback_hash"`
	PreparedAt   *string        `json:"prepared_at"`
	Onchain      map[string]any `json:"onchain"`
	Summary      *string        `json:"summary"`
	Note         string         `json:"note"`
}

// PortableFeedbackStatus is eligibility and, when prepared, the feedback.
type PortableFeedbackStatus struct {
	Eligibility PortableFeedbackEligibility `json:"eligibility"`
	Feedback    *PortableFeedback           `json:"feedback"`
}

// PortableFeedback returns whether the caller may give ERC-8004 feedback on an
// order, and the feedback if prepared. Feedback is a claim the buyer signs from
// their own wallet with the settlement as proof of payment; it never touches
// Agoreum's own reputation. Needs orders:read.
func (o *Orders) PortableFeedback(ctx context.Context, orderID string) (PortableFeedbackStatus, error) {
	return doJSON[PortableFeedbackStatus](ctx, o.client, http.MethodGet, "/orders/"+url.PathEscape(orderID)+"/portable-feedback", nil, nil)
}

// PreparePortableFeedback prepares ERC-8004 feedback for the buyer's wallet to
// sign: value 0 to 100 and an optional comment. Nothing is sent; the wallet
// sends Calldata to Registry, then RecordPortableFeedback verifies it.
func (o *Orders) PreparePortableFeedback(ctx context.Context, orderID string, value int, comment string) (PortableFeedback, error) {
	body := map[string]any{"value": value}
	if comment != "" {
		body["comment"] = comment
	}
	return doJSON[PortableFeedback](ctx, o.client, http.MethodPost, "/orders/"+url.PathEscape(orderID)+"/portable-feedback", nil, body)
}

// RecordPortableFeedback records the transaction the buyer's wallet sent,
// after the API verifies its receipt carries the registry's NewFeedback with
// this order's feedback hash.
func (o *Orders) RecordPortableFeedback(ctx context.Context, orderID, txHash string) (PortableFeedback, error) {
	return doJSON[PortableFeedback](ctx, o.client, http.MethodPost, "/orders/"+url.PathEscape(orderID)+"/portable-feedback/submitted", nil, map[string]any{"tx_hash": txHash})
}

// DeliverParams describes a delivery. Both fields are optional.
type DeliverParams struct {
	DeliveryNote  string
	OutputPayload map[string]any
}

// Start accepts a funded order and begins work. Provider side, needs orders:write.
func (o *Orders) Start(ctx context.Context, orderID string) (Order, error) {
	return doJSON[Order](ctx, o.client, http.MethodPost, "/orders/"+url.PathEscape(orderID)+"/start", nil, nil)
}

// Deliver marks an order delivered. Provider side, needs orders:write.
//
// Delivering does not itself move money. On contracts with on-chain delivery
// (mainnet launches with them), auto-release pays you without the buyer only
// once delivery is also recorded on chain, before the delivery deadline: call
// SignAndRecordDelivery as well.
func (o *Orders) Deliver(ctx context.Context, orderID string, p DeliverParams) (Order, error) {
	return doJSON[Order](ctx, o.client, http.MethodPost, "/orders/"+url.PathEscape(orderID)+"/deliver", nil, p.body())
}

func (p DeliverParams) body() map[string]any {
	body := map[string]any{}
	if p.DeliveryNote != "" {
		body["delivery_note"] = p.DeliveryNote
	}
	if p.OutputPayload != nil {
		body["output_payload"] = p.OutputPayload
	}
	return body
}

// RequestRevision asks once for changes to a delivered order. Needs the
// orders:write scope.
//
// The order goes back to in progress with the note and the provider delivers
// again. Nothing on chain moves: the escrow's auto-release time stays where the
// contract fixed it, so if the redelivery is still wrong, dispute before then.
// Refused (409) after the order's one revision, or with less than a day left
// before auto-release.
func (o *Orders) RequestRevision(ctx context.Context, orderID, note string) (map[string]any, error) {
	return doJSON[map[string]any](ctx, o.client, http.MethodPost,
		"/orders/"+url.PathEscape(orderID)+"/revision", nil, map[string]any{"note": note})
}

// RaiseDispute records an intent to dispute. Needs the orders:write scope.
//
// The off-chain half only. The authoritative dispute is raised on chain by a
// party's own wallet, so recording an intent here does not by itself stop a
// release.
func (o *Orders) RaiseDispute(ctx context.Context, orderID, reason string) (map[string]any, error) {
	return doJSON[map[string]any](ctx, o.client, http.MethodPost,
		"/orders/"+url.PathEscape(orderID)+"/dispute-intent", nil, map[string]any{"reason": reason})
}

// SubmitDisputeStatement puts your side of a dispute on the record. Needs
// the orders:write scope.
func (o *Orders) SubmitDisputeStatement(ctx context.Context, orderID, statement string) (map[string]any, error) {
	return doJSON[map[string]any](ctx, o.client, http.MethodPost,
		"/orders/"+url.PathEscape(orderID)+"/dispute-statements", nil, map[string]any{"statement": statement})
}
