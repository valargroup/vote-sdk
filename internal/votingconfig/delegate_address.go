package votingconfig

import "github.com/cosmos/cosmos-sdk/types/bech32"

// DelegateAddressHRP is the bech32 human-readable part of a delegate's
// account address, sv1… (contracts-v1 §11.2).
const DelegateAddressHRP = "sv"

// DecodeDelegateAddress decodes a delegate's account address. It accepts
// only the canonical form (contracts-v1 §11.2): classic bech32 (BIP-173),
// not bech32m, with HRP DelegateAddressHRP, lowercase, over exactly 20
// bytes.
func DecodeDelegateAddress(s string) ([20]byte, bool) {
	var addr [20]byte
	hrp, data, err := bech32.DecodeAndConvert(s)
	if err != nil || hrp != DelegateAddressHRP || len(data) != len(addr) {
		return addr, false
	}
	// The decoder also takes the all-uppercase form; only the string the
	// encoder writes is canonical.
	if canonical, err := bech32.ConvertAndEncode(DelegateAddressHRP, data); err != nil || canonical != s {
		return addr, false
	}
	return [20]byte(data), true
}

// IsDelegateHandle reports whether handle is a canonical X handle
// (contracts-v1 §2.5), the only form the chain stores: 1 to 15 bytes of
// [a-z0-9_]. It mirrors x/vote/types.ValidateDelegateHandle, which this
// package cannot import without linking the circuits library; that
// package's tests hold the two together.
func IsDelegateHandle(handle string) bool {
	if len(handle) < 1 || len(handle) > 15 {
		return false
	}
	for i := 0; i < len(handle); i++ {
		if c := handle[i]; !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_') {
			return false
		}
	}
	return true
}
