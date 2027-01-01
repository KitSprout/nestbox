package manifest

// Service is an extension's background service: nestbox's keeper runs Run
// all the time, and starts it again when it ends.
type Service struct {
	Run []string `json:"run"`
	// Channel is ChannelStdio where it exchanges envelopes on its standard
	// input and output, "" where it does not; Window is how many items it may
	// have at once then.
	Channel string `json:"channel,omitempty"`
	Window  int    `json:"window,omitempty"`
	// Without is what does not work while it is off, in one line.
	Without string `json:"without,omitempty"`
}
