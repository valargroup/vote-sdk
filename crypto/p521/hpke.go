package p521

import (
	"bytes"
	"fmt"
	"io"

	"github.com/cloudflare/circl/hpke"
)

// Deal transport is RFC 9180 HPKE in base mode with DHKEM(P-521,
// HKDF-SHA512), HKDF-SHA512 and ChaCha20-Poly1305.
var dealSuite = hpke.NewSuite(hpke.KEM_P521_HKDF_SHA512, hpke.KDF_HKDF_SHA512, hpke.AEAD_ChaCha20Poly1305)

const (
	// DealEncSize is the size of the HPKE encapsulated key, an uncompressed
	// SEC 1 point as RFC 9180 requires.
	DealEncSize = 133
	// DealCiphertextSize is the sealed share: 66 bytes plus a 16-byte tag.
	DealCiphertextSize = ScalarSize + 16
)

// DealContext names one deal. Its fields are bound into the HPKE info, so a
// deal opens only under the chain, round, dealer and recipient it was sealed
// for.
type DealContext struct {
	ChainID   string
	RoundID   []byte
	Dealer    string
	Recipient string
}

// info returns LP(tag) || LP(chain) || LP(round) || LP(dealer) ||
// LP(recipient), the same framing hashes use.
func (c DealContext) info() []byte {
	var b bytes.Buffer
	for _, field := range [][]byte{[]byte(dealInfoTag), []byte(c.ChainID), c.RoundID, []byte(c.Dealer), []byte(c.Recipient)} {
		writeLP(&b, field)
	}
	return b.Bytes()
}

// SealDeal encrypts a dealer's share to the recipient validator's registered
// P-521 key. It returns the encapsulated key and the ciphertext.
func SealDeal(recipient *Point, ctx DealContext, share *Scalar, rng io.Reader) (enc, ct []byte, err error) {
	pt := share.Bytes()
	defer clear(pt)
	enc, ct, err = hpkeSeal(recipient, ctx.info(), nil, pt, rng)
	if err != nil {
		return nil, nil, fmt.Errorf("p521: SealDeal: %w", err)
	}
	return enc, ct, nil
}

// OpenDeal decrypts a share sealed by SealDeal under the same context, using
// the recipient's registered secret key.
func OpenDeal(key *Scalar, ctx DealContext, enc, ct []byte) (*Scalar, error) {
	pt, err := hpkeOpen(key, ctx.info(), nil, enc, ct)
	if err != nil {
		return nil, fmt.Errorf("p521: OpenDeal: %w", err)
	}
	defer clear(pt)
	share, err := new(Scalar).SetBytes(pt)
	if err != nil {
		return nil, fmt.Errorf("p521: OpenDeal: %w", err)
	}
	return share, nil
}

// hpkeSeal is single-shot HPKE base mode sealing to pkR. rng supplies the
// ephemeral key seed (crypto/rand when nil).
func hpkeSeal(pkR *Point, info, aad, pt []byte, rng io.Reader) (enc, ct []byte, err error) {
	kem := hpke.KEM_P521_HKDF_SHA512.Scheme()
	pub, err := kem.UnmarshalBinaryPublicKey(pkR.p.Bytes())
	if err != nil {
		return nil, nil, err
	}
	sender, err := dealSuite.NewSender(pub, info)
	if err != nil {
		return nil, nil, err
	}
	enc, sealer, err := sender.Setup(rng)
	if err != nil {
		return nil, nil, err
	}
	ct, err = sealer.Seal(pt, aad)
	if err != nil {
		return nil, nil, err
	}
	return enc, ct, nil
}

// hpkeOpen is single-shot HPKE base mode opening with skR.
func hpkeOpen(skR *Scalar, info, aad, enc, ct []byte) ([]byte, error) {
	kem := hpke.KEM_P521_HKDF_SHA512.Scheme()
	skBytes := skR.bytesBE()
	defer clear(skBytes)
	priv, err := kem.UnmarshalBinaryPrivateKey(skBytes)
	if err != nil {
		return nil, err
	}
	receiver, err := dealSuite.NewReceiver(priv, info)
	if err != nil {
		return nil, err
	}
	opener, err := receiver.Setup(enc)
	if err != nil {
		return nil, err
	}
	return opener.Open(ct, aad)
}
