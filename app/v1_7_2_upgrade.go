package app

// V172UpgradeName coordinates acceptance of TX1 effects version 2, which
// pays the voting hotkey 1 zatoshi so Ledger can review the delegation.
const V172UpgradeName = "v1.7.2"

// registerV172Upgrade coordinates the new delegation sighash rule. Version 1
// delegations stay valid, and existing rounds and stores are preserved.
func (app *SvoteApp) registerV172Upgrade() {
	app.registerNoopUpgrade(V172UpgradeName)
}
