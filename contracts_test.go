package agoreum

// A server that lies consistently: every field agrees with every other, and all
// are wrong. The pins and Expected are what a buyer has that the server did not
// send, so each test changes the instructions everywhere at once, the way a
// hostile server would, and only those two can refuse them.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

const thief = "0xbad0bad0bad0bad0bad0bad0bad0bad0bad0bad0"

func refusedFor(t *testing.T, err error, reason string) {
	t.Helper()
	var refused *PaymentRefused
	if !errors.As(err, &refused) || !strings.Contains(err.Error(), reason) {
		t.Errorf("want a refusal saying %q, got %v", reason, err)
	}
}

// signedFor is an honest version 2 order with over applied, and the document to
// sign made to fit whatever the terms then are.
func signedFor(t *testing.T, over map[string]any) []byte {
	t.Helper()
	terms := signTerms(t)
	for k, v := range over {
		terms[k] = v
	}
	raw, _ := json.Marshal(terms)
	var in fundingInstructions
	if err := json.Unmarshal(raw, &in); err != nil {
		t.Fatal(err)
	}
	nonce, err := fundingNonce(in)
	if err != nil {
		t.Fatal(err)
	}
	signPart(terms, "message")["to"] = terms["escrow_contract"]
	signPart(terms, "message")["nonce"] = nonce
	signPart(terms, "domain")["verifyingContract"] = terms["token_address"]
	raw, _ = json.Marshal(terms)
	return raw
}

// x402For is the x402 vector under Agoreum's own operator on Base Sepolia with
// over applied to its paymentInfo, and hidden applied only to what the nonce is
// made from.
func x402For(t *testing.T, over, hidden map[string]any) []byte {
	t.Helper()
	var d map[string]any
	if err := json.Unmarshal(loadVector(t).Instructions, &d); err != nil {
		t.Fatal(err)
	}
	known, _ := PublishedContracts(84532)
	offer := d["payment_required"].(map[string]any)["accepts"].([]any)[0].(map[string]any)
	info := offer["extra"].(map[string]any)["paymentInfo"].(map[string]any)
	info["operator"] = known.Operators[0]
	for k, v := range over {
		info[k] = v
	}
	d["operator_contract"], d["provider_address"], offer["payTo"] = info["operator"], info["receiver"], info["receiver"]
	behind := map[string]any{}
	for k, v := range info {
		behind[k] = v
	}
	for k, v := range hidden {
		behind[k] = v
	}
	// An info that cannot be hashed has no nonce; the old one stays.
	if nonce, err := paymentNonce(behind, 84532, d["escrow_contract"].(string)); err == nil {
		d["erc3009_nonce"] = nonce
		d["typed_data"].(map[string]any)["message"].(map[string]any)["nonce"] = nonce
	}
	raw, _ := json.Marshal(d)
	return raw
}

func TestWhatAgoreumPublishesIsAccepted(t *testing.T) {
	if _, err := TransactionsFromInstructions(fundingInstructionsJSON(t, nil)); err != nil {
		t.Errorf("version 1: %v", err)
	}
	if _, err := AuthorizationToSign(signedFor(t, nil), signPayer); err != nil {
		t.Errorf("version 2: %v", err)
	}
	if _, err := NewX402Authorization(x402For(t, nil, nil)); err != nil {
		t.Errorf("x402: %v", err)
	}
	whole := regexp.MustCompile(`^0x[0-9a-fA-F]{40}$`)
	for _, chain := range []int64{8453, 84532} {
		known, ok := PublishedContracts(chain)
		if !ok {
			t.Fatalf("nothing published on %d", chain)
		}
		named := append([]string{known.USDC, known.AuthCaptureEscrow, known.TokenCollector}, known.Operators...)
		for address := range known.Escrows {
			named = append(named, address)
		}
		seen := map[string]bool{}
		for _, address := range named {
			if !whole.MatchString(address) || seen[strings.ToLower(address)] {
				t.Errorf("chain %d: %q is malformed or named twice", chain, address)
			}
			seen[strings.ToLower(address)] = true
		}
	}
}

func TestTheAnswerCannotBeUsedToChangeThePins(t *testing.T) {
	mine, _ := PublishedContracts(8453)
	mine.Escrows[thief], mine.Operators[0] = 1, thief
	again, _ := PublishedContracts(8453)
	if again.Escrows[thief] != 0 || again.Operators[0] == thief {
		t.Error("changing one copy changed what the SDK checks against")
	}
}

func TestAConsistentLieAboutTheContractsIsRefused(t *testing.T) {
	published, _ := PublishedContracts(84532)
	var elsewhere string
	for address, version := range published.Escrows {
		if version == 2 {
			elsewhere = address
		}
	}
	for reason, lies := range map[string][]map[string]any{
		"is not an Agoreum escrow": {{"escrow_contract": thief}, {"escrow_contract": elsewhere}},
		"is not USDC":              {{"token_address": thief}},
		"no contracts on chain 1":  {{"chain_id": 1}},
		"6 decimals":               {{"token_decimals": 2}},
		"is version 1":             {{"escrow_contract": fundingEscrow}},
	} {
		for _, lie := range lies {
			_, err := TransactionsFromInstructions(signedFor(t, lie))
			refusedFor(t, err, reason)
			_, err = AuthorizationToSign(signedFor(t, lie), signPayer)
			refusedFor(t, err, reason)
		}
	}
	_, err := NewX402Authorization(x402For(t, map[string]any{"operator": thief}, nil))
	refusedFor(t, err, "is not an Agoreum operator")
	published.Operators = []string{thief}
	if _, err := NewX402Authorization(x402For(t, map[string]any{"operator": thief}, nil), Expected{Contracts: &published}); err != nil {
		t.Errorf("a deployment of one's own was refused: %v", err)
	}
}

func TestWhatTheBuyerExpectedDecides(t *testing.T) {
	for reason, expect := range map[string]Expected{
		"200000000 base units are asked, more than 199.999999 USDC": {MaxAmount: "199.999999"},
		"not to " + thief:          {Provider: thief},
		"on chain 8453, not 84532": {ChainID: 84532},
	} {
		_, err := TransactionsFromInstructions(signedFor(t, nil), expect)
		refusedFor(t, err, reason)
		_, err = AuthorizationToSign(signedFor(t, nil), signPayer, expect)
		refusedFor(t, err, reason)
	}
	for reason, expect := range map[string]Expected{
		"102564102 base units are asked, more than 102.56 USDC": {MaxAmount: "102.56"},
		"not to " + thief:          {Provider: thief},
		"on chain 84532, not 8453": {ChainID: 8453},
	} {
		_, err := NewX402Authorization(x402For(t, nil, nil), expect)
		refusedFor(t, err, reason)
	}
	agreed := Expected{MaxAmount: "200", Provider: strings.ToLower(signSeller), ChainID: 8453}
	if _, err := AuthorizationToSign(signedFor(t, nil), signPayer, agreed); err != nil {
		t.Errorf("exactly the agreed payment was refused: %v", err)
	}
	for _, wrong := range []Expected{
		{MaxAmount: "ten"}, {MaxAmount: "-1"}, {MaxAmount: "0"}, {MaxAmount: "NaN"}, {MaxAmount: " "}, {MaxAmount: "0.0000001"},
		{Provider: "seller.eth"},
	} {
		if _, err := TransactionsFromInstructions(signedFor(t, nil), wrong); err == nil || !strings.Contains(err.Error(), "is not an a") {
			t.Errorf("%+v was taken for no limit (err %v)", wrong, err)
		}
	}
	if _, err := TransactionsFromInstructions(signedFor(t, nil), agreed, agreed); err == nil {
		t.Error("two expectations were taken")
	}
}

func TestTheX402NonceIsThisPaymentsOwn(t *testing.T) {
	v := loadVector(t)
	var d map[string]any
	_ = json.Unmarshal(v.Instructions, &d)
	info := d["payment_required"].(map[string]any)["accepts"].([]any)[0].(map[string]any)["extra"].(map[string]any)["paymentInfo"].(map[string]any)
	if nonce, err := paymentNonce(info, 84532, d["escrow_contract"].(string)); err != nil || nonce != d["erc3009_nonce"] {
		t.Fatalf("nonce = %s, %v; the API and the collector compute %v", nonce, err, d["erc3009_nonce"])
	}
	// The signature covers only the nonce, so this is where a thief would hide.
	for _, hidden := range []map[string]any{
		{"operator": thief}, {"receiver": thief}, {"feeReceiver": thief}, {"maxFeeBps": 10000}, {"salt": "1"},
	} {
		_, err := NewX402Authorization(x402For(t, nil, hidden))
		if !errors.Is(err, ErrX402InstructionsInconsistent) || !strings.Contains(err.Error(), "not the nonce of this paymentInfo") {
			t.Errorf("an honest page over the nonce of %v: %v", hidden, err)
		}
	}
	for _, broken := range []map[string]any{{"salt": "-1"}, {"salt": nil}, {"feeReceiver": "0x12"}, {"refundExpiry": "soon"}} {
		_, err := NewX402Authorization(x402For(t, broken, nil))
		if !errors.Is(err, ErrX402InstructionsInconsistent) || !strings.Contains(err.Error(), "not the nonce of this paymentInfo") {
			t.Errorf("a paymentInfo with %v: %v", broken, err)
		}
	}
}

func TestTheClientRefusesBeforeAnySignatureOrSend(t *testing.T) {
	cheap := Expected{MaxAmount: "1"}
	for name, body := range map[string][]byte{"fund": signedFor(t, nil), "sign": signedFor(t, nil), "x402": x402For(t, nil, nil)} {
		var methods []string
		client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			methods = append(methods, r.Method)
			writeJSON(w, 200, string(body))
		})
		asked := 0
		sign := func(context.Context, EIP712TypedData) (string, error) {
			asked++
			return "0x" + strings.Repeat("ab", 65), nil
		}
		var err error
		switch name {
		case "fund":
			_, err = client.Orders.Fund(context.Background(), signOrder, func(context.Context, FundingTransaction) (string, error) {
				asked++
				return "0x" + strings.Repeat("ab", 32), nil
			}, cheap)
		case "sign":
			_, err = client.Orders.FundWithSignature(context.Background(), signOrder, signPayer, sign, cheap)
		case "x402":
			_, err = client.Orders.AuthorizeAndSubmitX402(context.Background(), signOrder, signPayer, sign, cheap)
		}
		refusedFor(t, err, "more than 1 USDC")
		if asked != 0 || !reflect.DeepEqual(methods, []string{http.MethodGet}) {
			t.Errorf("%s: asked %d times, requests %v", name, asked, methods)
		}
	}
}
