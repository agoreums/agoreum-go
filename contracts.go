package agoreum

// The contracts a payment may go to, and what the buyer agreed to pay.
//
// Payment instructions come from a server. Comparing them with themselves shows
// that they are consistent, not that they are right: a server that lies
// consistently names its own contract, its own wallet or a larger amount
// everywhere at once (outside report, 2026-12-30). So two things here do not come
// from the instructions: the addresses of USDC and of Agoreum's contracts on each
// chain, and, when you pass an Expected, what you agreed to pay and to whom.

import (
	"fmt"
	"math/big"
	"strings"
)

// Contracts are the addresses a payment on one chain may name. Yours, if you run
// your own deployment.
type Contracts struct {
	USDC string
	// Escrows maps an escrow's address to its version: 1 is AgoreumEscrow, 2 is
	// AgoreumEscrowV2.
	Escrows map[string]int
	// Operators are those of the x402 auth-capture rail.
	Operators []string
	// AuthCaptureEscrow holds x402 payments, and TokenCollector is what it takes
	// them through.
	AuthCaptureEscrow string
	TokenCollector    string
}

// PublishedContracts is what Agoreum runs on a chain: 8453 is Base and 84532 its
// test network, Base Sepolia. ok is false for any other chain. Each call returns
// its own copy, so changing one cannot change what the SDK checks against.
func PublishedContracts(chainID int64) (contracts Contracts, ok bool) {
	const (
		authCapture = "0xf96815976523E00e65Be8f34cA5e64b4f41EB19c"
		collector   = "0x8612dfdc421f80336cd14E8EF9cb1E765dB5ab88"
	)
	switch chainID {
	case 8453:
		return Contracts{
			USDC: "0x833589fCD6eDb6E08f4c7C32D4f71b54bdA02913",
			Escrows: map[string]int{
				"0x0D8eEA79e7C4C57FBe0c31581142Cb87e2C9E1C9": 1,
				"0xD057842849497Ec819143d0d44089f06c9cC31e2": 2,
			},
			Operators: []string{
				"0xd5bb254cB2dDa978B43aF3e14be453A49580Ae45",
				"0x417F493fB01747dd701720F6FC29043d58405a9C",
			},
			AuthCaptureEscrow: authCapture, TokenCollector: collector,
		}, true
	case 84532:
		return Contracts{
			USDC: "0x036CbD53842c5426634e7929541eC2318f3dCF7e",
			Escrows: map[string]int{
				"0x13c90ba1441bD02d55801Cb2F8bDA3515020A16D": 1,
				"0x8c3902a1D339BD6Cc46b08EF9801A94796A67255": 2,
			},
			Operators: []string{
				"0xB9884cE28783849EB554B880774A401B6CCB1E5d",
				"0xf1B335c775420438786FeDe0d4A123f0fB879Db2",
			},
			AuthCaptureEscrow: authCapture, TokenCollector: collector,
		}, true
	}
	return Contracts{}, false
}

// notOurs says why contract is not Agoreum's version 2 contract called name on chainID,
// or "" when it is. One Contracts in own replaces the published addresses.
func notOurs(name string, chainID int64, contract string, own []Contracts) string {
	known, have := PublishedContracts(chainID)
	if len(own) == 1 {
		known, have = own[0], true
	}
	if !have {
		return fmt.Sprintf("Agoreum has no contracts on chain %d", chainID)
	}
	if name == escrowDomainName {
		for address, version := range known.Escrows {
			if version == 2 && strings.EqualFold(address, contract) {
				return ""
			}
		}
	} else {
		for _, address := range known.Operators {
			if strings.EqualFold(address, contract) {
				return ""
			}
		}
	}
	return fmt.Sprintf("%s is not Agoreum's %s on chain %d", contract, name, chainID)
}

// Expected is what you agreed to before asking how to pay. Each field is checked
// when it is set. Pass one to Fund, FundWithSignature, AuthorizeAndSubmitX402 or
// any function that reads payment instructions; without it the contracts are
// still checked, and the amount and the provider are whatever the server says.
type Expected struct {
	// MaxAmount is the most you will pay for the order in USDC, fee included, as
	// a decimal string such as "10.26".
	MaxAmount string
	// Provider is the wallet that is to be paid.
	Provider string
	// ChainID is the chain you mean to pay on.
	ChainID int64
	// Contracts replaces the published addresses, for a deployment of your own.
	Contracts *Contracts
}

// PaymentRefused is returned, before anything is signed or sent, when the
// instructions are not a payment you agreed to, or not one to Agoreum's contracts.
type PaymentRefused struct{ Problems []string }

func (e *PaymentRefused) Error() string {
	return "agoreum: this payment is refused: " + strings.Join(e.Problems, "; ")
}

// payment is the part of either rail's instructions that says what is paid where.
type payment struct {
	x402                                     bool
	chainID                                  int64
	token, escrow, escrowVersion             string
	tokenDecimals                            string
	operator, collector, provider, baseUnits string
}

func checkPayment(p payment, expect []Expected) error {
	var want Expected
	if len(expect) > 1 {
		return fmt.Errorf("agoreum: give one Expected, not %d", len(expect))
	} else if len(expect) == 1 {
		want = expect[0]
	}
	// A limit that cannot be read must never pass for no limit.
	var most *big.Int
	if want.MaxAmount != "" {
		units, ok := USDCBaseUnits(want.MaxAmount)
		if ok {
			most, ok = new(big.Int).SetString(units, 10)
		}
		if !ok || most.Sign() <= 0 {
			return fmt.Errorf("agoreum: MaxAmount is not an amount of USDC: %q", want.MaxAmount)
		}
	}
	if want.Provider != "" && !addressPattern.MatchString(want.Provider) {
		return fmt.Errorf("agoreum: Provider is not an address: %q", want.Provider)
	}
	var problems []string
	problem := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }
	if want.ChainID != 0 && p.chainID != want.ChainID {
		problem("the payment is on chain %d, not %d", p.chainID, want.ChainID)
	}
	known, ok := PublishedContracts(p.chainID)
	if want.Contracts != nil {
		known, ok = *want.Contracts, true
	}
	if !ok {
		problem("Agoreum has no contracts on chain %d", p.chainID)
		return &PaymentRefused{Problems: problems}
	}
	if !strings.EqualFold(p.token, known.USDC) {
		problem("%s is not USDC on chain %d", p.token, p.chainID)
	}
	if p.tokenDecimals != "" && p.tokenDecimals != "6" {
		problem("USDC has 6 decimals, and the instructions say otherwise")
	}
	if p.x402 {
		operator := false
		for _, address := range known.Operators {
			operator = operator || strings.EqualFold(address, p.operator)
		}
		if !operator {
			problem("%s is not an Agoreum operator on chain %d", p.operator, p.chainID)
		}
		if !strings.EqualFold(p.escrow, known.AuthCaptureEscrow) {
			problem("%s is not the escrow of the x402 rail on chain %d", p.escrow, p.chainID)
		}
		if !strings.EqualFold(p.collector, known.TokenCollector) {
			problem("%s is not its token collector on chain %d", p.collector, p.chainID)
		}
	} else {
		version := 0
		for address, v := range known.Escrows {
			if strings.EqualFold(address, p.escrow) {
				version = v
			}
		}
		if version == 0 {
			problem("%s is not an Agoreum escrow on chain %d", p.escrow, p.chainID)
		} else if fmt.Sprint(version) != p.escrowVersion {
			problem("%s is version %d, and the instructions say otherwise", p.escrow, version)
		}
	}
	if want.Provider != "" && !strings.EqualFold(p.provider, want.Provider) {
		problem("the payment goes to %s, not to %s", p.provider, want.Provider)
	}
	if most != nil {
		asked, ok := new(big.Int).SetString(p.baseUnits, 10)
		if !ok || asked.Sign() < 0 || asked.Cmp(most) > 0 {
			problem("%s base units are asked, more than %s USDC", p.baseUnits, want.MaxAmount)
		}
	}
	if len(problems) > 0 {
		return &PaymentRefused{Problems: problems}
	}
	return nil
}
