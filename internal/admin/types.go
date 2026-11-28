// Package admin proxies canonical voting config and exposes HTTP endpoints for
// validator join and proxy delegate registration (pending queues in SQLite).
package admin

import "time"

// PendingRegistrationTTL is how long an operator remains in the pending join
// queue, or a delegate in the pending delegate queue, before the row expires
// (SQLite; not configurable).
const PendingRegistrationTTL = 7 * 24 * time.Hour

// PendingEvictionSweepInterval is how often expired pending_registrations and
// pending_delegates rows are deleted (not configurable).
const PendingEvictionSweepInterval = time.Hour

// VotingConfigRefreshInterval is how often the admin re-fetches static
// voting-config from ConfigURL and follows it to the dynamic config, so the
// cached GET /api/voting-config response stays warm.
// Not configurable — the CDN is small, this is purely a freshness window.
const VotingConfigRefreshInterval = time.Minute

// Config holds the admin server configuration, read from app.toml [admin].
type Config struct {
	// Disable turns off the admin server entirely.
	Disable bool `mapstructure:"disable"`

	// ConfigURL is the voting-config base or static-config URL. The admin
	// fetches static-voting-config.json, follows dynamic_config_url for
	// GET /api/voting-config, and uses the same base for config PR automation.
	// Override for staging mirrors or fork testing.
	ConfigURL string `mapstructure:"config_url"`

	// DBPath is the SQLite path for pending validator registrations.
	// Default: $HOME/.svoted/admin.db (resolved in New).
	DBPath string `mapstructure:"db_path"`

	// ConfigPRGitHubToken enables backend-assisted PR creation for
	// dynamic-voting-config.json. It is populated from
	// SVOTE_CONFIG_PR_GITHUB_TOKEN so the token is not written to app.toml.
	ConfigPRGitHubToken string
}

// DefaultConfig returns the default admin configuration.
func DefaultConfig() Config {
	return Config{
		Disable:   true,
		ConfigURL: "https://voting.valargroup.dev/prod/",
	}
}

// ServiceEntry is the wire format for a server in the voting-config response.
type ServiceEntry struct {
	URL             string `json:"url"`
	Label           string `json:"label"`
	OperatorAddress string `json:"operator_address,omitempty"`
}

// VotingConfig is the wire format returned by GET /api/voting-config.
type VotingConfig struct {
	Version     int            `json:"version"`
	VoteServers []ServiceEntry `json:"vote_servers"`
	PIRServers  []ServiceEntry `json:"pir_endpoints"`
	// SnapshotHeight is the canonical Orchard nullifier-tree snapshot height
	// for the current voting round. PIR servers must serve this exact height,
	// and the admin UI auto-populates round drafts from it.
	SnapshotHeight *uint64 `json:"snapshot_height,omitempty"`
}

// PendingRegistration is a row in pending_registrations and the API shape for
// GET /api/pending-validators.
type PendingRegistration struct {
	OperatorAddress string `json:"operator_address"`
	URL             string `json:"url"`
	Moniker         string `json:"moniker"`
	RequestedAt     int64  `json:"requested_at"`
	ExpiresAt       int64  `json:"expires_at"`
}

// PendingDelegate is a row in pending_delegates and the API shape for
// GET /api/pending-delegates: a delegate's signed request for coordinators
// to register it (proxy delegation contracts-v1, revised registration).
type PendingDelegate struct {
	Address     string `json:"address"`
	Handle      string `json:"handle"`
	ProofURL    string `json:"proof_url"`
	ProofID     string `json:"proof_id"`
	RequestedAt int64  `json:"requested_at"`
	ExpiresAt   int64  `json:"expires_at"`
}
