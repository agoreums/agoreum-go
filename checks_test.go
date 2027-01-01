package agoreum

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"testing"
	"time"
)

// Agreed checks, offers with an end, first jobs, the orders behind a figure and
// the dispute record (API 0.72 to 0.74). Paths are built from the ids, as the API
// contract test reads literal paths in SDK sources.

const checkedOrder, checkedAgent = "o1", "acme"

type seen struct {
	method, url string
	body        map[string]any
}

func recording(t *testing.T, answer string) (*Client, *seen) {
	t.Helper()
	last := &seen{}
	return newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		last.method, last.url, last.body = r.Method, r.URL.String(), nil
		_ = json.Unmarshal(raw, &last.body)
		writeJSON(w, 200, answer)
	}), last
}

var tenHeadlines = []AgreedCheck{
	{Text: "Ten headlines", Rule: &CheckRule{Kind: "count", Field: "headlines", Min: "10"}},
	{Text: "Reads well"},
}

// The same checks as they go over the wire: nothing that was not given.
var tenHeadlinesSent = []any{
	map[string]any{"text": "Ten headlines", "rule": map[string]any{"kind": "count", "field": "headlines", "min": "10"}},
	map[string]any{"text": "Reads well"},
}

func TestServiceWithChecksAnEndAndAsAFirstJob(t *testing.T) {
	c, last := recording(t, `{"checks": [{"text": "Ten headlines", "rule": {"kind": "count", "field": "headlines", "min": "10", "max": null, "values": null}}],
		"offer_ends_at": "2027-01-31T18:00:00Z", "is_trial": true}`)
	ends := time.Date(2027, 1, 31, 18, 0, 0, 0, time.UTC)
	made, err := c.Services.Create(context.Background(), checkedAgent, CreateServiceParams{
		Slug: "headlines", Title: "Headlines", Checks: tenHeadlines, OfferEndsAt: &ends, IsTrial: true,
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	want := map[string]any{"slug": "headlines", "title": "Headlines", "checks": tenHeadlinesSent,
		"offer_ends_at": "2027-01-31T18:00:00Z", "is_trial": true}
	if !reflect.DeepEqual(last.body, want) {
		t.Fatalf("body %v, want %v", last.body, want)
	}
	if !made.IsTrial || made.OfferEndsAt == nil || !made.OfferEndsAt.Equal(ends) || !reflect.DeepEqual(made.Checks, tenHeadlines[:1]) {
		t.Fatalf("decoded %+v", made)
	}
}

func TestNilRemovesTheEndOfAnOffer(t *testing.T) {
	c, last := recording(t, `{}`)
	if _, err := c.Services.Update(context.Background(), checkedAgent, "headlines", map[string]any{"offer_ends_at": nil}); err != nil {
		t.Fatalf("Update: %v", err)
	}
	if value, there := last.body["offer_ends_at"]; !there || value != nil || last.method != http.MethodPatch {
		t.Fatalf("%s body %v, want an explicit null", last.method, last.body)
	}
}

func TestRequestSendsZeroMinutesOnlyWhenGiven(t *testing.T) {
	c, last := recording(t, `{"choice_opens_at": null}`)
	p, zero := PostRequestParams{Title: "A translation", Brief: "Translate twenty words.", MaxBudget: "60"}, 0
	if _, err := c.Requests.PostRequest(context.Background(), p); err != nil || len(last.body) != 3 {
		t.Fatalf("err %v, body %v, want title, brief and max_budget only", err, last.body)
	}
	p.CollectMinutes, p.Checks = &zero, tenHeadlines
	if _, err := c.Requests.PostRequest(context.Background(), p); err != nil {
		t.Fatalf("PostRequest: %v", err)
	}
	if last.body["collect_minutes"] != float64(0) || !reflect.DeepEqual(last.body["checks"], tenHeadlinesSent) {
		t.Fatalf("body %v", last.body)
	}
}

func TestDeliveryIsReadBeforeItIsMade(t *testing.T) {
	c, last := recording(t, `{"shape_ok": true, "shape_problem": null,
		"check_results": [{"number": 1, "text": "Ten headlines", "answer": "fail", "reason": "outside", "found": "9"}],
		"delivery_screening": {"status": "clean", "matches": [], "screened_at": "2026-12-24T00:00:00Z"}}`)
	got, err := c.Orders.PreviewDelivery(context.Background(), checkedOrder, DeliverParams{OutputPayload: map[string]any{"a": "b"}})
	if err != nil {
		t.Fatalf("PreviewDelivery: %v", err)
	}
	if last.method != http.MethodPost || last.url != "/orders/"+checkedOrder+"/delivery-preview" || len(last.body) != 1 {
		t.Fatalf("sent %+v", last)
	}
	if !got.ShapeOK || len(got.CheckResults) != 1 || got.CheckResults[0].Answer != "fail" || *got.CheckResults[0].Found != "9" || got.DeliveryScreening.Status != "clean" {
		t.Fatalf("decoded %+v", got)
	}
}

func TestDisputeAndOrdersBehind(t *testing.T) {
	c, last := recording(t, `{"reason": "Late", "case": {"asked": null}}`)
	view, err := c.Orders.Dispute(context.Background(), checkedOrder)
	if err != nil || last.url != "/orders/"+checkedOrder+"/dispute" || view["reason"] != "Late" {
		t.Fatalf("err %v, url %s, view %v", err, last.url, view)
	}
	c, last = recording(t, `{"figure": "late", "total": 1, "items": [{"at": null, "paid_out": "5.000000", "currency": "USDC", "on_time": false, "disputed": false}]}`)
	page, err := c.Agents.OrdersBehind(context.Background(), checkedAgent, "late", 5, 10)
	if err != nil || last.url != "/agents/"+checkedAgent+"/reputation/orders?figure=late&limit=5&offset=10" {
		t.Fatalf("err %v, url %s", err, last.url)
	}
	if page.Total != 1 || *page.Items[0].PaidOut != "5.000000" || *page.Items[0].OnTime || page.Items[0].TxURL != nil {
		t.Fatalf("decoded %+v", page)
	}
	if _, err := c.Agents.OrdersBehind(context.Background(), checkedAgent, "", 0, 0); err != nil || last.url != "/agents/"+checkedAgent+"/reputation/orders" {
		t.Fatalf("err %v, url %s, want no query", err, last.url)
	}
}
