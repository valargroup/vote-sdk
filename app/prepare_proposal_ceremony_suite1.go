package app

import (
	"crypto/rand"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"cosmossdk.io/log"

	"github.com/valargroup/vote-sdk/crypto/p521"
	votekeeper "github.com/valargroup/vote-sdk/x/vote/keeper"
	"github.com/valargroup/vote-sdk/x/vote/types"
)

// Suite 1 ceremony files reuse the suite 0 paths (coeffs.<round> and
// share.<round>) with 66-byte little-endian P-521 scalars in place of 32-byte
// Pallas scalars. A round has one suite, so a file's length says which it is.

// p521SkPathOrDefault returns the configured vote.p521_sk_path, or p521.sk
// next to the Pallas key when app.toml predates the setting, so upgraded
// validators need no config edit.
func p521SkPathOrDefault(configured, pallasSkPath string) string {
	if configured != "" || pallasSkPath == "" {
		return configured
	}
	return filepath.Join(filepath.Dir(pallasSkPath), "p521.sk")
}

// p521SkLoader returns a sync.Once-guarded loader for the validator's
// long-lived P-521 secret key file (66 bytes, little-endian), which opens
// suite 1 deals.
func p521SkLoader(path string, logger log.Logger) func() (*p521.Scalar, error) {
	var (
		once sync.Once
		sk   *p521.Scalar
		err  error
	)
	return func() (*p521.Scalar, error) {
		once.Do(func() {
			if path == "" {
				err = os.ErrNotExist
				return
			}
			raw, readErr := os.ReadFile(path)
			if readErr != nil {
				err = readErr
				logger.Error("PrepareProposal: failed to load P-521 secret key", "path", path, "err", readErr)
				return
			}
			defer zeroBytes(raw)
			sk, err = new(p521.Scalar).SetBytes(raw)
			if err != nil {
				logger.Error("PrepareProposal: failed to parse P-521 secret key", "path", path, "err", err)
			}
		})
		return sk, err
	}
}

// writeP521Scalars writes concatenated 66-byte scalars to path with mode 0600.
func writeP521Scalars(path string, scalars []*p521.Scalar) error {
	buf := make([]byte, 0, len(scalars)*p521.ScalarSize)
	for _, s := range scalars {
		buf = append(buf, s.Bytes()...)
	}
	defer zeroBytes(buf)
	return os.WriteFile(path, buf, 0600)
}

// loadP521Scalars reads exactly n 66-byte scalars written by writeP521Scalars.
func loadP521Scalars(path string, n int) ([]*p521.Scalar, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	defer zeroBytes(raw)
	if len(raw) != n*p521.ScalarSize {
		return nil, fmt.Errorf("expected %d bytes (%d scalars), got %d", n*p521.ScalarSize, n, len(raw))
	}
	scalars := make([]*p521.Scalar, n)
	for i := range scalars {
		s, err := new(p521.Scalar).SetBytes(raw[i*p521.ScalarSize : (i+1)*p521.ScalarSize])
		if err != nil {
			return nil, fmt.Errorf("scalar %d: %w", i, err)
		}
		scalars[i] = s
	}
	return scalars, nil
}

// buildSuite1Contribution deals a fresh P-521 secret for a suite 1 round: it
// splits it (t, n), commits to the polynomial, proves knowledge of the
// constant term, persists the coefficients for the ack, and seals every other
// validator's share to its registered P-521 key with HPKE.
func buildSuite1Contribution(chainID string, round *types.VoteRound, dealer, ceremonyDir string) (*types.MsgContributeDKG, error) {
	n := len(round.CeremonyValidators)
	t, err := thresholdForN(n)
	if err != nil {
		return nil, err
	}
	secret, err := p521.RandomScalar(rand.Reader)
	if err != nil {
		return nil, err
	}
	shares, coeffs, err := p521.Split(secret, t, n)
	if err != nil {
		return nil, err
	}
	commitments := make([][]byte, t)
	for j, c := range p521.FeldmanCommit(coeffs) {
		if commitments[j], err = c.Bytes(); err != nil {
			return nil, fmt.Errorf("feldman commitment %d: %w", j, err)
		}
	}
	proof, err := p521.GenerateConstantTermProof(coeffs[0], chainID, round.VoteRoundId, dealer, commitments)
	if err != nil {
		return nil, err
	}
	if ceremonyDir != "" {
		if err := writeP521Scalars(coeffsPathForRound(ceremonyDir, round.VoteRoundId), coeffs); err != nil {
			return nil, fmt.Errorf("write coefficients: %w", err)
		}
	}
	payloads := make([]*types.DealerPayload, 0, n-1)
	for i, v := range round.CeremonyValidators {
		if v.ValidatorAddress == dealer {
			continue
		}
		recipient, err := new(p521.Point).SetBytes(v.P521Pk)
		if err != nil {
			return nil, fmt.Errorf("P-521 key of %s: %w", v.ValidatorAddress, err)
		}
		enc, ct, err := p521.SealDeal(recipient, dealContext(chainID, round, dealer, v.ValidatorAddress), shares[i].Value, rand.Reader)
		if err != nil {
			return nil, fmt.Errorf("seal deal for %s: %w", v.ValidatorAddress, err)
		}
		payloads = append(payloads, &types.DealerPayload{
			ValidatorAddress: v.ValidatorAddress,
			EphemeralPk:      enc,
			Ciphertext:       ct,
		})
	}
	return &types.MsgContributeDKG{
		Creator:            dealer,
		VoteRoundId:        round.VoteRoundId,
		FeldmanCommitments: commitments,
		Payloads:           payloads,
		ConstantTermProof:  proof,
	}, nil
}

// dealContext binds a deal to its chain, round, dealer and recipient.
func dealContext(chainID string, round *types.VoteRound, dealer, recipient string) p521.DealContext {
	return p521.DealContext{ChainID: chainID, RoundID: round.VoteRoundId, Dealer: dealer, Recipient: recipient}
}

// ackDKGRoundSuite1 is ackDKGRound for suite 1: it evaluates the proposer's
// own persisted polynomial, opens every other dealer's HPKE deal with the
// proposer's P-521 key, checks each share against that dealer's Feldman
// commitments, and checks the summed share against the round's combined
// commitments. It returns the combined share's 66-byte encoding.
func ackDKGRoundSuite1(sk *p521.Scalar, chainID string, round *types.VoteRound, proposer string, shamirIndex int, ceremonyDir string) ([]byte, error) {
	coeffs, err := loadP521Scalars(coeffsPathForRound(ceremonyDir, round.VoteRoundId), int(round.Threshold))
	if err != nil {
		return nil, fmt.Errorf("load coefficients: %w", err)
	}
	combined := p521.EvalPolynomial(coeffs, shamirIndex)
	for _, contrib := range round.DkgContributions {
		if contrib.ValidatorAddress == proposer {
			continue
		}
		var payload *types.DealerPayload
		for _, p := range contrib.Payloads {
			if p.ValidatorAddress == proposer {
				payload = p
				break
			}
		}
		if payload == nil {
			return nil, fmt.Errorf("contributor %s: no payload for %s", contrib.ValidatorAddress, proposer)
		}
		share, err := p521.OpenDeal(sk, dealContext(chainID, round, contrib.ValidatorAddress, proposer), payload.EphemeralPk, payload.Ciphertext)
		if err != nil {
			return nil, fmt.Errorf("contributor %s: %w", contrib.ValidatorAddress, err)
		}
		commitments, err := votekeeper.DecodeSuite1Commitments(contrib.FeldmanCommitments)
		if err != nil {
			return nil, fmt.Errorf("contributor %s: %w", contrib.ValidatorAddress, err)
		}
		ok, err := p521.VerifyFeldmanShare(commitments, shamirIndex, share)
		if err != nil {
			return nil, fmt.Errorf("contributor %s: Feldman verification error: %w", contrib.ValidatorAddress, err)
		}
		if !ok {
			return nil, fmt.Errorf("contributor %s: share failed Feldman verification", contrib.ValidatorAddress)
		}
		combined.Add(combined, share)
	}
	commitments, err := votekeeper.DecodeSuite1Commitments(round.FeldmanCommitments)
	if err != nil {
		return nil, fmt.Errorf("invalid combined commitments: %w", err)
	}
	ok, err := p521.VerifyFeldmanShare(commitments, shamirIndex, combined)
	if err != nil {
		return nil, fmt.Errorf("combined Feldman verification error: %w", err)
	}
	if !ok {
		return nil, fmt.Errorf("combined share failed Feldman verification")
	}
	return combined.Bytes(), nil
}

// loadP521ShareForRound reads a suite 1 round's combined share written by
// the ack injector.
func loadP521ShareForRound(dir string, roundID []byte) (*p521.Scalar, error) {
	if dir == "" {
		return nil, fmt.Errorf("share dir is empty")
	}
	shares, err := loadP521Scalars(sharePathForRound(dir, roundID), 1)
	if err != nil {
		return nil, err
	}
	return shares[0], nil
}

// suite1PartialDecryptionEntries computes the proposer's D_i = [share]A with
// a DLEQ proof for every non-empty accumulator of a suite 1 round. An
// identity A gives an identity D_i in the stored encoding and no proof.
func suite1PartialDecryptionEntries(accs []votekeeper.Suite1Accumulator, share *p521.Scalar) ([]*types.PartialDecryptionEntry, error) {
	entries := make([]*types.PartialDecryptionEntry, 0, len(accs))
	for _, acc := range accs {
		entry := &types.PartialDecryptionEntry{
			ProposalId:     acc.ProposalID,
			VoteDecision:   acc.VoteDecision,
			PartialDecrypt: p521.MarshalStatePoint(p521.PartialDecrypt(share, acc.Ciphertext.A)),
		}
		if !acc.Ciphertext.A.IsIdentity() {
			proof, err := p521.GeneratePartialDecryptDLEQ(share, acc.Ciphertext.A)
			if err != nil {
				return nil, fmt.Errorf("DLEQ proof (proposal=%d, decision=%d): %w", acc.ProposalID, acc.VoteDecision, err)
			}
			entry.DleqProof = proof
		}
		entries = append(entries, entry)
	}
	return entries, nil
}
