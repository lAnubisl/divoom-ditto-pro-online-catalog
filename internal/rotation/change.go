package rotation

// Change describes how a persisted settings update affects playback.
type Change uint8

const (
	SettingsChanged Change = iota
	Reschedule
	ManualTakeover
)
