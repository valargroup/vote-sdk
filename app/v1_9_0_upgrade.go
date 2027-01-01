package app

// V190UpgradeName coordinates the switch to the delegation verifying key
// that allows TX1 and voting notes to use different receivers.
const V190UpgradeName = "v1.9.0"

// Existing rounds and stores need no migration. Validators must run the
// new binary at the scheduled height because the two keys reject each
// other's proofs.
func (app *SvoteApp) registerV190Upgrade() {
	app.registerNoopUpgrade(V190UpgradeName)
}
