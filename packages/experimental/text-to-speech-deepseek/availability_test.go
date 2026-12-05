// Port of DSH packages/experimental/text-to-speech-deepseek/tests/availability.spec.ts:
// publication order and shutdown of the credential-derived availability.

package texttospeechdeepseek

import (
	"errors"
	"sync/atomic"
	"testing"

	texttospeech "github.com/zeokeel/zeokeel/packages/experimental/text-to-speech"
)

type inspection struct {
	state texttospeech.SynthesisAvailability
	err   error
}

func TestStartsUnavailablePublishesEachInspectionAndReportsAFailedInspection(t *testing.T) {
	results := []inspection{
		{state: texttospeech.Ready()},
		{err: errors.New("keychain locked")},
		{err: errors.New("offline")},
	}
	availability := NewCredentialAvailability(func() (texttospeech.SynthesisAvailability, error) {
		next := results[0]
		results = results[1:]
		return next.state, next.err
	})
	var notified atomic.Int32
	unsubscribe := availability.Subscribe(func() { notified.Add(1) })
	if got := availability.Snapshot(); got != texttospeech.Unavailable(texttospeech.ReasonSignInRequired) {
		t.Fatal(got)
	}
	availability.Refresh()
	if got := availability.Snapshot(); got != texttospeech.Ready() {
		t.Fatal(got)
	}
	availability.Refresh()
	if got := availability.Snapshot(); got != texttospeech.Failed("keychain locked") {
		t.Fatal(got)
	}
	availability.Refresh()
	if got := availability.Snapshot(); got != texttospeech.Failed("offline") {
		t.Fatal(got)
	}
	if notified.Load() != 3 {
		t.Fatal(notified.Load())
	}
	unsubscribe()
}

func TestDiscardsAReplacedInspectionAndPublishesNothingOnceStopped(t *testing.T) {
	first := make(chan inspection)
	started := make(chan struct{})
	pending := []func() (texttospeech.SynthesisAvailability, error){
		func() (texttospeech.SynthesisAvailability, error) {
			close(started)
			result := <-first
			return result.state, result.err
		},
		func() (texttospeech.SynthesisAvailability, error) { return texttospeech.Ready(), nil },
		func() (texttospeech.SynthesisAvailability, error) { return texttospeech.Failed("late"), nil },
	}
	var calls atomic.Int32
	availability := NewCredentialAvailability(func() (texttospeech.SynthesisAvailability, error) {
		return pending[calls.Add(1)-1]()
	})
	var notified atomic.Int32
	availability.Subscribe(func() { notified.Add(1) })
	stale := make(chan struct{})
	go func() {
		availability.Refresh()
		close(stale)
	}()
	<-started
	availability.Refresh()
	first <- inspection{state: texttospeech.Failed("stale")}
	<-stale
	if got := availability.Snapshot(); got != texttospeech.Ready() {
		t.Fatal(got)
	}
	availability.Stop()
	availability.Refresh()
	if got := availability.Snapshot(); got != texttospeech.Ready() {
		t.Fatal(got)
	}
	if notified.Load() != 1 {
		t.Fatal(notified.Load())
	}
}
