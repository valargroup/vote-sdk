package cli_test

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/cosmos/cosmos-sdk/client"
	sdk "github.com/cosmos/cosmos-sdk/types"
	moduletestutil "github.com/cosmos/cosmos-sdk/types/module/testutil"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/valargroup/vote-sdk/x/vote/client/cli"
	"github.com/valargroup/vote-sdk/x/vote/types"
)

func TestCreateVotingSessionReadsTheAddressList(t *testing.T) {
	root := bytes.Repeat([]byte{3}, 32)
	file := filepath.Join(t.TempDir(), "round.json")
	input, err := json.Marshal(map[string]any{"address_list_root": hex.EncodeToString(root), "address_list_size": 54})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(file, input, 0o600))

	config := moduletestutil.MakeTestEncodingConfig()
	types.RegisterInterfaces(config.InterfaceRegistry)
	var out bytes.Buffer
	ctx := client.Context{}.WithCodec(config.Codec).WithInterfaceRegistry(config.InterfaceRegistry).
		WithTxConfig(config.TxConfig).WithOutput(&out)
	cmd := cli.CmdCreateVotingSession()
	cmd.SetArgs([]string{file, "--generate-only", "--offline", "--account-number", "1", "--sequence", "1", "--from", sdk.AccAddress(make([]byte, 20)).String()})
	require.NoError(t, cmd.ExecuteContext(context.WithValue(context.Background(), client.ClientContextKey, &ctx)))

	tx, err := config.TxConfig.TxJSONDecoder()(out.Bytes())
	require.NoError(t, err)
	var session types.MsgCreateVotingSession
	require.NoError(t, proto.Unmarshal(tx.GetMsgs()[0].(*types.MsgProposeCoordinatorAction).Payload.Value, &session))
	require.Equal(t, root, session.AddressListRoot)
	require.EqualValues(t, 54, session.AddressListSize)
}
