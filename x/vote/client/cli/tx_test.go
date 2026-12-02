package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/cosmos/cosmos-sdk/client"
	sdk "github.com/cosmos/cosmos-sdk/types"
	moduletestutil "github.com/cosmos/cosmos-sdk/types/module/testutil"

	"github.com/valargroup/vote-sdk/x/vote/types"
)

// TestCreateVotingSessionProxyFlag generates create-voting-session's unsigned
// proposal and checks that --proxy-delegation sets the session's proxy flag,
// and that a msg file setting the flag itself is refused.
func TestCreateVotingSessionProxyFlag(t *testing.T) {
	file := `{
		"snapshot_height": 1000,
		"snapshot_blockhash": "aabb",
		"proposals_hash": "ccdd",
		"vote_end_time": 1893456000,
		"nullifier_imt_root": "eeff",
		"nc_root": "0011",
		"title": "Round",
		"proposals": [{"id": 1, "title": "Upgrade", "options": [{"index": 0, "label": "Yes"}, {"index": 1, "label": "No"}]}]
	}`
	encoding := moduletestutil.MakeTestEncodingConfig()
	types.RegisterInterfaces(encoding.InterfaceRegistry)
	from := sdk.AccAddress(bytes.Repeat([]byte{1}, 20)).String()
	// generate runs the command on msgFile with --generate-only and the given
	// flags, and returns the session its proposal carries.
	generate := func(msgFile string, flags ...string) (*types.MsgCreateVotingSession, error) {
		path := filepath.Join(t.TempDir(), "session.json")
		require.NoError(t, os.WriteFile(path, []byte(msgFile), 0o600))
		var out bytes.Buffer
		clientCtx := client.Context{}.WithTxConfig(encoding.TxConfig).WithCodec(encoding.Codec).
			WithInterfaceRegistry(encoding.InterfaceRegistry).WithOutput(&out)
		cmd := CmdCreateVotingSession()
		cmd.SilenceUsage, cmd.SilenceErrors = true, true
		cmd.SetContext(context.WithValue(context.Background(), client.ClientContextKey, &clientCtx))
		cmd.SetArgs(append([]string{path, "--generate-only", "--from", from, "--chain-id", "test"}, flags...))
		if err := cmd.Execute(); err != nil {
			return nil, err
		}
		tx, err := encoding.TxConfig.TxJSONDecoder()(out.Bytes())
		require.NoError(t, err)
		propose := tx.GetMsgs()[0].(*types.MsgProposeCoordinatorAction)
		var session types.MsgCreateVotingSession
		require.NoError(t, proto.Unmarshal(propose.Payload.Value, &session))
		return &session, nil
	}

	for _, proxyDelegation := range []bool{false, true} {
		var flags []string
		if proxyDelegation {
			flags = append(flags, "--proxy-delegation")
		}
		session, err := generate(file, flags...)
		require.NoError(t, err)
		require.Equal(t, proxyDelegation, session.ProxyDelegation)
		require.Equal(t, from, session.Creator)
		require.Equal(t, uint64(1000), session.SnapshotHeight)
	}

	inFile := strings.Replace(file, `"title": "Round",`, `"title": "Round", "proxy_delegation": true,`, 1)
	_, err := generate(inFile, "--proxy-delegation")
	require.ErrorContains(t, err, "--proxy-delegation")
}
