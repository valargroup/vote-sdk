package app

import (
	"context"
	"fmt"

	upgradetypes "cosmossdk.io/x/upgrade/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/module"
)

// V180UpgradeName activates suite 1, the P-521 tally
// (docs/suite1-p521-tally.md, Cutover).
const V180UpgradeName = "v1.8.0"

// registerV180Upgrade sets the suite 1 activation height to the upgrade
// height, so every round whose creation executes from then on must be suite
// 1. The plan schedules it in the gap between rounds: no round is open and
// none is created until validators register P-521 keys. Existing rounds and
// stores are kept, and suite 0 rounds still verify and tally as before.
func (app *SvoteApp) registerV180Upgrade() {
	app.UpgradeKeeper.SetUpgradeHandler(
		V180UpgradeName,
		func(ctx context.Context, plan upgradetypes.Plan, vm module.VersionMap) (module.VersionMap, error) {
			kvStore := app.VoteKeeper.OpenKVStore(ctx)
			if err := app.VoteKeeper.SetSuite1ActivationHeight(kvStore, uint64(plan.Height)); err != nil {
				return nil, fmt.Errorf("set suite 1 activation height: %w", err)
			}
			sdk.UnwrapSDKContext(ctx).Logger().Info("suite 1 (P-521 tally) active", "height", plan.Height)
			return vm, nil
		},
	)
}
