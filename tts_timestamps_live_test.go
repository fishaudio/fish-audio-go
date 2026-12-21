package fishaudio

import (
	"context"
	"encoding/binary"
	"math"
	"os"
	"reflect"
	"testing"
	"time"
)

// TestTTSTimestampsLive checks text to speech with timestamps on the real
// API: two short syntheses of one sentence each. It runs only when
// FISH_LIVE_TESTS=1 and FISH_API_KEY are set.
func TestTTSTimestampsLive(t *testing.T) {
	key := os.Getenv("FISH_API_KEY")
	if os.Getenv("FISH_LIVE_TESTS") != "1" || key == "" {
		t.Skip("set FISH_LIVE_TESTS=1 and FISH_API_KEY to run")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	client := NewClient(WithAPIKey(key))
	const text = "Hello! Welcome to Fish Audio."
	words := []string{"Hello", "Welcome", "to", "Fish", "Audio"}
	textsOf := func(segments []TTSTimestampSegment) []string {
		var out []string
		for _, s := range segments {
			out = append(out, s.Text)
		}
		return out
	}

	t.Run("ConvertWithTimestamps", func(t *testing.T) {
		result, err := client.TTS.ConvertWithTimestamps(ctx, &ConvertParams{Text: text, Format: AudioFormatWAV})
		if err != nil {
			t.Fatal(err)
		}
		if result.Header.Get("X-Fish-Trace-Id") == "" {
			t.Error("no trace id")
		}
		// 16-bit mono PCM after a plain 44-byte WAV header.
		rate := binary.LittleEndian.Uint32(result.Audio[24:28])
		seconds := float64(len(result.Audio)-44) / float64(rate*2)
		duration, ok := result.Duration.Get()
		if !ok || math.Abs(duration-seconds) > 0.1 {
			t.Errorf("duration = %v, %v; the audio is %.2f s", duration, ok, seconds)
		}
		if got := textsOf(result.Segments); !reflect.DeepEqual(got, words) {
			t.Errorf("segments = %v, want %v", got, words)
		}
		for _, s := range result.Segments {
			if s.Start < 0 || s.End < s.Start || s.End > seconds+0.1 {
				t.Errorf("segment %+v is outside the audio", s)
			}
		}
	})

	t.Run("StreamWithTimestamps", func(t *testing.T) {
		stream, err := client.TTS.StreamWithTimestamps(ctx, &StreamParams{Text: text, Format: AudioFormatOpus})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = stream.Close() }()
		events, bytes := 0, 0
		for stream.Next() {
			events++
			bytes += len(stream.Event().Audio)
		}
		if err := stream.Err(); err != nil {
			t.Fatal(err)
		}
		if events < 2 || bytes < 1000 {
			t.Errorf("%d events, %d bytes of audio", events, bytes)
		}
		if got := textsOf(stream.Segments()); !reflect.DeepEqual(got, words) {
			t.Errorf("segments = %v, want %v", got, words)
		}
	})
}
