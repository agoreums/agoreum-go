package agoreum

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestAnIDThatNamesNothingIsRefusedBeforeAnythingIsSent(t *testing.T) {
	asked := 0
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		asked++
		if r.URL.EscapedPath() != "/agents/..%2Forders%2Freceived" {
			t.Errorf("asked for %s", r.URL.EscapedPath())
		}
		writeJSON(w, 200, `{}`)
	})
	for _, id := range []string{"", ".", ".."} {
		if _, err := c.Orders.Get(context.Background(), id); err == nil || !strings.Contains(err.Error(), "only dots") {
			t.Errorf("id %q: %v", id, err)
		}
		if _, err := c.Orders.Events(context.Background(), id); err == nil {
			t.Errorf("id %q in the middle of a path was sent", id)
		}
	}
	if _, err := c.Agents.Get(context.Background(), "../orders/received"); err != nil {
		t.Fatal(err)
	}
	if asked != 1 {
		t.Errorf("asked %d times, want 1", asked)
	}
}

func TestARedirectIsAnErrorAndTheKeyIsNotTakenAlong(t *testing.T) {
	var keys []string
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		keys = append(keys, r.Header.Get("X-API-Key"))
		writeJSON(w, 200, `{}`)
	}))
	defer other.Close()
	here := httptest.NewServer(http.RedirectHandler(other.URL, http.StatusTemporaryRedirect))
	defer here.Close()

	mine := &http.Client{}
	for _, opts := range [][]Option{{WithBaseURL(here.URL)}, {WithBaseURL(here.URL), WithHTTPClient(mine)}} {
		c, err := NewClient("ak_test", opts...)
		if err != nil {
			t.Fatal(err)
		}
		var apiErr *APIError
		if _, err := c.Me(context.Background()); !errors.As(err, &apiErr) || apiErr.StatusCode != 307 {
			t.Errorf("a redirect gave %v", err)
		}
	}
	if len(keys) != 0 {
		t.Errorf("the key went to another host: %v", keys)
	}
	if mine.CheckRedirect != nil {
		t.Error("the caller's own client was changed")
	}
}

func TestATimeoutNeverChangesTheCallersOwnClient(t *testing.T) {
	mine := &http.Client{Timeout: time.Minute}
	c, _ := NewClient("ak_test", WithHTTPClient(mine), WithTimeout(time.Second))
	if mine.Timeout != time.Minute || c.httpClient.Timeout != time.Minute {
		t.Errorf("mine %v, used %v", mine.Timeout, c.httpClient.Timeout)
	}
	c, _ = NewClient("ak_test", WithTimeout(time.Second))
	if c.httpClient.Timeout != time.Second {
		t.Errorf("WithTimeout alone gave %v", c.httpClient.Timeout)
	}
}

func TestAnAbsentRetryAfterIsZeroAndAnOrderKeepsItsWholePayload(t *testing.T) {
	if got := parseAPIError(404, nil, parseRetryAfter("")).RetryAfter; got != 0 {
		t.Errorf("RetryAfter = %v", got)
	}
	var o Order
	if err := json.Unmarshal([]byte(`{"id":"o","settlement_rail":"escrow","escrow":{"version":2}}`), &o); err != nil {
		t.Fatal(err)
	}
	escrow, _ := o.Raw["escrow"].(map[string]any)
	if o.ID != "o" || o.SettlementRail != "escrow" || escrow["version"] != float64(2) {
		t.Errorf("%+v", o)
	}
	var former *ErrNotCanonicalisable = &NotCanonicalisable{Path: "a", Reason: "b"}
	if former.Error() != "a: b" {
		t.Error(former)
	}
}
