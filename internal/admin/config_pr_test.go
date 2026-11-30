package admin

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"cosmossdk.io/log"
	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
	"github.com/gorilla/mux"
	"github.com/valargroup/vote-sdk/internal/votingconfig"
)

func TestHandleCreateConfigPRTokenMissing(t *testing.T) {
	t.Parallel()

	r := mux.NewRouter()
	a := &Admin{logger: log.NewNopLogger()}
	RegisterRoutes(r, func() *Admin { return a }, log.NewNopLogger())

	req := httptest.NewRequest(http.MethodPost, "/api/config-prs", bytes.NewBufferString(`{}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("want 503, got %d body=%s", w.Code, w.Body.String())
	}
}

func TestNewAdminFollowsStaticConfigDynamicURL(t *testing.T) {
	t.Parallel()

	var sawStaticFetch, sawDynamicFetch bool
	var cdn *httptest.Server
	cdn = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/prod/static-voting-config.json":
			sawStaticFetch = true
			writeJSON(t, w, map[string]any{
				"static_config_version": 1,
				"dynamic_config_url":    cdn.URL + "/prod/dynamic-voting-config.json",
			})
			return
		case "/prod/dynamic-voting-config.json":
			sawDynamicFetch = true
			writeJSON(t, w, VotingConfig{
				Version: 1,
				VoteServers: []ServiceEntry{{
					URL:   "https://prod.vote-chain-primary.example",
					Label: "primary",
				}},
				PIRServers: []ServiceEntry{{
					URL:   "https://prod.pir.example",
					Label: "pir",
				}},
			})
			return
		default:
			http.Error(w, "unexpected path: "+r.URL.Path, http.StatusNotFound)
		}
	}))
	defer cdn.Close()

	a, err := New(Config{
		ConfigURL: cdn.URL + "/",
	}, t.TempDir(), nil, nil, log.NewNopLogger())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()

	if !sawStaticFetch || !sawDynamicFetch {
		t.Fatalf("expected static and dynamic config fetches, got static=%v dynamic=%v", sawStaticFetch, sawDynamicFetch)
	}
	if a.configURL != cdn.URL+"/prod/static-voting-config.json" {
		t.Fatalf("unexpected resolved config URL: %q", a.configURL)
	}
	if got := a.configPR.dynamicConfigPath(); got != "prod/dynamic-voting-config.json" {
		t.Fatalf("unexpected dynamic PR path: %q", got)
	}
	if got := a.configPR.staticConfigPath(); got != "prod/static-voting-config.json" {
		t.Fatalf("unexpected static PR path: %q", got)
	}
}

func TestHandleCreateConfigPRRejectsBadSignature(t *testing.T) {
	t.Parallel()

	body := validCreateConfigPRRequest(t)
	body.Auth.Signature = base64.StdEncoding.EncodeToString([]byte("bad"))

	r := mux.NewRouter()
	a := &Admin{
		configPR:         testConfigPRAutomation("https://example.invalid"),
		logger:           log.NewNopLogger(),
		checkVoteManager: func(string) bool { return true },
	}
	RegisterRoutes(r, func() *Admin { return a }, log.NewNopLogger())

	w := serveCreateConfigPR(t, r, body)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("want 401, got %d body=%s", w.Code, w.Body.String())
	}
}

func TestHandleCreateConfigPRRejectsNonVoteManager(t *testing.T) {
	t.Parallel()

	body := validCreateConfigPRRequest(t)

	r := mux.NewRouter()
	a := &Admin{
		configPR:         testConfigPRAutomation("https://example.invalid"),
		logger:           log.NewNopLogger(),
		checkVoteManager: func(string) bool { return false },
	}
	RegisterRoutes(r, func() *Admin { return a }, log.NewNopLogger())

	w := serveCreateConfigPR(t, r, body)
	if w.Code != http.StatusForbidden {
		t.Fatalf("want 403, got %d body=%s", w.Code, w.Body.String())
	}
}

func TestHandleCreateConfigPRCreatesPullRequest(t *testing.T) {
	t.Parallel()

	body := validCreateConfigPRRequest(t)
	dynamicConfig, staticConfig := configDocuments(t, nil)

	var sawCreateRef, sawUpdateContent, sawCreatePR bool
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer test-token" {
			t.Fatalf("missing authorization header: %q", got)
		}
		path := r.URL.Path
		switch {
		case r.Method == http.MethodGet && path == "/repos/valargroup/token-holder-voting-config/git/ref/heads/main":
			writeJSON(t, w, map[string]any{"object": map[string]string{"sha": "main-sha"}})
		case r.Method == http.MethodPost && path == "/repos/valargroup/token-holder-voting-config/git/refs":
			sawCreateRef = true
			writeJSON(t, w, map[string]any{"ref": "refs/heads/config-production-round-" + body.RoundID[:12]})
		case r.Method == http.MethodGet && path == "/repos/valargroup/token-holder-voting-config/contents/prod/dynamic-voting-config.json" && r.URL.Query().Get("ref") == "main":
			writeContent(t, w, dynamicConfig, "dynamic-main-sha")
		case r.Method == http.MethodGet && path == "/repos/valargroup/token-holder-voting-config/contents/prod/static-voting-config.json" && r.URL.Query().Get("ref") == "main":
			writeContent(t, w, staticConfig, "static-main-sha")
		case r.Method == http.MethodGet && path == "/repos/valargroup/token-holder-voting-config/contents/prod/dynamic-voting-config.json" && strings.HasPrefix(r.URL.Query().Get("ref"), "config-production-round-"):
			http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
		case r.Method == http.MethodPut && path == "/repos/valargroup/token-holder-voting-config/contents/prod/dynamic-voting-config.json":
			sawUpdateContent = true
			var req struct {
				Content string `json:"content"`
				Branch  string `json:"branch"`
				SHA     string `json:"sha"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Fatal(err)
			}
			if req.Branch != "config-production-round-"+body.RoundID[:12] || req.SHA != "dynamic-main-sha" {
				t.Fatalf("unexpected update request: %+v", req)
			}
			updated, err := base64.StdEncoding.DecodeString(req.Content)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(updated), body.RoundID) {
				t.Fatalf("updated config missing round id: %s", updated)
			}
			writeJSON(t, w, map[string]any{"commit": map[string]string{"sha": "commit-sha"}})
		case r.Method == http.MethodPost && path == "/repos/valargroup/token-holder-voting-config/pulls":
			sawCreatePR = true
			writeJSON(t, w, map[string]string{"html_url": "https://github.com/valargroup/token-holder-voting-config/pull/123"})
		default:
			t.Fatalf("unexpected GitHub request: %s %s?%s", r.Method, path, r.URL.RawQuery)
		}
	}))
	defer gh.Close()

	r := mux.NewRouter()
	a := &Admin{
		configPR:         testConfigPRAutomation(gh.URL),
		logger:           log.NewNopLogger(),
		checkVoteManager: func(string) bool { return true },
	}
	RegisterRoutes(r, func() *Admin { return a }, log.NewNopLogger())

	w := serveCreateConfigPR(t, r, body)
	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d body=%s", w.Code, w.Body.String())
	}
	var resp createConfigPRResponse
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatal(err)
	}
	if resp.HTMLURL == "" || resp.CommitSHA != "commit-sha" {
		t.Fatalf("unexpected response: %+v", resp)
	}
	if !sawCreateRef || !sawUpdateContent || !sawCreatePR {
		t.Fatalf("missing GitHub calls: ref=%v update=%v pr=%v", sawCreateRef, sawUpdateContent, sawCreatePR)
	}
}

func TestMergeConfigPREntryRejectsEaPKMismatch(t *testing.T) {
	t.Parallel()

	body := validCreateConfigPRRequest(t)
	existing := body.Entry
	existing.EaPK = base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{9}, 32))
	dynamicConfig, staticConfig := configDocuments(t, map[string]votingconfig.RoundEntry{
		body.RoundID: existing,
	})

	_, _, _, err := mergeConfigPREntry(dynamicConfig, staticConfig, body.RoundID, body.Entry, body.PIRLayout)
	if err == nil || !strings.Contains(err.Error(), "ea_pk mismatch") {
		t.Fatalf("want ea_pk mismatch, got %v", err)
	}
}

func TestMergeConfigPREntryPreservesOtherSignatures(t *testing.T) {
	t.Parallel()

	body := validCreateConfigPRRequest(t)
	existing := body.Entry
	existing.Signatures = append([]votingconfig.Signature{
		{KeyID: "other", Alg: votingconfig.AlgEd25519, Sig: body.Entry.Signatures[0].Sig},
	}, existing.Signatures...)
	dynamicConfig, staticConfig := configDocuments(t, map[string]votingconfig.RoundEntry{
		body.RoundID: existing,
	})

	merged, mergedExisting, _, err := mergeConfigPREntry(dynamicConfig, staticConfig, body.RoundID, body.Entry, body.PIRLayout)
	if err != nil {
		t.Fatal(err)
	}
	if !mergedExisting {
		t.Fatalf("expected mergedExisting")
	}
	var cfg votingconfig.SignedConfig
	if err := json.Unmarshal(merged, &cfg); err != nil {
		t.Fatal(err)
	}
	if got := len(cfg.Rounds[body.RoundID].Signatures); got != 2 {
		t.Fatalf("want 2 signatures, got %d", got)
	}
}

func TestMergeConfigPREntryPreservesPIRLayout(t *testing.T) {
	t.Parallel()

	body := validCreateConfigPRRequest(t)
	dynamicConfig, staticConfig := configDocuments(t, nil)
	merged, _, _, err := mergeConfigPREntry(dynamicConfig, staticConfig, body.RoundID, body.Entry, body.PIRLayout)
	if err != nil {
		t.Fatal(err)
	}

	var cfg votingconfig.SignedConfig
	if err := json.Unmarshal(merged, &cfg); err != nil {
		t.Fatal(err)
	}
	want := testConfigPIRLayout()
	if cfg.PIRLayout != want {
		t.Fatalf("pir_layout = %+v, want %+v", cfg.PIRLayout, want)
	}
}

func TestMergeConfigPREntryResolvesTrustedKeyID(t *testing.T) {
	t.Parallel()

	body := validCreateConfigPRRequest(t)
	body.Entry.Signatures[0].KeyID = "keplr:sv1example"
	dynamicConfig, staticConfig := configDocuments(t, nil)

	merged, _, resolvedKeyIDs, err := mergeConfigPREntry(dynamicConfig, staticConfig, body.RoundID, body.Entry, body.PIRLayout)
	if err != nil {
		t.Fatal(err)
	}
	var cfg votingconfig.SignedConfig
	if err := json.Unmarshal(merged, &cfg); err != nil {
		t.Fatal(err)
	}
	got := cfg.Rounds[body.RoundID].Signatures[0].KeyID
	if got != "valar-test" {
		t.Fatalf("want trusted key id, got %q", got)
	}
	if len(resolvedKeyIDs) != 1 || resolvedKeyIDs[0] != "valar-test" {
		t.Fatalf("want resolved key ids [valar-test], got %v", resolvedKeyIDs)
	}
}

func TestConfigPRBodyUsesResolvedKeyIDs(t *testing.T) {
	t.Parallel()

	body := validCreateConfigPRRequest(t)
	body.Entry.Signatures[0].KeyID = "keplr:sv1example"

	got := configPRBody(body, false, []string{"valar-test"}, configPRAutomation{})
	if !strings.Contains(got, "Trusted key IDs (from static-voting-config.json) attesting this entry: valar-test.") {
		t.Fatalf("PR body missing resolved trusted key ID line:\n%s", got)
	}
	if strings.Contains(got, "keplr:sv1example") {
		t.Fatalf("PR body should not surface raw keplr placeholder key ID:\n%s", got)
	}
}

func TestConfigPRPathForConfigURL(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		configURL  string
		configPath string
		label      string
		dynamic    string
		static     string
		branchName string
	}{
		{
			name:       "production base URL",
			configURL:  "https://raw.githubusercontent.com/valargroup/token-holder-voting-config/main/",
			configPath: "prod",
			label:      "production",
			dynamic:    "prod/dynamic-voting-config.json",
			static:     "prod/static-voting-config.json",
			branchName: "config-production-round-aaaaaaaaaaaa",
		},
		{
			name:       "gateway staging base URL",
			configURL:  "https://voting.valargroup.dev/stage/",
			configPath: "stage",
			label:      "staging",
			dynamic:    "stage/dynamic-voting-config.json",
			static:     "stage/static-voting-config.json",
			branchName: "config-staging-round-aaaaaaaaaaaa",
		},
		{
			name:       "gateway production base URL",
			configURL:  "https://voting.valargroup.dev/prod/",
			configPath: "prod",
			label:      "production",
			dynamic:    "prod/dynamic-voting-config.json",
			static:     "prod/static-voting-config.json",
			branchName: "config-production-round-aaaaaaaaaaaa",
		},
		{
			name:       "root dynamic file URL defaults to production",
			configURL:  "https://voting.valargroup.org/prod/dynamic-voting-config.json",
			configPath: "prod",
			label:      "production",
			dynamic:    "prod/dynamic-voting-config.json",
			static:     "prod/static-voting-config.json",
			branchName: "config-production-round-aaaaaaaaaaaa",
		},
		{
			name:       "prod file URL maps to production folder",
			configURL:  "https://voting.valargroup.org/prod/dynamic-voting-config.json",
			configPath: "prod",
			label:      "production",
			dynamic:    "prod/dynamic-voting-config.json",
			static:     "prod/static-voting-config.json",
			branchName: "config-production-round-aaaaaaaaaaaa",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			configPath, label := configPRPathForConfigURL(tt.configURL)
			if configPath != tt.configPath || label != tt.label {
				t.Fatalf("unexpected target: configPath=%q label=%q", configPath, label)
			}
			automation := configPRAutomation{
				ConfigPath:       configPath,
				EnvironmentLabel: label,
			}
			if dynamic := automation.dynamicConfigPath(); dynamic != tt.dynamic {
				t.Fatalf("want dynamic path %q, got %q", tt.dynamic, dynamic)
			}
			if static := automation.staticConfigPath(); static != tt.static {
				t.Fatalf("want static path %q, got %q", tt.static, static)
			}
			if got := automation.branchName(strings.Repeat("a", 64)); got != tt.branchName {
				t.Fatalf("want branch %q, got %q", tt.branchName, got)
			}
		})
	}
}

func TestConfigURLForFile(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		configURL string
		fileName  string
		want      string
	}{
		{
			name:      "gateway production base URL",
			configURL: "https://voting.valargroup.dev/prod/",
			fileName:  dynamicConfigName,
			want:      "https://voting.valargroup.dev/prod/dynamic-voting-config.json",
		},
		{
			name:      "gateway staging base URL",
			configURL: "https://voting.valargroup.dev/stage/",
			fileName:  staticConfigName,
			want:      "https://voting.valargroup.dev/stage/static-voting-config.json",
		},
		{
			name:      "legacy prod base URL",
			configURL: "https://raw.githubusercontent.com/valargroup/token-holder-voting-config/main/prod/",
			fileName:  dynamicConfigName,
			want:      "https://raw.githubusercontent.com/valargroup/token-holder-voting-config/main/prod/dynamic-voting-config.json",
		},
		{
			name:      "dynamic file URL",
			configURL: "https://raw.githubusercontent.com/valargroup/token-holder-voting-config/main/prod/dynamic-voting-config.json",
			fileName:  staticConfigName,
			want:      "https://raw.githubusercontent.com/valargroup/token-holder-voting-config/main/prod/static-voting-config.json",
		},
		{
			name:      "legacy prod dynamic file URL",
			configURL: "https://raw.githubusercontent.com/valargroup/token-holder-voting-config/main/prod/dynamic-voting-config.json",
			fileName:  staticConfigName,
			want:      "https://raw.githubusercontent.com/valargroup/token-holder-voting-config/main/prod/static-voting-config.json",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := configURLForFile(tt.configURL, tt.fileName); got != tt.want {
				t.Fatalf("want %q, got %q", tt.want, got)
			}
		})
	}
}

func validCreateConfigPRRequest(t *testing.T) createConfigPRRequest {
	t.Helper()
	roundID := strings.Repeat("a", 64)
	eaPK := bytes.Repeat([]byte{1}, 32)
	entry := signedRoundEntry(t, roundID, eaPK, "valar-test")
	var eaPKArray [32]byte
	copy(eaPKArray[:], eaPK)
	payload, err := votingconfig.CanonicalPayloadV2(roundID, eaPKArray, testConfigPIRLayout())
	if err != nil {
		t.Fatal(err)
	}
	hash := votingconfig.SignedPayloadHash(payload)
	body := createConfigPRRequest{
		RoundID:           roundID,
		Entry:             entry,
		PIRLayout:         testConfigPIRLayout(),
		SignedPayloadHash: hexString(hash[:]),
		Title:             "Test round",
	}
	body.Auth = signedConfigPRAuth(t, body)
	return body
}

func signedRoundEntry(t *testing.T, roundID string, eaPK []byte, keyID string) votingconfig.RoundEntry {
	t.Helper()
	priv := testEd25519PrivateKey()
	var eaPKArray [32]byte
	copy(eaPKArray[:], eaPK)
	sig, err := votingconfig.SignV2(priv, roundID, eaPKArray, testConfigPIRLayout())
	if err != nil {
		t.Fatal(err)
	}
	return votingconfig.RoundEntry{
		AuthVersion: votingconfig.AuthVersionV2,
		EaPK:        base64.StdEncoding.EncodeToString(eaPK),
		Signatures: []votingconfig.Signature{{
			KeyID: keyID,
			Alg:   votingconfig.AlgEd25519,
			Sig:   base64.StdEncoding.EncodeToString(sig),
		}},
	}
}

func signedConfigPRAuth(t *testing.T, body createConfigPRRequest) configPRAuth {
	t.Helper()
	priv := secp256k1.GenPrivKey()
	pub := priv.PubKey().(*secp256k1.PubKey)
	address, err := pubKeyToAddress(pub.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	entryHash, err := hashRoundEntry(body.Entry)
	if err != nil {
		t.Fatal(err)
	}
	payloadBytes, err := marshalConfigPRIntentPayload(configPRIntentPayload{
		Action:            configPRAction,
		RoundID:           body.RoundID,
		SignedPayloadHash: body.SignedPayloadHash,
		EntrySHA256:       entryHash,
		IMTVerification:   imtVerificationAcknowledgment{Acknowledged: true, StatementVersion: 1},
		Timestamp:         time.Now().Unix(),
	})
	if err != nil {
		t.Fatal(err)
	}
	signDoc := makeSignArbitraryDoc(address, string(payloadBytes))
	sig, err := priv.Sign(signDoc)
	if err != nil {
		t.Fatal(err)
	}
	return configPRAuth{
		SignerAddress: address,
		Payload:       string(payloadBytes),
		Signature:     base64.StdEncoding.EncodeToString(sig),
		PubKey:        base64.StdEncoding.EncodeToString(pub.Bytes()),
	}
}

func configDocuments(t *testing.T, rounds map[string]votingconfig.RoundEntry) ([]byte, []byte) {
	t.Helper()
	if rounds == nil {
		rounds = map[string]votingconfig.RoundEntry{}
	}
	cfg := votingconfig.SignedConfig{
		ConfigVersion: votingconfig.ConfigVersionV1,
		VoteServers:   []votingconfig.Endpoint{{URL: "https://vote.example", Label: "vote"}},
		PIREndpoints:  []votingconfig.Endpoint{{URL: "https://pir.example", Label: "pir"}},
		PIRLayout:     testConfigPIRLayout(),
		SupportedVersions: votingconfig.SupportedVersions{
			PIR:          []string{"v0"},
			VoteProtocol: "v0",
			Tally:        "v0",
			VoteServer:   "v1",
		},
		Rounds: rounds,
	}
	dynamic, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		t.Fatal(err)
	}

	pub := testEd25519PrivateKey().Public().(ed25519.PublicKey)
	staticCfg := votingconfig.StaticConfig{
		StaticConfigVersion: votingconfig.StaticConfigVersionV1,
		DynamicConfigURL:    "https://example.com/dynamic-voting-config.json",
		TrustedKeys: []votingconfig.TrustedKey{{
			KeyID:  "valar-test",
			Alg:    votingconfig.AlgEd25519,
			Pubkey: base64.StdEncoding.EncodeToString(pub),
		}},
	}
	static, err := json.MarshalIndent(staticCfg, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return append(dynamic, '\n'), append(static, '\n')
}

func testConfigPIRLayout() votingconfig.PIRLayout {
	return votingconfig.PIRLayout{PIRDepth: 19, Tier0Layers: 12, Tier1Layers: 7, PolyLen: votingconfig.PolyLen4096}
}

func testEd25519PrivateKey() ed25519.PrivateKey {
	return ed25519.NewKeyFromSeed(bytes.Repeat([]byte{7}, ed25519.SeedSize))
}

func serveCreateConfigPR(t *testing.T, r *mux.Router, body createConfigPRRequest) *httptest.ResponseRecorder {
	t.Helper()
	data, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/config-prs", bytes.NewReader(data))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func testConfigPRAutomation(apiURL string) configPRAutomation {
	return configPRAutomation{
		GitHubToken:      "test-token",
		Owner:            "valargroup",
		Repo:             "token-holder-voting-config",
		BaseBranch:       "main",
		APIURL:           apiURL,
		ConfigPath:       "prod",
		EnvironmentLabel: "production",
	}
}

func writeContent(t *testing.T, w http.ResponseWriter, content []byte, sha string) {
	t.Helper()
	writeJSON(t, w, map[string]string{
		"encoding": "base64",
		"content":  base64.StdEncoding.EncodeToString(content),
		"sha":      sha,
	})
}

func writeJSON(t *testing.T, w http.ResponseWriter, body any) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(body); err != nil {
		t.Fatal(err)
	}
}

func hexString(data []byte) string {
	const alphabet = "0123456789abcdef"
	out := make([]byte, len(data)*2)
	for i, b := range data {
		out[i*2] = alphabet[b>>4]
		out[i*2+1] = alphabet[b&0x0f]
	}
	return string(out)
}

func validCreateConfigPRBatchRequest(t *testing.T, n int) createConfigPRRequest {
	t.Helper()
	if n > 16 {
		t.Fatalf("batch helper supports at most 16 rounds, got %d", n)
	}
	eaPK := bytes.Repeat([]byte{1}, 32)
	var eaPKArray [32]byte
	copy(eaPKArray[:], eaPK)
	rounds := make([]configPRRoundInput, 0, n)
	for i := 0; i < n; i++ {
		roundID := strings.Repeat(string(rune('a'+i)), 64)
		payload, err := votingconfig.CanonicalPayloadV2(roundID, eaPKArray, testConfigPIRLayout())
		if err != nil {
			t.Fatal(err)
		}
		hash := votingconfig.SignedPayloadHash(payload)
		rounds = append(rounds, configPRRoundInput{
			RoundID:           roundID,
			Entry:             signedRoundEntry(t, roundID, eaPK, "valar-test"),
			SignedPayloadHash: hexString(hash[:]),
		})
	}
	body := createConfigPRRequest{
		PIRLayout: testConfigPIRLayout(),
		Rounds:    rounds,
		BatchName: "Load test",
	}
	body.Auth = signedConfigPRBatchAuth(t, body)
	return body
}

func signedConfigPRBatchAuth(t *testing.T, body createConfigPRRequest) configPRAuth {
	t.Helper()
	priv := secp256k1.GenPrivKey()
	pub := priv.PubKey().(*secp256k1.PubKey)
	address, err := pubKeyToAddress(pub.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	intentRounds := make([]configPRBatchIntentRound, 0, len(body.Rounds))
	for _, in := range body.Rounds {
		entryHash, err := hashRoundEntry(in.Entry)
		if err != nil {
			t.Fatal(err)
		}
		intentRounds = append(intentRounds, configPRBatchIntentRound{
			RoundID:           in.RoundID,
			SignedPayloadHash: in.SignedPayloadHash,
			EntrySHA256:       entryHash,
			IMTVerification:   imtVerificationAcknowledgment{Acknowledged: true, StatementVersion: 1},
		})
	}
	payloadBytes, err := marshalConfigPRIntentPayload(configPRBatchIntentPayload{
		Action:    configPRBatchAction,
		Rounds:    intentRounds,
		Timestamp: time.Now().Unix(),
	})
	if err != nil {
		t.Fatal(err)
	}
	signDoc := makeSignArbitraryDoc(address, string(payloadBytes))
	sig, err := priv.Sign(signDoc)
	if err != nil {
		t.Fatal(err)
	}
	return configPRAuth{
		SignerAddress: address,
		Payload:       string(payloadBytes),
		Signature:     base64.StdEncoding.EncodeToString(sig),
		PubKey:        base64.StdEncoding.EncodeToString(pub.Bytes()),
	}
}

func TestHandleCreateConfigPRBatchCreatesSinglePR(t *testing.T) {
	t.Parallel()

	body := validCreateConfigPRBatchRequest(t, 3)
	roundIDs := []string{body.Rounds[0].RoundID, body.Rounds[1].RoundID, body.Rounds[2].RoundID}
	wantBranch := testConfigPRAutomation("").batchBranchName(roundIDs)
	dynamicConfig, staticConfig := configDocuments(t, nil)

	var createRefCount, updateContentCount, createPRCount int
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		switch {
		case r.Method == http.MethodGet && path == "/repos/valargroup/token-holder-voting-config/git/ref/heads/main":
			writeJSON(t, w, map[string]any{"object": map[string]string{"sha": "main-sha"}})
		case r.Method == http.MethodPost && path == "/repos/valargroup/token-holder-voting-config/git/refs":
			createRefCount++
			var req struct {
				Ref string `json:"ref"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Fatal(err)
			}
			if req.Ref != "refs/heads/"+wantBranch {
				t.Fatalf("unexpected batch branch ref: %q, want %q", req.Ref, "refs/heads/"+wantBranch)
			}
			writeJSON(t, w, map[string]any{"ref": req.Ref})
		case r.Method == http.MethodGet && path == "/repos/valargroup/token-holder-voting-config/contents/prod/dynamic-voting-config.json" && r.URL.Query().Get("ref") == "main":
			writeContent(t, w, dynamicConfig, "dynamic-main-sha")
		case r.Method == http.MethodGet && path == "/repos/valargroup/token-holder-voting-config/contents/prod/static-voting-config.json" && r.URL.Query().Get("ref") == "main":
			writeContent(t, w, staticConfig, "static-main-sha")
		case r.Method == http.MethodGet && path == "/repos/valargroup/token-holder-voting-config/contents/prod/dynamic-voting-config.json" && r.URL.Query().Get("ref") == wantBranch:
			http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
		case r.Method == http.MethodPut && path == "/repos/valargroup/token-holder-voting-config/contents/prod/dynamic-voting-config.json":
			updateContentCount++
			var req struct {
				Content string `json:"content"`
				Branch  string `json:"branch"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Fatal(err)
			}
			if req.Branch != wantBranch {
				t.Fatalf("unexpected update branch: %q", req.Branch)
			}
			updated, err := base64.StdEncoding.DecodeString(req.Content)
			if err != nil {
				t.Fatal(err)
			}
			for _, roundID := range roundIDs {
				if !strings.Contains(string(updated), roundID) {
					t.Fatalf("updated config missing round id %s: %s", roundID, updated)
				}
			}
			writeJSON(t, w, map[string]any{"commit": map[string]string{"sha": "commit-sha"}})
		case r.Method == http.MethodPost && path == "/repos/valargroup/token-holder-voting-config/pulls":
			createPRCount++
			var req struct {
				Title string `json:"title"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(req.Title, "Load test") || !strings.Contains(req.Title, "3 rounds") {
				t.Fatalf("unexpected batch PR title: %q", req.Title)
			}
			writeJSON(t, w, map[string]string{"html_url": "https://github.com/valargroup/token-holder-voting-config/pull/124"})
		default:
			t.Fatalf("unexpected GitHub request: %s %s?%s", r.Method, path, r.URL.RawQuery)
		}
	}))
	defer gh.Close()

	r := mux.NewRouter()
	a := &Admin{
		configPR:         testConfigPRAutomation(gh.URL),
		logger:           log.NewNopLogger(),
		checkVoteManager: func(string) bool { return true },
	}
	RegisterRoutes(r, func() *Admin { return a }, log.NewNopLogger())

	w := serveCreateConfigPR(t, r, body)
	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d body=%s", w.Code, w.Body.String())
	}
	var resp createConfigPRResponse
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatal(err)
	}
	if resp.HTMLURL == "" || resp.Branch != wantBranch || resp.CommitSHA != "commit-sha" {
		t.Fatalf("unexpected response: %+v", resp)
	}
	if createRefCount != 1 || updateContentCount != 1 || createPRCount != 1 {
		t.Fatalf("want exactly one ref/commit/PR, got ref=%d update=%d pr=%d", createRefCount, updateContentCount, createPRCount)
	}
}

func TestHandleCreateConfigPRBatchRejectsMismatchedIntent(t *testing.T) {
	t.Parallel()

	body := validCreateConfigPRBatchRequest(t, 2)
	// Swap the request rounds after signing so the intent no longer matches.
	body.Rounds[0], body.Rounds[1] = body.Rounds[1], body.Rounds[0]

	r := mux.NewRouter()
	a := &Admin{
		configPR:         testConfigPRAutomation("https://example.invalid"),
		logger:           log.NewNopLogger(),
		checkVoteManager: func(string) bool { return true },
	}
	RegisterRoutes(r, func() *Admin { return a }, log.NewNopLogger())

	w := serveCreateConfigPR(t, r, body)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("want 401, got %d body=%s", w.Code, w.Body.String())
	}
}

func TestHandleCreateConfigPRBatchRejectsDuplicateRounds(t *testing.T) {
	t.Parallel()

	body := validCreateConfigPRBatchRequest(t, 2)
	body.Rounds[1] = body.Rounds[0]
	body.Auth = signedConfigPRBatchAuth(t, body)

	r := mux.NewRouter()
	a := &Admin{
		configPR:         testConfigPRAutomation("https://example.invalid"),
		logger:           log.NewNopLogger(),
		checkVoteManager: func(string) bool { return true },
	}
	RegisterRoutes(r, func() *Admin { return a }, log.NewNopLogger())

	w := serveCreateConfigPR(t, r, body)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "duplicate round_id") {
		t.Fatalf("want 400 duplicate round_id, got %d body=%s", w.Code, w.Body.String())
	}
}

func TestHandleCreateConfigPRBatchRejectsMixedForms(t *testing.T) {
	t.Parallel()

	single := validCreateConfigPRRequest(t)
	body := validCreateConfigPRBatchRequest(t, 2)
	body.RoundID = single.RoundID
	body.SignedPayloadHash = single.SignedPayloadHash

	r := mux.NewRouter()
	a := &Admin{
		configPR:         testConfigPRAutomation("https://example.invalid"),
		logger:           log.NewNopLogger(),
		checkVoteManager: func(string) bool { return true },
	}
	RegisterRoutes(r, func() *Admin { return a }, log.NewNopLogger())

	w := serveCreateConfigPR(t, r, body)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "must not set both") {
		t.Fatalf("want 400 mixed forms, got %d body=%s", w.Code, w.Body.String())
	}
}

func TestBatchBranchNameDeterministic(t *testing.T) {
	t.Parallel()

	automation := testConfigPRAutomation("")
	roundA := strings.Repeat("a", 64)
	roundB := strings.Repeat("b", 64)
	got := automation.batchBranchName([]string{roundA, roundB})
	reordered := automation.batchBranchName([]string{roundB, roundA})
	if got != reordered {
		t.Fatalf("batch branch name is order-dependent: %q vs %q", got, reordered)
	}
	if !strings.HasPrefix(got, "config-production-rounds-") {
		t.Fatalf("unexpected batch branch name: %q", got)
	}
	other := automation.batchBranchName([]string{roundA})
	if got == other {
		t.Fatalf("different round sets produced the same branch name: %q", got)
	}
}

func TestMergeConfigPREntryPreservesBallotAttestation(t *testing.T) {
	t.Parallel()

	body := validCreateConfigPRRequest(t)
	existing := body.Entry
	existing.BallotAttestation = signedTestBallotAttestation(t, body.RoundID, body.Entry.EaPK)
	dynamicConfig, staticConfig := configDocuments(t, map[string]votingconfig.RoundEntry{
		body.RoundID: existing,
	})

	merged, _, _, err := mergeConfigPREntry(dynamicConfig, staticConfig, body.RoundID, body.Entry, body.PIRLayout)
	if err != nil {
		t.Fatal(err)
	}
	var cfg votingconfig.SignedConfig
	if err := json.Unmarshal(merged, &cfg); err != nil {
		t.Fatal(err)
	}
	got := cfg.Rounds[body.RoundID].BallotAttestation
	if got == nil || got.BallotDigest != existing.BallotAttestation.BallotDigest {
		t.Fatalf("merging a v2 signature dropped the ballot attestation: %+v", got)
	}
}

func TestMergeConfigPREntryRejectsUnverifiableBallotAttestation(t *testing.T) {
	t.Parallel()

	body := validCreateConfigPRRequest(t)
	body.Entry.BallotAttestation = signedTestBallotAttestation(t, body.RoundID, body.Entry.EaPK)
	body.Entry.BallotAttestation.BallotDigest = strings.Repeat("0", 64)
	dynamicConfig, staticConfig := configDocuments(t, nil)

	_, _, _, err := mergeConfigPREntry(dynamicConfig, staticConfig, body.RoundID, body.Entry, body.PIRLayout)
	if err == nil || !strings.Contains(err.Error(), "ballot_attestation") {
		t.Fatalf("want ballot_attestation error, got %v", err)
	}
}

func TestMergeConfigPREntryNamesTheFixForAStaleCarriedAttestation(t *testing.T) {
	t.Parallel()

	// The published attestation's only signer has since left trusted_keys, so
	// the attestation the admin UI's v2-only entry would carry over is stale.
	body := validCreateConfigPRRequest(t)
	existing := body.Entry
	existing.BallotAttestation = signedTestBallotAttestation(t, body.RoundID, body.Entry.EaPK)
	existing.BallotAttestation.Signatures[0].KeyID = "retired-key"
	dynamicConfig, staticConfig := configDocuments(t, map[string]votingconfig.RoundEntry{
		body.RoundID: existing,
	})

	_, _, _, err := mergeConfigPREntry(dynamicConfig, staticConfig, body.RoundID, body.Entry, body.PIRLayout)
	if err == nil || !strings.Contains(err.Error(), "sign --round-file") {
		t.Fatalf("want an error naming the re-attestation fix, got %v", err)
	}
}

func signedTestBallotAttestation(t *testing.T, roundID, eaPKB64 string) *votingconfig.BallotAttestation {
	t.Helper()
	eaPKBytes, err := votingconfig.DecodeBase64Fixed(eaPKB64, 32, "ea_pk")
	if err != nil {
		t.Fatal(err)
	}
	var eaPK [32]byte
	copy(eaPK[:], eaPKBytes)
	ballot := votingconfig.Ballot{
		Title: "Round",
		Proposals: []votingconfig.BallotProposal{{
			ID: 1, Title: "Question",
			Options: []votingconfig.BallotOption{{Index: 0, Label: "A"}, {Index: 1, Label: "B"}},
		}},
	}
	digest := ballot.Digest()
	sig, err := votingconfig.SignBallotAttestation(testEd25519PrivateKey(), roundID, eaPK, testConfigPIRLayout(), digest)
	if err != nil {
		t.Fatal(err)
	}
	return &votingconfig.BallotAttestation{
		BallotDigest: hex.EncodeToString(digest[:]),
		Signatures: []votingconfig.Signature{{
			KeyID: "valar-test", Alg: votingconfig.AlgEd25519, Sig: base64.StdEncoding.EncodeToString(sig),
		}},
	}
}

func TestMergeConfigPREntryEnforcesAStaticRequirementForBallotAttestation(t *testing.T) {
	t.Parallel()

	body := validCreateConfigPRRequest(t)
	dynamicConfig, staticConfig := configDocuments(t, nil)
	staticConfig = withRequiredBallotAttestation(t, staticConfig)

	_, _, _, err := mergeConfigPREntry(dynamicConfig, staticConfig, body.RoundID, body.Entry, body.PIRLayout)
	if err == nil || !strings.Contains(err.Error(), "requires a ballot_attestation") {
		t.Fatalf("want missing-attestation error, got %v", err)
	}

	body.Entry.BallotAttestation = signedTestBallotAttestation(t, body.RoundID, body.Entry.EaPK)
	if _, _, _, err := mergeConfigPREntry(dynamicConfig, staticConfig, body.RoundID, body.Entry, body.PIRLayout); err != nil {
		t.Fatalf("attested entry rejected: %v", err)
	}
}

func withRequiredBallotAttestation(t *testing.T, static []byte) []byte {
	t.Helper()
	var cfg votingconfig.StaticConfig
	if err := json.Unmarshal(static, &cfg); err != nil {
		t.Fatal(err)
	}
	cfg.RequireBallotAttestation = true
	out, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return out
}
