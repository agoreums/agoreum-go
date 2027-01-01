package agoreum

// Funding a version 2 escrow with one signature: no approval, no transaction,
// no ETH.
//
// AgoreumEscrowV2's createEscrowWithAuthorization takes USDC with the buyer's
// ERC-3009 ReceiveWithAuthorization. The buyer signs once and Agoreum sends the
// call and pays its gas. Orders that support it carry "authorization" in their
// payment instructions (API 0.64.0).
//
// The signature moves money, so nothing is signed unless the document is
// exactly this order's: USDC's ReceiveWithAuthorization and nothing else, on the
// chain and token the instructions name, for the order's amount, payable to the
// escrow contract, with the nonce the contract gives these terms. That nonce is
// computed here from the escrow id, provider, token, amount, both windows and
// evaluator, and the contract computes it again when the call arrives, so a
// signature over it can fund this order on these terms and nothing else. The
// SDK never sees a key.

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/bits"
	"net/http"
	"net/url"
	"strings"
)

const fundingType = "Funding(bytes32 escrowId,address provider,address token,uint256 amount," +
	"uint64 deliveryWindow,uint64 autoReleaseWindow,address evaluator)"

// ErrSignatureFundingNotOffered is returned when an order's instructions carry
// no authorization; fund it with the two transactions (Orders.Fund).
var ErrSignatureFundingNotOffered = errors.New("agoreum: this order cannot be funded by a signature; use Orders.Fund, or Orders.AuthorizeAndSubmitX402 on the x402 rail")

// FundingSignatureResult is what the relay did. It is not whether the order is
// funded; read the order for that. Status is funded_on_chain, submitted or
// already_funded.
type FundingSignatureResult struct {
	OrderID         string  `json:"order_id"`
	OrderRef        string  `json:"order_reference"`
	Status          string  `json:"status"`
	EscrowID        string  `json:"escrow_id"`
	EscrowContract  string  `json:"escrow_contract"`
	ChainID         int64   `json:"chain_id"`
	TransactionHash *string `json:"transaction_hash"`
	ExplorerURL     *string `json:"explorer_url"`
	OrderStatus     string  `json:"order_status"`
	Note            string  `json:"note"`
}

func keccakPermute(a *[25]uint64) {
	lfsr := 1
	for round := 0; round < 24; round++ {
		var c [5]uint64
		for x := range c {
			c[x] = a[x] ^ a[x+5] ^ a[x+10] ^ a[x+15] ^ a[x+20]
		}
		for x := 0; x < 5; x++ {
			d := c[(x+4)%5] ^ bits.RotateLeft64(c[(x+1)%5], 1)
			for y := 0; y < 25; y += 5 {
				a[x+y] ^= d
			}
		}
		x, y, lane := 1, 0, a[1]
		for t := 0; t < 24; t++ {
			x, y = y, (2*x+3*y)%5
			lane, a[x+5*y] = a[x+5*y], bits.RotateLeft64(lane, (t+1)*(t+2)/2%64)
		}
		for row := 0; row < 25; row += 5 {
			var r [5]uint64
			copy(r[:], a[row:row+5])
			for i := range r {
				a[row+i] = r[i] ^ (^r[(i+1)%5] & r[(i+2)%5])
			}
		}
		for j := 0; j < 7; j++ {
			lfsr = (lfsr<<1 ^ (lfsr>>7)*0x71) & 0xff
			if lfsr&2 != 0 {
				a[0] ^= 1 << ((1 << j) - 1)
			}
		}
	}
}

// keccak256 is Ethereum's Keccak-256; the standard library has none.
func keccak256(data []byte) [32]byte {
	const rate = 136
	padded := make([]byte, len(data)+rate-len(data)%rate)
	copy(padded, data)
	padded[len(data)] |= 0x01
	padded[len(padded)-1] |= 0x80
	var state [25]uint64
	for start := 0; start < len(padded); start += rate {
		for i := 0; i < rate/8; i++ {
			state[i] ^= binary.LittleEndian.Uint64(padded[start+8*i:])
		}
		keccakPermute(&state)
	}
	var out [32]byte
	for i := 0; i < 4; i++ {
		binary.LittleEndian.PutUint64(out[8*i:], state[i])
	}
	return out
}

func fundingNonce(in fundingInstructions) (string, error) {
	if !bytes32Pattern.MatchString(in.EscrowID) {
		return "", inconsistent("escrow_id is not 32 bytes: %q", in.EscrowID)
	}
	evaluator := zeroAddress
	if in.Evaluator != nil && *in.Evaluator != "" {
		evaluator = *in.Evaluator
	}
	typehash := keccak256([]byte(fundingType))
	words := hex.EncodeToString(typehash[:])
	for _, part := range []struct {
		value, name string
		bits        uint // 0 is an address
	}{
		{in.EscrowContract, "escrow_contract", 0},
		{in.EscrowID, "escrow_id", 256},
		{in.ProviderAddress, "provider_address", 0},
		{in.TokenAddress, "token_address", 0},
		{in.AmountBaseUnits, "amount_base_units", 256},
		{in.DeliveryWindowSeconds.String(), "delivery_window_seconds", 64},
		{in.AutoReleaseWindowSecond.String(), "auto_release_window_seconds", 64},
		{evaluator, "evaluator", 0},
	} {
		word, err := strings.ToLower(strings.TrimPrefix(part.value, "0x")), error(nil)
		if part.name != "escrow_id" {
			if part.bits == 0 {
				word, err = addressWord(part.value, part.name)
			} else {
				word, err = uintWord(part.value, part.name, part.bits)
			}
		}
		if err != nil {
			return "", err
		}
		words += word
	}
	packed, err := hex.DecodeString(words)
	if err != nil {
		return "", inconsistent("the terms do not encode: %v", err)
	}
	nonce := keccak256(packed)
	return "0x" + hex.EncodeToString(nonce[:]), nil
}

// AuthorizationToSign is the EIP-712 document payer signs to fund the order a
// payment-instructions response body describes, once it has been checked. It
// returns ErrSignatureFundingNotOffered when the body carries none, and a
// *FundingInstructionsInconsistent when the document is not exactly this
// order's authorization, and a *PaymentRefused when it is not a payment to
// Agoreum's contracts or not the one you expect.
func AuthorizationToSign(body []byte, payer string, expect ...Expected) (EIP712TypedData, error) {
	var none EIP712TypedData
	var offered struct {
		SettlementRail string `json:"settlement_rail"`
		Authorization  *struct {
			TypedData   EIP712TypedData `json:"typed_data"`
			ValidBefore json.Number     `json:"valid_before"`
		} `json:"authorization"`
	}
	if err := json.Unmarshal(body, &offered); err != nil {
		return none, fmt.Errorf("agoreum: decoding payment instructions: %w", err)
	}
	if (offered.SettlementRail != "" && offered.SettlementRail != "escrow") || offered.Authorization == nil {
		return none, ErrSignatureFundingNotOffered
	}
	// Rail, version, evaluator, addresses and amounts, and that they are Agoreum's and yours.
	if _, err := TransactionsFromInstructions(body, expect...); err != nil {
		return none, err
	}
	var in fundingInstructions
	if err := json.Unmarshal(body, &in); err != nil {
		return none, fmt.Errorf("agoreum: decoding payment instructions: %w", err)
	}
	if _, err := addressWord(payer, "payer"); err != nil {
		return none, err
	}
	nonce, err := fundingNonce(in)
	if err != nil {
		return none, err
	}
	td := offered.Authorization.TypedData
	problems := receiveWithAuthorizationShape(td)
	for _, check := range []struct {
		ok      bool
		problem string
	}{
		{in.EscrowVersion.String() == "2", "the order is not on a version 2 escrow"},
		{td.Domain.ChainID == in.ChainID, "typed data chainId is not the instructions' chain"},
		{strings.EqualFold(td.Domain.VerifyingContract, in.TokenAddress), "typed data verifyingContract is not the token"},
		{strings.EqualFold(td.Message["to"], in.EscrowContract), "typed data recipient is not the escrow contract"},
		{td.Message["value"] == in.AmountBaseUnits, "typed data value is not the order amount"},
		{td.Message["validAfter"] == "0", "typed data validAfter is not zero"},
		{td.Message["validBefore"] == offered.Authorization.ValidBefore.String(), "typed data validBefore is not the published expiry"},
		{strings.EqualFold(td.Message["nonce"], nonce), "typed data nonce is not the contract's nonce for these terms"},
	} {
		if !check.ok {
			problems = append(problems, check.problem)
		}
	}
	if len(problems) > 0 {
		return none, inconsistent("%s", strings.Join(problems, "; "))
	}
	td.Message["from"] = payer // td was decoded here, so nobody else holds this map
	return td, nil
}

// FundingAuthorization is what payer signs to fund a version 2 order with no
// transaction and no ETH, checked against the order's own terms and the
// contract's own nonce. See AuthorizationToSign.
func (o *Orders) FundingAuthorization(ctx context.Context, orderID, payer string, expect ...Expected) (EIP712TypedData, error) {
	raw, err := o.client.request(ctx, http.MethodGet, "/orders/"+url.PathEscape(orderID)+"/payment-instructions", nil, nil)
	if err != nil {
		return EIP712TypedData{}, err
	}
	return AuthorizationToSign(raw, payer, expect...)
}

// SubmitFundingSignature hands Agoreum the signature; it sends the call and pays
// the gas. Safe to repeat: a retry after a lost response answers
// "already_funded". The order shows as funded once the chain confirms it. Needs
// orders:write.
func (o *Orders) SubmitFundingSignature(ctx context.Context, orderID, payer, signature string) (FundingSignatureResult, error) {
	return doJSON[FundingSignatureResult](ctx, o.client, http.MethodPost,
		"/orders/"+url.PathEscape(orderID)+"/funding-signature", nil, map[string]any{"from": payer, "signature": signature})
}

// FundWithSignature funds a version 2 order with one signature: check, sign,
// submit. payer must be a wallet verified on your account and hold the USDC; it
// needs no ETH. Say in an Expected the most you will pay and who is to be paid.
func (o *Orders) FundWithSignature(ctx context.Context, orderID, payer string, sign SignTypedData, expect ...Expected) (FundingSignatureResult, error) {
	document, err := o.FundingAuthorization(ctx, orderID, payer, expect...)
	if err != nil {
		return FundingSignatureResult{}, err
	}
	signature, err := sign(ctx, document)
	if err != nil {
		return FundingSignatureResult{}, err
	}
	if !strings.HasPrefix(signature, "0x") || len(signature) < 132 {
		return FundingSignatureResult{}, errors.New("agoreum: sign must return a 0x-prefixed hex signature of 65 bytes or more")
	}
	return o.SubmitFundingSignature(ctx, orderID, payer, signature)
}
