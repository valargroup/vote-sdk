package app

import (
	"bytes"
	"crypto/rand"
	"testing"
	"time"

	"cosmossdk.io/log"
	"github.com/stretchr/testify/require"

	"github.com/valargroup/vote-sdk/crypto/p521"
	votekeeper "github.com/valargroup/vote-sdk/x/vote/keeper"
	"github.com/valargroup/vote-sdk/x/vote/types"
)

// TestSuite1CeremonyInjectorsDealAndAck runs the suite 1 contribution and ack
// injector logic for three validators, each with its own ceremony directory:
// every dealer seals HPKE deals to the others' registered keys, every
// recipient opens and Feldman-checks them, and t of the resulting shares
// decrypt a ciphertext under the joint key. A deal opened under the wrong
// key fails.
func TestSuite1CeremonyInjectorsDealAndAck(t *testing.T) {
	const n, chainID = 3, "svote-test"
	threshold, err := thresholdForN(n)
	require.NoError(t, err)

	round := &types.VoteRound{
		VoteRoundId: bytes.Repeat([]byte{0x61}, 32),
		CryptoSuite: types.CryptoSuiteP521,
		Threshold:   uint32(threshold),
	}
	sks := make([]*p521.Scalar, n)
	dirs := make([]string, n)
	for i := range sks {
		sks[i], err = p521.RandomScalar(rand.Reader)
		require.NoError(t, err)
		pk, err := new(p521.Point).ScalarBaseMult(sks[i]).Bytes()
		require.NoError(t, err)
		round.CeremonyValidators = append(round.CeremonyValidators, &types.ValidatorPallasKey{
			ValidatorAddress: string(rune('a' + i)), P521Pk: pk, ShamirIndex: uint32(i + 1),
		})
		dirs[i] = t.TempDir()
	}

	var all [][]*p521.Point
	for i, v := range round.CeremonyValidators {
		msg, err := buildSuite1Contribution(chainID, round, v.ValidatorAddress, dirs[i])
		require.NoError(t, err)
		require.Len(t, msg.Payloads, n-1)
		require.NoError(t, p521.VerifyConstantTermProof(msg.ConstantTermProof, chainID, round.VoteRoundId, v.ValidatorAddress, msg.FeldmanCommitments))
		round.DkgContributions = append(round.DkgContributions, &types.DKGContribution{
			ValidatorAddress: v.ValidatorAddress, FeldmanCommitments: msg.FeldmanCommitments, Payloads: msg.Payloads,
		})
		pts, err := votekeeper.DecodeSuite1Commitments(msg.FeldmanCommitments)
		require.NoError(t, err)
		all = append(all, pts)
	}
	combined, err := p521.CombineCommitments(all)
	require.NoError(t, err)
	for _, c := range combined {
		b, err := c.Bytes()
		require.NoError(t, err)
		round.FeldmanCommitments = append(round.FeldmanCommitments, b)
	}

	shares := make([]*p521.Scalar, n)
	for i, v := range round.CeremonyValidators {
		raw, err := ackDKGRoundSuite1(sks[i], chainID, round, v.ValidatorAddress, i+1, dirs[i])
		require.NoError(t, err)
		shares[i], err = new(p521.Scalar).SetBytes(raw)
		require.NoError(t, err)
	}
	_, err = ackDKGRoundSuite1(sks[1], chainID, round, round.CeremonyValidators[0].ValidatorAddress, 1, dirs[0])
	require.Error(t, err, "deals open only under the recipient's key")

	ct, err := p521.Encrypt(combined[0], 9, rand.Reader)
	require.NoError(t, err)
	partials := make([]p521.PartialDecryption, threshold)
	for i := range partials {
		partials[i] = p521.PartialDecryption{Index: n - i, D: p521.PartialDecrypt(shares[n-1-i], ct.A)}
	}
	sA, err := p521.CombinePartials(partials, threshold)
	require.NoError(t, err)
	require.Equal(t, 1, new(p521.Point).Sub(ct.B, sA).Equal(p521.ValuePoint(9)))
}

// TestSuite1TallyJob checks that the tally job runs in the background, that
// PrepareProposal sees no result until it finishes, and that the solved
// totals include an accumulator whose A is the identity.
func TestSuite1TallyJob(t *testing.T) {
	secret, err := p521.RandomScalar(rand.Reader)
	require.NoError(t, err)
	shares, coeffs, err := p521.Split(secret, 2, 3)
	require.NoError(t, err)
	pk := p521.FeldmanCommit(coeffs)[0]

	ordinary, err := p521.Encrypt(pk, 1234, rand.Reader)
	require.NoError(t, err)
	cancelled := &p521.Ciphertext{A: p521.NewIdentityPoint(), B: p521.ValuePoint(56)}

	accs := []votekeeper.Suite1Accumulator{
		{ProposalID: 1, VoteDecision: 0, Ciphertext: ordinary},
		{ProposalID: 1, VoteDecision: 1, Ciphertext: cancelled},
	}
	for i := range accs {
		for _, s := range shares[1:] {
			accs[i].Partials = append(accs[i].Partials, p521.PartialDecryption{
				Index: s.Index, D: p521.PartialDecrypt(s.Value, accs[i].Ciphertext.A),
			})
		}
	}

	jobs := newSuite1TallyJobs()
	roundID := bytes.Repeat([]byte{0x62}, 32)
	load := func() ([]votekeeper.Suite1Accumulator, error) { return accs, nil }
	entries, ok, err := jobs.result(roundID, 2, load, log.NewNopLogger())
	require.NoError(t, err)
	require.False(t, ok, "the first call only starts the job")
	require.Eventually(t, func() bool {
		entries, ok, err = jobs.result(roundID, 2, load, log.NewNopLogger())
		return ok || err != nil
	}, time.Minute, 10*time.Millisecond)
	require.NoError(t, err)
	require.Equal(t, []*types.TallyEntry{
		{ProposalId: 1, VoteDecision: 0, TotalValue: 1234},
		{ProposalId: 1, VoteDecision: 1, TotalValue: 56},
	}, entries)
}
