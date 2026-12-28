package types_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/valargroup/vote-sdk/testutil"
	"github.com/valargroup/vote-sdk/x/vote/types"
)

func TestMsgDelegateBonsaiRefusesWrongSizes(t *testing.T) {
	valid := func() *types.MsgDelegateBonsai {
		return &types.MsgDelegateBonsai{
			VoteRoundId: make([]byte, 32), BonsaiNullifier: make([]byte, 32), VanCmx: make([]byte, 32),
			Proof: make([]byte, types.MaxBonsaiProofSize),
		}
	}
	require.NoError(t, valid().ValidateBasic())

	for field, change := range map[string]func(*types.MsgDelegateBonsai, int){
		"vote_round_id":    func(m *types.MsgDelegateBonsai, n int) { m.VoteRoundId = make([]byte, n) },
		"bonsai_nullifier": func(m *types.MsgDelegateBonsai, n int) { m.BonsaiNullifier = make([]byte, n) },
		"van_cmx":          func(m *types.MsgDelegateBonsai, n int) { m.VanCmx = make([]byte, n) },
	} {
		for _, size := range []int{0, 31, 33} {
			msg := valid()
			change(msg, size)
			require.ErrorContains(t, msg.ValidateBasic(), field, "%d bytes", size)
		}
	}
	for _, size := range []int{0, types.MaxBonsaiProofSize + 1} {
		msg := valid()
		msg.Proof = make([]byte, size)
		require.ErrorContains(t, msg.ValidateBasic(), "proof", "%d bytes", size)
	}
}

func TestCreateVotingSessionChecksTheAddressList(t *testing.T) {
	root := make([]byte, 32)
	for name, list := range map[string]struct {
		root   []byte
		size   uint64
		reason string
	}{
		"no list":       {},
		"list":          {root: root, size: types.MaxAddressListSize},
		"short root":    {root: root[:31], size: 1, reason: "empty or 32 bytes"},
		"long root":     {root: make([]byte, 33), size: 1, reason: "empty or 32 bytes"},
		"root, no size": {root: root, reason: "set together"},
		"size, no root": {size: 1, reason: "set together"},
		"too long":      {root: root, size: types.MaxAddressListSize + 1, reason: "cannot exceed"},
	} {
		msg := testutil.ValidCreateVotingSession()
		msg.AddressListRoot, msg.AddressListSize = list.root, list.size
		if list.reason == "" {
			require.NoError(t, msg.ValidateBasic(), name)
		} else {
			require.ErrorContains(t, msg.ValidateBasic(), list.reason, name)
		}
	}
}
