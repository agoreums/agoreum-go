package agoreum

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

// Funding with one signature: the SDK signs only this order's own
// authorization. The vector is the contract's: AgoreumEscrowV2 computed the
// nonce and accepted the calldata in it
// (apps/api/tests/fixtures/escrow_v2_funding_vector.json).

const (
	signOrder  = "66666666-6666-6666-6666-666666666666"
	signPayer  = "0xc77385Fa3f8e58D538462Ec26eDf260373BfDeF0"
	signEscrow = "0x2e234DAe75C793f67A35089C9d99245E1C58470b"
	signERC20  = "0x5615dEB798BB3E4dFa0139dFa1b3D433Cc23b72f"
	// The vector's contracts were test deployments. An order to pay names Agoreum's own.
	liveEscrow  = "0xD057842849497Ec819143d0d44089f06c9cC31e2"
	liveUSDC    = "0x833589fCD6eDb6E08f4c7C32D4f71b54bdA02913"
	signSeller  = "0x970AbF4Ba687C652C61e6fCB6747D250b9fc9Ed4"
	signAnother = "0x1111111111111111111111111111111111111111"
)

func signTerms(t *testing.T) map[string]any {
	t.Helper()
	terms := map[string]any{
		"order_id": signOrder, "settlement_rail": "escrow", "chain_id": 8453, "escrow_version": 2,
		"escrow_contract": liveEscrow, "token_address": liveUSDC, "provider_address": signSeller, "evaluator": nil,
		"escrow_id":         "0x4ca4734f43ae56ca595e277bbcc1c1d376c04403088792925635b1113f2bb88a",
		"amount_base_units": "200000000", "delivery_window_seconds": 259200, "auto_release_window_seconds": 259200,
	}
	var in fundingInstructions
	raw, _ := json.Marshal(terms)
	if err := json.Unmarshal(raw, &in); err != nil {
		t.Fatal(err)
	}
	nonce, err := fundingNonce(in)
	if err != nil {
		t.Fatal(err)
	}
	field := func(name, kind string) map[string]any { return map[string]any{"name": name, "type": kind} }
	terms["authorization"] = map[string]any{
		"valid_before": 1800000000,
		"typed_data": map[string]any{
			"types": map[string]any{
				"EIP712Domain": []any{field("name", "string"), field("version", "string"), field("chainId", "uint256"), field("verifyingContract", "address")},
				"ReceiveWithAuthorization": []any{field("from", "address"), field("to", "address"), field("value", "uint256"),
					field("validAfter", "uint256"), field("validBefore", "uint256"), field("nonce", "bytes32")},
			},
			"primaryType": "ReceiveWithAuthorization",
			"domain":      map[string]any{"name": "USD Coin", "version": "2", "chainId": 8453, "verifyingContract": liveUSDC},
			"message": map[string]any{"from": zeroAddress, "to": liveEscrow, "value": "200000000",
				"validAfter": "0", "validBefore": "1800000000", "nonce": nonce},
		},
	}
	return terms
}

func signPart(terms map[string]any, part string) map[string]any {
	return terms["authorization"].(map[string]any)["typed_data"].(map[string]any)[part].(map[string]any)
}

func TestKeccakAndTheContractsNonce(t *testing.T) {
	for in, want := range map[string]string{
		"":    "c5d2460186f7233c927e7db2dcc703c0e500b653ca82273b7bfad8045d85a470",
		"abc": "4e03657aea45a94fc7d47ba826c8d667c0d1e6e33a64a036ec44f58fa12d6c45",
		// A block is 136 bytes, and these lengths pad differently.
		strings.Repeat("Z", 135): "03c527855334eb2e62b3b9b4d02ab76721707d3dde5fb218369640ee2edc7f3a",
		strings.Repeat("Z", 136): "ddc757d2caa82320e140f35833c18e8cc3b230b2b9a48def3d98461ffae81716",
		strings.Repeat("Z", 137): "37a14cb79c82d4b7d837a3f8ea134a324b138a5e4e3bb0814b75e52b17975b9c",
		strings.Repeat("Z", 272): "55f08c872f52ae47a17f2ed98203965fe6361a0a3036291c800eaec1fefe1a7e",
	} {
		got := keccak256([]byte(in))
		if hex.EncodeToString(got[:]) != want {
			t.Errorf("keccak256(%q) = %x", in, got)
		}
	}
	evaluator := "0x761cd038E5e7F7FA5C993209698f18211330726b"
	nonce, err := fundingNonce(fundingInstructions{
		EscrowContract: signEscrow, TokenAddress: signERC20, ProviderAddress: signSeller, Evaluator: &evaluator,
		EscrowID:        "0x4ca4734f43ae56ca595e277bbcc1c1d376c04403088792925635b1113f2bb88a",
		AmountBaseUnits: "200000000", DeliveryWindowSeconds: "259200", AutoReleaseWindowSecond: "259200",
	})
	if err != nil || nonce != "0xfea033ead61684e27a842a2e323b8b6b52912105ce3b55561e49b1a47b1c311d" {
		t.Fatalf("nonce = %s, %v; the contract computed another", nonce, err)
	}
}

func TestAuthorizationToSignRefusesAnyOtherDocument(t *testing.T) {
	raw, _ := json.Marshal(signTerms(t))
	document, err := AuthorizationToSign(raw, signPayer)
	if err != nil || document.Message["from"] != signPayer {
		t.Fatalf("an honest document was refused: %v (from %q)", err, document.Message["from"])
	}
	for reason, change := range map[string]func(map[string]any){
		"recipient is not the escrow contract":    func(m map[string]any) { signPart(m, "message")["to"] = signAnother },
		"value is not the order amount":           func(m map[string]any) { signPart(m, "message")["value"] = "200000001" },
		"validAfter is not zero":                  func(m map[string]any) { signPart(m, "message")["validAfter"] = "1" },
		"validBefore is not the published expiry": func(m map[string]any) { signPart(m, "message")["validBefore"] = "1800000001" },
		"nonce is not the contract's nonce":       func(m map[string]any) { m["provider_address"] = signAnother },
		"has no field for":                        func(m map[string]any) { signPart(m, "message")["spender"] = signAnother },
		"chainId is not the instructions' chain":  func(m map[string]any) { signPart(m, "domain")["chainId"] = 1 },
		"verifyingContract is not the token":      func(m map[string]any) { signPart(m, "domain")["verifyingContract"] = signAnother },
		"is not USDC's on chain":                  func(m map[string]any) { signPart(m, "domain")["name"] = "Permit2" },
		"name an evaluator":                       func(m map[string]any) { m["evaluator"] = signAnother },
		"not ReceiveWithAuthorization": func(m map[string]any) {
			m["authorization"].(map[string]any)["typed_data"].(map[string]any)["primaryType"] = "Permit"
		},
	} {
		terms := signTerms(t)
		change(terms)
		raw, _ := json.Marshal(terms)
		_, err := AuthorizationToSign(raw, signPayer)
		var refused *FundingInstructionsInconsistent
		if !errors.As(err, &refused) || !strings.Contains(err.Error(), reason) {
			t.Errorf("want a refusal saying %q, got %v", reason, err)
		}
	}
	terms := signTerms(t)
	terms["authorization"] = nil
	raw, _ = json.Marshal(terms)
	if _, err := AuthorizationToSign(raw, signPayer); !errors.Is(err, ErrSignatureFundingNotOffered) {
		t.Errorf("an order without the offer answered %v", err)
	}
}

func TestFundWithSignature(t *testing.T) {
	signature := "0x" + strings.Repeat("ab", 65)
	run := func(terms map[string]any, answer string) (FundingSignatureResult, []string, int, error) {
		var posted []string
		signed := 0
		client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet {
				raw, _ := json.Marshal(terms)
				writeJSON(w, 200, string(raw))
				return
			}
			body, _ := io.ReadAll(r.Body)
			posted = append(posted, r.URL.Path+" "+string(body))
			writeJSON(w, 200, `{"status": "submitted", "transaction_hash": "0x`+strings.Repeat("cd", 32)+`"}`)
		})
		result, err := client.Orders.FundWithSignature(context.Background(), signOrder, signPayer,
			func(_ context.Context, document EIP712TypedData) (string, error) {
				signed++
				return answer, nil
			})
		return result, posted, signed, err
	}

	result, posted, signed, err := run(signTerms(t), signature)
	if err != nil || result.Status != "submitted" || signed != 1 || len(posted) != 1 ||
		!strings.HasPrefix(posted[0], "/orders/"+signOrder+"/funding-signature ") ||
		!strings.Contains(posted[0], signature) || !strings.Contains(posted[0], signPayer) {
		t.Fatalf("result %+v, posted %v, signed %d, err %v", result, posted, signed, err)
	}
	wrong := signTerms(t)
	signPart(wrong, "message")["to"] = signAnother
	if _, posted, signed, err := run(wrong, signature); err == nil || signed != 0 || len(posted) != 0 {
		t.Errorf("a wrong document was signed %d times and posted %v (err %v)", signed, posted, err)
	}
	if _, posted, _, err := run(signTerms(t), "nope"); err == nil || len(posted) != 0 {
		t.Errorf("something that is not a signature was posted: %v (err %v)", posted, err)
	}
}
