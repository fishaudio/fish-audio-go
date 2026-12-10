// Package fishaudio is the official Go library for the Fish Audio API:
// text-to-speech, speech-to-text and voice cloning.
//
// Create a client (it reads the API key from FISH_API_KEY) and generate audio:
//
//	client := fishaudio.NewClient()
//	defer client.Close()
//
//	audio, err := client.TTS.Convert(ctx, &fishaudio.ConvertParams{
//		Text: "Hello, world!",
//	})
//	if err != nil {
//		return err
//	}
//	err = os.WriteFile("output.mp3", audio, 0644)
//
// The services are client.TTS (text-to-speech, also over a WebSocket),
// client.ASR (speech-to-text, also realtime), client.Voices (voice models)
// and client.Account (API credit). Errors from the API are *APIError, or a
// typed error such as *PaymentRequiredError that wraps it; match them with
// errors.As.
//
// The guide with examples for every feature is
// https://github.com/fishaudio/fish-audio-go/blob/main/docs/guide.md and the
// API documentation is https://docs.fish.audio.
package fishaudio
