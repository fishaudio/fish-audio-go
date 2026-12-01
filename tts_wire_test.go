package fishaudio

import (
	"encoding/json"
	"testing"

	"github.com/vmihailenco/msgpack/v5"
)

// The comments on TTSConfig.OpusBitrate and ChunkLength say a zero value is not
// sent, so the API applies its own default. Check both encodings the SDK uses:
// JSON over HTTP and MessagePack over the WebSocket.
func TestTTSRequest_ZeroOpusBitrateAndChunkLengthAreNotSent(t *testing.T) {
	for _, tc := range []struct {
		name   string
		config TTSConfig
		want   map[string]any // field -> value; nil value means absent
	}{
		{"zero", TTSConfig{}, map[string]any{"opus_bitrate": nil, "chunk_length": nil}},
		{"set", TTSConfig{OpusBitrate: -1000, ChunkLength: 300}, map[string]any{"opus_bitrate": int64(-1000), "chunk_length": int64(300)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config := tc.config
			req := NewClient(WithAPIKey("k")).TTS.buildRequest(&StreamParams{Text: "Hi", Config: &config})

			jsonBytes, err := json.Marshal(req)
			if err != nil {
				t.Fatal(err)
			}
			var fromJSON map[string]any
			if err := json.Unmarshal(jsonBytes, &fromJSON); err != nil {
				t.Fatal(err)
			}
			msgpackBytes, err := msgpack.Marshal(req)
			if err != nil {
				t.Fatal(err)
			}
			var fromMsgpack map[string]any
			if err := msgpack.Unmarshal(msgpackBytes, &fromMsgpack); err != nil {
				t.Fatal(err)
			}

			for field, want := range tc.want {
				for encoding, got := range map[string]map[string]any{"JSON": fromJSON, "MessagePack": fromMsgpack} {
					value, present := got[field]
					switch {
					case want == nil && present:
						t.Errorf("%s: %s = %v, want it absent", encoding, field, value)
					case want != nil && !present:
						t.Errorf("%s: %s absent, want %v", encoding, field, want)
					case want != nil && toInt64(value) != want:
						t.Errorf("%s: %s = %v, want %v", encoding, field, value, want)
					}
				}
			}
		})
	}
}

func toInt64(v any) any {
	switch n := v.(type) {
	case float64:
		return int64(n)
	case int8:
		return int64(n)
	case int16:
		return int64(n)
	case int32:
		return int64(n)
	case int64:
		return n
	case uint8:
		return int64(n)
	case uint16:
		return int64(n)
	}
	return v
}
