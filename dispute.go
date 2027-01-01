package agoreum

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

// DisputeSignatureRequest is what the buyer's wallet signs to open a dispute without
// gas, so that a buyer who paid by signature and holds no ETH can still stop the
// automatic payment.
type DisputeSignatureRequest struct {
	OrderID   string          `json:"order_id"`
	ChainID   int64           `json:"chain_id"`
	Contract  string          `json:"contract"`
	Signer    string          `json:"signer"`
	Digest    string          `json:"digest"`
	TypedData EIP712TypedData `json:"typed_data"`
	Reason    string          `json:"reason"`
	// Deadline is in Unix seconds. The signature covers it: send it back unchanged.
	Deadline int64  `json:"deadline"`
	Note     string `json:"note"`
}

// DisputeRelayResult is what the relay did: Status is "recorded", or "submitted" when
// the transaction is sent and not yet mined.
type DisputeRelayResult struct {
	OrderID         string `json:"order_id"`
	Status          string `json:"status"`
	TransactionHash string `json:"transaction_hash"`
	ExplorerURL     string `json:"explorer_url"`
}

// DisputeRequestInconsistent is returned, before anything is signed, when a statement
// is not the dispute you asked for.
type DisputeRequestInconsistent struct{ Problems []string }

func (e *DisputeRequestInconsistent) Error() string {
	return "agoreum: dispute statement refused: " + strings.Join(e.Problems, "; ")
}

// The API's statements last an hour. More than a day is not one of them.
const maxDisputeValidity = 24 * time.Hour

// Domain name -> the version 2 contract's Dispute fields, in order.
var disputeShapes = map[string][]deliveryField{
	escrowDomainName: {
		{"escrowId", "bytes32"}, {"termsHash", "bytes32"}, {"reason", "string"}, {"deadline", "uint256"},
	},
	operatorDomainName: {{"paymentInfoHash", "bytes32"}, {"reason", "string"}, {"deadline", "uint256"}},
}

// CheckDisputeRequest returns a *DisputeRequestInconsistent unless the request's typed
// data is a dispute with reason for one of Agoreum's version 2 contracts.
// SignAndOpenDispute calls it before the signer. Pass one Contracts to replace the
// published addresses, for a deployment of your own.
func CheckDisputeRequest(req DisputeSignatureRequest, reason string, own ...Contracts) error {
	td := req.TypedData
	var problems []string
	problem := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }
	if len(own) > 1 {
		return fmt.Errorf("agoreum: give one Contracts, not %d", len(own))
	}
	if td.PrimaryType != "Dispute" {
		problem("primaryType is %q, not Dispute", td.PrimaryType)
	}
	if strings.Join(sortedKeys(td.Types), ",") != "Dispute,EIP712Domain" {
		problem("types are not exactly EIP712Domain and Dispute")
	}
	if !sameFields(td.Types["EIP712Domain"], eip712DomainFields) {
		problem("EIP712Domain is not name, version, chainId, verifyingContract")
	}
	if td.Domain.ChainID != req.ChainID {
		problem("domain chainId is not the response's chain_id")
	}
	if req.Contract == "" || !strings.EqualFold(td.Domain.VerifyingContract, req.Contract) {
		problem("domain verifyingContract is not the response's contract")
	}
	shape, ok := disputeShapes[td.Domain.Name]
	if !ok || td.Domain.Version != "2" {
		problem("domain %q version %q takes no signed dispute", td.Domain.Name, td.Domain.Version)
	} else {
		known, have := PublishedContracts(req.ChainID)
		if len(own) == 1 {
			known, have = own[0], true
		}
		if !have {
			problem("Agoreum has no contracts on chain %d", req.ChainID)
		} else {
			ours := false
			if td.Domain.Name == escrowDomainName {
				for address, version := range known.Escrows {
					ours = ours || (version == 2 && strings.EqualFold(address, req.Contract))
				}
			} else {
				for _, address := range known.Operators {
					ours = ours || strings.EqualFold(address, req.Contract)
				}
			}
			if !ours {
				problem("%s is not Agoreum's %s on chain %d", req.Contract, td.Domain.Name, req.ChainID)
			}
		}
		names := make([]string, len(shape))
		for i, f := range shape {
			names[i] = f.name
			if f.typ == "bytes32" && !deliveryBytes32.MatchString(td.Message[f.name]) {
				problem("message %s is not a bytes32", f.name)
			}
		}
		sort.Strings(names)
		if !sameFields(td.Types["Dispute"], shape) || strings.Join(sortedKeys(td.Message), ",") != strings.Join(names, ",") {
			problem("the Dispute fields are not the contract's")
		}
	}
	if td.Message["reason"] != reason || req.Reason != reason {
		problem("the reason is not the one you gave")
	}
	deadline, read := new(big.Int).SetString(td.Message["deadline"], 10)
	if !read || deadline.Cmp(big.NewInt(req.Deadline)) != 0 {
		problem("the deadline signed is not the one the response names")
	} else if req.Deadline > time.Now().Add(maxDisputeValidity).Unix() {
		problem("the statement could be used for more than a day")
	}
	if len(problems) > 0 {
		return &DisputeRequestInconsistent{Problems: problems}
	}
	return nil
}

// DisputeSignature returns what the buyer's wallet signs to open a dispute without gas.
// Needs the orders:write scope. It opens nothing and stores nothing. The reason (10 to
// 2,000 characters) is part of what is signed, is written on chain and stays public. An
// order in a version 1 contract answers a conflict with code
// signed_dispute_not_supported; there Settle sends it from your own wallet.
func (o *Orders) DisputeSignature(ctx context.Context, orderID, reason string) (DisputeSignatureRequest, error) {
	return doJSON[DisputeSignatureRequest](ctx, o.client, http.MethodPost,
		"/orders/"+url.PathEscape(orderID)+"/dispute-signature", nil, map[string]any{"reason": reason})
}

// RelayDispute sends a signed dispute to the contract. Agoreum pays the gas. reason and
// deadline are those of the statement that was signed. The order reads as disputed once
// the chain says so.
func (o *Orders) RelayDispute(ctx context.Context, orderID, reason string, deadline int64, signature string) (DisputeRelayResult, error) {
	return doJSON[DisputeRelayResult](ctx, o.client, http.MethodPost,
		"/orders/"+url.PathEscape(orderID)+"/dispute-relay", nil,
		map[string]any{"reason": reason, "deadline": deadline, "signature": signature})
}

// SignAndOpenDispute opens a dispute with one signature of the buyer's wallet, no ETH
// needed. It fetches the statement, refuses anything but a dispute with your reason for
// one of Agoreum's version 2 contracts, has your signer sign it and relays it. The SDK
// never sees a key. A dispute stops the automatic payment and moves no money. Pass one
// Contracts for a deployment of your own.
func (o *Orders) SignAndOpenDispute(ctx context.Context, orderID, reason string, sign SignTypedData, own ...Contracts) (DisputeRelayResult, error) {
	req, err := o.DisputeSignature(ctx, orderID, reason)
	if err != nil {
		return DisputeRelayResult{}, err
	}
	if err := CheckDisputeRequest(req, reason, own...); err != nil {
		return DisputeRelayResult{}, err
	}
	signature, err := sign(ctx, req.TypedData)
	if err != nil {
		return DisputeRelayResult{}, err
	}
	if !strings.HasPrefix(signature, "0x") || len(signature) < 132 {
		return DisputeRelayResult{}, errors.New("agoreum: sign must return a 0x-prefixed hex signature of 65 bytes or more")
	}
	return o.RelayDispute(ctx, orderID, reason, req.Deadline, signature)
}
