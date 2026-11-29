package types_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
)

// findProxyMessage returns the registered descriptor named name.
func findProxyMessage(t *testing.T, name protoreflect.FullName) protoreflect.MessageDescriptor {
	t.Helper()
	mt, err := protoregistry.GlobalTypes.FindMessageByName(name)
	require.NoError(t, err, "%s is not generated", name)
	return mt.Descriptor()
}

// TestProxyDelegationProtoWireRules checks the wire rules the schemas carry
// beyond their fields (docs/proxy-delegation/contracts-v1.md §0, §3.1): the
// REST-borne batch has no oneof, which encoding/json cannot fill, and the
// retired field numbers stay reserved. The client's entry decoder refuses
// entry field 3.
func TestProxyDelegationProtoWireRules(t *testing.T) {
	for _, name := range []protoreflect.FullName{"svote.v1.MsgProxyDelegationBatch", "svote.v1.ProxyDelegationAction"} {
		require.Zero(t, findProxyMessage(t, name).Oneofs().Len(), "%s must not use a oneof", name)
	}
	for name, numbers := range map[protoreflect.FullName][]protoreflect.FieldNumber{
		"svote.v1.ProxyDelegateEntry":          {3},
		"svote.v1.ProxyDelegationRoundState":   {2},
		"svote.v1.ProxyDelegationParams":       {1, 2},
		"svote.v1.MsgSetProxyDelegationParams": {2, 3},
	} {
		reserved := findProxyMessage(t, name).ReservedRanges()
		for _, number := range numbers {
			require.True(t, reserved.Has(number), "%s must reserve field %d", name, number)
		}
	}
}
