package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"time"

	dbm "github.com/cosmos/cosmos-db"

	clienthelpers "cosmossdk.io/client/v2/helpers"
	"cosmossdk.io/depinject"
	"cosmossdk.io/log"
	storetypes "cosmossdk.io/store/types"
	upgradekeeper "cosmossdk.io/x/upgrade/keeper"
	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"

	"github.com/cosmos/cosmos-sdk/baseapp"
	"github.com/cosmos/cosmos-sdk/client"
	"github.com/cosmos/cosmos-sdk/codec"
	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	"github.com/cosmos/cosmos-sdk/runtime"
	"github.com/cosmos/cosmos-sdk/server"
	"github.com/cosmos/cosmos-sdk/server/api"
	"github.com/cosmos/cosmos-sdk/server/config"
	servertypes "github.com/cosmos/cosmos-sdk/server/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/module"
	authkeeper "github.com/cosmos/cosmos-sdk/x/auth/keeper"
	bankkeeper "github.com/cosmos/cosmos-sdk/x/bank/keeper"
	consensuskeeper "github.com/cosmos/cosmos-sdk/x/consensus/keeper"
	slashingkeeper "github.com/cosmos/cosmos-sdk/x/slashing/keeper"
	stakingkeeper "github.com/cosmos/cosmos-sdk/x/staking/keeper"

	"github.com/cosmos/cosmos-sdk/x/auth/ante"

	voteapi "github.com/valargroup/vote-sdk/api"
	"github.com/valargroup/vote-sdk/internal/admin"
	"github.com/valargroup/vote-sdk/internal/helper"
	"github.com/valargroup/vote-sdk/internal/ui"
	votekeeper "github.com/valargroup/vote-sdk/x/vote/keeper"
)

// DefaultNodeHome is the default home directory for the svoted daemon.
var DefaultNodeHome string

var (
	_ runtime.AppI            = (*SvoteApp)(nil)
	_ servertypes.Application = (*SvoteApp)(nil)
)

const (
	helperMaxBlockStaleness  = 3 * time.Minute
	helperStatusQueryTimeout = 3 * time.Second
)

// SvoteApp extends an ABCI application for the Shielded-Vote chain.
// Built from a stripped-down Cosmos SDK simapp with only the minimal
// modules needed for block production (auth, bank, staking, slashing,
// consensus, genutil).
type SvoteApp struct {
	*runtime.App
	legacyAmino       *codec.LegacyAmino
	appCodec          codec.Codec
	txConfig          client.TxConfig
	interfaceRegistry codectypes.InterfaceRegistry

	// Keepers for the minimal module set.
	AccountKeeper         authkeeper.AccountKeeper
	BankKeeper            bankkeeper.BaseKeeper
	StakingKeeper         *stakingkeeper.Keeper
	SlashingKeeper        slashingkeeper.Keeper
	ConsensusParamsKeeper consensuskeeper.Keeper

	// Vote module keeper.
	VoteKeeper    *votekeeper.Keeper
	UpgradeKeeper *upgradekeeper.Keeper

	// CometBFT RPC endpoint for the vote API handler (read from app.toml vote.comet_rpc).
	cometRPC string

	// Helper server (set externally by PostSetup, may be nil).
	helperRef atomic.Pointer[helper.Helper]

	// checkTxBlockTimeReady is published by Commit after BaseApp rebuilds its
	// CheckTx state with the latest consensus header.
	checkTxBlockTimeReady atomic.Bool
	checkTxBlockHeight    atomic.Int64

	// Admin server (set externally by PostSetup, may be nil).
	adminRef atomic.Pointer[admin.Admin]

	// UI dist path (set externally by PostSetup; empty = UI disabled).
	uiDistPath string

	// Crypto verifier cache readiness.
	cryptoWarmup cryptoWarmupState
}

func init() {
	var err error
	DefaultNodeHome, err = clienthelpers.GetNodeHomeDirectory(".svoted")
	if err != nil {
		panic(err)
	}
}

// NewSvoteApp returns a reference to an initialized SvoteApp.
func NewSvoteApp(
	logger log.Logger,
	db dbm.DB,
	traceStore io.Writer,
	loadLatest bool,
	appOpts servertypes.AppOptions,
	baseAppOptions ...func(*baseapp.BaseApp),
) *SvoteApp {
	var (
		app        = &SvoteApp{}
		appBuilder *runtime.AppBuilder

		// Merge the AppConfig and runtime configuration.
		appConfig = depinject.Configs(
			AppConfig,
			depinject.Supply(
				appOpts,
				logger,
			),
		)
	)

	if err := depinject.Inject(appConfig,
		&appBuilder,
		&app.appCodec,
		&app.legacyAmino,
		&app.txConfig,
		&app.interfaceRegistry,
		&app.AccountKeeper,
		&app.BankKeeper,
		&app.StakingKeeper,
		&app.SlashingKeeper,
		&app.ConsensusParamsKeeper,
		&app.VoteKeeper,
		&app.UpgradeKeeper,
	); err != nil {
		panic(err)
	}

	app.App = appBuilder.Build(db, traceStore, baseAppOptions...)
	app.SetPrepareCheckStater(func(ctx sdk.Context) {
		if ctx.BlockTime().Unix() < 0 {
			app.checkTxBlockHeight.Store(0)
			app.checkTxBlockTimeReady.Store(false)
			return
		}
		app.checkTxBlockHeight.Store(ctx.BlockHeight())
		app.checkTxBlockTimeReady.Store(true)
	})

	// Install custom TxDecoder that handles both vote wire format
	// ([tag || protobuf_msg]) and standard Cosmos Tx encoding.
	standardDecoder := app.TxConfig().TxDecoder()
	app.SetTxDecoder(CustomTxDecoder(standardDecoder))

	// Register streaming services.
	if err := app.RegisterStreamingServices(appOpts, app.kvStoreKeys()); err != nil {
		panic(err)
	}

	// Set a dual-mode ante handler:
	// - Vote txs (VoteTxWrapper): custom ZKP/RedPallas validation
	// - Standard Cosmos txs: standard SDK ante chain (sig verify, fees)
	app.setAnteHandler(app.txConfig)

	// Read config paths for auto-injection handlers.
	// Expand environment variables (e.g. $HOME) in paths from app.toml.
	eaSkPathRaw, _ := appOpts.Get("vote.ea_sk_path").(string)
	eaSkPath := os.ExpandEnv(eaSkPathRaw)
	pallasSkPathRaw, _ := appOpts.Get("vote.pallas_sk_path").(string)
	pallasSkPath := os.ExpandEnv(pallasSkPathRaw)
	p521SkPathRaw, _ := appOpts.Get("vote.p521_sk_path").(string)
	p521SkPath := p521SkPathOrDefault(os.ExpandEnv(p521SkPathRaw), pallasSkPath)
	app.cometRPC, _ = appOpts.Get("vote.comet_rpc").(string)
	logger.Info("Auto-injection config",
		"vote.ea_sk_path", eaSkPath,
		"vote.pallas_sk_path", pallasSkPath,
		"vote.p521_sk_path", p521SkPath,
		"vote.comet_rpc", app.cometRPC)

	// Derive ceremony data directory from legacy ea_sk_path.
	ceremonyDir := ceremonyDirFromPath(eaSkPath)

	// Install composed PrepareProposal handler:
	// 1. DKG contribution injection: each validator contributes to Joint-Feldman DKG
	// 2. Ceremony ack injection: auto-ack when ceremony is DEALT (DKG or dealer path)
	// 3. Threshold partial decryption: submit D_i = share * C1 when TALLYING (threshold mode)
	// 4. Tally injection: Lagrange-combine partials (threshold) or decrypt directly (legacy)
	ceremonyDKGHandler := CeremonyDKGContributionPrepareProposalHandler(
		app.VoteKeeper,
		app.StakingKeeper,
		pallasSkPath,
		ceremonyDir,
		logger,
	)
	ceremonyAckHandler := CeremonyAckPrepareProposalHandler(
		app.VoteKeeper,
		app.StakingKeeper,
		pallasSkPath,
		p521SkPath,
		ceremonyDir,
		logger,
	)
	partialDecryptHandler := PartialDecryptPrepareProposalInjector(
		app.VoteKeeper,
		app.StakingKeeper,
		ceremonyDir,
		logger,
	)
	tallyHandler := TallyPrepareProposalHandler(
		app.VoteKeeper,
		app.StakingKeeper,
		ceremonyDir,
		logger,
	)
	app.SetPrepareProposal(ComposedPrepareProposalHandler(
		ceremonyDKGHandler,
		ceremonyAckHandler,
		partialDecryptHandler,
		tallyHandler,
		logger,
	))

	// Install ProcessProposal handler that validates injected ack and tally txs.
	app.SetProcessProposal(ProcessProposalHandler(
		app.VoteKeeper,
		logger,
	))

	app.RegisterUpgradeHandlers()

	if err := app.Load(loadLatest); err != nil {
		panic(err)
	}

	return app
}

// setAnteHandler wires up the dual-mode ante handler chain.
//   - Vote transactions (VoteTxWrapper): ZKP/RedPallas validation with infinite gas
//   - Standard Cosmos transactions: standard SDK ante chain (sig verify, fees, etc.)
func (app *SvoteApp) setAnteHandler(txConfig client.TxConfig) {
	cryptoOpts := ProductionOpts()
	anteHandler, err := NewDualAnteHandler(DualAnteHandlerOptions{
		HandlerOptions: ante.HandlerOptions{
			AccountKeeper:   app.AccountKeeper,
			BankKeeper:      app.BankKeeper,
			SignModeHandler: txConfig.SignModeHandler(),
			SigGasConsumer:  ante.DefaultSigVerificationGasConsumer,
		},
		VoteKeeper:           app.VoteKeeper,
		SigVerifier:          cryptoOpts.SigVerifier,
		ZKPVerifier:          cryptoOpts.ZKPVerifier,
		LocalCommittedHeight: app.LastBlockHeight,
	})
	if err != nil {
		panic(err)
	}

	app.SetAnteHandler(anteHandler)
}

// LegacyAmino returns the app's amino codec.
func (app *SvoteApp) LegacyAmino() *codec.LegacyAmino {
	return app.legacyAmino
}

// AppCodec returns the app's codec.
func (app *SvoteApp) AppCodec() codec.Codec {
	return app.appCodec
}

// InterfaceRegistry returns the app's InterfaceRegistry.
func (app *SvoteApp) InterfaceRegistry() codectypes.InterfaceRegistry {
	return app.interfaceRegistry
}

// TxConfig returns the app's TxConfig.
func (app *SvoteApp) TxConfig() client.TxConfig {
	return app.txConfig
}

// CheckTxBlockTimeReady reports whether Commit has initialized BaseApp's
// CheckTx state with a non-negative consensus block time for this process.
func (app *SvoteApp) CheckTxBlockTimeReady() bool {
	return app.checkTxBlockTimeReady.Load()
}

// CheckTxBlockHeight returns the latest block height published by Commit, or
// zero before the first post-restart block.
func (app *SvoteApp) CheckTxBlockHeight() uint64 {
	height := app.checkTxBlockHeight.Load()
	if height < 0 {
		return 0
	}
	return uint64(height)
}

// GetKey returns the KVStoreKey for the provided store key.
func (app *SvoteApp) GetKey(storeKey string) *storetypes.KVStoreKey {
	sk := app.UnsafeFindStoreKey(storeKey)
	kvStoreKey, ok := sk.(*storetypes.KVStoreKey)
	if !ok {
		return nil
	}
	return kvStoreKey
}

// kvStoreKeys returns all the app's KV store keys.
func (app *SvoteApp) kvStoreKeys() map[string]*storetypes.KVStoreKey {
	keys := make(map[string]*storetypes.KVStoreKey)
	for _, k := range app.GetStoreKeys() {
		if kv, ok := k.(*storetypes.KVStoreKey); ok {
			keys[kv.Name()] = kv
		}
	}
	return keys
}

// LoadHeight loads a particular height.
func (app *SvoteApp) LoadHeight(height int64) error {
	return app.LoadVersion(height)
}

// ValidatorValoperExists returns true if the staking module has a validator
// record for the given valoper bech32 address, regardless of bond status.
func (app *SvoteApp) ValidatorValoperExists(valoper string) bool {
	valAddr, err := sdk.ValAddressFromBech32(valoper)
	if err != nil {
		return false
	}
	ctx := app.NewUncachedContext(false, cmtproto.Header{Height: app.LastBlockHeight()})
	_, err = app.StakingKeeper.GetValidator(ctx, valAddr)
	return err == nil
}

// IsVoteManager returns true if the given account address is currently in the
// vote-manager set.
func (app *SvoteApp) IsVoteManager(address string) bool {
	ctx := app.NewUncachedContext(false, cmtproto.Header{Height: app.LastBlockHeight()})
	ok, err := app.VoteKeeper.IsVoteManager(ctx, address)
	return err == nil && ok
}

// SimulationManager implements the SimulationApp interface (required by runtime.AppI).
// We don't use simulation, so this returns nil.
func (app *SvoteApp) SimulationManager() *module.SimulationManager {
	return nil
}

// RegisterAPIRoutes registers all application module routes with the provided API server.
func (app *SvoteApp) RegisterAPIRoutes(apiSvr *api.Server, apiConfig config.APIConfig) {
	app.App.RegisterAPIRoutes(apiSvr, apiConfig)
	// Cosmos SDK appends its own /metrics route after RegisterAPIRoutes returns.
	// Gorilla/mux selects this earlier route, and its DefaultGatherer contains
	// both our collectors and the SDK's HashiCorp Prometheus sink.
	helper.RegisterMetricsRoute(apiSvr.Router)

	// Register vote module REST endpoints (tx submission + queries).
	// Use the CometBFT RPC address from app.toml [vote] section so it
	// works regardless of port offsets (e.g. multi-validator local setups).
	cometRPC := app.cometRPC
	if cometRPC == "" {
		cometRPC = "http://localhost:26657"
	} else if strings.HasPrefix(cometRPC, "tcp://") {
		cometRPC = "http://" + strings.TrimPrefix(cometRPC, "tcp://")
	}
	voteHandler := voteapi.NewHandler(voteapi.HandlerConfig{
		CometRPCEndpoint: cometRPC,
		Snapshot: voteapi.SnapshotConfig{
			PIRServiceURLResolver: app.resolveAdminPIRServiceURL,
			LightwalletdURLs:      voteapi.ParseLightwalletdURLs(os.Getenv("SVOTE_LWD_URLS")),
			ZcashNetwork:          os.Getenv("SVOTE_ZCASH_NETWORK"),
		},
		CryptoReadiness:          app.CryptoWarmupStatus,
		DelegationKeyFingerprint: delegationKeyFingerprint,
	})
	voteHandler.RegisterTxRoutes(apiSvr.Router)
	voteHandler.RegisterQueryRoutes(apiSvr.Router, apiSvr.ClientCtx)

	// Register helper routes unconditionally; handler resolves the backing store
	// at request time, so routes are mounted even before PostSetup initializes
	// the helper runtime.
	helper.RegisterRoutesWithValidationGetters(apiSvr.Router, func() *helper.ShareStore {
		h := app.GetHelper()
		if h == nil {
			return nil
		}
		return h.Store
	}, func() string {
		h := app.GetHelper()
		if h == nil {
			return ""
		}
		return h.APIToken
	}, func() bool {
		h := app.GetHelper()
		if h == nil {
			return false
		}
		return h.ExposeQueueStatus
	}, func() bool {
		h := app.GetHelper()
		if h == nil {
			return false
		}
		return h.ExposeQueueSummary
	}, func() bool {
		return app.HelperNodeReady()
	}, func() helper.TreeReader {
		h := app.GetHelper()
		if h == nil {
			return nil
		}
		return h.Tree()
	}, func() helper.VCHashFunc {
		h := app.GetHelper()
		if h == nil {
			return nil
		}
		return h.VCHash
	}, func() helper.ShareNullifierChecker {
		h := app.GetHelper()
		if h == nil {
			return nil
		}
		return h.ShareNullifierChecker
	}, func() helper.RoundStatusChecker {
		h := app.GetHelper()
		if h == nil {
			return nil
		}
		return h.RoundStatus
	}, func() helper.SharePayloadValidator {
		h := app.GetHelper()
		if h == nil {
			return nil
		}
		return h.PayloadValidator
	}, func() helper.ShareChoiceValidator {
		h := app.GetHelper()
		if h == nil {
			return nil
		}
		return h.ChoiceValidator
	}, func() *helper.Suite1Deps {
		h := app.GetHelper()
		if h == nil {
			return nil
		}
		return h.Suite1
	}, app.Logger().With("module", "helper"))

	// Register admin server routes (voting-config proxy from GitHub Pages CDN).
	admin.RegisterRoutes(apiSvr.Router, func() *admin.Admin {
		return app.GetAdmin()
	}, app.Logger().With("module", "admin"))

	// Register UI runtime config (resolves SVOTE_UI_MODE; default "prod" hides
	// developer-only widgets so an unset env var can never leak them in prod).
	admin.RegisterUIConfigRoutes(apiSvr.Router, app.Logger().With("module", "admin"))

	// Register swagger API.
	if err := server.RegisterSwaggerAPI(apiSvr.ClientCtx, apiSvr.Router, apiConfig.Swagger); err != nil {
		panic(err)
	}

	// Register UI static file server (must be last — catch-all PathPrefix("/")).
	// Uses a getter so routes work even though PostSetup sets the dist path
	// after RegisterAPIRoutes runs.
	ui.RegisterRoutes(apiSvr.Router, func() string {
		return app.uiDistPath
	}, app.Logger().With("module", "ui"))
}

func (app *SvoteApp) resolveAdminPIRServiceURL(_ context.Context) (string, error) {
	a := app.GetAdmin()
	if a == nil {
		return "", fmt.Errorf("admin server not initialized")
	}
	cfg, err := a.GetVotingConfig()
	if err != nil {
		return "", fmt.Errorf("voting-config: %w", err)
	}
	if cfg == nil || len(cfg.PIRServers) == 0 || strings.TrimSpace(cfg.PIRServers[0].URL) == "" {
		return "", fmt.Errorf("voting-config has no pir_endpoints")
	}
	return cfg.PIRServers[0].URL, nil
}

// HelperNodeReady reports whether the local Comet node is caught up and has a
// recent block. Helper ingress and queued processing both fail closed on this
// check so stale chain state cannot accept or submit shares.
func (app *SvoteApp) HelperNodeReady() bool {
	ready, err := app.localNodeReadyForHelper(helperMaxBlockStaleness)
	if err != nil {
		app.Logger().Warn("helper unavailable: local Comet status check failed", "error", err)
		return false
	}
	return ready
}

func (app *SvoteApp) localNodeReadyForHelper(maxStaleness time.Duration) (bool, error) {
	cometRPC := app.cometRPC
	if cometRPC == "" {
		cometRPC = "http://localhost:26657"
	} else if strings.HasPrefix(cometRPC, "tcp://") {
		cometRPC = "http://" + strings.TrimPrefix(cometRPC, "tcp://")
	}

	statusURL := strings.TrimRight(cometRPC, "/") + "/status"
	ctx, cancel := context.WithTimeout(context.Background(), helperStatusQueryTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, statusURL, nil)
	if err != nil {
		return false, fmt.Errorf("create status request: %w", err)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return false, fmt.Errorf("query status: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false, fmt.Errorf("status returned HTTP %d", resp.StatusCode)
	}

	var statusResp struct {
		Result struct {
			SyncInfo struct {
				LatestBlockTime string `json:"latest_block_time"`
				CatchingUp      bool   `json:"catching_up"`
			} `json:"sync_info"`
		} `json:"result"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&statusResp); err != nil {
		return false, fmt.Errorf("decode status response: %w", err)
	}
	if statusResp.Result.SyncInfo.LatestBlockTime == "" {
		return false, fmt.Errorf("status missing latest_block_time")
	}

	latestBlockTime, err := time.Parse(time.RFC3339Nano, statusResp.Result.SyncInfo.LatestBlockTime)
	if err != nil {
		return false, fmt.Errorf("parse latest_block_time: %w", err)
	}

	return !statusResp.Result.SyncInfo.CatchingUp && time.Since(latestBlockTime) <= maxStaleness, nil
}

// SetHelper publishes the helper instance for concurrent readers.
func (app *SvoteApp) SetHelper(h *helper.Helper) {
	app.helperRef.Store(h)
}

// GetHelper returns the currently published helper instance.
func (app *SvoteApp) GetHelper() *helper.Helper {
	return app.helperRef.Load()
}

// SetAdmin publishes the admin instance for concurrent readers.
func (app *SvoteApp) SetAdmin(a *admin.Admin) {
	app.adminRef.Store(a)
}

// GetAdmin returns the currently published admin instance.
func (app *SvoteApp) GetAdmin() *admin.Admin {
	return app.adminRef.Load()
}

// SetUIDistPath sets the path to the built UI dist directory.
func (app *SvoteApp) SetUIDistPath(path string) {
	app.uiDistPath = path
}
