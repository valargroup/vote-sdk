package p521

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"testing"

	"filippo.io/nistec"
	"github.com/stretchr/testify/require"
)

// The base mode DHKEM(P-521, HKDF-SHA512), HKDF-SHA512, ChaCha20-Poly1305
// vector (mode 0, kem_id 0x0012, kdf_id 0x0003, aead_id 0x0003) and its first
// encryption, from the CFRG test-vectors.json at commit 5f503c5 that CIRCL
// also tests against.
const (
	vectorInfo = "4f6465206f6e2061204772656369616e2055726e"
	vectorIkmE = "f9d540fde009bb1e5e71617c122a079862306b97144c8c4dca45ef6605c2ec9c43527c150800f5608a7e4cff771226579e7c776fb3def4e22e68e9fdc92340e94b6e"
	vectorSkRm = "015b59f17366a1d4442e5b92d883a8f35fe8d88fea0e5bac6dfac7153c78fd0c6248c618b083899a7d62ba6e00e8a22cdde628dd5399b9a3377bb898792ff6f54ab9"
	vectorPkRm = "040084698a47358f06a92926ee826a6784341285ee45f4b8269de271a8c6f03d5e8e24f628de13f5c37377b7cabfbd67bc98f9e8e758dfbee128b2fe752cd32f0f3ccd0061baec1ed7c6b52b7558bc120f783e5999c8952242d9a20baf421ccfc2a2b87c42d7b5b806fea6d518d5e9cd7bfd6c85beb5adeb72da41ac3d4f27bba83cff24d7"
	vectorEnc  = "0400edc201c9b32988897a7f7b19104ebb54fc749faa41a67e9931e87ec30677194898074afb9a5f40a97df2972368a0c594e5b60e90d1ff83e9e35f8ff3ad200fd6d70028b5645debe9f1f335dbc1225c066218e85cf82a05fbe361fa477740b906cb3083076e4d17232513d102627597d38e354762cf05b3bd0f33dc4d0fb78531afd3fd"
	vectorAad  = "436f756e742d30"
	vectorPt   = "4265617574792069732074727574682c20747275746820626561757479"
	vectorCt   = "16d0a57d7dc5106a947b8ed6cb759af864fe8f60aa7f7e4665df083167aebecc9e423badf1ccb4937ac4ee96df"
)

// TestHPKEVector reproduces the vector's enc and ciphertext, opens it, and
// rejects a tampered AAD.
func TestHPKEVector(t *testing.T) {
	h := func(s string) []byte {
		b, err := hex.DecodeString(s)
		require.NoError(t, err)
		return b
	}
	pk, err := nistec.NewP521Point().SetBytes(h(vectorPkRm))
	require.NoError(t, err)
	skLE := h(vectorSkRm)
	reverse(skLE)
	sk, err := new(Scalar).SetBytes(skLE)
	require.NoError(t, err)
	info, aad := h(vectorInfo), h(vectorAad)

	enc, ct, err := hpkeSeal(&Point{pk}, info, aad, h(vectorPt), bytes.NewReader(h(vectorIkmE)))
	require.NoError(t, err)
	require.Equal(t, h(vectorEnc), enc)
	require.Equal(t, h(vectorCt), ct)

	pt, err := hpkeOpen(sk, info, aad, enc, ct)
	require.NoError(t, err)
	require.Equal(t, h(vectorPt), pt)

	tamperedAad := bytes.Clone(aad)
	tamperedAad[len(tamperedAad)-1] ^= 1
	_, err = hpkeOpen(sk, info, tamperedAad, enc, ct)
	require.Error(t, err)
}

// TestDealRoundTripAndBinding opens a deal with the right key and context, and
// rejects a wrong key, a tampered ciphertext and each changed context field.
func TestDealRoundTripAndBinding(t *testing.T) {
	key, err := RandomScalar(rand.Reader)
	require.NoError(t, err)
	pub := new(Point).ScalarBaseMult(key)
	share, err := RandomScalar(rand.Reader)
	require.NoError(t, err)
	ctx := DealContext{ChainID: "chain", RoundID: []byte{1, 2, 3}, Dealer: "val-a", Recipient: "val-b"}

	enc, ct, err := SealDeal(pub, ctx, share, rand.Reader)
	require.NoError(t, err)
	require.Len(t, enc, DealEncSize)
	require.Len(t, ct, DealCiphertextSize)
	opened, err := OpenDeal(key, ctx, enc, ct)
	require.NoError(t, err)
	require.Equal(t, 1, opened.equal(share))

	wrongKey, err := RandomScalar(rand.Reader)
	require.NoError(t, err)
	_, err = OpenDeal(wrongKey, ctx, enc, ct)
	require.Error(t, err)

	tamperedCt := bytes.Clone(ct)
	tamperedCt[0] ^= 1
	_, err = OpenDeal(key, ctx, enc, tamperedCt)
	require.Error(t, err)

	for name, other := range map[string]DealContext{
		"chain":     {ChainID: "other", RoundID: ctx.RoundID, Dealer: ctx.Dealer, Recipient: ctx.Recipient},
		"round":     {ChainID: ctx.ChainID, RoundID: []byte{1, 2, 4}, Dealer: ctx.Dealer, Recipient: ctx.Recipient},
		"dealer":    {ChainID: ctx.ChainID, RoundID: ctx.RoundID, Dealer: "val-c", Recipient: ctx.Recipient},
		"recipient": {ChainID: ctx.ChainID, RoundID: ctx.RoundID, Dealer: ctx.Dealer, Recipient: "val-c"},
		// LP framing keeps field boundaries apart.
		"boundary": {ChainID: "chai", RoundID: append([]byte("n"), ctx.RoundID...), Dealer: ctx.Dealer, Recipient: ctx.Recipient},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := OpenDeal(key, other, enc, ct)
			require.Error(t, err)
		})
	}
}
