package listen

// State values, reported to the controller as listen_state. The DataClient
// holds the same strings as its ListenStream/ListenLocal/ListenDegraded/
// ListenWaiting.
const (
	StateStream   = "stream"
	StateLocal    = "local"
	StateDegraded = "degraded"
	StateWaiting  = "waiting"
)

// Resolve decides what the device does with its wake stream.
//
// A device with no microphone (micErr says why) is DEGRADED whatever was
// asked: it can neither stream nor listen, and reporting either would be a
// statement about listening that is not true.
//
// Before the first config push (configured false) the device is WAITING: it
// has not been told how to listen, and the built-in default is the streaming
// mode, so acting on it sent audio nobody had asked for (an unmute in that
// window did). Nothing is sent and no turn is started until the push arrives.
//
// Private listening needs all three: the operator asked for on-device wake
// word (owwOnDevice=on), the controller understands sessions, and a scorer is
// loaded. The first two missing mean STREAM, which is what the device did
// before this existed and what an older controller depends on. The third
// missing means DEGRADED, never stream: a device asked to listen privately
// that cannot score must not quietly start sending its microphone instead.
// The button still works, and scorerErr says why to whoever looks.
func Resolve(micErr string, configured bool, onDevice bool, controllerHasSessions bool, scorerLoaded bool,
	scorerErr string) (state, reason string) {
	if micErr != "" {
		return StateDegraded, micErr
	}
	if !configured {
		return StateWaiting, "waiting for its settings"
	}
	if !onDevice || !controllerHasSessions {
		return StateStream, ""
	}
	if !scorerLoaded {
		if scorerErr == "" {
			scorerErr = "wake word runtime not loaded"
		}
		return StateDegraded, scorerErr
	}
	return StateLocal, ""
}
