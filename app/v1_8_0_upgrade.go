package app

// V180UpgradeName coordinates acceptance of TX1 effects version 2, which
// pays the voting hotkey 1 zatoshi so Ledger can review the delegation.
const V180UpgradeName = "v1.8.0"

// registerV180Upgrade coordinates the new delegation sighash rule. Version 1
// delegations stay valid, and existing rounds and stores are preserved.
func (app *SvoteApp) registerV180Upgrade() {
	app.registerNoopUpgrade(V180UpgradeName)
}
