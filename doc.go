// Package fishaudio is the official Go library for the Fish Audio API:
// text-to-speech, speech-to-text, voice cloning and voice agents.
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
//	return os.WriteFile("output.mp3", audio, 0644)
//
// The default model, s3-pro, is billed. With no API credit, set
// Model: fishaudio.ModelS3ProFree, the same model at $0 under fair-use limits.
//
// The services are client.TTS (text-to-speech, also over a WebSocket),
// client.ASR (speech-to-text, also realtime), client.Voices (voice models),
// client.Account (API credit) and client.Agents (voice agents; package
// webhooks checks the requests they send to your server).
//
// An HTTP error response, including a refused WebSocket connection, is an
// *APIError, or a typed error such as *PaymentRequiredError that wraps it.
// If the connection fails or times out before an HTTP response or during a
// WebSocket dial, errors.As finds an *APIConnectionError. If the caller's
// context ends the call, check the context error or its cause instead.
// An error the server sends on an open WebSocket stream is a *WebSocketError
// (text-to-speech) or an *ASRRealtimeError (realtime transcription). Match
// them with errors.As.
//
// The guide with usage examples is
// https://github.com/fishaudio/fish-audio-go/blob/main/docs/guide.md and the
// API documentation is https://docs.fish.audio.
package fishaudio
