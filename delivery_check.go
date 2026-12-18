package agoreum

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// DeliveryRequestInconsistent is returned, before anything is signed, when a
// delivery statement is not one of the shapes a contract accepts or does not
// name the contract and chain its own response names.
//
// Until 0.7.0-rc.15 SignAndRecordDelivery passed typed_data to the signer
// exactly as received, so a hostile or compromised response could have the
// provider sign anything, a USDC transfer authorization included, while its
// plain fields described a delivery (outside reports, December 2026).
type DeliveryRequestInconsistent struct {
	Problems []string
}

func (e *DeliveryRequestInconsistent) Error() string {
	return "agoreum: delivery statement refused: " + strings.Join(e.Problems, "; ")
}

type deliveryField struct{ name, typ string }

// "domain name|version" -> the Delivery struct's fields, in order.
var deliveryShapes = map[string][]deliveryField{
	"AgoreumEscrow|1":       {{"escrowId", "bytes32"}},
	"AgoreumEscrow|2":       {{"escrowId", "bytes32"}, {"termsHash", "bytes32"}, {"deadline", "uint256"}},
	"AgoreumX402Operator|1": {{"paymentInfoHash", "bytes32"}},
	"AgoreumX402Operator|2": {{"paymentInfoHash", "bytes32"}, {"deadline", "uint256"}},
}

const (
	escrowDomainName   = "AgoreumEscrow"
	operatorDomainName = "AgoreumX402Operator"
)

var deliveryRailDomain = map[string]string{
	"escrow":            escrowDomainName,
	"x402-auth-capture": operatorDomainName,
}

var eip712DomainFields = []deliveryField{
	{"name", "string"}, {"version", "string"}, {"chainId", "uint256"}, {"verifyingContract", "address"},
}

var (
	deliveryBytes32 = regexp.MustCompile(`^0x[0-9a-fA-F]{64}$`)
	deliveryUint    = regexp.MustCompile(`^[0-9]+$`)
)

func sameFields(got []EIP712Field, want []deliveryField) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i].Name != want[i].name || got[i].Type != want[i].typ {
			return false
		}
	}
	return true
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// CheckDeliveryRequest returns a *DeliveryRequestInconsistent unless the
// request's typed data is a Delivery statement for the contract and chain the
// request names. SignAndRecordDelivery calls it before the signer.
func CheckDeliveryRequest(req DeliverySignatureRequest) error {
	td := req.TypedData
	var problems []string
	if td.PrimaryType != "Delivery" {
		problems = append(problems, fmt.Sprintf("primaryType is %q, not Delivery", td.PrimaryType))
	}
	if keys := sortedKeys(td.Types); strings.Join(keys, ",") != "Delivery,EIP712Domain" {
		problems = append(problems, "types are not exactly EIP712Domain and Delivery")
	}
	if !sameFields(td.Types["EIP712Domain"], eip712DomainFields) {
		problems = append(problems, "EIP712Domain is not name, version, chainId, verifyingContract")
	}
	shape, known := deliveryShapes[td.Domain.Name+"|"+td.Domain.Version]
	if !known {
		problems = append(problems, fmt.Sprintf("domain %q version %q is no Agoreum contract", td.Domain.Name, td.Domain.Version))
	} else {
		if want, ok := deliveryRailDomain[req.SettlementRail]; ok && td.Domain.Name != want {
			problems = append(problems, fmt.Sprintf("domain %q is not the %s rail's contract", td.Domain.Name, req.SettlementRail))
		}
		if !sameFields(td.Types["Delivery"], shape) {
			problems = append(problems, "Delivery fields are not the contract's")
		}
		names := make([]string, len(shape))
		for i, f := range shape {
			names[i] = f.name
		}
		sort.Strings(names)
		if strings.Join(sortedKeys(td.Message), ",") != strings.Join(names, ",") {
			problems = append(problems, "message fields are not the contract's")
		}
		for _, f := range shape {
			value := td.Message[f.name]
			if f.typ == "bytes32" && !deliveryBytes32.MatchString(value) {
				problems = append(problems, "message "+f.name+" is not a bytes32")
			}
			if f.typ == "uint256" && !deliveryUint.MatchString(value) {
				problems = append(problems, "message "+f.name+" is not an unsigned integer")
			}
		}
	}
	if td.Domain.ChainID != req.ChainID {
		problems = append(problems, "domain chainId is not the response's chain_id")
	}
	if req.Contract == "" || !strings.EqualFold(td.Domain.VerifyingContract, req.Contract) {
		problems = append(problems, "domain verifyingContract is not the response's contract")
	}
	if len(problems) > 0 {
		return &DeliveryRequestInconsistent{Problems: problems}
	}
	return nil
}

// EIP712Message is a typed-data message. Values are strings, as wallets accept
// them for every EIP-712 type; a JSON number (the v2 Delivery statement's
// deadline, for one) is kept as its exact decimal digits rather than refused,
// which is what decoding into a plain map[string]string did before 0.7.0-rc.15.
type EIP712Message map[string]string

// UnmarshalJSON accepts strings and integral numbers.
func (m *EIP712Message) UnmarshalJSON(data []byte) error {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	out := make(EIP712Message, len(raw))
	for key, value := range raw {
		value = bytes.TrimSpace(value)
		if len(value) > 0 && value[0] == '"' {
			var s string
			if err := json.Unmarshal(value, &s); err != nil {
				return err
			}
			out[key] = s
			continue
		}
		var n json.Number
		decoder := json.NewDecoder(bytes.NewReader(value))
		decoder.UseNumber()
		if err := decoder.Decode(&n); err != nil {
			return fmt.Errorf("agoreum: typed data message %q is neither a string nor a number", key)
		}
		if !deliveryUint.MatchString(n.String()) {
			return fmt.Errorf("agoreum: typed data message %q is not an unsigned integer: %s", key, n.String())
		}
		out[key] = n.String()
	}
	*m = out
	return nil
}
