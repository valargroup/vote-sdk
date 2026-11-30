package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"github.com/valargroup/vote-sdk/internal/keplrderive"
	"github.com/valargroup/vote-sdk/internal/votingconfig"
)

func main() {
	if err := newRootCmd().Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func newRootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:           "voting-config",
		Short:         "Sign and verify shielded-vote round configuration",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.AddCommand(newKeygenCmd(), newConfigAttestationKeygenCmd(), newSignCmd(), newVerifyCmd())
	return root
}

func newKeygenCmd() *cobra.Command {
	var (
		signerID string
		outPath  string
		force    bool
	)
	cmd := &cobra.Command{
		Use:   "keygen",
		Short: "Generate a fresh Ed25519 keypair",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if signerID == "" {
				return errors.New("--signer-id is required")
			}
			if outPath != "" {
				if err := refuseOverwrite(outPath, force); err != nil {
					return err
				}
			}

			pub, priv, err := ed25519.GenerateKey(rand.Reader)
			if err != nil {
				return fmt.Errorf("generate ed25519 key: %w", err)
			}
			seedB64 := base64.StdEncoding.EncodeToString(priv.Seed())
			pubB64 := base64.StdEncoding.EncodeToString(pub)

			if outPath != "" {
				if err := writeFile(outPath, []byte(seedB64+"\n"), 0o600); err != nil {
					return err
				}
			}

			trustedKey := votingconfig.TrustedKey{
				KeyID:  signerID,
				Alg:    votingconfig.AlgEd25519,
				Pubkey: pubB64,
			}
			trustedKeyJSON, err := json.Marshal(trustedKey)
			if err != nil {
				return fmt.Errorf("marshal trusted key: %w", err)
			}

			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "signer_id: %s\n", signerID)
			fmt.Fprintf(out, "public_key_b64: %s\n", pubB64)
			fmt.Fprintf(out, "trusted_keys_entry: %s\n", trustedKeyJSON)
			if outPath != "" {
				fmt.Fprintf(out, "private_key_file: %s\n", outPath)
			} else {
				fmt.Fprintf(out, "private_key_seed_b64: %s\n", seedB64)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&signerID, "signer-id", "", "Signer identifier matching trusted_keys.json[].key_id")
	cmd.Flags().StringVar(&outPath, "out", "", "Write base64(seed) private key to this path instead of stdout")
	cmd.Flags().BoolVar(&force, "force", false, "Overwrite --out if it already exists")
	return cmd
}

func newConfigAttestationKeygenCmd() *cobra.Command {
	var (
		chainID       string
		bip44Path     string
		bech32Prefix  string
		purpose       string
		signerID      string
		mnemonicFile  string
		mnemonicStdin bool
		passphrase    string
		outPath       string
		force         bool
	)
	cmd := &cobra.Command{
		Use:   "config-attestation-keygen",
		Short: "Derive the voting Ed25519 key from a Keplr/Cosmos mnemonic",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if strings.TrimSpace(chainID) == "" {
				return errors.New("--chain-id is required")
			}
			if outPath != "" {
				if err := refuseOverwrite(outPath, force); err != nil {
					return err
				}
			}

			mnemonic, err := loadMnemonic(mnemonicFile, mnemonicStdin, os.Stdin)
			if err != nil {
				return err
			}
			derived, err := keplrderive.DeriveSigner(keplrderive.DerivationParams{
				Mnemonic:        mnemonic,
				BIP39Passphrase: passphrase,
				BIP44Path:       bip44Path,
				Bech32Prefix:    bech32Prefix,
				ChainID:         chainID,
				Purpose:         purpose,
			})
			if err != nil {
				return err
			}
			if signerID == "" {
				signerID = "keplr:" + derived.Address
			}

			seedB64 := base64.StdEncoding.EncodeToString(derived.Ed25519Seed)
			pubB64 := base64.StdEncoding.EncodeToString(derived.Ed25519Pub)
			if outPath != "" {
				if err := writeFile(outPath, []byte(seedB64+"\n"), 0o600); err != nil {
					return err
				}
			}

			trustedKey := votingconfig.TrustedKey{
				KeyID:  signerID,
				Alg:    votingconfig.AlgEd25519,
				Pubkey: pubB64,
			}
			trustedKeyJSON, err := json.Marshal(trustedKey)
			if err != nil {
				return fmt.Errorf("marshal trusted key: %w", err)
			}

			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "chain_id: %s\n", strings.TrimSpace(chainID))
			fmt.Fprintf(out, "derived_address: %s\n", derived.Address)
			fmt.Fprintf(out, "signer_id: %s\n", signerID)
			fmt.Fprintf(out, "public_key_b64: %s\n", pubB64)
			fmt.Fprintf(out, "trusted_keys_entry: %s\n", trustedKeyJSON)
			if outPath != "" {
				fmt.Fprintf(out, "private_key_file: %s\n", outPath)
			} else {
				fmt.Fprintf(out, "private_key_seed_b64: %s\n", seedB64)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&chainID, "chain-id", "", "Chain ID used in the Ed25519 derivation info")
	cmd.Flags().StringVar(&bip44Path, "bip44-path", keplrderive.DefaultBIP44Path, "Cosmos HD path used by Keplr")
	cmd.Flags().StringVar(&bech32Prefix, "bech32-prefix", keplrderive.DefaultBech32Prefix, "Account bech32 prefix")
	cmd.Flags().StringVar(&purpose, "purpose", keplrderive.DefaultPurpose, "Keplr signArbitrary purpose string")
	cmd.Flags().StringVar(&signerID, "signer-id", "", "Signer identifier for trusted_keys (default: keplr:<derived_address>)")
	cmd.Flags().StringVar(&mnemonicFile, "mnemonic-file", "", "Read BIP-39 mnemonic from this file")
	cmd.Flags().BoolVar(&mnemonicStdin, "mnemonic-stdin", false, "Read BIP-39 mnemonic from stdin")
	cmd.Flags().StringVar(&passphrase, "bip39-passphrase", "", "Optional BIP-39 passphrase")
	cmd.Flags().StringVar(&outPath, "out", "", "Write derived base64 Ed25519 seed to this path instead of stdout")
	cmd.Flags().BoolVar(&force, "force", false, "Overwrite --out if it already exists")
	return cmd
}

func newSignCmd() *cobra.Command {
	var (
		roundID     string
		eaPKB64     string
		signerID    string
		privFile    string
		privStdin   bool
		mergePath   string
		roundFile   string
		staticPath  string
		pirDepth    uint32
		tier0Layers uint32
		tier1Layers uint32
		polyLen     uint32
	)
	cmd := &cobra.Command{
		Use:   "sign",
		Short: "Sign one voting-config-v2 round entry",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := votingconfig.ValidateRoundID(roundID); err != nil {
				return err
			}
			if signerID == "" {
				return errors.New("--signer-id is required")
			}
			eaPK, err := parseEaPK(eaPKB64)
			if err != nil {
				return err
			}
			priv, err := loadPrivateKey(privFile, privStdin, os.Stdin)
			if err != nil {
				return err
			}
			layout := votingconfig.PIRLayout{
				PIRDepth:    pirDepth,
				Tier0Layers: tier0Layers,
				Tier1Layers: tier1Layers,
				PolyLen:     polyLen,
			}
			if err := votingconfig.ValidatePIRLayout(layout); err != nil {
				return err
			}
			sig, err := votingconfig.SignV2(priv, roundID, eaPK, layout)
			if err != nil {
				return err
			}
			entry := votingconfig.RoundEntry{
				AuthVersion: votingconfig.AuthVersionV2,
				EaPK:        base64.StdEncoding.EncodeToString(eaPK[:]),
				Signatures: []votingconfig.Signature{{
					KeyID: signerID,
					Alg:   votingconfig.AlgEd25519,
					Sig:   base64.StdEncoding.EncodeToString(sig),
				}},
			}

			if roundFile != "" {
				attestation, err := attestBallot(cmd.ErrOrStderr(), roundFile, roundID, eaPK, layout, signerID, priv)
				if err != nil {
					return err
				}
				entry.BallotAttestation = attestation
			}

			if staticPath != "" && mergePath == "" {
				return errors.New("--static-config checks the merged entry and requires --merge")
			}
			if mergePath != "" {
				var staticConfig *votingconfig.StaticConfig
				if staticPath != "" {
					if staticConfig, err = readStaticConfig(staticPath); err != nil {
						return err
					}
				}
				if err := mergeEntry(cmd.ErrOrStderr(), mergePath, roundID, entry, layout, staticConfig); err != nil {
					return err
				}
				fmt.Fprintf(cmd.ErrOrStderr(), "merged: %s\n", mergePath)
			} else {
				data, err := json.MarshalIndent(entry, "", "  ")
				if err != nil {
					return fmt.Errorf("marshal round entry: %w", err)
				}
				if _, err := cmd.OutOrStdout().Write(append(data, '\n')); err != nil {
					return err
				}
			}

			payload, err := votingconfig.CanonicalPayloadV2(roundID, eaPK, layout)
			if err != nil {
				return err
			}
			hash := votingconfig.SignedPayloadHash(payload)
			fmt.Fprintf(cmd.ErrOrStderr(), "signed_payload_hash: %s\n", hex.EncodeToString(hash[:]))
			return nil
		},
	}
	cmd.Flags().StringVar(&roundID, "round-id", "", "Round id (64 lowercase hex characters)")
	cmd.Flags().StringVar(&eaPKB64, "ea-pk", "", "Election authority public key (base64-encoded 32 bytes)")
	cmd.Flags().StringVar(&signerID, "signer-id", "", "Signer identifier matching trusted_keys.json[].key_id")
	cmd.Flags().StringVar(&privFile, "privkey-file", "", "Read base64(seed) Ed25519 private key from this file")
	cmd.Flags().BoolVar(&privStdin, "privkey-stdin", false, "Read base64(seed) Ed25519 private key from stdin")
	cmd.Flags().StringVar(&mergePath, "merge", "", "Rewrite this dynamic-voting-config.json with the signed entry merged in")
	cmd.Flags().StringVar(&staticPath, "static-config", "", "With --merge, check the merged entry against this static-voting-config.json before writing, including any ballot_attestation carried over from the existing entry")
	cmd.Flags().StringVar(&roundFile, "round-file", "", "Also attest the round's ballot, read from this saved GET /shielded-vote/v1/round/{round_id} response from a node you trust")
	cmd.Flags().Uint32Var(&pirDepth, "pir-depth", 0, "pir_layout.pir_depth bound into the signature (must match the dynamic config)")
	cmd.Flags().Uint32Var(&tier0Layers, "tier0-layers", 0, "pir_layout.tier0_layers bound into the signature")
	cmd.Flags().Uint32Var(&tier1Layers, "tier1-layers", 0, "pir_layout.tier1_layers bound into the signature")
	cmd.Flags().Uint32Var(&polyLen, "poly-len", 0, "pir_layout.poly_len bound into the signature (2048 or 4096; must match the dynamic config)")
	return cmd
}

func newVerifyCmd() *cobra.Command {
	var (
		configPath       string
		staticConfigPath string
		jsonOut          bool
	)
	cmd := &cobra.Command{
		Use:   "verify",
		Short: "Verify dynamic voting config round signatures",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if configPath == "" {
				return errors.New("--config is required")
			}
			if staticConfigPath == "" {
				return errors.New("--static-config is required")
			}
			cfg, err := readConfig(configPath)
			if err != nil {
				return err
			}
			if err := votingconfig.ValidateWrapper(cfg); err != nil {
				return err
			}
			staticConfig, err := readStaticConfig(staticConfigPath)
			if err != nil {
				return err
			}
			attested := 0
			for roundID, entry := range cfg.Rounds {
				switch entry.AuthVersion {
				case votingconfig.AuthVersionV1, votingconfig.AuthVersionV2:
				default:
					return fmt.Errorf("round %s: unsupported auth_version %d", roundID, entry.AuthVersion)
				}
				if !votingconfig.VerifyEntrySignatures(roundID, entry, staticConfig.TrustedKeys, cfg.PIRLayout) {
					return fmt.Errorf("round %s: no valid signature", roundID)
				}
				if err := votingconfig.ValidateBallotAttestation(roundID, entry, staticConfig.TrustedKeys, cfg.PIRLayout); err != nil {
					return err
				}
				if err := votingconfig.RequireBallotAttestation(roundID, entry, staticConfig); err != nil {
					return err
				}
				if entry.BallotAttestation != nil {
					attested++
				}
			}
			if jsonOut {
				result := struct {
					OK             bool `json:"ok"`
					Rounds         int  `json:"rounds"`
					BallotAttested int  `json:"ballot_attested"`
				}{OK: true, Rounds: len(cfg.Rounds), BallotAttested: attested}
				data, err := json.MarshalIndent(result, "", "  ")
				if err != nil {
					return fmt.Errorf("marshal verify result: %w", err)
				}
				_, err = cmd.OutOrStdout().Write(append(data, '\n'))
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "OK: verified %d round entries, %d with ballot attestation\n", len(cfg.Rounds), attested)
			return nil
		},
	}
	cmd.Flags().StringVar(&configPath, "config", "", "Path to dynamic-voting-config.json")
	cmd.Flags().StringVar(&staticConfigPath, "static-config", "", "Path to static-voting-config.json")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "Write machine-readable verification result")
	return cmd
}

// mergeEntry merges a freshly signed entry into the dynamic config at path.
//
// An existing ballot_attestation is carried over when the new entry has none,
// but its signatures bind pir_layout and only count under trusted keys, so it
// may no longer verify. With staticConfig the merged entry is checked as
// `verify` would check it, and nothing is written on failure; without it, a
// carried-over attestation is reported to warn as unchecked.
func mergeEntry(warn io.Writer, path, roundID string, entry votingconfig.RoundEntry, signedLayout votingconfig.PIRLayout, staticConfig *votingconfig.StaticConfig) error {
	cfg, err := readConfig(path)
	if err != nil {
		return err
	}
	if cfg.PIRLayout != signedLayout {
		return fmt.Errorf(
			"pir_layout mismatch: signed %d/%d/%d poly_len=%d but %s advertises %d/%d/%d poly_len=%d",
			signedLayout.PIRDepth, signedLayout.Tier0Layers, signedLayout.Tier1Layers, signedLayout.PolyLen, path,
			cfg.PIRLayout.PIRDepth, cfg.PIRLayout.Tier0Layers, cfg.PIRLayout.Tier1Layers, cfg.PIRLayout.PolyLen,
		)
	}
	if cfg.Rounds == nil {
		cfg.Rounds = map[string]votingconfig.RoundEntry{}
	}
	existing, ok := cfg.Rounds[roundID]
	if ok {
		if existing.EaPK != entry.EaPK {
			return fmt.Errorf("round %s: ea_pk mismatch in merge target", roundID)
		}
		switch existing.AuthVersion {
		case votingconfig.AuthVersionV1:
			// Legacy v1 signatures cover a different preimage; replace the
			// entry outright instead of merging incompatible signatures.
		case entry.AuthVersion:
			entry.Signatures = mergeSignatures(existing.Signatures, entry.Signatures[0])
		default:
			return fmt.Errorf("round %s: cannot merge into auth_version %d", roundID, existing.AuthVersion)
		}
		carried := entry.BallotAttestation == nil && existing.BallotAttestation != nil
		attestation, err := votingconfig.MergeBallotAttestations(existing.BallotAttestation, entry.BallotAttestation)
		if err != nil {
			return fmt.Errorf("round %s: %w", roundID, err)
		}
		entry.BallotAttestation = attestation
		if carried && staticConfig == nil {
			fmt.Fprintf(warn, "warning: round %s keeps its existing ballot_attestation unchecked; it stops verifying after a pir_layout change or key rotation. Pass --static-config to check it, or --round-file to re-attest.\n", roundID)
		}
	}
	if staticConfig != nil {
		if !votingconfig.VerifyEntrySignatures(roundID, entry, staticConfig.TrustedKeys, cfg.PIRLayout) {
			return fmt.Errorf("round %s: no valid signature", roundID)
		}
		if err := votingconfig.ValidateBallotAttestation(roundID, entry, staticConfig.TrustedKeys, cfg.PIRLayout); err != nil {
			return err
		}
		if err := votingconfig.RequireBallotAttestation(roundID, entry, staticConfig); err != nil {
			return err
		}
	}
	cfg.Rounds[roundID] = entry

	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal merged config: %w", err)
	}
	return os.WriteFile(path, append(data, '\n'), 0o644)
}

// attestBallot reads a saved round, checks it is the round being signed, shows
// the signer the ballot they are attesting, and signs its digest.
func attestBallot(review io.Writer, roundFile, roundID string, eaPK [32]byte, layout votingconfig.PIRLayout, signerID string, priv ed25519.PrivateKey) (*votingconfig.BallotAttestation, error) {
	raw, err := os.ReadFile(roundFile)
	if err != nil {
		return nil, fmt.Errorf("read round-file %q: %w", roundFile, err)
	}
	served, err := votingconfig.ParseServedRound(raw)
	if err != nil {
		return nil, err
	}
	if served.RoundID != roundID {
		return nil, fmt.Errorf("round-file vote_round_id %s does not match --round-id %s", served.RoundID, roundID)
	}
	if served.EaPK != eaPK {
		return nil, errors.New("round-file ea_pk does not match --ea-pk")
	}
	digest := served.Ballot.Digest()
	printBallot(review, served.Ballot)
	fmt.Fprintf(review, "ballot_digest: %s\n", hex.EncodeToString(digest[:]))

	sig, err := votingconfig.SignBallotAttestation(priv, roundID, eaPK, layout, digest)
	if err != nil {
		return nil, err
	}
	return &votingconfig.BallotAttestation{
		BallotDigest: hex.EncodeToString(digest[:]),
		Signatures: []votingconfig.Signature{{
			KeyID: signerID,
			Alg:   votingconfig.AlgEd25519,
			Sig:   base64.StdEncoding.EncodeToString(sig),
		}},
	}, nil
}

// printBallot writes the attested content in display order, quoted so that
// leading, trailing, and invisible characters are visible to the signer.
func printBallot(w io.Writer, ballot votingconfig.Ballot) {
	fmt.Fprintln(w, "ballot being attested:")
	fmt.Fprintf(w, "  title: %q\n", ballot.Title)
	fmt.Fprintf(w, "  description: %q\n", ballot.Description)
	fmt.Fprintf(w, "  discussion_url: %q\n", ballot.DiscussionURL)
	for _, proposal := range ballot.Proposals {
		fmt.Fprintf(w, "  proposal %d: %q\n", proposal.ID, proposal.Title)
		fmt.Fprintf(w, "    description: %q\n", proposal.Description)
		fmt.Fprintf(w, "    zip_number: %q  forum_url: %q\n", proposal.ZipNumber, proposal.ForumURL)
		for _, option := range proposal.Options {
			fmt.Fprintf(w, "    option %d: %q", option.Index, option.Label)
			if option.Description != "" {
				fmt.Fprintf(w, " (%q)", option.Description)
			}
			fmt.Fprintln(w)
		}
	}
}

func mergeSignatures(existing []votingconfig.Signature, sig votingconfig.Signature) []votingconfig.Signature {
	merged := append([]votingconfig.Signature(nil), existing...)
	for i := range merged {
		if merged[i].KeyID == sig.KeyID {
			merged[i] = sig
			return merged
		}
	}
	return append(merged, sig)
}

func readConfig(path string) (*votingconfig.SignedConfig, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config %q: %w", path, err)
	}
	var cfg votingconfig.SignedConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return nil, fmt.Errorf("parse config %q: %w", path, err)
	}
	return &cfg, nil
}

func readStaticConfig(path string) (*votingconfig.StaticConfig, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read static config %q: %w", path, err)
	}
	trimmed := strings.TrimSpace(string(raw))
	if len(trimmed) > 0 && trimmed[0] == '[' {
		return nil, errors.New("input is a flat array; --static-config now requires the static-config object shape (see static-voting-config-sample.json)")
	}
	var cfg votingconfig.StaticConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return nil, fmt.Errorf("parse static config %q: %w", path, err)
	}
	if err := votingconfig.ValidateStaticConfig(&cfg); err != nil {
		return nil, err
	}
	return &cfg, nil
}

func parseEaPK(eaPKB64 string) ([32]byte, error) {
	var eaPK [32]byte
	raw, err := votingconfig.DecodeBase64Fixed(eaPKB64, 32, "ea_pk")
	if err != nil {
		return eaPK, err
	}
	copy(eaPK[:], raw)
	return eaPK, nil
}

func loadPrivateKey(file string, stdin bool, stdinReader io.Reader) (ed25519.PrivateKey, error) {
	envKey := os.Getenv("VOTING_CONFIG_PRIVKEY")
	sources := 0
	if file != "" {
		sources++
	}
	if envKey != "" {
		sources++
	}
	if stdin {
		sources++
	}
	if sources == 0 {
		return nil, errors.New("no signer key provided: use --privkey-file, VOTING_CONFIG_PRIVKEY, or --privkey-stdin")
	}
	if sources > 1 {
		return nil, errors.New("multiple signer keys provided: pick exactly one of --privkey-file, VOTING_CONFIG_PRIVKEY, --privkey-stdin")
	}

	var seedB64 string
	switch {
	case file != "":
		raw, err := os.ReadFile(file)
		if err != nil {
			return nil, fmt.Errorf("read privkey-file %q: %w", file, err)
		}
		seedB64 = strings.TrimSpace(string(raw))
	case envKey != "":
		seedB64 = strings.TrimSpace(envKey)
	case stdin:
		raw, err := io.ReadAll(stdinReader)
		if err != nil {
			return nil, fmt.Errorf("read privkey from stdin: %w", err)
		}
		seedB64 = strings.TrimSpace(string(raw))
	}

	seed, err := base64.StdEncoding.DecodeString(seedB64)
	if err != nil {
		return nil, fmt.Errorf("decode privkey base64: %w", err)
	}
	if len(seed) != ed25519.SeedSize {
		return nil, fmt.Errorf("decoded privkey is %d bytes, expected %d", len(seed), ed25519.SeedSize)
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

func loadMnemonic(file string, stdin bool, stdinReader io.Reader) (string, error) {
	envMnemonic := os.Getenv("VOTING_CONFIG_MNEMONIC")
	sources := 0
	if file != "" {
		sources++
	}
	if envMnemonic != "" {
		sources++
	}
	if stdin {
		sources++
	}
	if sources == 0 {
		return "", errors.New("no mnemonic provided: use --mnemonic-file, VOTING_CONFIG_MNEMONIC, or --mnemonic-stdin")
	}
	if sources > 1 {
		return "", errors.New("multiple mnemonics provided: pick exactly one of --mnemonic-file, VOTING_CONFIG_MNEMONIC, --mnemonic-stdin")
	}

	var mnemonic string
	switch {
	case file != "":
		raw, err := os.ReadFile(file)
		if err != nil {
			return "", fmt.Errorf("read mnemonic-file %q: %w", file, err)
		}
		mnemonic = string(raw)
	case envMnemonic != "":
		mnemonic = envMnemonic
	case stdin:
		raw, err := io.ReadAll(stdinReader)
		if err != nil {
			return "", fmt.Errorf("read mnemonic from stdin: %w", err)
		}
		mnemonic = string(raw)
	}

	mnemonic = strings.Join(strings.Fields(mnemonic), " ")
	if mnemonic == "" {
		return "", errors.New("mnemonic is empty")
	}
	return mnemonic, nil
}

func refuseOverwrite(path string, force bool) error {
	if _, err := os.Stat(path); err == nil && !force {
		return fmt.Errorf("refusing to overwrite existing file %q (pass --force to allow)", path)
	}
	return nil
}

func writeFile(path string, data []byte, mode os.FileMode) error {
	if dir := filepath.Dir(path); dir != "" {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return fmt.Errorf("mkdir %q: %w", dir, err)
		}
	}
	if err := os.WriteFile(path, data, mode); err != nil {
		return fmt.Errorf("write %q: %w", path, err)
	}
	return nil
}
