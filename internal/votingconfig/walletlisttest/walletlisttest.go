// Package walletlisttest loads the vizor_list case of the shared wallet list
// vectors (docs/proxy-delegation/contracts-v1.md §13) for the config
// tooling's tests. It reads vote-sdk's copy of the client vector file by path,
// since the root testutil package, which embeds it, links the circuits library
// that the release job's voting-config tests run without.
package walletlisttest

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// VizorList is the vizor_list case of the wallet_list_payload vectors, a
// two-row list: its published document, its signed payload and the key that
// signs it as "valargroup".
type VizorList struct {
	Document string
	Payload  []byte
	Signer   ed25519.PrivateKey
}

// Load returns the vizor_list case of testutil/testdata/proxy_delegation_v1.json.
func Load(t testing.TB) VizorList {
	t.Helper()
	_, here, _, _ := runtime.Caller(0)
	raw, err := os.ReadFile(filepath.Join(filepath.Dir(here), "../../../testutil/testdata/proxy_delegation_v1.json"))
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Cases []struct {
			Name   string `json:"name"`
			Inputs struct {
				Seed string `json:"signer_secret_seed"`
			} `json:"inputs"`
			Expected struct {
				Payload  string `json:"payload"`
				Document string `json:"document"`
			} `json:"expected"`
		} `json:"wallet_list_payload"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	for _, c := range file.Cases {
		if c.Name != "vizor_list" {
			continue
		}
		seed, err := hex.DecodeString(c.Inputs.Seed)
		if err != nil || len(seed) != ed25519.SeedSize {
			t.Fatalf("vizor_list signer seed: %v", err)
		}
		payload, err := hex.DecodeString(c.Expected.Payload)
		if err != nil {
			t.Fatal(err)
		}
		return VizorList{Document: c.Expected.Document, Payload: payload, Signer: ed25519.NewKeyFromSeed(seed)}
	}
	t.Fatal("no vizor_list vector")
	return VizorList{}
}
