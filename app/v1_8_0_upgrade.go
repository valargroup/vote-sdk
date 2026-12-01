package app

// V180UpgradeName coordinates activation of proxy delegation.
const V180UpgradeName = "v1.8.0"

// registerV180Upgrade registers the proxy delegation cutover. The proxy
// stores read absent values as fixed defaults (contracts-v1 §9), so no store
// migration is required.
func (app *SvoteApp) registerV180Upgrade() {
	app.registerNoopUpgrade(V180UpgradeName)
}
