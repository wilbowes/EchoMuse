package speaker

import (
	"errors"
	"reflect"
	"testing"
)

// Android restarts itself when `media` is left stopped, so it must come back
// after the speaker is held, and also when the speaker could not be opened.
func TestMediaComesBackAfterTheSpeakerOpens(t *testing.T) {
	for _, want := range []error{nil, errors.New("no speaker")} {
		var did []string
		err := withMediaStopped(
			func(action string) { did = append(did, action) },
			func() error { did = append(did, "open"); return want })
		if err != want {
			t.Fatalf("err = %v, want %v", err, want)
		}
		if exp := []string{"stop", "open", "start"}; !reflect.DeepEqual(did, exp) {
			t.Fatalf("open error %v: did %v, want %v", want, did, exp)
		}
	}
}
