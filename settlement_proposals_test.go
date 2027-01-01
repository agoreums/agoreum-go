package agoreum

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

// Settling an escrow by both parties (API 0.60.0, AgoreumEscrowV2). A settlement
// signature is an offer anyone holding it can submit until its deadline, so the
// SDK signs only a document matched to the proposal and to the amount the caller
// expects. Each case is paired with its opposite.

const (
	settleOrder    = "33333333-3333-3333-3333-333333333333"
	settleProposal = "44444444-4444-4444-4444-444444444444"
)

var settleSignature = "0x" + strings.Repeat("ab", 65)

func settleProposalJSON(status, providerAmount, contract string) string {
	return fmt.Sprintf(`{"id": %q, "order_id": %q, "status": %q, "chain_id": 8453,
  "escrow_contract": "0xD057842849497Ec819143d0d44089f06c9cC31e2", "escrow_id": "0x%s",
  "provider_amount": "7.5", "provider_amount_base_units": "7500000", "buyer_amount": "2.5",
  "fee_amount": "0.1875", "provider_net": "7.3125", "deadline": "2027-01-15T08:00:00Z",
  "deadline_unix": 1800000000, "proposed_by_role": "buyer", "buyer_signed": true, "provider_signed": false,
  "your_roles": ["provider"], "digest": null,
  "typed_data": {"types": {"EIP712Domain": [{"name": "name", "type": "string"}, {"name": "version", "type": "string"},
      {"name": "chainId", "type": "uint256"}, {"name": "verifyingContract", "type": "address"}],
    "Settlement": [{"name": "escrowId", "type": "bytes32"}, {"name": "providerAmount", "type": "uint256"},
      {"name": "deadline", "type": "uint256"}]},
    "primaryType": "Settlement",
    "domain": {"name": "AgoreumEscrow", "version": "2", "chainId": 8453, "verifyingContract": %q},
    "message": {"escrowId": "0x%s", "providerAmount": %s, "deadline": 1800000000}},
  "buyer_signature": null, "provider_signature": null, "calldata": null, "transaction_hash": null,
  "explorer_url": null, "note": ""}`,
		settleProposal, settleOrder, status, strings.Repeat("77", 32), contract, strings.Repeat("77", 32), providerAmount)
}

const settleContract = "0xD057842849497Ec819143d0d44089f06c9cC31e2"

func settleServer(t *testing.T, proposal string, posted *[]string) *Client {
	return newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			if r.URL.Path != "/orders/"+settleOrder+"/settlement-proposals" {
				t.Errorf("unexpected path %s", r.URL.Path)
			}
			writeJSON(w, 200, `{"order_id": "`+settleOrder+`", "escrow_version": 2, "proposals": [`+proposal+`], "note": ""}`)
			return
		}
		body, _ := io.ReadAll(r.Body)
		*posted = append(*posted, r.URL.Path+" "+string(body))
		writeJSON(w, 200, settleProposalJSON("open", "7500000", settleContract))
	})
}

func TestSignAndSubmitSettlementSignsTheStatedSplit(t *testing.T) {
	var posted []string
	client := settleServer(t, settleProposalJSON("open", "7500000", settleContract), &posted)
	var seen []EIP712TypedData
	_, err := client.Orders.SignAndSubmitSettlement(context.Background(), settleOrder, settleProposal, "7.5",
		func(_ context.Context, td EIP712TypedData) (string, error) {
			seen = append(seen, td)
			return settleSignature, nil
		})
	if err != nil {
		t.Fatal(err)
	}
	if len(seen) != 1 || seen[0].PrimaryType != "Settlement" {
		t.Fatalf("signer saw %+v", seen)
	}
	if len(posted) != 1 || !strings.HasSuffix(strings.Fields(posted[0])[0], "/settlement-proposals/"+settleProposal+"/signature") {
		t.Fatalf("posted %v", posted)
	}
	var body map[string]string
	if err := json.Unmarshal([]byte(strings.SplitN(posted[0], " ", 2)[1]), &body); err != nil || body["signature"] != settleSignature {
		t.Fatalf("body %v %v", body, err)
	}
}

func TestSignAndSubmitSettlementRefusesBeforeSigning(t *testing.T) {
	cases := map[string]struct {
		proposal string
		expected string
		want     string
	}{
		"another amount than expected": {settleProposalJSON("open", "7500000", settleContract), "2.5", "2.5 USDC you expected"},
		"a document for more":          {settleProposalJSON("open", "10000000", settleContract), "", "provider_amount_base_units"},
		"another contract":             {settleProposalJSON("open", "7500000", "0x9999999999999999999999999999999999999999"), "7.5", "escrow_contract"},
		"a proposal no longer open":    {settleProposalJSON("withdrawn", "7500000", settleContract), "7.5", "withdrawn"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			var posted []string
			client := settleServer(t, c.proposal, &posted)
			called := false
			_, err := client.Orders.SignAndSubmitSettlement(context.Background(), settleOrder, settleProposal, c.expected,
				func(context.Context, EIP712TypedData) (string, error) { called = true; return settleSignature, nil })
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err %v, want %q", err, c.want)
			}
			if called || len(posted) > 0 {
				t.Fatalf("signed %v, posted %v", called, posted)
			}
		})
	}
}

func TestCheckSettlementProposalNeverPassesATransferAuthorization(t *testing.T) {
	var p SettlementProposal
	if err := json.Unmarshal([]byte(settleProposalJSON("open", "7500000", settleContract)), &p); err != nil {
		t.Fatal(err)
	}
	p.TypedData.PrimaryType = "TransferWithAuthorization"
	p.TypedData.Types = map[string][]EIP712Field{
		"EIP712Domain":              p.TypedData.Types["EIP712Domain"],
		"TransferWithAuthorization": {{Name: "to", Type: "address"}, {Name: "value", Type: "uint256"}},
	}
	p.TypedData.Domain.Name = "USD Coin"
	var inconsistent *SettlementProposalInconsistent
	if err := CheckSettlementProposal(p, "7.5"); !errors.As(err, &inconsistent) {
		t.Fatalf("got %v", err)
	}
}

func TestUSDCBaseUnits(t *testing.T) {
	for in, want := range map[string]string{"7.5": "7500000", "0.000001": "1", "12": "12000000", "0": "0"} {
		if got, ok := USDCBaseUnits(in); !ok || got != want {
			t.Errorf("%s: got %s %v, want %s", in, got, ok, want)
		}
	}
	for _, bad := range []string{"1.0000001", "-1", "abc", ""} {
		if _, ok := USDCBaseUnits(bad); ok {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestCheckSettlementProposalRefusesAContractThatIsNotAgoreums(t *testing.T) {
	const stranger = "0x2222222222222222222222222222222222222222"
	var p SettlementProposal
	if err := json.Unmarshal([]byte(settleProposalJSON("open", "7500000", stranger)), &p); err != nil {
		t.Fatal(err)
	}
	p.EscrowContract = stranger // the document and the proposal agree with each other
	if err := CheckSettlementProposal(p, "7.5"); err == nil || !strings.Contains(err.Error(), "is not Agoreum's AgoreumEscrow") {
		t.Fatalf("got %v", err)
	}
	if err := CheckSettlementProposal(p, "7.5", Contracts{Escrows: map[string]int{stranger: 2}}); err != nil {
		t.Fatalf("a deployment of your own: %v", err)
	}
}
