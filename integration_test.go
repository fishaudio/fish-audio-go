//go:build integration

package fishaudio

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

// These tests call the real API. They run with
//
//	FISH_API_KEY=... go test -tags=integration -run '^TestIntegration' .
//
// and are skipped without a key.
func integrationClient(t *testing.T) (context.Context, *Client) {
	t.Helper()
	if os.Getenv("FISH_API_KEY") == "" {
		t.Skip("FISH_API_KEY is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)
	return ctx, NewClient()
}

// Speech from the default model, and the same words back with their timings.
func TestIntegration_SpeechAndBack(t *testing.T) {
	ctx, client := integrationClient(t)

	audio, err := client.TTS.Convert(ctx, &ConvertParams{Text: "Hello world, this is a test."})
	if err != nil {
		t.Fatalf("Convert() error = %v", err)
	}

	result, err := client.ASR.Transcribe(ctx, audio, &TranscribeParams{Model: ASRModelTranscribe2Pro})
	if err != nil {
		t.Fatalf("Transcribe() error = %v", err)
	}
	// One word: the punctuation between words changes from run to run.
	if !strings.Contains(strings.ToLower(result.Text), "hello") {
		t.Errorf("Text = %q, want the spoken words", result.Text)
	}
	if len(result.Segments) == 0 {
		t.Error("Segments is empty, want word timings")
	}
}

func TestIntegration_VoiceSearch(t *testing.T) {
	ctx, client := integrationClient(t)

	page, err := client.Voices.List(ctx, &ListVoicesParams{Title: "narrator", PageSize: 5})
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	var titles []string
	for _, voice := range page.Items {
		titles = append(titles, voice.Title)
	}
	if !strings.Contains(strings.ToLower(strings.Join(titles, "\n")), "narrat") {
		t.Errorf("titles = %q, want one that matches the search", titles)
	}
}
