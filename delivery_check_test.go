package agoreum

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
)

// The delivery statement is checked before the signer runs (0.7.0-rc.15,
// outside reports, December 2026). Each hostile document is paired with the
// genuine one it imitates, and the v2 shapes, whose deadline is a JSON number,
// decode and pass.

const domainTypeJSON = `[{"name": "name", "type": "string"}, {"name": "version", "type": "string"},
  {"name": "chainId", "type": "uint256"}, {"name": "verifyingContract", "type": "address"}]`

const contractAddr = "0x1111111111111111111111111111111111111111"

func decodeRequest(t *testing.T, raw string) DeliverySignatureRequest {
	t.Helper()
	var req DeliverySignatureRequest
	if err := json.Unmarshal([]byte(raw), &req); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return req
}

func requestWith(rail, typed string) string {
	return `{"order_id": "o", "settlement_rail": "` + rail + `", "chain_id": 8453, "contract": "` + contractAddr +
		`", "signer": "0x2222222222222222222222222222222222222222", "digest": "0x00", "typed_data": ` + typed +
		`, "delivery_deadline": null, "delivered_at": null, "note": ""}`
}

func TestEveryV2ShapeDecodesAndPasses(t *testing.T) {
	escrow := `{"types": {"EIP712Domain": ` + domainTypeJSON + `, "Delivery": [{"name": "escrowId", "type": "bytes32"},
    {"name": "termsHash", "type": "bytes32"}, {"name": "deadline", "type": "uint256"}]}, "primaryType": "Delivery",
    "domain": {"name": "AgoreumEscrow", "version": "2", "chainId": 8453, "verifyingContract": "` + contractAddr + `"},
    "message": {"escrowId": "0x` + strings.Repeat("77", 32) + `", "termsHash": "0x` + strings.Repeat("88", 32) + `", "deadline": 1800000000}}`
	operator := `{"types": {"EIP712Domain": ` + domainTypeJSON + `, "Delivery": [{"name": "paymentInfoHash", "type": "bytes32"},
    {"name": "deadline", "type": "uint256"}]}, "primaryType": "Delivery",
    "domain": {"name": "AgoreumX402Operator", "version": "2", "chainId": 8453, "verifyingContract": "` + contractAddr + `"},
    "message": {"paymentInfoHash": "0x` + strings.Repeat("77", 32) + `", "deadline": 1800000000}}`
	for rail, typed := range map[string]string{"escrow": escrow, "x402-auth-capture": operator} {
		req := decodeRequest(t, requestWith(rail, typed))
		if req.TypedData.Message["deadline"] != "1800000000" {
			t.Errorf("%s: deadline decoded as %q, want its exact digits", rail, req.TypedData.Message["deadline"])
		}
		if err := CheckDeliveryRequest(req); err != nil {
			t.Errorf("%s: a genuine v2 statement was refused: %v", rail, err)
		}
	}
}

func TestHostileStatementsAreRefusedBeforeSigning(t *testing.T) {
	transfer := `{"types": {"EIP712Domain": ` + domainTypeJSON + `, "TransferWithAuthorization": [{"name": "from", "type": "address"},
    {"name": "to", "type": "address"}, {"name": "value", "type": "uint256"}, {"name": "validAfter", "type": "uint256"},
    {"name": "validBefore", "type": "uint256"}, {"name": "nonce", "type": "bytes32"}]}, "primaryType": "TransferWithAuthorization",
    "domain": {"name": "USD Coin", "version": "2", "chainId": 8453, "verifyingContract": "0x833589fCD6eDb6E08f4c7C32D4f71b54bdA02913"},
    "message": {"from": "0x2222222222222222222222222222222222222222", "to": "0x6666666666666666666666666666666666666666",
    "value": "100000000", "validAfter": "0", "validBefore": "99999999999", "nonce": "0x` + strings.Repeat("00", 32) + `"}}`
	genuine := `{"types": {"EIP712Domain": ` + domainTypeJSON + `, "Delivery": [{"name": "escrowId", "type": "bytes32"}]},
    "primaryType": "Delivery", "domain": {"name": "AgoreumEscrow", "version": "1", "chainId": 8453, "verifyingContract": "` +
		contractAddr + `"}, "message": {"escrowId": "0x` + strings.Repeat("77", 32) + `"}}`
	otherContract := strings.Replace(genuine, contractAddr, "0x9999999999999999999999999999999999999999", 1)
	otherChain := strings.Replace(genuine, `"chainId": 8453`, `"chainId": 1`, 1)

	if err := CheckDeliveryRequest(decodeRequest(t, requestWith("escrow", genuine))); err != nil {
		t.Fatalf("the genuine statement was refused: %v", err)
	}
	for label, typed := range map[string]string{
		"a USDC transfer authorization": transfer, "another contract": otherContract, "another chain": otherChain,
	} {
		var posted []string
		signerCalled := false
		c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet {
				writeJSON(w, 200, requestWith("escrow", typed))
				return
			}
			posted = append(posted, r.URL.Path)
			writeJSON(w, 200, `{}`)
		})
		_, err := c.Orders.SignAndRecordDelivery(context.Background(), "o",
			func(context.Context, EIP712TypedData) (string, error) {
				signerCalled = true
				return deliverySignature, nil
			})
		var refused *DeliveryRequestInconsistent
		if !errors.As(err, &refused) {
			t.Errorf("%s: err = %v, want DeliveryRequestInconsistent", label, err)
		}
		if signerCalled || len(posted) != 0 {
			t.Errorf("%s: signer called %v, posted %d", label, signerCalled, len(posted))
		}
	}
	// The same genuine statement presented for the other rail is refused too.
	if err := CheckDeliveryRequest(decodeRequest(t, requestWith("x402-auth-capture", genuine))); err == nil {
		t.Error("an escrow statement was accepted on the x402 rail")
	}
}
