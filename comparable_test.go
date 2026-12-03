package fishaudio

import (
	"reflect"
	"testing"
)

// TranscribeParams must stay comparable: callers may compare it with == or
// use it as a map key. A slice or map field breaks their build.
var _ = TranscribeParams{} == TranscribeParams{}

// Whether each exported params and options type is comparable. Adding a
// slice, map or func field to a comparable type breaks callers that use ==
// or map keys, so a change here must be deliberate. The types marked false
// already held a slice, map or func before this test was written.
func TestParamsComparability(t *testing.T) {
	types := []struct {
		value      any
		comparable bool
	}{
		{TranscribeParams{}, true},
		{ASRProOptions{}, false}, // held by pointer in TranscribeParams
		{ASRRealtimeParams{}, true},
		{ASRConfigureParams{}, false},
		{ASRResults{}, true},
		{ASRTurnDetection{}, true},
		{ASRContext{}, false},
		{ASRContextItem{}, true},
		{ConvertParams{}, false},
		{StreamParams{}, false},
		{TTSConfig{}, false},
		{Prosody{}, true},
		{ReferenceAudio{}, false},
		{GetCreditsParams{}, true},
		{ListVoicesParams{}, false},
		{CreateVoiceParams{}, false},
		{UpdateVoiceParams{}, false},
		{RequestOptions{}, false},
		{WebSocketOptions{}, false},
	}
	for _, tt := range types {
		typ := reflect.TypeOf(tt.value)
		if got := typ.Comparable(); got != tt.comparable {
			t.Errorf("%s comparable = %v, want %v", typ.Name(), got, tt.comparable)
		}
	}
}
