package speaker

// withMediaStopped runs open with Android's `media` service stopped, then
// starts it again whether or not open worked.
//
// Stopped, because mediaserver takes the speaker PCM when a plug is in at boot
// and our open would park behind it forever (#80). Started again, because
// nothing else does: init leaves a stopped service off, and Android's
// AudioService then blocks in setParameters the next time the screen turns on
// or off (an action button press does it), until the watchdog kills
// system_server about 60s later and takes WiFi down with it (VVV, FireOS 5,
// 2026-12-24). On emOS there is no such service and run fails harmlessly.
func withMediaStopped(run func(action string), open func() error) error {
	run("stop")
	defer run("start")
	return open()
}
