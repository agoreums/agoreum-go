package agoreum

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

// Opening a dispute by signature: a buyer without ETH can defend what they paid for.
// The statement comes from a server, so each genuine document is paired with the hostile
// ones that imitate it, and the signer must not run for any of those.

const (
	disputeReason   = "The report has no sources, and the order asks for them."
	disputeEscrow   = "0xD057842849497Ec819143d0d44089f06c9cC31e2"
	disputeOperator = "0x417F493fB01747dd701720F6FC29043d58405a9C"
)

func disputeStatement(t *testing.T, rail string, deadline int64) DisputeSignatureRequest {
	t.Helper()
	name, contract, hashField := "AgoreumEscrow", disputeEscrow, "escrowId"
	if rail == "x402" {
		name, contract, hashField = "AgoreumX402Operator", disputeOperator, "paymentInfoHash"
	}
	fields := []map[string]string{{"name": hashField, "type": "bytes32"}}
	message := map[string]any{hashField: "0x" + strings.Repeat("77", 32), "reason": disputeReason, "deadline": deadline}
	if rail != "x402" {
		fields = append(fields, map[string]string{"name": "termsHash", "type": "bytes32"})
		message["termsHash"] = "0x" + strings.Repeat("88", 32)
	}
	fields = append(fields, map[string]string{"name": "reason", "type": "string"}, map[string]string{"name": "deadline", "type": "uint256"})
	raw, err := json.Marshal(map[string]any{
		"order_id": "o", "chain_id": 8453, "contract": strings.ToLower(contract), "signer": "0x" + strings.Repeat("22", 20),
		"digest": "0x00", "reason": disputeReason, "deadline": deadline, "note": "",
		"typed_data": map[string]any{
			"types":       map[string]any{"EIP712Domain": json.RawMessage(domainTypeJSON), "Dispute": fields},
			"primaryType": "Dispute",
			"domain":      map[string]any{"name": name, "version": "2", "chainId": 8453, "verifyingContract": contract},
			"message":     message,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	var req DisputeSignatureRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return req
}

func openDispute(t *testing.T, req DisputeSignatureRequest) (result DisputeRelayResult, signed bool, relayed map[string]any, err error) {
	t.Helper()
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/dispute-signature") {
			raw, _ := json.Marshal(req)
			writeJSON(w, 200, string(raw))
			return
		}
		body, _ := io.ReadAll(r.Body)
		if jsonErr := json.Unmarshal(body, &relayed); jsonErr != nil {
			t.Errorf("relay body: %v", jsonErr)
		}
		writeJSON(w, 200, `{"order_id": "o", "status": "recorded", "transaction_hash": "0xee", "explorer_url": ""}`)
	})
	result, err = c.Orders.SignAndOpenDispute(context.Background(), "o", disputeReason,
		func(context.Context, EIP712TypedData) (string, error) { signed = true; return deliverySignature, nil })
	return
}

func TestOneSignatureOpensADispute(t *testing.T) {
	deadline := time.Now().Add(time.Hour).Unix()
	for _, rail := range []string{"escrow", "x402"} {
		result, signed, relayed, err := openDispute(t, disputeStatement(t, rail, deadline))
		if err != nil || !signed || result.Status != "recorded" {
			t.Fatalf("%s: %+v signed %v: %v", rail, result, signed, err)
		}
		if relayed["reason"] != disputeReason || relayed["signature"] != deliverySignature || relayed["deadline"] != float64(deadline) {
			t.Errorf("%s: relayed %v", rail, relayed)
		}
	}
}

func TestAnythingButTheDisputeIsRefusedBeforeSigning(t *testing.T) {
	deadline := time.Now().Add(time.Hour).Unix()
	contract := func(r *DisputeSignatureRequest, address string) {
		r.Contract, r.TypedData.Domain.VerifyingContract = address, address
	}
	for label, change := range map[string]func(*DisputeSignatureRequest){
		"a USDC transfer": func(r *DisputeSignatureRequest) {
			r.TypedData.PrimaryType = "TransferWithAuthorization"
			r.TypedData.Types = map[string][]EIP712Field{
				"EIP712Domain": r.TypedData.Types["EIP712Domain"], "TransferWithAuthorization": {{Name: "to", Type: "address"}},
			}
			r.TypedData.Domain.Name = "USD Coin"
			r.TypedData.Message = EIP712Message{"to": "0x" + strings.Repeat("66", 20)}
		},
		"a contract that is not Agoreum's": func(r *DisputeSignatureRequest) { contract(r, "0x"+strings.Repeat("99", 20)) },
		"the version 1 contract":           func(r *DisputeSignatureRequest) { contract(r, "0x0D8eEA79e7C4C57FBe0c31581142Cb87e2C9E1C9") },
		"version 1's domain":               func(r *DisputeSignatureRequest) { r.TypedData.Domain.Version = "1" },
		"another chain in the domain":      func(r *DisputeSignatureRequest) { r.TypedData.Domain.ChainID = 1 },
		"a chain Agoreum is not on":        func(r *DisputeSignatureRequest) { r.ChainID, r.TypedData.Domain.ChainID = 1, 1 },
		"other words than the buyer's": func(r *DisputeSignatureRequest) {
			r.Reason, r.TypedData.Message["reason"] = "I withdraw every complaint.", "I withdraw every complaint."
		},
		"other words only in what is signed":   func(r *DisputeSignatureRequest) { r.TypedData.Message["reason"] = "Nothing is wrong here." },
		"a deadline that is not the one shown": func(r *DisputeSignatureRequest) { r.Deadline += 60 },
		"one more field":                       func(r *DisputeSignatureRequest) { r.TypedData.Message["to"] = "0x" + strings.Repeat("66", 20) },
		"another type beside it":               func(r *DisputeSignatureRequest) { r.TypedData.Types["Permit"] = nil },
		"a split under the same name":          func(r *DisputeSignatureRequest) { r.TypedData.PrimaryType = "Settlement" },
		"a deadline next year":                 func(r *DisputeSignatureRequest) { *r = disputeStatement(t, "escrow", deadline+365*86400) },
	} {
		req := disputeStatement(t, "escrow", deadline)
		change(&req)
		_, signed, relayed, err := openDispute(t, req)
		var refused *DisputeRequestInconsistent
		if !errors.As(err, &refused) || signed || relayed != nil {
			t.Errorf("%s: signed %v, relayed %v, error %v", label, signed, relayed, err)
		}
	}
}

func TestADeploymentOfYourOwnNamesItsContracts(t *testing.T) {
	req := disputeStatement(t, "escrow", time.Now().Add(time.Hour).Unix())
	mine := "0x" + strings.Repeat("44", 20)
	req.Contract, req.TypedData.Domain.VerifyingContract = mine, mine
	if err := CheckDisputeRequest(req, disputeReason, Contracts{Escrows: map[string]int{mine: 2}}); err != nil {
		t.Errorf("your own contract was refused: %v", err)
	}
	if err := CheckDisputeRequest(req, disputeReason, Contracts{Escrows: map[string]int{mine: 1}}); err == nil {
		t.Error("a version 1 contract was accepted")
	}
}
