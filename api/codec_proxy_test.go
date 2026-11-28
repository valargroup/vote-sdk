package api

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/require"
	protov2 "google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/valargroup/vote-sdk/testutil/proxytest"
	"github.com/valargroup/vote-sdk/x/vote/types"
)

// unknownField99 is field 99 with varint value 1, which no vote message has.
var unknownField99 = protoreflect.RawFields{0x98, 0x06, 0x01}

// proxyBatchForCodecTest returns a 0x09 batch with a registration and two DCs.
func proxyBatchForCodecTest() *types.MsgProxyDelegationBatch {
	roundID := bytes.Repeat([]byte{0x01}, 32)
	dc := func(seed byte) *types.ProxyDelegationAction {
		return &types.ProxyDelegationAction{
			VanNullifier:              bytes.Repeat([]byte{seed}, 32),
			RVpk:                      bytes.Repeat([]byte{seed + 1}, 32),
			VoteAuthorityNoteNew:      bytes.Repeat([]byte{seed + 2}, 32),
			ProxyDelegationCommitment: bytes.Repeat([]byte{seed + 3}, 32),
			DcSlotNullifier:           bytes.Repeat([]byte{seed + 4}, 32),
			Proof:                     []byte("proof"),
			VoteAuthSig:               bytes.Repeat([]byte{seed + 5}, 64),
		}
	}
	return &types.MsgProxyDelegationBatch{
		VoteRoundId: roundID,
		Registration: &types.MsgDelegateVote{
			VoteRoundId:   roundID,
			VanCmx:        bytes.Repeat([]byte{0x02}, 32),
			GovNullifiers: [][]byte{bytes.Repeat([]byte{0x03}, 32)},
		},
		Dcs:          []*types.ProxyDelegationAction{dc(0x10), dc(0x20)},
		ExpiryHeight: 2_000_500,
	}
}

// TestProxyDelegationTagsEnabled checks that 0x09 is a vote tag with the gate
// open and 0x0B is not, and that a batch encodes deterministically, decodes
// back and refuses an unknown field at any depth.
func TestProxyDelegationTagsEnabled(t *testing.T) {
	proxytest.SkipUnlessEnabled(t)
	require.True(t, IsVoteTag(TagProxyDelegationBatch))
	require.False(t, IsVoteTag(0x0B))

	msg := proxyBatchForCodecTest()
	raw, err := EncodeVoteTx(msg)
	require.NoError(t, err)
	again, err := EncodeVoteTx(msg)
	require.NoError(t, err)
	require.Equal(t, raw, again, "encoding is deterministic")
	require.Equal(t, TagProxyDelegationBatch, raw[0])

	tag, decoded, err := DecodeVoteTx(raw)
	require.NoError(t, err)
	require.Equal(t, TagProxyDelegationBatch, tag)
	require.True(t, protov2.Equal(msg, decoded.(protov2.Message)))

	_, _, err = DecodeVoteTx(append(append([]byte(nil), raw...), unknownField99...))
	require.ErrorContains(t, err, "unknown fields")

	nested := proxyBatchForCodecTest()
	nested.Dcs[1].ProtoReflect().SetUnknown(unknownField99)
	raw, err = EncodeVoteTx(nested)
	require.NoError(t, err)
	_, _, err = DecodeVoteTx(raw)
	require.ErrorContains(t, err, "unknown fields")
}

// TestProxyDelegationTagsRejectNonCanonicalEncodings checks byte equality with
// the deterministic re-encoding: a body that decodes to the same message
// through a different encoding is refused.
func TestProxyDelegationTagsRejectNonCanonicalEncodings(t *testing.T) {
	proxytest.SkipUnlessEnabled(t)
	batch, err := EncodeVoteTx(proxyBatchForCodecTest())
	require.NoError(t, err)
	// vote_comm_tree_anchor_height = 0 written out, though proto3 omits it.
	_, _, err = DecodeVoteTx(append(append([]byte(nil), batch...), 0x10, 0x00))
	require.ErrorContains(t, err, "non-canonical")
}
