package keeper_test

import (
	"encoding/binary"
	"encoding/hex"
	"testing"

	"github.com/mikelodder7/curvey"
	"github.com/stretchr/testify/require"

	"github.com/valargroup/vote-sdk/crypto/elgamal"
	"github.com/valargroup/vote-sdk/x/vote/keeper"
)

// routingEaPK and routingEaSK are the election key of every routing case, a
// compressed point and a 32-byte little-endian scalar. ea_sk is given only so
// the test can decrypt.
const (
	routingEaPK = "5c69dd0632ef42ba80cf9e55847e23a7df8e96c9b97c28edb0dfab4ea2cc1094"
	routingEaSK = "8898b5d54ddf1cb5b44ef8ae64591ef2f6fc6a4d17d4b7e0f3a427a7b84fdf1f"
)

// routingCases are fixed routing derivations (contracts-v1 §5.6): a combined
// bucket and the rho and final RerandomizeRoutedBucket returns for it. The
// ciphertexts are MarshalCiphertext encodings and rho is a 32-byte
// little-endian scalar. In the griefing cases combined's C1 is the identity.
var routingCases = []struct {
	name                     string
	roundID                  string
	proposalID, voteDecision uint32
	griefing                 bool
	combined, rho, final     string
}{
	{"direct_tally_and_one_pool", "1f441d34b751ac952dd483f06f80a2ef6d5b9961e2f8653847c09f2ee512a504", 1, 0, false,
		"b619e4b0c580d8dd14e7bd896e1ea92e2a1bb0fcc955d2928413cd9f9466b1bf6eb38b005447e35fa266638f2f78a83bc05973e6094cb67f2c1b9ea3a64680bc",
		"4cefd840ba9b3b2d6090972c734ae005fb834834a8a8b594f3f1845b311f0c0a",
		"8a28d57b64a3e11da911b8d1337dc7926c6a4f0f534fad885f36b8654ce37091867609908f17f13abc11a8a8bdc65f112e480f04e1f5d54d27f1c89ebf7bbe92"},
	{"pools_without_direct_tally", "1f441d34b751ac952dd483f06f80a2ef6d5b9961e2f8653847c09f2ee512a504", 2, 1, false,
		"c84195491271bb32d26d81c8aa5f8a3ab11cabc66fb01fbfb2c74f4140bbf312616dd975325b11feae13beceaede42773601ec8db7cd54656809c7fc2ac9ed83",
		"3d8ad5dbb987fe2f1f6a6183586ad7671c9aecaefc7e13cb066fedd088eab612",
		"b45a1e05670168af6a834aee9a7c21852a65fd41c7a32cb15ca36961334c7a28ff7fa5580e72e81afd6798433297ff3ba45663026db552ee050f05ed11100099"},
	{"last_proposal_last_option", "1f441d34b751ac952dd483f06f80a2ef6d5b9961e2f8653847c09f2ee512a504", 50, 7, false,
		"a849334a27111d0f18376e0c7260a4a22fd85dfc58e0ed95287c5dae10e3112a4f54c46248a580c53ca52feece34157a50c142060fd7cd4cb816f5b06a86d43e",
		"d8a642c614ff0375c76229dff248a87061dca0835492a9c15ae05a070a34382c",
		"965160474d830378a25df05224d8fcb097becee2331301595af308a68383251de9dd14eb78505ecc1aa108c617cac2cbb45c1e35023af1f6a78c23ffeefa1d1d"},
	{"same_bucket_other_round", "13db48edab78f794cd30d2e03f27bc7b72aaf3c584c1ecc038645b3dd1b1da33", 1, 0, false,
		"b619e4b0c580d8dd14e7bd896e1ea92e2a1bb0fcc955d2928413cd9f9466b1bf6eb38b005447e35fa266638f2f78a83bc05973e6094cb67f2c1b9ea3a64680bc",
		"c5c128f4557f3f3a928dcdcf03d032f863e860437988716a0833d82cb6b64900",
		"6ba0397c6daa7b7b1782607d5ae43f9db9b9a2397924b16f7650dc4dbb617209c18f3a6dc02780bf4b2cfcf2ed751e3ab76b5bad0187dbe52b4bcd2982d911b6"},
	{"identity_c1_griefing", "1f441d34b751ac952dd483f06f80a2ef6d5b9961e2f8653847c09f2ee512a504", 1, 1, true,
		"0000000000000000000000000000000000000000000000000000000000000000063dee13bfbf85e51134ae24da377b611a195d92c3607e08ccbf753e85b4fd93",
		"11f948d91f84b0397677da3721b4276cc5495facb45f98f3c81257c74c17bd13",
		"79a4b27d531020962ec565237696329624174a6e3809b2a0d7ff33efae2a0fa7e3409386d456571f1a4e3e354ce3fdc80c0a9eaa03898db1df09decd664c749b"},
	{"identity_ciphertext_griefing", "1f441d34b751ac952dd483f06f80a2ef6d5b9961e2f8653847c09f2ee512a504", 3, 2, true,
		"00000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000",
		"8cb920e20cd35c2ae9ec74367d194e25e1eb8a6bd8a9eff1d5397169fd3b420f",
		"b03afcc5e1ade5de4196a9a26ac4476836fabf0fbabe20f5ab37ffbd6784b7375949428d7b645464e74064324a2fb01e111101261af3093d358ff7b6e40c699e"},
}

// TestRoutingVectors recomputes every routing case. RerandomizeRoutedBucket
// must reproduce rho and final, rho must be the hash of the contract's
// preimage, built here by hand, and final must decrypt under ea_sk to
// combined's value with a C1 that a partial-decryption DLEQ accepts. In the
// griefing cases that DLEQ rejects combined's C1.
func TestRoutingVectors(t *testing.T) {
	eaPK, err := elgamal.UnmarshalPublicKey(routingHex(t, routingEaPK))
	require.NoError(t, err)
	eaSK, err := elgamal.UnmarshalSecretKey(routingHex(t, routingEaSK))
	require.NoError(t, err)
	require.True(t, elgamal.PallasGenerator().Mul(eaSK.Scalar).Equal(eaPK.Point), "ea_pk is ea_sk * G")
	for _, c := range routingCases {
		t.Run(c.name, func(t *testing.T) {
			roundID := routingHex(t, c.roundID)
			combinedBytes := routingHex(t, c.combined)
			combined, err := elgamal.UnmarshalCiphertext(combinedBytes)
			require.NoError(t, err)

			final, rho, err := keeper.RerandomizeRoutedBucket(eaPK, roundID, c.proposalID, c.voteDecision, combined)
			require.NoError(t, err)
			finalBytes, err := elgamal.MarshalCiphertext(final)
			require.NoError(t, err)
			require.Equal(t, c.rho, hex.EncodeToString(rho.Bytes()), "rho")
			require.Equal(t, c.final, hex.EncodeToString(finalBytes), "final")

			preimage := append([]byte("svote-route-rerand-v1"), roundID...)
			preimage = binary.BigEndian.AppendUint32(preimage, c.proposalID)
			preimage = binary.BigEndian.AppendUint32(preimage, c.voteDecision)
			preimage = append(preimage, combinedBytes...)
			require.Equal(t, new(curvey.ScalarPallas).Hash(preimage).Bytes(), rho.Bytes(), "rho is the preimage's hash")
			zero, err := elgamal.EncryptWithRandomness(eaPK, 0, rho)
			require.NoError(t, err)
			recomputed, err := elgamal.MarshalCiphertext(elgamal.HomomorphicAdd(combined, zero))
			require.NoError(t, err)
			require.Equal(t, finalBytes, recomputed, "final is combined plus Enc(0, rho)")

			require.False(t, final.C1.IsIdentity(), "final C1")
			require.False(t, final.C2.IsIdentity(), "final C2")
			require.True(t, elgamal.DecryptToPoint(eaSK, final).Equal(elgamal.DecryptToPoint(eaSK, combined)),
				"final decrypts to combined's value")
			require.True(t, partialDecryptionVerifies(eaSK, eaPK, final.C1))
			if c.griefing {
				require.True(t, combined.C1.IsIdentity(), "the naive sum's C1 is the identity")
				require.False(t, partialDecryptionVerifies(eaSK, eaPK, combined.C1))
			}
		})
	}
}

// routingHex decodes a hex literal of the routing cases.
func routingHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	require.NoError(t, err)
	return b
}

// partialDecryptionVerifies reports whether a partial-decryption DLEQ by sk
// over c1 verifies, as the tally requires of every non-empty bucket.
func partialDecryptionVerifies(sk *elgamal.SecretKey, pk *elgamal.PublicKey, c1 curvey.Point) bool {
	proof, err := elgamal.GeneratePartialDecryptDLEQ(sk.Scalar, c1)
	if err != nil {
		return false
	}
	return elgamal.VerifyPartialDecryptDLEQ(proof, pk.Point, c1, c1.Mul(sk.Scalar)) == nil
}
