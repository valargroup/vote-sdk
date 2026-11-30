package admin

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/valargroup/vote-sdk/internal/votingconfig"
)

const (
	configPRAction       = "create_config_pr"
	configPRBatchAction  = "create_config_pr_batch"
	configPRRepoOwner    = "valargroup"
	configPRRepoName     = "token-holder-voting-config"
	configPRBaseBranch   = "main"
	configPRGitHubAPIURL = "https://api.github.com"
	dynamicConfigName    = "dynamic-voting-config.json"
	staticConfigName     = "static-voting-config.json"

	maxConfigPRBatchRounds = 32
)

type configPRAutomation struct {
	GitHubToken      string
	Owner            string
	Repo             string
	BaseBranch       string
	APIURL           string
	ConfigPath       string
	EnvironmentLabel string
}

func newConfigPRAutomation(cfg Config) configPRAutomation {
	out := configPRAutomation{
		GitHubToken: strings.TrimSpace(cfg.ConfigPRGitHubToken),
		Owner:       configPRRepoOwner,
		Repo:        configPRRepoName,
		BaseBranch:  configPRBaseBranch,
		APIURL:      configPRGitHubAPIURL,
	}
	out.ConfigPath, out.EnvironmentLabel = configPRPathForConfigURL(cfg.ConfigURL)
	return out
}

func configPRPathForConfigURL(configURL string) (string, string) {
	configPath := strings.TrimSpace(configURL)
	if parsed, err := url.Parse(configURL); err == nil {
		configPath = parsed.Path
	}

	// The PR endpoint has no separate static-config setting. It derives the
	// matching files from the same repo directory selected by admin.config_url.
	configDir := path.Base(strings.TrimRight(configPath, "/"))
	if configDir == dynamicConfigName || configDir == staticConfigName {
		configDir = path.Base(path.Dir(configPath))
	}
	switch configDir {
	case "prod":
		return "prod", "production"
	case "stage":
		return "stage", "staging"
	default:
		return "prod", "production"
	}
}

func configURLForFile(configURL, name string) string {
	configURL = strings.TrimSpace(configURL)
	if configURL == "" {
		return name
	}

	if parsed, err := url.Parse(configURL); err == nil && parsed.Scheme != "" {
		parsed.Path = configPathForFile(parsed.Path, name)
		parsed.RawQuery = ""
		parsed.Fragment = ""
		return parsed.String()
	}
	return configPathForFile(configURL, name)
}

func configPathForFile(configPath, name string) string {
	configPath = strings.TrimSpace(configPath)
	trimmed := strings.TrimRight(configPath, "/")
	configName := path.Base(trimmed)
	if configName == dynamicConfigName || configName == staticConfigName {
		configDir := path.Dir(trimmed)
		if path.Base(configDir) == "stage" || path.Base(configDir) == "prod" {
			return path.Join(configDir, name)
		}
		return path.Join(configDir, "prod", name)
	}
	if configName == "stage" || configName == "prod" {
		return path.Join(trimmed, name)
	}
	return path.Join(configPath, "prod", name)
}

func (c configPRAutomation) dynamicConfigPath() string {
	return c.configFilePath(dynamicConfigName)
}

func (c configPRAutomation) staticConfigPath() string {
	return c.configFilePath(staticConfigName)
}

func (c configPRAutomation) configFilePath(name string) string {
	if c.ConfigPath == "" {
		return name
	}
	return path.Join(c.ConfigPath, name)
}

func (c configPRAutomation) environmentLabel() string {
	if c.EnvironmentLabel != "" {
		return c.EnvironmentLabel
	}
	return "production"
}

func (c configPRAutomation) branchName(roundID string) string {
	env := strings.ReplaceAll(c.environmentLabel(), " ", "-")
	if env == "legacy-root" {
		return fmt.Sprintf("config-round-%s", roundID[:12])
	}
	return fmt.Sprintf("config-%s-round-%s", env, roundID[:12])
}

// batchBranchName is deterministic over the set of round ids (order
// independent) so a retried batch reuses the same branch and open PR.
func (c configPRAutomation) batchBranchName(roundIDs []string) string {
	sorted := append([]string(nil), roundIDs...)
	sort.Strings(sorted)
	sum := sha256.Sum256([]byte(strings.Join(sorted, ",")))
	hash12 := hex.EncodeToString(sum[:])[:12]
	env := strings.ReplaceAll(c.environmentLabel(), " ", "-")
	if env == "legacy-root" {
		return fmt.Sprintf("config-rounds-%s", hash12)
	}
	return fmt.Sprintf("config-%s-rounds-%s", env, hash12)
}

func (c configPRAutomation) enabled() bool {
	return c.GitHubToken != ""
}

type configPRAuth struct {
	SignerAddress string `json:"signer_address"`
	Payload       string `json:"payload"`
	Signature     string `json:"signature"`
	PubKey        string `json:"pub_key"`
}

type configPRRoundInput struct {
	RoundID           string                  `json:"round_id"`
	Entry             votingconfig.RoundEntry `json:"entry"`
	SignedPayloadHash string                  `json:"signed_payload_hash"`
}

type createConfigPRRequest struct {
	// Legacy single-round fields; still accepted when Rounds is empty.
	RoundID string                  `json:"round_id,omitempty"`
	Entry   votingconfig.RoundEntry `json:"entry,omitempty"`
	// PIRLayout the signer bound into the v2 signature (including poly_len).
	// Must match the pir_layout in the target dynamic config or the merged
	// file would carry entries that can never verify. Shared by all batch
	// entries.
	PIRLayout         votingconfig.PIRLayout `json:"pir_layout"`
	SignedPayloadHash string                 `json:"signed_payload_hash,omitempty"`
	Title             string                 `json:"title,omitempty"`
	// Rounds selects the batch form: all entries land in a single branch,
	// commit, and PR. When non-empty the legacy single-round fields must be
	// empty.
	Rounds    []configPRRoundInput `json:"rounds,omitempty"`
	BatchName string               `json:"batch_name,omitempty"`
	Auth      configPRAuth         `json:"auth"`
}

func (r createConfigPRRequest) isBatch() bool {
	return len(r.Rounds) > 0
}

func (r createConfigPRRequest) roundInputs() []configPRRoundInput {
	if r.isBatch() {
		return r.Rounds
	}
	return []configPRRoundInput{{
		RoundID:           r.RoundID,
		Entry:             r.Entry,
		SignedPayloadHash: r.SignedPayloadHash,
	}}
}

type createConfigPRResponse struct {
	HTMLURL                 string `json:"html_url"`
	Branch                  string `json:"branch"`
	CommitSHA               string `json:"commit_sha,omitempty"`
	MergedExistingSignature bool   `json:"merged_existing_signature"`
}

// imtVerificationAcknowledgment records the signer's statement, not proof that
// a verifier ran. Version 1 acknowledges rebuilding the round's snapshot IMT.
type imtVerificationAcknowledgment struct {
	Acknowledged     bool `json:"acknowledged"`
	StatementVersion int  `json:"statement_version"`
}

func (a imtVerificationAcknowledgment) validate() error {
	if !a.Acknowledged || a.StatementVersion != 1 {
		return fmt.Errorf("acknowledge IMT root verification before opening a PR; refresh the dashboard if needed")
	}
	return nil
}

type configPRIntentPayload struct {
	Action            string                        `json:"action"`
	RoundID           string                        `json:"round_id"`
	SignedPayloadHash string                        `json:"signed_payload_hash"`
	EntrySHA256       string                        `json:"entry_sha256"`
	IMTVerification   imtVerificationAcknowledgment `json:"imt_verification"`
	Timestamp         int64                         `json:"timestamp"`
}

type configPRBatchIntentRound struct {
	RoundID           string                        `json:"round_id"`
	SignedPayloadHash string                        `json:"signed_payload_hash"`
	EntrySHA256       string                        `json:"entry_sha256"`
	IMTVerification   imtVerificationAcknowledgment `json:"imt_verification"`
}

type configPRBatchIntentPayload struct {
	Action    string                     `json:"action"`
	Rounds    []configPRBatchIntentRound `json:"rounds"`
	Timestamp int64                      `json:"timestamp"`
}

func marshalConfigPRIntentPayload(payload any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(payload); err != nil {
		return nil, err
	}
	return bytes.TrimSpace(buf.Bytes()), nil
}

func (h *apiHandler) handleCreateConfigPR(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		corsHeaders(w)
		w.WriteHeader(http.StatusNoContent)
		return
	}

	a := h.getAdmin()
	if a == nil {
		jsonError(w, "admin server not initialized", http.StatusServiceUnavailable)
		return
	}
	if !a.configPR.enabled() {
		jsonError(w, "config PR automation is not configured", http.StatusServiceUnavailable)
		return
	}

	var body createConfigPRRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		jsonError(w, "invalid JSON body", http.StatusBadRequest)
		return
	}
	if err := validateCreateConfigPRRequest(body); err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := authorizeConfigPRRequest(a, body); err != nil {
		status := http.StatusUnauthorized
		if err == errConfigPRForbidden {
			status = http.StatusForbidden
		}
		jsonError(w, err.Error(), status)
		return
	}

	resp, err := a.createConfigPR(r.Context(), body)
	if err != nil {
		h.logger.Error("create config PR", "error", err)
		jsonError(w, err.Error(), http.StatusBadGateway)
		return
	}
	jsonResponse(w, resp, http.StatusOK)
}

var errConfigPRForbidden = fmt.Errorf("signer is not a current vote manager")

func authorizeConfigPRRequest(a *Admin, body createConfigPRRequest) error {
	var verifyIntent func() (timestamp int64, canonical []byte, err error)
	if body.isBatch() {
		verifyIntent = func() (int64, []byte, error) {
			var intent configPRBatchIntentPayload
			if err := json.Unmarshal([]byte(body.Auth.Payload), &intent); err != nil {
				return 0, nil, fmt.Errorf("invalid auth payload")
			}
			if intent.Action != configPRBatchAction || len(intent.Rounds) != len(body.Rounds) {
				return 0, nil, fmt.Errorf("auth payload does not match request")
			}
			for i, in := range body.Rounds {
				entryHash, err := hashRoundEntry(in.Entry)
				if err != nil {
					return 0, nil, err
				}
				got := intent.Rounds[i]
				if err := got.IMTVerification.validate(); err != nil {
					return 0, nil, err
				}
				if got.RoundID != in.RoundID ||
					got.SignedPayloadHash != in.SignedPayloadHash ||
					got.EntrySHA256 != entryHash {
					return 0, nil, fmt.Errorf("auth payload does not match request")
				}
			}
			canonical, err := marshalConfigPRIntentPayload(intent)
			if err != nil {
				return 0, nil, fmt.Errorf("marshal auth payload: %w", err)
			}
			return intent.Timestamp, canonical, nil
		}
	} else {
		verifyIntent = func() (int64, []byte, error) {
			entryHash, err := hashRoundEntry(body.Entry)
			if err != nil {
				return 0, nil, err
			}
			var intent configPRIntentPayload
			if err := json.Unmarshal([]byte(body.Auth.Payload), &intent); err != nil {
				return 0, nil, fmt.Errorf("invalid auth payload")
			}
			if err := intent.IMTVerification.validate(); err != nil {
				return 0, nil, err
			}
			if intent.Action != configPRAction ||
				intent.RoundID != body.RoundID ||
				intent.SignedPayloadHash != body.SignedPayloadHash ||
				intent.EntrySHA256 != entryHash {
				return 0, nil, fmt.Errorf("auth payload does not match request")
			}
			canonical, err := marshalConfigPRIntentPayload(intent)
			if err != nil {
				return 0, nil, fmt.Errorf("marshal auth payload: %w", err)
			}
			return intent.Timestamp, canonical, nil
		}
	}

	timestamp, wantPayload, err := verifyIntent()
	if err != nil {
		return err
	}
	now := time.Now().Unix()
	if abs64(now-timestamp) > timestampWindowSecs {
		return fmt.Errorf("timestamp too far from server time (>5min)")
	}
	if string(wantPayload) != body.Auth.Payload {
		return fmt.Errorf("auth payload is not canonical")
	}
	if body.Auth.SignerAddress == "" || body.Auth.Signature == "" || body.Auth.PubKey == "" {
		return fmt.Errorf("missing auth fields")
	}
	if err := VerifyArbitrarySignature(body.Auth.SignerAddress, body.Auth.Payload, body.Auth.Signature, body.Auth.PubKey); err != nil {
		return err
	}
	if !a.IsVoteManager(body.Auth.SignerAddress) {
		return errConfigPRForbidden
	}
	return nil
}

func validateCreateConfigPRRequest(body createConfigPRRequest) error {
	if body.isBatch() {
		if body.RoundID != "" || body.SignedPayloadHash != "" {
			return fmt.Errorf("request must not set both rounds and single-round fields")
		}
		if len(body.Rounds) > maxConfigPRBatchRounds {
			return fmt.Errorf("batch must not exceed %d rounds", maxConfigPRBatchRounds)
		}
		seen := make(map[string]bool, len(body.Rounds))
		for _, in := range body.Rounds {
			if seen[in.RoundID] {
				return fmt.Errorf("duplicate round_id in batch: %s", in.RoundID)
			}
			seen[in.RoundID] = true
		}
	}
	if err := votingconfig.ValidatePIRLayout(body.PIRLayout); err != nil {
		return err
	}
	for _, in := range body.roundInputs() {
		if err := validateConfigPRRound(in, body.PIRLayout); err != nil {
			return err
		}
	}
	return nil
}

func validateConfigPRRound(in configPRRoundInput, layout votingconfig.PIRLayout) error {
	if err := votingconfig.ValidateRoundID(in.RoundID); err != nil {
		return fmt.Errorf("round_id must be 64 lowercase hex characters")
	}
	// New entries must be auth_version 2: v1 signatures do not bind the round
	// id and are replayable across rounds.
	if in.Entry.AuthVersion != votingconfig.AuthVersionV2 {
		return fmt.Errorf("unsupported auth_version; new entries must use auth_version 2")
	}
	if in.Entry.EaPK == "" {
		return fmt.Errorf("entry.ea_pk is required")
	}
	eaPKBytes, err := votingconfig.DecodeBase64Fixed(in.Entry.EaPK, 32, "entry.ea_pk")
	if err != nil {
		return fmt.Errorf("entry.ea_pk must be base64-encoded 32 bytes")
	}
	if len(in.Entry.Signatures) == 0 {
		return fmt.Errorf("entry.signatures must contain at least one signature")
	}
	for _, sig := range in.Entry.Signatures {
		if sig.KeyID == "" {
			return fmt.Errorf("entry.signatures.key_id is required")
		}
		if sig.Alg != votingconfig.AlgEd25519 {
			return fmt.Errorf("entry.signatures.alg must be ed25519")
		}
		if _, err := votingconfig.DecodeBase64Fixed(sig.Sig, 64, "entry.signatures.sig"); err != nil {
			return fmt.Errorf("entry.signatures.sig must be base64-encoded 64 bytes")
		}
	}
	var eaPK [32]byte
	copy(eaPK[:], eaPKBytes)
	payload, err := votingconfig.CanonicalPayloadV2(in.RoundID, eaPK, layout)
	if err != nil {
		return fmt.Errorf("failed to build canonical payload")
	}
	hash := votingconfig.SignedPayloadHash(payload)
	if in.SignedPayloadHash != hex.EncodeToString(hash[:]) {
		return fmt.Errorf("signed_payload_hash does not match round_id, entry.ea_pk, and pir_layout")
	}
	return nil
}

func hashRoundEntry(entry votingconfig.RoundEntry) (string, error) {
	data, err := json.Marshal(entry)
	if err != nil {
		return "", fmt.Errorf("marshal entry: %w", err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

func (a *Admin) createConfigPR(ctx context.Context, body createConfigPRRequest) (*createConfigPRResponse, error) {
	a.configPRMu.Lock()
	defer a.configPRMu.Unlock()
	client := newGitHubConfigClient(a.configPR)
	rounds := body.roundInputs()
	var branch string
	if body.isBatch() {
		roundIDs := make([]string, 0, len(rounds))
		for _, in := range rounds {
			roundIDs = append(roundIDs, in.RoundID)
		}
		branch = a.configPR.batchBranchName(roundIDs)
	} else {
		branch = a.configPR.branchName(body.RoundID)
	}
	dynamicPath := a.configPR.dynamicConfigPath()
	staticPath := a.configPR.staticConfigPath()

	mainSHA, err := client.getRefSHA(ctx, a.configPR.BaseBranch)
	if err != nil {
		return nil, err
	}
	branchExists := false
	if err := client.createRef(ctx, branch, mainSHA); err != nil {
		if ghErr, ok := err.(*githubAPIError); ok && ghErr.Status == http.StatusUnprocessableEntity {
			branchExists = true
		} else {
			return nil, err
		}
	}

	dynamicContent, _, err := client.getContent(ctx, dynamicPath, a.configPR.BaseBranch)
	if err != nil {
		return nil, err
	}
	staticContent, _, err := client.getContent(ctx, staticPath, a.configPR.BaseBranch)
	if err != nil {
		return nil, err
	}

	branchContent, branchFileSHA, err := client.getContent(ctx, dynamicPath, branch)
	if err != nil {
		if branchExists {
			return nil, err
		}
		branchContent, branchFileSHA, err = client.getContent(ctx, dynamicPath, a.configPR.BaseBranch)
		if err != nil {
			return nil, err
		}
	}

	var branchConfig votingconfig.SignedConfig
	if branchExists {
		if err := json.Unmarshal(branchContent, &branchConfig); err != nil {
			return nil, fmt.Errorf("parse branch config: %w", err)
		}
		if branchConfig.PIRLayout != body.PIRLayout {
			return nil, fmt.Errorf("branch pir_layout differs from signed layout")
		}
	}

	mergedContent := dynamicContent
	mergedExisting := false
	var resolvedKeyIDs []string
	for _, in := range rounds {
		var preserved []votingconfig.RoundEntry
		if existing, ok := branchConfig.Rounds[in.RoundID]; ok {
			preserved = append(preserved, existing)
		}

		var roundMerged bool
		var keyIDs []string
		mergedContent, roundMerged, keyIDs, err = mergeConfigPREntry(mergedContent, staticContent, in.RoundID, in.Entry, body.PIRLayout, preserved...)
		if err != nil {
			return nil, err
		}
		mergedExisting = mergedExisting || roundMerged
		for _, keyID := range keyIDs {
			if !slices.Contains(resolvedKeyIDs, keyID) {
				resolvedKeyIDs = append(resolvedKeyIDs, keyID)
			}
		}
	}

	message := fmt.Sprintf("Add signed config entry for round %s", rounds[0].RoundID[:12])
	if body.isBatch() {
		message = fmt.Sprintf("Add signed config entries for %d rounds", len(rounds))
	}
	var commitSHA string
	// An acknowledgment can change even when the signed config is unchanged.
	if !bytes.Equal(branchContent, mergedContent) {
		commitSHA, err = client.updateContent(ctx, dynamicPath, branch, branchFileSHA, message, mergedContent)
		if err != nil {
			return nil, err
		}
	}

	prBody := appendIMTAcknowledgments(configPRBody(body, mergedExisting, resolvedKeyIDs, a.configPR), body)
	pr, err := client.createPullRequest(ctx, branch, a.configPR.BaseBranch, configPRTitle(body), prBody)
	if err != nil {
		if ghErr, ok := err.(*githubAPIError); ok && ghErr.Status == http.StatusUnprocessableEntity {
			pr, err = client.findOpenPullRequest(ctx, branch, a.configPR.BaseBranch)
			if err == nil {
				updatedBody := appendIMTAcknowledgments(pr.Body, body)
				if updatedBody != pr.Body {
					if pr.Number <= 0 {
						return nil, fmt.Errorf("existing PR has no number")
					}
					err = client.doJSON(ctx, http.MethodPatch, client.repoPath(fmt.Sprintf("pulls/%d", pr.Number)), nil, map[string]string{"body": updatedBody}, nil)
				}
			}
		}
		if err != nil {
			return nil, err
		}
	}
	return &createConfigPRResponse{
		HTMLURL:                 pr.HTMLURL,
		Branch:                  branch,
		CommitSHA:               commitSHA,
		MergedExistingSignature: mergedExisting,
	}, nil
}

// mergeConfigPREntry combines base, preserved branch, and incoming signatures
// before validating against current trusted keys. Incoming signatures win ties.
func mergeConfigPREntry(dynamicContent, staticContent []byte, roundID string, entry votingconfig.RoundEntry, signedLayout votingconfig.PIRLayout, preserved ...votingconfig.RoundEntry) ([]byte, bool, []string, error) {
	var cfg votingconfig.SignedConfig
	if err := json.Unmarshal(dynamicContent, &cfg); err != nil {
		return nil, false, nil, fmt.Errorf("parse dynamic-voting-config.json: %w", err)
	}
	if err := votingconfig.ValidateWrapper(&cfg); err != nil {
		return nil, false, nil, err
	}
	// The layout the signer attested must be the layout this file advertises;
	// otherwise the merged entry could never verify against the file.
	if cfg.PIRLayout != signedLayout {
		return nil, false, nil, fmt.Errorf(
			"pir_layout mismatch: signed %d/%d/%d poly_len=%d but dynamic config advertises %d/%d/%d poly_len=%d",
			signedLayout.PIRDepth, signedLayout.Tier0Layers, signedLayout.Tier1Layers, signedLayout.PolyLen,
			cfg.PIRLayout.PIRDepth, cfg.PIRLayout.Tier0Layers, cfg.PIRLayout.Tier1Layers, cfg.PIRLayout.PolyLen,
		)
	}

	var staticCfg votingconfig.StaticConfig
	if err := json.Unmarshal(staticContent, &staticCfg); err != nil {
		return nil, false, nil, fmt.Errorf("parse static-voting-config.json: %w", err)
	}
	if err := votingconfig.ValidateStaticConfig(&staticCfg); err != nil {
		return nil, false, nil, err
	}

	entry, err := resolveConfigPREntrySignatureKeyIDs(roundID, entry, staticCfg.TrustedKeys, cfg.PIRLayout)
	if err != nil {
		return nil, false, nil, err
	}
	resolvedKeyIDs := make([]string, 0, len(entry.Signatures))
	for _, sig := range entry.Signatures {
		resolvedKeyIDs = append(resolvedKeyIDs, sig.KeyID)
	}

	if cfg.Rounds == nil {
		cfg.Rounds = map[string]votingconfig.RoundEntry{}
	}
	var existingEntries []votingconfig.RoundEntry
	if existing, ok := cfg.Rounds[roundID]; ok {
		existingEntries = append(existingEntries, existing)
	}
	for _, existing := range preserved {
		if existing.AuthVersion == entry.AuthVersion {
			existing, err = resolveConfigPREntrySignatureKeyIDs(roundID, existing, staticCfg.TrustedKeys, cfg.PIRLayout)
			if err != nil {
				return nil, false, nil, err
			}
		}
		existingEntries = append(existingEntries, existing)
	}
	var signatures []votingconfig.Signature
	for _, existing := range existingEntries {
		if existing.EaPK != entry.EaPK {
			return nil, false, nil, fmt.Errorf("round %s: ea_pk mismatch in merge target", roundID)
		}
		// The admin UI signs only the v2 payload, so an incoming entry
		// normally has no ballot attestation; keep the one already published.
		attestation, err := votingconfig.MergeBallotAttestations(existing.BallotAttestation, entry.BallotAttestation)
		if err != nil {
			return nil, false, nil, fmt.Errorf("round %s: %w", roundID, err)
		}
		entry.BallotAttestation = attestation
		switch existing.AuthVersion {
		case votingconfig.AuthVersionV1:
			// Legacy v1 signatures cover a different preimage.
			continue
		case entry.AuthVersion:
			signatures = mergeConfigPRSignatures(signatures, existing.Signatures)
		default:
			return nil, false, nil, fmt.Errorf("round %s: cannot merge into auth_version %d", roundID, existing.AuthVersion)
		}
	}
	entry.Signatures = mergeConfigPRSignatures(signatures, entry.Signatures)
	mergedExisting := len(existingEntries) > 0
	cfg.Rounds[roundID] = entry

	// Authenticate the entry being changed. Unchanged historical rounds may
	// still bind an older PIR layout; preserve them for wallets to authenticate
	// individually rather than blocking a newly signed round's PR.
	if !votingconfig.VerifyEntrySignatures(roundID, entry, staticCfg.TrustedKeys, cfg.PIRLayout) {
		return nil, false, nil, fmt.Errorf("round %s: no valid signature", roundID)
	}
	// Wallets drop the ballot binding of an attestation that does not verify,
	// or skip the round when the static config requires one, so never
	// publish one that does not.
	if err := votingconfig.ValidateBallotAttestation(roundID, entry, staticCfg.TrustedKeys, cfg.PIRLayout); err != nil {
		return nil, false, nil, err
	}
	if err := votingconfig.RequireBallotAttestation(roundID, entry, &staticCfg); err != nil {
		return nil, false, nil, err
	}

	data, err := json.MarshalIndent(&cfg, "", "  ")
	if err != nil {
		return nil, false, nil, fmt.Errorf("marshal dynamic-voting-config.json: %w", err)
	}
	return append(data, '\n'), mergedExisting, resolvedKeyIDs, nil
}

func resolveConfigPREntrySignatureKeyIDs(roundID string, entry votingconfig.RoundEntry, trusted []votingconfig.TrustedKey, layout votingconfig.PIRLayout) (votingconfig.RoundEntry, error) {
	entryEaPK, err := votingconfig.DecodeBase64Fixed(entry.EaPK, 32, "entry.ea_pk")
	if err != nil {
		return entry, fmt.Errorf("entry.ea_pk must be base64-encoded 32 bytes")
	}
	var eaPK [32]byte
	copy(eaPK[:], entryEaPK)
	payload, err := votingconfig.CanonicalPayload(entry.AuthVersion, roundID, eaPK, layout)
	if err != nil {
		return entry, fmt.Errorf("failed to build canonical payload")
	}

	resolved := entry
	resolved.Signatures = append([]votingconfig.Signature(nil), entry.Signatures...)
	for i, sig := range resolved.Signatures {
		if sig.Alg != votingconfig.AlgEd25519 {
			continue
		}
		if keyID, ok := resolveConfigPRSignatureKeyID(sig, trusted, payload); ok {
			resolved.Signatures[i].KeyID = keyID
		}
	}
	return resolved, nil
}

func resolveConfigPRSignatureKeyID(sig votingconfig.Signature, trusted []votingconfig.TrustedKey, payload []byte) (string, bool) {
	for _, key := range trusted {
		if key.KeyID == sig.KeyID && configPRSignatureMatchesTrustedKey(sig, key, payload) {
			return key.KeyID, true
		}
	}
	for _, key := range trusted {
		if configPRSignatureMatchesTrustedKey(sig, key, payload) {
			return key.KeyID, true
		}
	}
	return "", false
}

func configPRSignatureMatchesTrustedKey(sig votingconfig.Signature, key votingconfig.TrustedKey, payload []byte) bool {
	if sig.Alg != votingconfig.AlgEd25519 || key.Alg != votingconfig.AlgEd25519 {
		return false
	}
	pub, err := votingconfig.DecodeBase64Fixed(key.Pubkey, ed25519.PublicKeySize, "trusted_keys.pubkey")
	if err != nil {
		return false
	}
	sigBytes, err := votingconfig.DecodeBase64Fixed(sig.Sig, ed25519.SignatureSize, "signatures.sig")
	if err != nil {
		return false
	}
	return ed25519.Verify(ed25519.PublicKey(pub), payload, sigBytes)
}

func mergeConfigPRSignatures(existing, incoming []votingconfig.Signature) []votingconfig.Signature {
	merged := append([]votingconfig.Signature(nil), existing...)
	for _, sig := range incoming {
		replaced := false
		for i := range merged {
			if merged[i].KeyID == sig.KeyID {
				merged[i] = sig
				replaced = true
				break
			}
		}
		if !replaced {
			merged = append(merged, sig)
		}
	}
	return merged
}

func configPRTitle(body createConfigPRRequest) string {
	if body.isBatch() {
		name := strings.TrimSpace(body.BatchName)
		if name == "" {
			name = strings.TrimSpace(body.Title)
		}
		if name != "" {
			return fmt.Sprintf("Add signed config entries: %s (%d rounds)", name, len(body.Rounds))
		}
		return fmt.Sprintf("Add signed config entries for %d rounds", len(body.Rounds))
	}
	if strings.TrimSpace(body.Title) != "" {
		return fmt.Sprintf("Add signed config entry for %s", strings.TrimSpace(body.Title))
	}
	return fmt.Sprintf("Add signed config entry for round %s", body.RoundID[:12])
}

func configPRBody(body createConfigPRRequest, mergedExisting bool, trustedKeyIDs []string, automation configPRAutomation) string {
	keyIDsLine := strings.Join(trustedKeyIDs, ", ")
	if keyIDsLine == "" {
		keyIDsLine = "(unresolved)"
	}
	mergeNote := "new round entry"
	if mergedExisting {
		mergeNote = "merged with existing round entry"
	}
	if body.isBatch() {
		var roundLines strings.Builder
		for _, in := range body.Rounds {
			fmt.Fprintf(&roundLines, "- %s (signed_payload_hash %s)\n", in.RoundID, in.SignedPayloadHash)
		}
		return fmt.Sprintf(`## Summary
- Add %d signed %s dynamic config entries.
- Target file: %s.
- Trusted key IDs (from %s) attesting these entries: %s.
- Authenticated vote manager: %s.
- Merge mode: %s.

## Rounds
%s
## Reviewer check
- CI will verify %s against %s.
`, len(body.Rounds), automation.environmentLabel(), automation.dynamicConfigPath(), automation.staticConfigPath(), keyIDsLine, body.Auth.SignerAddress, mergeNote, roundLines.String(), automation.dynamicConfigPath(), automation.staticConfigPath())
	}
	return fmt.Sprintf(`## Summary
- Add signed %s dynamic config entry for round %s.
- Target file: %s.
- Trusted key IDs (from %s) attesting this entry: %s.
- Authenticated vote manager: %s.
- Merge mode: %s.

## Reviewer check
- signed_payload_hash: %s
- CI will verify %s against %s.
`, automation.environmentLabel(), body.RoundID, automation.dynamicConfigPath(), automation.staticConfigPath(), keyIDsLine, body.Auth.SignerAddress, mergeNote, body.SignedPayloadHash, automation.dynamicConfigPath(), automation.staticConfigPath())
}

// appendIMTAcknowledgments preserves previous signers' records when a PR is
// reused. The marker identifies a signer, round, and signed authorization so
// retries do not duplicate the statement.
func appendIMTAcknowledgments(existing string, body createConfigPRRequest) string {
	result := existing
	for _, in := range body.roundInputs() {
		sum := sha256.Sum256([]byte(body.Auth.SignerAddress + "|" + in.RoundID + "|" + in.SignedPayloadHash))
		marker := fmt.Sprintf("<!-- imt-verification-v1:%x -->", sum)
		if strings.Contains(result, marker) {
			continue
		}
		result += fmt.Sprintf("\n\n%s\nVote manager `%s` acknowledged independently rebuilding the IMT for round `%s` and obtaining the matching on-chain root. Signed round authorization: `%s`.\n", marker, body.Auth.SignerAddress, in.RoundID, in.SignedPayloadHash)
	}
	return result
}

type githubConfigClient struct {
	cfg        configPRAutomation
	httpClient *http.Client
}

func newGitHubConfigClient(cfg configPRAutomation) *githubConfigClient {
	return &githubConfigClient{
		cfg:        cfg,
		httpClient: &http.Client{Timeout: 20 * time.Second},
	}
}

type githubAPIError struct {
	Status  int
	Message string
}

func (e *githubAPIError) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("GitHub API HTTP %d: %s", e.Status, e.Message)
	}
	return fmt.Sprintf("GitHub API HTTP %d", e.Status)
}

func (c *githubConfigClient) getContent(ctx context.Context, path, ref string) ([]byte, string, error) {
	var resp struct {
		Content  string `json:"content"`
		Encoding string `json:"encoding"`
		SHA      string `json:"sha"`
	}
	if err := c.doJSON(ctx, http.MethodGet, c.repoPath("contents/"+path), url.Values{"ref": {ref}}, nil, &resp); err != nil {
		return nil, "", err
	}
	if resp.Encoding != "base64" {
		return nil, "", fmt.Errorf("GitHub content %s uses unsupported encoding %q", path, resp.Encoding)
	}
	content, err := base64.StdEncoding.DecodeString(removeBase64Whitespace(resp.Content))
	if err != nil {
		return nil, "", fmt.Errorf("decode GitHub content %s: %w", path, err)
	}
	return content, resp.SHA, nil
}

func (c *githubConfigClient) getRefSHA(ctx context.Context, branch string) (string, error) {
	var resp struct {
		Object struct {
			SHA string `json:"sha"`
		} `json:"object"`
	}
	if err := c.doJSON(ctx, http.MethodGet, c.repoPath("git/ref/heads/"+branch), nil, nil, &resp); err != nil {
		return "", err
	}
	if resp.Object.SHA == "" {
		return "", fmt.Errorf("GitHub ref %s has empty sha", branch)
	}
	return resp.Object.SHA, nil
}

func (c *githubConfigClient) createRef(ctx context.Context, branch, sha string) error {
	body := map[string]string{
		"ref": "refs/heads/" + branch,
		"sha": sha,
	}
	return c.doJSON(ctx, http.MethodPost, c.repoPath("git/refs"), nil, body, nil)
}

func (c *githubConfigClient) updateContent(ctx context.Context, path, branch, sha, message string, content []byte) (string, error) {
	body := map[string]string{
		"message": message,
		"content": base64.StdEncoding.EncodeToString(content),
		"branch":  branch,
		"sha":     sha,
	}
	var resp struct {
		Commit struct {
			SHA string `json:"sha"`
		} `json:"commit"`
	}
	if err := c.doJSON(ctx, http.MethodPut, c.repoPath("contents/"+path), nil, body, &resp); err != nil {
		return "", err
	}
	return resp.Commit.SHA, nil
}

type githubPullRequest struct {
	Number  int    `json:"number"`
	Body    string `json:"body"`
	HTMLURL string `json:"html_url"`
}

func (c *githubConfigClient) createPullRequest(ctx context.Context, head, base, title, body string) (*githubPullRequest, error) {
	req := map[string]string{
		"title": title,
		"head":  head,
		"base":  base,
		"body":  body,
	}
	var resp githubPullRequest
	if err := c.doJSON(ctx, http.MethodPost, c.repoPath("pulls"), nil, req, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

func (c *githubConfigClient) findOpenPullRequest(ctx context.Context, head, base string) (*githubPullRequest, error) {
	query := url.Values{
		"state": {"open"},
		"head":  {c.cfg.Owner + ":" + head},
		"base":  {base},
	}
	var pulls []githubPullRequest
	if err := c.doJSON(ctx, http.MethodGet, c.repoPath("pulls"), query, nil, &pulls); err != nil {
		return nil, err
	}
	if len(pulls) == 0 || pulls[0].HTMLURL == "" {
		return nil, fmt.Errorf("existing pull request for branch %s was not found", head)
	}
	return &pulls[0], nil
}

func (c *githubConfigClient) repoPath(path string) string {
	return "/repos/" + url.PathEscape(c.cfg.Owner) + "/" + url.PathEscape(c.cfg.Repo) + "/" + path
}

func (c *githubConfigClient) doJSON(ctx context.Context, method, path string, query url.Values, body interface{}, out interface{}) error {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(data)
	}
	endpoint := c.cfg.APIURL + path
	if len(query) > 0 {
		endpoint += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, reader)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Authorization", "Bearer "+c.cfg.GitHubToken)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var parsed struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(respBody, &parsed)
		return &githubAPIError{Status: resp.StatusCode, Message: parsed.Message}
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(respBody, out); err != nil {
		return fmt.Errorf("decode GitHub API response: %w", err)
	}
	return nil
}

func removeBase64Whitespace(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, ch := range s {
		switch ch {
		case '\n', '\r', '\t', ' ':
			continue
		default:
			b.WriteRune(ch)
		}
	}
	return b.String()
}
