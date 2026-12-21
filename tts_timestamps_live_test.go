package fishaudio

import (
	"bytes"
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
		seconds := wavSeconds(t, result.Audio)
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
		events, size := 0, 0
		for stream.Next() {
			events++
			size += len(stream.Event().Audio)
		}
		if err := stream.Err(); err != nil {
			t.Fatal(err)
		}
		if events < 2 || size < 1000 {
			t.Errorf("%d events, %d bytes of audio", events, size)
		}
		if got := textsOf(stream.Segments()); !reflect.DeepEqual(got, words) {
			t.Errorf("segments = %v, want %v", got, words)
		}
	})
}

// wavSeconds is the length of a WAV file, read from its fmt and data chunks.
// A streamed file may give its data size as 0 or 0xFFFFFFFF: then the rest of
// the file is the data.
func wavSeconds(t *testing.T, wav []byte) float64 {
	t.Helper()
	if len(wav) < 12 || !bytes.Equal(wav[:4], []byte("RIFF")) || !bytes.Equal(wav[8:12], []byte("WAVE")) {
		t.Fatalf("not a WAV file: %d bytes", len(wav))
	}
	var byteRate uint32
	for pos := 12; pos+8 <= len(wav); {
		id, size := string(wav[pos:pos+4]), binary.LittleEndian.Uint32(wav[pos+4:pos+8])
		body := pos + 8
		switch {
		case id == "fmt " && size >= 16 && body+16 <= len(wav):
			byteRate = binary.LittleEndian.Uint32(wav[body+8 : body+12])
		case id == "data" && byteRate > 0:
			n := len(wav) - body
			if size != 0 && size != math.MaxUint32 && int(size) < n {
				n = int(size)
			}
			return float64(n) / float64(byteRate)
		}
		pos = body + int(size) + int(size&1)
	}
	t.Fatal("no fmt or data chunk in the WAV file")
	return 0
}
