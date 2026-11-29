package types_test

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	errorsmod "cosmossdk.io/errors"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	svtest "github.com/valargroup/vote-sdk/testutil"
	"github.com/valargroup/vote-sdk/x/vote/types"
)

// These tests check the chain's side of the proxy delegation golden vectors
// (docs/proxy-delegation/contracts-v1.md §13).

// hexBytes is a byte string that the vector file writes as lowercase hex.
type hexBytes []byte

// UnmarshalJSON decodes a lowercase hex string and rejects null, which the
// vector file uses only for fields these tests decode as *hexBytes.
func (b *hexBytes) UnmarshalJSON(data []byte) error {
	if string(data) == "null" {
		return errors.New("unexpected null hex field")
	}
	var s string
	if err := json.Unmarshal(data, &s); err != nil {
		return err
	}
	if s != strings.ToLower(s) {
		return errors.New("hex field is not lowercase: " + s)
	}
	decoded, err := hex.DecodeString(s)
	if err != nil {
		return err
	}
	*b = decoded
	return nil
}

// vectorCase is one {name, inputs, expected} case of a vector section.
type vectorCase[I, E any] struct {
	Name     string `json:"name"`
	Inputs   I      `json:"inputs"`
	Expected E      `json:"expected"`
}

// decodeVectorSection decodes section name of the client vector file into
// out, rejecting fields that out does not model, and fails if the section is
// absent.
func decodeVectorSection(t *testing.T, name string, out any) {
	t.Helper()
	var sections map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(svtest.ProxyDelegationV1Vectors(), &sections))
	raw, ok := sections[name]
	require.Truef(t, ok, "vector section %q is missing", name)
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	require.NoErrorf(t, dec.Decode(out), "decode vector section %q", name)
}

// requireHex fails unless got equals want, comparing hex for readable diffs.
func requireHex(t *testing.T, want, got []byte, msgAndArgs ...any) {
	t.Helper()
	require.Equal(t, hex.EncodeToString(want), hex.EncodeToString(got), msgAndArgs...)
}

// TestProxyVectorsD1 checks D1 and batch_digest, and how they relate
// (contracts-v1 §4.1).
func TestProxyVectorsD1(t *testing.T) {
	type dc struct {
		RVpk                      hexBytes `json:"r_vpk"`
		VanNullifier              hexBytes `json:"van_nullifier"`
		VoteAuthorityNoteNew      hexBytes `json:"vote_authority_note_new"`
		ProxyDelegationCommitment hexBytes `json:"proxy_delegation_commitment"`
		DCSlotNullifier           hexBytes `json:"dc_slot_nullifier"`
	}
	type inputs struct {
		ChainID                  string    `json:"chain_id"`
		VoteRoundID              hexBytes  `json:"vote_round_id"`
		VoteCommTreeAnchorHeight uint64    `json:"vote_comm_tree_anchor_height"`
		ExpiryHeight             uint64    `json:"expiry_height"`
		RegistrationVanCmx       *hexBytes `json:"registration_van_cmx"`
		DCs                      []dc      `json:"dcs"`
	}
	type expected struct {
		D1          hexBytes `json:"d1"`
		BatchDigest hexBytes `json:"batch_digest"`
	}
	var cases []vectorCase[inputs, expected]
	decodeVectorSection(t, "d1", &cases)
	require.NotEmpty(t, cases)

	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			in := c.Inputs
			msg := &types.MsgProxyDelegationBatch{
				VoteRoundId:              in.VoteRoundID,
				VoteCommTreeAnchorHeight: in.VoteCommTreeAnchorHeight,
				ExpiryHeight:             in.ExpiryHeight,
			}
			if in.RegistrationVanCmx != nil {
				msg.Registration = &types.MsgDelegateVote{VanCmx: *in.RegistrationVanCmx}
			}
			for _, d := range in.DCs {
				msg.Dcs = append(msg.Dcs, &types.ProxyDelegationAction{
					VanNullifier:              d.VanNullifier,
					RVpk:                      d.RVpk,
					VoteAuthorityNoteNew:      d.VoteAuthorityNoteNew,
					ProxyDelegationCommitment: d.ProxyDelegationCommitment,
					DcSlotNullifier:           d.DCSlotNullifier,
				})
			}
			sighash := func() []byte {
				d1, err := types.ComputeProxyDelegationBatchSighash(in.ChainID, msg)
				require.NoError(t, err)
				return d1
			}
			batchDigest := func() []byte {
				digest, err := types.ComputeProxyDelegationBatchDigest(in.ChainID, msg)
				require.NoError(t, err)
				return digest
			}
			d1 := sighash()
			requireHex(t, c.Expected.D1, d1, "d1")
			requireHex(t, c.Expected.BatchDigest, batchDigest(), "batch_digest")

			// Re-signing with a new expiry keeps the batch identity, since
			// batch_digest is D1 at expiry 0, and the registration is signed.
			msg.ExpiryHeight++
			require.NotEqual(t, d1, sighash(), "expiry must change D1")
			requireHex(t, c.Expected.BatchDigest, batchDigest(), "expiry must not change batch_digest")
			msg.ExpiryHeight = 0
			requireHex(t, c.Expected.BatchDigest, sighash(), "batch_digest is D1 at expiry 0")
			msg.ExpiryHeight = in.ExpiryHeight
			if msg.Registration == nil {
				msg.Registration = &types.MsgDelegateVote{VanCmx: bytes.Repeat([]byte{7}, 32)}
			} else {
				msg.Registration = nil
			}
			require.NotEqual(t, d1, sighash(), "the registration must change D1")
		})
	}
}

// TestProxyVectorsCanonicalForms checks the canonical X handle and post id
// rules (contracts-v1 §2.5).
func TestProxyVectorsCanonicalForms(t *testing.T) {
	type expected struct {
		Canonical bool `json:"canonical"`
	}
	var handles []vectorCase[struct {
		Handle string `json:"handle"`
	}, expected]
	decodeVectorSection(t, "handle", &handles)
	require.NotEmpty(t, handles)
	for _, c := range handles {
		t.Run("handle/"+c.Name, func(t *testing.T) {
			err := types.ValidateDelegateHandle(c.Inputs.Handle)
			require.Equal(t, c.Expected.Canonical, err == nil, "%v", err)
			if err != nil {
				require.ErrorIs(t, err, types.ErrInvalidField)
			}
		})
	}

	var proofIDs []vectorCase[struct {
		ProofID string `json:"proof_id"`
	}, expected]
	decodeVectorSection(t, "proof_id", &proofIDs)
	require.NotEmpty(t, proofIDs)
	for _, c := range proofIDs {
		t.Run("proof_id/"+c.Name, func(t *testing.T) {
			err := types.ValidateDelegateProofID(c.Inputs.ProofID)
			require.Equal(t, c.Expected.Canonical, err == nil, "%v", err)
			if err != nil {
				require.ErrorIs(t, err, types.ErrInvalidField)
			}
		})
	}
}

// TestProxyVectorsDelegateAddress checks the delegate address's sv1 form
// (contracts-v1 §2.5, §11.2): every encoding case's bytes format to its
// address, and every decode case parses exactly when it expects no error.
// The fingerprint and display are client display forms the chain has no
// counterpart of.
func TestProxyVectorsDelegateAddress(t *testing.T) {
	var section struct {
		Encoding []vectorCase[struct {
			Bytes         hexBytes `json:"bytes"`
			DelegateIndex uint32   `json:"delegate_index"`
		}, struct {
			Address     string `json:"address"`
			Fingerprint string `json:"fingerprint"`
			Display     string `json:"display"`
		}] `json:"encoding"`
		Decode []vectorCase[struct {
			Text string `json:"text"`
		}, struct {
			Bytes *hexBytes `json:"bytes"`
			Error *string   `json:"error"`
		}] `json:"decode"`
	}
	decodeVectorSection(t, "delegate_address", &section)
	require.NotEmpty(t, section.Encoding)
	require.NotEmpty(t, section.Decode)

	for _, c := range section.Encoding {
		t.Run("encoding/"+c.Name, func(t *testing.T) {
			address, err := types.FormatDelegateAddress(c.Inputs.Bytes)
			require.NoError(t, err)
			require.Equal(t, c.Expected.Address, address)
			decoded, err := types.ParseDelegateAddress(address)
			require.NoError(t, err)
			requireHex(t, c.Inputs.Bytes, decoded)
		})
	}
	for _, c := range section.Decode {
		t.Run("decode/"+c.Name, func(t *testing.T) {
			decoded, err := types.ParseDelegateAddress(c.Inputs.Text)
			requireVectorVerdict(t, c.Expected.Error, err)
			if err != nil {
				require.ErrorIs(t, err, types.ErrInvalidField)
				return
			}
			require.NotNil(t, c.Expected.Bytes)
			requireHex(t, *c.Expected.Bytes, decoded)
		})
	}
}

// TestProxyVectorsDomains checks that the Go domains are the vector file's.
func TestProxyVectorsDomains(t *testing.T) {
	var domains struct {
		Existing        []string `json:"existing"`
		ProxyDelegation []string `json:"proxy_delegation"`
		PrefixFree      bool     `json:"prefix_free"`
	}
	decodeVectorSection(t, "domains", &domains)
	require.ElementsMatch(t, svoteDomains, slices.Concat(domains.Existing, domains.ProxyDelegation))
	require.True(t, domains.PrefixFree)
}

// TestProxyVectorsKVKeys checks the entry, address, handle, next-index,
// params, ballot and pool share count store keys (contracts-v1 §3.2): the
// client file's entry keys, which wallets prove, and the keys only the chain
// uses.
func TestProxyVectorsKVKeys(t *testing.T) {
	type inputs struct {
		Kind          string   `json:"kind"`
		DelegateIndex uint32   `json:"delegate_index"`
		Address       string   `json:"address"`
		Handle        string   `json:"handle"`
		VoteRoundID   hexBytes `json:"vote_round_id"`
	}
	type expected struct {
		Key hexBytes `json:"key"`
	}
	var cases []vectorCase[inputs, expected]
	decodeVectorSection(t, "kv_keys", &cases)
	require.NotEmpty(t, cases)
	h := func(s string) hexBytes {
		b, err := hex.DecodeString(s)
		require.NoError(t, err)
		return b
	}
	round := "c142ce6987b7d2b1133e86ebf059fc97f80c65d36825adc7febbef6694e17128"
	cases = append(cases, []vectorCase[inputs, expected]{
		{"address", inputs{Kind: "address", Address: "sv1nvuctkq0wta5w4vn3sfyggtgs9x0shp2f22yp2"}, expected{h("1a029b3985d80f72fb4755938c12442168814cf85c2a")}},
		{"handle", inputs{Kind: "handle", Handle: "alice"}, expected{h("1a03616c696365")}},
		{"handle_longest", inputs{Kind: "handle", Handle: "aaaaaaaaaaaaaaa"}, expected{h("1a03616161616161616161616161616161")}},
		{"next_index", inputs{Kind: "next_index"}, expected{h("1a04")}},
		{"params", inputs{Kind: "params"}, expected{h("1a06")}},
		{"ballot_first_index", inputs{Kind: "ballot", DelegateIndex: 1, VoteRoundID: h(round)}, expected{h("1b" + round + "00000001")}},
		{"ballot_17", inputs{Kind: "ballot", DelegateIndex: 17, VoteRoundID: h(round)}, expected{h("1b" + round + "00000011")}},
		{"pool_share_count_17", inputs{Kind: "pool_share_count", DelegateIndex: 17, VoteRoundID: h(round)}, expected{h("0b" + round + "0000000000000011")}},
	}...)

	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			in := c.Inputs
			var (
				key []byte
				err error
			)
			switch in.Kind {
			case "entry":
				key = types.ProxyDelegateEntryKey(in.DelegateIndex)
			case "address":
				var address []byte
				address, err = types.ParseDelegateAddress(in.Address)
				require.NoError(t, err)
				key, err = types.ProxyDelegateAddressKey(address)
			case "handle":
				key = types.ProxyDelegateHandleKey(in.Handle)
			case "next_index":
				key = types.ProxyNextDelegateIndexKey
			case "params":
				key = types.ProxyDelegationParamsKey
			case "ballot":
				key, err = types.DelegateBallotKey(in.VoteRoundID, in.DelegateIndex)
			case "pool_share_count":
				key, err = types.ShareCountKey(in.VoteRoundID, types.PoolProposalID, in.DelegateIndex)
			default:
				t.Fatalf("unknown key kind %q", in.Kind)
			}
			require.NoError(t, err)
			requireHex(t, c.Expected.Key, key)
		})
	}
}

// requireVectorVerdict fails unless got passes exactly when the vector
// expects no error. The Go errors do not name the vector's failure kinds.
func requireVectorVerdict(t *testing.T, want *string, got error) {
	t.Helper()
	if want == nil {
		require.NoError(t, got)
	} else {
		require.Errorf(t, got, "want %s", *want)
	}
}

// TestProxyVectorsEntry checks that every entry the client decoder accepts
// is the chain's own encoding: the entry's deterministic protobuf is the
// case's value, and the value decodes back to it (contracts-v1 §3.1, §11.6).
// The refused values exercise the client's strict decoder, which the chain
// has no counterpart of.
func TestProxyVectorsEntry(t *testing.T) {
	type entry struct {
		Index            uint32 `json:"index"`
		Address          string `json:"address"`
		Handle           string `json:"handle"`
		ProofID          string `json:"proof_id"`
		Status           uint32 `json:"status"`
		StatusReason     uint32 `json:"status_reason"`
		RegisteredHeight uint64 `json:"registered_height"`
	}
	var cases []vectorCase[struct {
		Value hexBytes `json:"value"`
	}, struct {
		Entry *entry  `json:"entry"`
		Error *string `json:"error"`
	}]
	decodeVectorSection(t, "entry", &cases)
	accepted := 0
	for _, c := range cases {
		if c.Expected.Entry == nil {
			require.NotNil(t, c.Expected.Error, c.Name)
			continue
		}
		accepted++
		t.Run(c.Name, func(t *testing.T) {
			want := c.Expected.Entry
			address, err := types.ParseDelegateAddress(want.Address)
			require.NoError(t, err)
			msg := &types.ProxyDelegateEntry{
				Index: want.Index, Address: address, Handle: want.Handle, ProofId: want.ProofID,
				Status: want.Status, StatusReason: want.StatusReason, RegisteredHeight: want.RegisteredHeight,
			}
			encoded, err := proto.MarshalOptions{Deterministic: true}.Marshal(msg)
			require.NoError(t, err)
			requireHex(t, c.Inputs.Value, encoded)
			var decoded types.ProxyDelegateEntry
			require.NoError(t, proto.Unmarshal(c.Inputs.Value, &decoded))
			require.True(t, proto.Equal(msg, &decoded))
		})
	}
	require.Positive(t, accepted)
}

// TestProxyVectorsErrors checks each error's registered code in codespace
// vote (contracts-v1 §6), and that the client file's codes, those the wallet
// acts on, are the chain's.
func TestProxyVectorsErrors(t *testing.T) {
	registered := map[string]struct {
		err  *errorsmod.Error
		code uint32
	}{
		"ErrDuplicateNullifier":      {types.ErrDuplicateNullifier, 2},
		"ErrRoundNotFound":           {types.ErrRoundNotFound, 3},
		"ErrRoundNotActive":          {types.ErrRoundNotActive, 4},
		"ErrInvalidProof":            {types.ErrInvalidProof, 5},
		"ErrInvalidSignature":        {types.ErrInvalidSignature, 6},
		"ErrInvalidAnchorHeight":     {types.ErrInvalidAnchorHeight, 7},
		"ErrInvalidField":            {types.ErrInvalidField, 9},
		"ErrCommitmentTreeFull":      {types.ErrCommitmentTreeFull, 11},
		"ErrProxyDelegationPaused":   {types.ErrProxyDelegationPaused, 51},
		"ErrProxyBatchExpired":       {types.ErrProxyBatchExpired, 52},
		"ErrDelegateNotFound":        {types.ErrDelegateNotFound, 53},
		"ErrDelegateSuspended":       {types.ErrDelegateSuspended, 54},
		"ErrDelegateRetired":         {types.ErrDelegateRetired, 55},
		"ErrDelegateBallotExists":    {types.ErrDelegateBallotExists, 57},
		"ErrInvalidBallot":           {types.ErrInvalidBallot, 58},
		"ErrRegistryFull":            {types.ErrRegistryFull, 60},
		"ErrDelegateAddressInUse":    {types.ErrDelegateAddressInUse, 61},
		"ErrHandleTaken":             {types.ErrHandleTaken, 62},
		"ErrInvalidProxyParams":      {types.ErrInvalidProxyParams, 68},
		"ErrProxyDelegationDisabled": {types.ErrProxyDelegationDisabled, 69},
	}
	for name, r := range registered {
		codespace, code, _ := errorsmod.ABCIInfo(r.err, false)
		require.Equal(t, types.ModuleName, codespace, name)
		require.Equal(t, r.code, code, name)
	}

	var cases []struct {
		Name      string `json:"name"`
		Code      uint32 `json:"code"`
		Codespace string `json:"codespace"`
	}
	decodeVectorSection(t, "errors", &cases)
	require.NotEmpty(t, cases)
	for _, c := range cases {
		r, ok := registered[c.Name]
		require.Truef(t, ok, "no Go error is registered as %s", c.Name)
		require.Equal(t, types.ModuleName, c.Codespace, c.Name)
		require.Equal(t, r.code, c.Code, c.Name)
	}
}
