package cmd

import (
	"crypto/rand"
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/cosmos/cosmos-sdk/client/flags"

	"github.com/valargroup/vote-sdk/app"
	"github.com/valargroup/vote-sdk/crypto/p521"
)

// P521KeygenCmd generates the validator's long-lived P-521 keypair, which
// suite 1 ceremonies seal deals to.
func P521KeygenCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "p521-keygen",
		Short: "Generate the P-521 keypair for suite 1 ceremony deals",
		Long: `Generates a P-521 keypair and writes:
  - <home>/p521.sk  (66-byte little-endian secret scalar)
  - <home>/p521.pk  (67-byte SEC1 compressed public key)

Register the public key with 'svoted tx vote register-p521-key'. The node
reads the secret key from vote.p521_sk_path, or p521.sk next to the Pallas
key, to open its suite 1 deals. Existing files are never overwritten.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			homeDir, _ := cmd.Flags().GetString(flags.FlagHome)
			if homeDir == "" {
				return fmt.Errorf("--home flag is required")
			}
			skPath, pkPath, err := writeP521Keypair(homeDir)
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "P-521 keypair generated:\n  SK: %s\n  PK: %s\n", skPath, pkPath)
			return nil
		},
	}
	cmd.Flags().String(flags.FlagHome, app.DefaultNodeHome, "The application home directory")
	return cmd
}

// writeP521Keypair writes a fresh P-521 keypair to <home>/p521.sk and
// <home>/p521.pk, refusing to replace an existing secret key.
func writeP521Keypair(homeDir string) (skPath, pkPath string, err error) {
	sk, err := p521.RandomScalar(rand.Reader)
	if err != nil {
		return "", "", err
	}
	pk, err := new(p521.Point).ScalarBaseMult(sk).Bytes()
	if err != nil {
		return "", "", err
	}
	skPath = filepath.Join(homeDir, "p521.sk")
	pkPath = filepath.Join(homeDir, "p521.pk")
	skBytes := sk.Bytes()
	defer clear(skBytes)
	f, err := os.OpenFile(skPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return "", "", fmt.Errorf("writing P-521 secret key: %w", err)
	}
	if _, err := f.Write(skBytes); err != nil {
		f.Close()
		return "", "", fmt.Errorf("writing P-521 secret key: %w", err)
	}
	if err := f.Close(); err != nil {
		return "", "", err
	}
	if err := os.WriteFile(pkPath, pk, 0644); err != nil {
		return "", "", fmt.Errorf("writing P-521 public key: %w", err)
	}
	return skPath, pkPath, nil
}
