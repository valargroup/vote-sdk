// Package delegateid holds the canonical forms of a proxy delegate's account
// address and X handle (docs/proxy-delegation/contracts-v1.md §2.5). The
// chain's validation and the admin server share it, and it imports nothing
// from the vote module, so the admin server builds without the circuits
// library.
package delegateid

import (
	"fmt"

	"github.com/cosmos/cosmos-sdk/types/bech32"
)

// AddressHRP is the bech32 prefix of a delegate's account address, the
// chain's account prefix.
const AddressHRP = "sv"

// AddressLen is the length of a delegate's account address.
const AddressLen = 20

// ParseAddress decodes a delegate's account address, which must be classic
// bech32 with HRP sv over exactly AddressLen bytes, in its canonical
// lowercase form. The error names the first rule address breaks.
func ParseAddress(address string) ([]byte, error) {
	hrp, decoded, err := bech32.DecodeAndConvert(address)
	if err != nil {
		return nil, fmt.Errorf("address %q is not bech32: %v", address, err)
	}
	if hrp != AddressHRP || len(decoded) != AddressLen {
		return nil, fmt.Errorf("address %q must be %d bytes under prefix %s", address, AddressLen, AddressHRP)
	}
	// The decoder also takes the all-uppercase form; only the string the
	// encoder writes is canonical.
	if canonical, err := bech32.ConvertAndEncode(AddressHRP, decoded); err != nil || canonical != address {
		return nil, fmt.Errorf("address %q is not in canonical lowercase form", address)
	}
	return decoded, nil
}

// CheckHandle returns an error unless handle is the canonical form of an X
// account name: 1 to 15 bytes of [a-z0-9_].
func CheckHandle(handle string) error {
	if n := len(handle); n == 0 || n > 15 {
		return fmt.Errorf("handle must be 1..15 bytes, got %d", n)
	}
	for i := 0; i < len(handle); i++ {
		if c := handle[i]; !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_') {
			return fmt.Errorf("handle %q is not canonical", handle)
		}
	}
	return nil
}
