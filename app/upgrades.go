package app

import (
	"context"

	upgradetypes "cosmossdk.io/x/upgrade/types"
	"github.com/cosmos/cosmos-sdk/types/module"

	"github.com/valargroup/vote-sdk/internal/saplingclose"
)

// RegisterUpgradeHandlers is the single place to register named x/upgrade
// handlers for future mainnet state-breaking releases. It is called before
// app.Load so future handlers can also install an UpgradeStoreLoader from the
// dumped upgrade-info file when stores are added, renamed, or deleted.
func (app *SvoteApp) RegisterUpgradeHandlers() {
	// Future mainnet upgrades should be registered here. Testnet repair
	// handlers should live in their own files with clear chain ID guards.
	app.registerV1Upgrade()
	app.registerIronwoodUpgrade()
	app.registerV120Upgrade()
	app.registerV130Upgrade()
	app.registerV131Upgrade()
	app.registerV140Upgrade()
	app.registerV150Upgrade()
	app.registerV160Upgrade()
	app.registerV170Upgrade()
	app.registerV180Upgrade()
	// The completed plan itself activates the cutoff. No round data is rewritten.
	app.registerNoopUpgrade(saplingclose.Plan)
	app.registerStageVoteFundingMigrationUpgrade()
	app.registerIsolatedRehearsalUpgrade()
}

// registerNoopUpgrade registers a coordinated binary cutover with no store migration.
func (app *SvoteApp) registerNoopUpgrade(name string) {
	app.UpgradeKeeper.SetUpgradeHandler(
		name,
		func(_ context.Context, _ upgradetypes.Plan, vm module.VersionMap) (module.VersionMap, error) {
			return vm, nil
		},
	)
}
