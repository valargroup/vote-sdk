package app

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	abci "github.com/cometbft/cometbft/abci/types"

	"cosmossdk.io/log"

	sdk "github.com/cosmos/cosmos-sdk/types"
	stakingkeeper "github.com/cosmos/cosmos-sdk/x/staking/keeper"

	"github.com/mikelodder7/curvey"
	"google.golang.org/protobuf/proto"

	voteapi "github.com/valargroup/vote-sdk/api"
	"github.com/valargroup/vote-sdk/crypto/ecies"
	"github.com/valargroup/vote-sdk/crypto/elgamal"
	"github.com/valargroup/vote-sdk/crypto/shamir"
	"github.com/valargroup/vote-sdk/sentry"
	votekeeper "github.com/valargroup/vote-sdk/x/vote/keeper"
	"github.com/valargroup/vote-sdk/x/vote/types"
)

// sharePathForRound returns the per-round Shamir share file path (threshold mode).
// In threshold mode each validator writes their scalar share here instead of the
// full ea_sk. The file stores 32 raw bytes (the Pallas Fq scalar).
//
//	<dir>/share.<hex(round_id)>
func sharePathForRound(dir string, roundID []byte) string {
	return filepath.Join(dir, "share."+hex.EncodeToString(roundID))
}

// thresholdForN delegates to the canonical keeper.ThresholdForN.
func thresholdForN(n int) (int, error) {
	return votekeeper.ThresholdForN(n)
}

// pallasSkLoader creates a sync.Once-guarded loader for the validator's
// Pallas secret key file. Shared by the deal and ack ceremony injectors.
func pallasSkLoader(pallasSkPath string, logger log.Logger, phase string) func() (*elgamal.SecretKey, error) {
	var (
		once sync.Once
		sk   *elgamal.SecretKey
		err  error
	)
	return func() (*elgamal.SecretKey, error) {
		once.Do(func() {
			if pallasSkPath == "" {
				logger.Warn(fmt.Sprintf("PrepareProposal: vote.pallas_sk_path is empty — auto-%s disabled", phase))
				err = os.ErrNotExist
				return
			}
			logger.Info(fmt.Sprintf("PrepareProposal: loading Pallas secret key for %s", phase), "path", pallasSkPath)
			raw, readErr := os.ReadFile(pallasSkPath)
			if readErr != nil {
				err = readErr
				logger.Error(fmt.Sprintf("PrepareProposal[%s]: failed to load Pallas secret key", phase),
					"path", pallasSkPath, "err", readErr)
				return
			}
			sk, err = elgamal.UnmarshalSecretKey(raw)
			if err != nil {
				logger.Error(fmt.Sprintf("PrepareProposal[%s]: failed to parse Pallas secret key", phase),
					"path", pallasSkPath, "err", err)
			}
		})
		return sk, err
	}
}

// coeffsPathForRound returns the file path for DKG polynomial coefficients.
// The coefficients are persisted so the ack handler (Phase 5) can compute the
// contributor's own partial share f_i(shamirIndex) without re-deriving the
// polynomial. The file stores t concatenated 32-byte Pallas scalars.
//
//	<dir>/coeffs.<hex(round_id)>
func coeffsPathForRound(dir string, roundID []byte) string {
	return filepath.Join(dir, "coeffs."+hex.EncodeToString(roundID))
}

// writeCoeffs serializes polynomial coefficients as concatenated 32-byte
// Pallas scalars and writes them to path with mode 0600.
func writeCoeffs(path string, coeffs []curvey.Scalar) error {
	buf := make([]byte, 0, len(coeffs)*32)
	for _, c := range coeffs {
		buf = append(buf, c.Bytes()...)
	}
	return os.WriteFile(path, buf, 0600)
}

// loadCoeffs reads polynomial coefficients persisted by the DKG contribution
// handler. Returns expectedT scalars parsed from the t*32 byte file. The raw
// bytes are zeroed after parsing.
func loadCoeffs(path string, expectedT int) ([]curvey.Scalar, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(raw) != expectedT*32 {
		zeroBytes(raw)
		return nil, fmt.Errorf("expected %d bytes (%d coefficients), got %d", expectedT*32, expectedT, len(raw))
	}
	coeffs := make([]curvey.Scalar, expectedT)
	for i := 0; i < expectedT; i++ {
		s, err := new(curvey.ScalarPallas).SetBytes(raw[i*32 : (i+1)*32])
		if err != nil {
			zeroBytes(raw)
			return nil, fmt.Errorf("coefficient %d: %w", i, err)
		}
		coeffs[i] = s
	}
	zeroBytes(raw)
	return coeffs, nil
}

// zeroAndDeleteCoeffsFile overwrites the DKG coefficients file with zeros and
// removes it. Call only from committed-state cleanup, after the ceremony has
// moved past the speculative ack window.
func zeroAndDeleteCoeffsFile(dir string, roundID []byte, logger log.Logger) {
	if dir == "" {
		return
	}
	path := coeffsPathForRound(dir, roundID)
	info, err := os.Stat(path)
	if err != nil {
		if !os.IsNotExist(err) {
			logger.Warn("coeffs cleanup: failed to stat", "path", path, "err", err)
		}
		return
	}
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		logger.Warn("coeffs cleanup: failed to open for zeroing", "path", path, "err", err)
		return
	}
	zeros := make([]byte, info.Size())
	_, _ = f.Write(zeros)
	_ = f.Sync()
	f.Close()
	if err := os.Remove(path); err != nil {
		logger.Warn("coeffs cleanup: failed to remove", "path", path, "err", err)
	}
}

// CeremonyDKGContributionPrepareProposalHandler returns a PrepareProposalInjector
// that generates and injects a MsgContributeDKG when the proposer is a ceremony
// validator in a REGISTERING round that has not yet received their contribution.
//
// Each validator independently:
//  1. Generates a random secret s_i and splits it into (t, n) Shamir shares
//  2. Computes Feldman commitments C_{i,j} = a_{i,j} * G for the polynomial
//  3. ECIES-encrypts share_{i,k} to validator k's Pallas public key (for k ≠ i)
//  4. Persists polynomial coefficients to disk for the ack handler
//  5. Injects MsgContributeDKG containing commitments and n-1 encrypted payloads
//
// The proposer's own share is not included in the payloads — the ack handler
// recomputes it from the persisted coefficients as f_i(shamirIndex).
func CeremonyDKGContributionPrepareProposalHandler(
	voteKeeper *votekeeper.Keeper,
	stakingKeeper *stakingkeeper.Keeper,
	pallasSkPath string,
	ceremonyDir string,
	logger log.Logger,
) PrepareProposalInjector {
	loadPallasSk := pallasSkLoader(pallasSkPath, logger, "dkg-contribute")

	return func(ctx sdk.Context, req *abci.RequestPrepareProposal, txs [][]byte) [][]byte {
		proposerValAddr, err := resolveProposer(ctx, stakingKeeper, req.ProposerAddress)
		if err != nil {
			return txs
		}

		kvStore := voteKeeper.OpenKVStore(ctx)

		round, err := voteKeeper.FindFirstPendingRound(kvStore, types.CeremonyStatus_CEREMONY_STATUS_REGISTERING)
		if err != nil {
			logger.Error("PrepareProposal[dkg-contribute]: failed to find pending round", "err", err)
			sentry.CaptureErr(err, map[string]string{"handler": "PrepareProposal", "stage": "find_pending_round_registering"})
			return txs
		}
		if round == nil {
			return txs
		}

		if _, found := votekeeper.FindValidatorInRoundCeremony(round, proposerValAddr); !found {
			return txs
		}

		if _, found := votekeeper.FindContributionInRound(round, proposerValAddr); found {
			return txs
		}

		if round.CryptoSuite == types.CryptoSuiteP521 {
			msg, err := buildSuite1Contribution(ctx.ChainID(), round, proposerValAddr, ceremonyDir)
			if err != nil {
				logger.Error("PrepareProposal[dkg-contribute]: suite 1 contribution failed", "err", err)
				sentry.CaptureErr(err, map[string]string{
					"handler":  "PrepareProposal",
					"stage":    "suite1_contribution",
					"round_id": hex.EncodeToString(round.VoteRoundId),
				})
				return txs
			}
			return injectCeremonyTx(txs, msg, voteapi.TagContributeDKG, logger, "dkg-contribute")
		}

		// Suite 0 deals need the proposer's Pallas key only to open deals
		// later, but keep the historical requirement that it be present.
		if _, err := loadPallasSk(); err != nil {
			return txs
		}

		G := elgamal.PallasGenerator()
		n := len(round.CeremonyValidators)
		t, err := thresholdForN(n)
		if err != nil {
			logger.Error("PrepareProposal[dkg-contribute]: threshold computation failed", "err", err)
			sentry.CaptureErr(err, map[string]string{"handler": "PrepareProposal", "stage": "dkg_threshold"})
			return txs
		}

		secret := new(curvey.ScalarPallas).Random(rand.Reader)
		defer zeroScalar(secret)

		shares, coeffs, err := shamir.Split(secret, t, n)
		if err != nil {
			logger.Error("PrepareProposal[dkg-contribute]: shamir split failed", "err", err)
			sentry.CaptureErr(err, map[string]string{"handler": "PrepareProposal", "stage": "shamir_split"})
			return txs
		}
		defer func() {
			for _, c := range coeffs {
				if c != nil {
					zeroScalar(c)
				}
			}
		}()
		defer func() {
			for i := range shares {
				if shares[i].Value != nil {
					zeroScalar(shares[i].Value)
				}
			}
		}()

		commitmentPts, err := shamir.FeldmanCommit(G, coeffs)
		if err != nil {
			logger.Error("PrepareProposal[dkg-contribute]: Feldman commit failed", "err", err)
			sentry.CaptureErr(err, map[string]string{"handler": "PrepareProposal", "stage": "feldman_commit"})
			return txs
		}
		feldmanCommitments := make([][]byte, len(commitmentPts))
		for j, c := range commitmentPts {
			feldmanCommitments[j] = c.ToAffineCompressed()
		}
		constantTermProof, err := elgamal.GenerateConstantTermProof(
			coeffs[0], ctx.ChainID(), round.VoteRoundId,
			proposerValAddr, feldmanCommitments,
		)
		if err != nil {
			logger.Error("PrepareProposal[dkg-contribute]: constant-term proof failed", "err", err)
			return txs
		}

		if ceremonyDir != "" {
			cp := coeffsPathForRound(ceremonyDir, round.VoteRoundId)
			if err := writeCoeffs(cp, coeffs); err != nil {
				logger.Error("PrepareProposal[dkg-contribute]: failed to write coefficients",
					"path", cp, "err", err)
				sentry.CaptureErr(err, map[string]string{
					"handler":  "PrepareProposal",
					"stage":    "write_coefficients",
					"round_id": hex.EncodeToString(round.VoteRoundId),
				})
				return txs
			}
		}

		payloads := make([]*types.DealerPayload, 0, n-1)
		for i, v := range round.CeremonyValidators {
			if v.ValidatorAddress == proposerValAddr {
				continue
			}
			recipientPk, err := elgamal.UnmarshalPublicKey(v.PallasPk)
			if err != nil {
				logger.Error("PrepareProposal[dkg-contribute]: invalid Pallas PK",
					"validator", v.ValidatorAddress, "err", err)
				sentry.CaptureErr(err, map[string]string{
					"handler":  "PrepareProposal",
					"stage":    "unmarshal_pallas_pk",
					"round_id": hex.EncodeToString(round.VoteRoundId),
				})
				return txs
			}
			env, err := ecies.Encrypt(G, recipientPk.Point, shares[i].Value.Bytes(), rand.Reader)
			if err != nil {
				logger.Error("PrepareProposal[dkg-contribute]: ECIES encryption failed",
					"validator", v.ValidatorAddress, "err", err)
				sentry.CaptureErr(err, map[string]string{
					"handler":  "PrepareProposal",
					"stage":    "ecies_encrypt",
					"round_id": hex.EncodeToString(round.VoteRoundId),
				})
				return txs
			}
			payloads = append(payloads, &types.DealerPayload{
				ValidatorAddress: v.ValidatorAddress,
				EphemeralPk:      env.Ephemeral.ToAffineCompressed(),
				Ciphertext:       env.Ciphertext,
			})
		}
		msg := &types.MsgContributeDKG{
			Creator:            proposerValAddr,
			VoteRoundId:        round.VoteRoundId,
			FeldmanCommitments: feldmanCommitments,
			Payloads:           payloads,
			ConstantTermProof:  constantTermProof,
		}

		txBytes, err := voteapi.EncodeCeremonyTx(msg, voteapi.TagContributeDKG)
		if err != nil {
			logger.Error("PrepareProposal[dkg-contribute]: failed to encode contribution tx", "err", err)
			sentry.CaptureErr(err, map[string]string{
				"handler":  "PrepareProposal",
				"stage":    "encode_dkg_tx",
				"round_id": hex.EncodeToString(round.VoteRoundId),
			})
			return txs
		}

		logger.Info("PrepareProposal[dkg-contribute]: injecting MsgContributeDKG",
			"proposer", proposerValAddr,
			"round", hex.EncodeToString(round.VoteRoundId),
			"validators", n,
			"threshold", t)
		return append([][]byte{txBytes}, txs...)
	}
}

// CeremonyAckPrepareProposalHandler returns a PrepareProposalInjector that
// checks whether a PENDING round's ceremony is in DEALT state and, if so,
// injects a MsgAckExecutiveAuthorityKey on behalf of the block proposer.
//
// The proposer loads their persisted polynomial coefficients, computes their
// own partial share, decrypts and verifies shares from every other contributor
// against that contributor's individual Feldman commitments, sums everything
// into a combined share, and verifies the result against the round's combined
// commitments. The coefficients file is deleted after success.
//
// The final share is written to <ceremonyDir>/share.<hex(round_id)> and a
// MsgAckExecutiveAuthorityKey is injected.
func CeremonyAckPrepareProposalHandler(
	voteKeeper *votekeeper.Keeper,
	stakingKeeper *stakingkeeper.Keeper,
	pallasSkPath string,
	p521SkPath string,
	ceremonyDir string,
	logger log.Logger,
) PrepareProposalInjector {
	loadPallasSk := pallasSkLoader(pallasSkPath, logger, "ack")
	loadP521Sk := p521SkLoader(p521SkPath, logger)

	return func(ctx sdk.Context, req *abci.RequestPrepareProposal, txs [][]byte) [][]byte {
		// Resolve the proposer validator address.
		proposerValAddr, err := resolveProposer(ctx, stakingKeeper, req.ProposerAddress)
		if err != nil {
			logger.Error("PrepareProposal[ack]: failed to resolve proposer validator", "err", err)
			return txs
		}

		kvStore := voteKeeper.OpenKVStore(ctx)

		// Find the first pending round in DEALT status.
		round, err := voteKeeper.FindFirstPendingRound(kvStore, types.CeremonyStatus_CEREMONY_STATUS_DEALT)
		if err != nil {
			logger.Error("PrepareProposal[ack]: failed to find dealt round", "err", err)
			sentry.CaptureErr(err, map[string]string{"handler": "PrepareProposal", "stage": "find_pending_round_dealt"})
			return txs
		}
		if round == nil {
			return txs
		}

		// Check if the proposer has already acked.
		if _, found := votekeeper.FindAckInRoundCeremony(round, proposerValAddr); found {
			return txs
		}

		// Check if the proposer is a ceremony validator.
		ceremonyVal, found := votekeeper.FindValidatorInRoundCeremony(round, proposerValAddr)
		if !found || ceremonyVal.ShamirIndex == 0 {
			return txs
		}

		shamirIndex := int(ceremonyVal.ShamirIndex)
		var secretBytes []byte
		if round.CryptoSuite == types.CryptoSuiteP521 {
			p521Sk, keyErr := loadP521Sk()
			if keyErr != nil {
				return txs
			}
			secretBytes, err = ackDKGRoundSuite1(p521Sk, ctx.ChainID(), round, proposerValAddr, shamirIndex, ceremonyDir)
		} else {
			pallasSk, keyErr := loadPallasSk()
			if keyErr != nil {
				return txs
			}
			var recoveredSk *elgamal.SecretKey
			secretBytes, recoveredSk, err = ackDKGRound(pallasSk, round, proposerValAddr, shamirIndex, elgamal.PallasGenerator(), ceremonyDir, logger)
			if recoveredSk != nil {
				defer zeroScalar(recoveredSk.Scalar)
			}
		}
		if err != nil {
			logger.Error("PrepareProposal[ack]: share recovery failed",
				"err", err, "proposer", proposerValAddr,
				"round", hex.EncodeToString(round.VoteRoundId))
			sentry.CaptureErr(err, map[string]string{
				"handler":  "PrepareProposal",
				"stage":    "ack_dkg_round",
				"round_id": hex.EncodeToString(round.VoteRoundId),
			})
			return txs
		}
		defer zeroBytes(secretBytes)

		if ceremonyDir != "" {
			diskPath := sharePathForRound(ceremonyDir, round.VoteRoundId)
			if err := os.WriteFile(diskPath, secretBytes, 0600); err != nil {
				logger.Error("PrepareProposal[ack]: failed to write secret to disk — skipping ack injection",
					"path", diskPath, "err", err)
				sentry.CaptureErr(err, map[string]string{
					"handler":  "PrepareProposal",
					"stage":    "write_share_to_disk",
					"round_id": hex.EncodeToString(round.VoteRoundId),
				})
				return txs
			}
			logger.Info("PrepareProposal[ack]: secret written to disk", "path", diskPath)
		}

		h := sha256.New()
		h.Write([]byte(types.AckDigestDomain))
		h.Write(round.EaPk)
		h.Write([]byte(proposerValAddr))
		ackSig := h.Sum(nil)

		ackMsg := &types.MsgAckExecutiveAuthorityKey{
			Creator:      proposerValAddr,
			VoteRoundId:  round.VoteRoundId,
			AckSignature: ackSig,
		}

		txBytes, err := voteapi.EncodeCeremonyTx(ackMsg, voteapi.TagAckExecutiveAuthorityKey)
		if err != nil {
			logger.Error("PrepareProposal[ack]: failed to encode ack tx", "err", err)
			sentry.CaptureErr(err, map[string]string{
				"handler":  "PrepareProposal",
				"stage":    "encode_ack_tx",
				"round_id": hex.EncodeToString(round.VoteRoundId),
			})
			return txs
		}

		logger.Info("PrepareProposal[ack]: injecting MsgAckExecutiveAuthorityKey",
			"proposer", proposerValAddr,
			"round", hex.EncodeToString(round.VoteRoundId))
		return append([][]byte{txBytes}, txs...)
	}
}

// ackDKGRound computes the proposer's combined Shamir share from DKG
// contributions. For each contributor (including self):
//
//   - Own contribution: evaluates the persisted polynomial at shamirIndex
//   - Other contributors: decrypts their ECIES payload and verifies against
//     that contributor's individual Feldman commitments
//
// The partial shares are summed into combined_share, which is verified against
// the round's combined Feldman commitments. The coefficients file is left on
// disk so a later proposer turn can retry if this speculative proposal does not
// commit; committed-state cleanup removes it once the ceremony is past acking.
func ackDKGRound(
	pallasSk *elgamal.SecretKey,
	round *types.VoteRound,
	proposerValAddr string,
	shamirIndex int,
	G curvey.Point,
	ceremonyDir string,
	logger log.Logger,
) ([]byte, *elgamal.SecretKey, error) {
	t := int(round.Threshold)

	coeffs, err := loadCoeffs(coeffsPathForRound(ceremonyDir, round.VoteRoundId), t)
	if err != nil {
		return nil, nil, fmt.Errorf("load coefficients: %w", err)
	}
	defer func() {
		for _, c := range coeffs {
			if c != nil {
				zeroScalar(c)
			}
		}
	}()

	// Evaluate the proposer's own polynomial at their shamir index.
	ownPartial := shamir.EvalPolynomial(coeffs, shamirIndex)
	combinedShare := ownPartial

	// Iterate over the DKG contributions and decrypt each share.
	for _, contrib := range round.DkgContributions {
		// Skip the proposer's own contribution.
		if contrib.ValidatorAddress == proposerValAddr {
			continue
		}

		// Find the payload for the proposer.
		var payload *types.DealerPayload
		for _, p := range contrib.Payloads {
			if p.ValidatorAddress == proposerValAddr {
				payload = p
				break
			}
		}
		if payload == nil {
			return nil, nil, fmt.Errorf("contributor %s: no payload for %s",
				contrib.ValidatorAddress, proposerValAddr)
		}

		// Decrypt the share.
		ephPk, err := elgamal.UnmarshalPublicKey(payload.EphemeralPk)
		if err != nil {
			return nil, nil, fmt.Errorf("contributor %s: invalid ephemeral_pk: %w",
				contrib.ValidatorAddress, err)
		}
		// Decrypt the share.
		shareBytes, err := ecies.Decrypt(pallasSk.Scalar, &ecies.Envelope{
			Ephemeral:  ephPk.Point,
			Ciphertext: payload.Ciphertext,
		})
		if err != nil {
			return nil, nil, fmt.Errorf("contributor %s: ECIES decryption failed: %w",
				contrib.ValidatorAddress, err)
		}

		shareSk, err := elgamal.UnmarshalSecretKey(shareBytes)
		zeroBytes(shareBytes)
		if err != nil {
			return nil, nil, fmt.Errorf("contributor %s: invalid share scalar: %w",
				contrib.ValidatorAddress, err)
		}

		contribCommitments, err := deserializeFeldmanCommitments(contrib.FeldmanCommitments)
		if err != nil {
			zeroScalar(shareSk.Scalar)
			return nil, nil, fmt.Errorf("contributor %s: invalid commitments: %w",
				contrib.ValidatorAddress, err)
		}

		// Verify the share against the contributor's Feldman commitments.
		ok, err := shamir.VerifyFeldmanShare(G, contribCommitments, shamirIndex, shareSk.Scalar)
		if err != nil {
			zeroScalar(shareSk.Scalar)
			return nil, nil, fmt.Errorf("contributor %s: Feldman verification error: %w",
				contrib.ValidatorAddress, err)
		}
		// If the share does not verify, return an error.
		if !ok {
			zeroScalar(shareSk.Scalar)
			return nil, nil, fmt.Errorf("contributor %s: share failed Feldman verification",
				contrib.ValidatorAddress)
		}

		// Sum the share into the combined share.
		combinedShare = combinedShare.Add(shareSk.Scalar)
		zeroScalar(shareSk.Scalar)
	}

	// Verify the combined share against the round's Feldman commitments.
	combinedCommitments, err := deserializeFeldmanCommitments(round.FeldmanCommitments)
	if err != nil {
		return nil, nil, fmt.Errorf("invalid combined commitments: %w", err)
	}
	ok, err := shamir.VerifyFeldmanShare(G, combinedCommitments, shamirIndex, combinedShare)
	if err != nil {
		return nil, nil, fmt.Errorf("combined Feldman verification error: %w", err)
	}
	if !ok {
		return nil, nil, fmt.Errorf("combined share failed Feldman verification")
	}

	// Return the combined share as a byte slice and the combined secret key.
	secretBytes := combinedShare.Bytes()
	return secretBytes, &elgamal.SecretKey{Scalar: combinedShare}, nil
}

// deserializeFeldmanCommitments converts serialized Feldman commitments (32-byte
// compressed Pallas points) into curvey.Point values for use with VerifyFeldmanShare
// and EvalCommitmentPolynomial.
func deserializeFeldmanCommitments(raw [][]byte) ([]curvey.Point, error) {
	if len(raw) == 0 {
		return nil, fmt.Errorf("empty feldman commitments")
	}
	pts := make([]curvey.Point, len(raw))
	for i, b := range raw {
		pt, err := elgamal.DecompressPallasPoint(b)
		if err != nil {
			return nil, fmt.Errorf("feldman commitment %d: %w", i, err)
		}
		pts[i] = pt
	}
	return pts, nil
}

// zeroAndDeleteShareFile overwrites the share file with zeros and removes it.
// Errors are logged but not fatal — the security-critical part is the overwrite.
func zeroAndDeleteShareFile(dir string, roundID []byte, logger log.Logger) {
	if dir == "" {
		return
	}
	path := sharePathForRound(dir, roundID)
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		if !os.IsNotExist(err) {
			logger.Warn("share cleanup: failed to open for zeroing", "path", path, "err", err)
		}
		return
	}
	// Zero the whole file: suite 1 shares are 66 bytes.
	size := int64(32)
	if info, statErr := f.Stat(); statErr == nil {
		size = info.Size()
	}
	_, _ = f.Write(make([]byte, size))
	_ = f.Sync()
	f.Close()
	if err := os.Remove(path); err != nil {
		logger.Warn("share cleanup: failed to remove", "path", path, "err", err)
	} else {
		logger.Info("share cleanup: zeroed and deleted share file", "path", path)
	}
}

// zeroScalar overwrites a Pallas scalar's internal limbs in place.
// curvey.Scalar.Zero() returns a *new* zero scalar without mutating the
// receiver, so we type-assert to ScalarPallas and call Field4.SetZero()
// which actually zeroes the memory backing the value.
func zeroScalar(s curvey.Scalar) {
	if ps, ok := s.(*curvey.ScalarPallas); ok && ps != nil && ps.Value != nil {
		ps.Value.SetZero()
	}
}

// zeroBytes overwrites a byte slice with zeros.
func zeroBytes(b []byte) {
	for i := range b {
		b[i] = 0
	}
}

// bytesEqual compares two byte slices for equality.
func bytesEqual(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// ceremonyDirFromPath derives the ceremony data directory (for per-round
// shares and coefficients) from the legacy ea_sk_path config value.
// If the path is empty, returns "".
func ceremonyDirFromPath(eaSkPath string) string {
	if eaSkPath == "" {
		return ""
	}
	return filepath.Dir(eaSkPath)
}

// loadShareForRound reads the per-round Shamir share file written by the ack
// handler and returns the scalar as an elgamal.SecretKey (same 32-byte format).
// Returns a non-nil error if the file doesn't exist.
func loadShareForRound(dir string, roundID []byte) (*elgamal.SecretKey, error) {
	if dir == "" {
		return nil, fmt.Errorf("share dir is empty")
	}
	path := sharePathForRound(dir, roundID)
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	sk, err := elgamal.UnmarshalSecretKey(raw)
	zeroBytes(raw)
	return sk, err
}

// injectCeremonyTx encodes a proposer-injected ceremony message and puts it at
// the front of the proposal, or leaves txs unchanged if encoding fails.
func injectCeremonyTx(txs [][]byte, msg proto.Message, tag byte, logger log.Logger, phase string) [][]byte {
	txBytes, err := voteapi.EncodeCeremonyTx(msg, tag)
	if err != nil {
		logger.Error(fmt.Sprintf("PrepareProposal[%s]: failed to encode tx", phase), "err", err)
		return txs
	}
	logger.Info(fmt.Sprintf("PrepareProposal[%s]: injecting %T", phase, msg))
	return append([][]byte{txBytes}, txs...)
}
