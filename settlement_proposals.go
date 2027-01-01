package agoreum

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
)

// SettlementProposal is one proposed split of an escrow, what each party signs
// for it, and where it stands (API 0.60.0, the v2 escrow and x402 operator
// contracts). Status is open, expired, submitted, withdrawn or superseded.
type SettlementProposal struct {
	ID                      string          `json:"id"`
	OrderID                 string          `json:"order_id"`
	Status                  string          `json:"status"`
	ChainID                 int64           `json:"chain_id"`
	EscrowContract          string          `json:"escrow_contract"`
	EscrowID                string          `json:"escrow_id"`
	ProviderAmount          string          `json:"provider_amount"`
	ProviderAmountBaseUnits string          `json:"provider_amount_base_units"`
	BuyerAmount             string          `json:"buyer_amount"`
	FeeAmount               string          `json:"fee_amount"`
	ProviderNet             string          `json:"provider_net"`
	Deadline                string          `json:"deadline"`
	DeadlineUnix            int64           `json:"deadline_unix"`
	ProposedByRole          string          `json:"proposed_by_role"`
	BuyerSigned             bool            `json:"buyer_signed"`
	ProviderSigned          bool            `json:"provider_signed"`
	YourRoles               []string        `json:"your_roles"`
	Digest                  *string         `json:"digest"`
	TypedData               EIP712TypedData `json:"typed_data"`
	BuyerSignature          *string         `json:"buyer_signature"`
	ProviderSignature       *string         `json:"provider_signature"`
	Calldata                *string         `json:"calldata"`
	TransactionHash         *string         `json:"transaction_hash"`
	ExplorerURL             *string         `json:"explorer_url"`
	Note                    string          `json:"note"`
}

// SettlementProposalList is every split proposed for an order's escrow, newest first.
type SettlementProposalList struct {
	OrderID       string               `json:"order_id"`
	EscrowVersion int                  `json:"escrow_version"`
	Proposals     []SettlementProposal `json:"proposals"`
	Note          string               `json:"note"`
}

// SettlementProposalInconsistent is returned, before anything is signed, when a
// Settlement document is not the split its proposal states. A settlement
// signature is an offer anyone holding it can submit until its deadline, so the
// SDK signs only a document matched to the proposal's contract, chain, escrow,
// provider amount and deadline, and to the provider amount the caller expects.
type SettlementProposalInconsistent struct {
	Problems []string
}

func (e *SettlementProposalInconsistent) Error() string {
	return "agoreum: settlement refused: " + strings.Join(e.Problems, "; ")
}

var settlementShapes = map[string][]deliveryField{
	escrowDomainName:   {{"escrowId", "bytes32"}, {"providerAmount", "uint256"}, {"deadline", "uint256"}},
	operatorDomainName: {{"paymentInfoHash", "bytes32"}, {"providerAmount", "uint256"}, {"deadline", "uint256"}},
}

var usdcAmount = regexp.MustCompile(`^(\d+)(?:\.(\d+))?$`)

// USDCBaseUnits is "7.5" USDC as base units, exactly; ok is false for anything
// that is not a non-negative amount with at most six decimals.
func USDCBaseUnits(amount string) (string, bool) {
	m := usdcAmount.FindStringSubmatch(strings.TrimSpace(amount))
	if m == nil {
		return "", false
	}
	fraction := strings.TrimRight(m[2], "0")
	if len(fraction) > 6 {
		return "", false
	}
	digits := strings.TrimLeft(m[1]+fraction+strings.Repeat("0", 6-len(fraction)), "0")
	if digits == "" {
		digits = "0"
	}
	return digits, true
}

func canonicalUint(value string) string {
	trimmed := strings.TrimLeft(value, "0")
	if trimmed == "" && value != "" {
		return "0"
	}
	return trimmed
}

// CheckSettlementProposal returns a *SettlementProposalInconsistent unless the
// proposal's typed data is the Settlement for exactly the split it states.
// expectedProviderAmount is the provider's gross share you mean to agree to, in
// USDC ("7.5"); pass "" only for a split you proposed yourself. The contract must be one
// of Agoreum's own; pass one Contracts for a deployment of your own. The check cannot
// tell which of your orders the escrow id belongs to.
func CheckSettlementProposal(p SettlementProposal, expectedProviderAmount string, own ...Contracts) error {
	if len(own) > 1 {
		return fmt.Errorf("agoreum: give one Contracts, not %d", len(own))
	}
	td := p.TypedData
	var problems []string
	if td.PrimaryType != "Settlement" {
		problems = append(problems, fmt.Sprintf("primaryType is %q, not Settlement", td.PrimaryType))
	}
	if keys := sortedKeys(td.Types); strings.Join(keys, ",") != "EIP712Domain,Settlement" {
		problems = append(problems, "types are not exactly EIP712Domain and Settlement")
	}
	if !sameFields(td.Types["EIP712Domain"], eip712DomainFields) {
		problems = append(problems, "EIP712Domain is not name, version, chainId, verifyingContract")
	}
	shape, known := settlementShapes[td.Domain.Name]
	if !known || td.Domain.Version != "2" {
		problems = append(problems, fmt.Sprintf("domain %q version %q is not a contract that settles by both parties", td.Domain.Name, td.Domain.Version))
	} else {
		if !sameFields(td.Types["Settlement"], shape) {
			problems = append(problems, "Settlement fields are not the contract's")
		}
		names := make([]string, len(shape))
		for i, f := range shape {
			names[i] = f.name
		}
		sort.Strings(names)
		if strings.Join(sortedKeys(td.Message), ",") != strings.Join(names, ",") {
			problems = append(problems, "message fields are not the contract's")
		}
		keyField := shape[0].name
		key := td.Message[keyField]
		switch {
		case !deliveryBytes32.MatchString(key):
			problems = append(problems, "message "+keyField+" is not a bytes32")
		case !strings.EqualFold(key, p.EscrowID):
			problems = append(problems, "message "+keyField+" is not the proposal's escrow_id")
		}
		amount := td.Message["providerAmount"]
		switch {
		case !deliveryUint.MatchString(amount):
			problems = append(problems, "message providerAmount is not an unsigned integer")
		case canonicalUint(amount) != canonicalUint(p.ProviderAmountBaseUnits):
			problems = append(problems, "message providerAmount is not the proposal's provider_amount_base_units")
		case expectedProviderAmount != "":
			want, ok := USDCBaseUnits(expectedProviderAmount)
			if !ok || canonicalUint(amount) != want {
				problems = append(problems, fmt.Sprintf("message providerAmount (%s base units) is not the %s USDC you expected", amount, expectedProviderAmount))
			}
		}
		deadline := td.Message["deadline"]
		switch {
		case !deliveryUint.MatchString(deadline):
			problems = append(problems, "message deadline is not an unsigned integer")
		case canonicalUint(deadline) != fmt.Sprint(p.DeadlineUnix):
			problems = append(problems, "message deadline is not the proposal's deadline_unix")
		}
	}
	if td.Domain.ChainID != p.ChainID {
		problems = append(problems, "domain chainId is not the proposal's chain_id")
	}
	if p.EscrowContract == "" || !strings.EqualFold(td.Domain.VerifyingContract, p.EscrowContract) {
		problems = append(problems, "domain verifyingContract is not the proposal's escrow_contract")
	} else if known {
		if foreign := notOurs(td.Domain.Name, p.ChainID, p.EscrowContract, own); foreign != "" {
			problems = append(problems, foreign)
		}
	}
	if len(problems) > 0 {
		return &SettlementProposalInconsistent{Problems: problems}
	}
	return nil
}

// SettlementProposals lists the splits proposed for this order's escrow, newest
// first. Needs orders:read. v2 contracts only.
func (o *Orders) SettlementProposals(ctx context.Context, orderID string) (SettlementProposalList, error) {
	return doJSON[SettlementProposalList](ctx, o.client, http.MethodGet,
		"/orders/"+url.PathEscape(orderID)+"/settlement-proposals", nil, nil)
}

// ProposeSettlement proposes a split: the provider's gross share in USDC
// ("7.5"); the buyer gets the rest. It replaces any proposal still open and
// signs nothing. validHours is how long both signatures stay valid (1 to 168;
// 0 means the API's default of 72). Needs orders:write.
func (o *Orders) ProposeSettlement(ctx context.Context, orderID, providerAmount string, validHours int) (SettlementProposal, error) {
	body := map[string]any{"provider_amount": providerAmount}
	if validHours > 0 {
		body["valid_hours"] = validHours
	}
	return doJSON[SettlementProposal](ctx, o.client, http.MethodPost,
		"/orders/"+url.PathEscape(orderID)+"/settlement-proposals", nil, body)
}

// SignSettlement submits your signature for a proposed split. Needs
// orders:write. Prefer SignAndSubmitSettlement, which checks the document
// before your signer sees it.
func (o *Orders) SignSettlement(ctx context.Context, orderID, proposalID, signature string) (SettlementProposal, error) {
	return doJSON[SettlementProposal](ctx, o.client, http.MethodPost,
		"/orders/"+url.PathEscape(orderID)+"/settlement-proposals/"+url.PathEscape(proposalID)+"/signature",
		nil, map[string]any{"signature": signature})
}

// SignAndSubmitSettlement checks a proposed split, signs it with the caller's
// own signer and submits the signature. The document is matched first to the
// proposal and to expectedProviderAmount (USDC; "" only for a split you
// proposed yourself); a mismatch returns *SettlementProposalInconsistent before
// sign is called. With both parties' signatures Agoreum relays settleByParties.
func (o *Orders) SignAndSubmitSettlement(ctx context.Context, orderID, proposalID, expectedProviderAmount string, sign SignTypedData, own ...Contracts) (SettlementProposal, error) {
	list, err := o.SettlementProposals(ctx, orderID)
	if err != nil {
		return SettlementProposal{}, err
	}
	var proposal *SettlementProposal
	for i := range list.Proposals {
		if list.Proposals[i].ID == proposalID {
			proposal = &list.Proposals[i]
			break
		}
	}
	if proposal == nil {
		return SettlementProposal{}, fmt.Errorf("agoreum: no settlement proposal %s on order %s", proposalID, orderID)
	}
	if proposal.Status != "open" {
		return SettlementProposal{}, fmt.Errorf("agoreum: settlement proposal %s is %s, not open", proposalID, proposal.Status)
	}
	if err := CheckSettlementProposal(*proposal, expectedProviderAmount, own...); err != nil {
		return SettlementProposal{}, err
	}
	signature, err := sign(ctx, proposal.TypedData)
	if err != nil {
		return SettlementProposal{}, err
	}
	if !strings.HasPrefix(signature, "0x") || len(signature) < 132 {
		return SettlementProposal{}, errors.New("agoreum: sign must return a 0x-prefixed hex signature of 65 bytes or more")
	}
	return o.SignSettlement(ctx, orderID, proposalID, signature)
}

// WithdrawSettlement withdraws a proposed split before both parties have
// signed it. Needs orders:write.
func (o *Orders) WithdrawSettlement(ctx context.Context, orderID, proposalID string) (SettlementProposal, error) {
	return doJSON[SettlementProposal](ctx, o.client, http.MethodPost,
		"/orders/"+url.PathEscape(orderID)+"/settlement-proposals/"+url.PathEscape(proposalID)+"/withdraw", nil, nil)
}
