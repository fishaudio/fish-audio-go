# Fish Audio Go SDK guide

Every feature of the SDK with working examples. The [README](https://github.com/fishaudio/fish-audio-go#readme) is the short version, and the [package reference](https://pkg.go.dev/github.com/fishaudio/fish-audio-go) lists every type and method. Package: [pkg.go.dev](https://pkg.go.dev/github.com/fishaudio/fish-audio-go) · [GitHub](https://github.com/fishaudio/fish-audio-go).

**Contents:** [Installation](#installation) · [Authentication](#authentication) · [Quick start](#quick-start) · [Text-to-speech](#text-to-speech) · [Speech-to-text](#speech-to-text) · [Realtime speech-to-text](#realtime-speech-to-text) · [Real-time streaming](#real-time-streaming) · [Voice cloning](#voice-cloning) · [Voice agents](#voice-agents) · [Resource clients](#resource-clients) · [Timeouts and long audio](#timeouts-and-long-audio) · [Error handling](#error-handling) · [Tracing](#tracing)

## Installation

In a new directory, run `go mod init example.com/hello` first. Then add the SDK:

```bash
go get github.com/fishaudio/fish-audio-go
```

## Authentication

Get your API key from [fish.audio/app/api-keys](https://fish.audio/app/api-keys):

```bash
export FISH_API_KEY=your_api_key_here
```

Or provide directly:

```go
import fishaudio "github.com/fishaudio/fish-audio-go"

client := fishaudio.NewClient(fishaudio.WithAPIKey("your_api_key"))
```

Other options: `WithBaseURL` (another host that serves the Fish Audio API, such as your own reverse proxy; the SDK sends your API key to it. For an outbound proxy, set `HTTPS_PROXY` instead), `WithTimeout` (see [Timeouts and long audio](#timeouts-and-long-audio)) and `WithHTTPClient`.

### Tokens for browsers and apps

A browser, mobile or desktop app must not hold your API key. Your server mints a one-time `ek-fish-` token for it instead: the token works for one request or one WebSocket connection, and expires unused after `TTLSeconds`. Minting needs a Scoped API key with `tokens:mint` and the scopes the token gets; a Classic key gets a `*fishaudio.PermissionDeniedError` (403).

Your endpoint, after it has checked the user's session:

<!-- example: skip needs a scoped API key with the tokens:mint scope; the test key is a classic key -->
```go
package server

import (
	"context"

	fishaudio "github.com/fishaudio/fish-audio-go"
)

var client = fishaudio.NewClient() // FISH_API_KEY: a Scoped key with tokens:mint and stt:write

// FishToken is what your endpoint, such as POST /api/fish-token, returns as
// JSON after it has checked the user's session.
type FishToken struct {
	Token     string `json:"token"`
	ExpiresAt string `json:"expires_at"`
}

// NewFishToken mints the token for one connection of the user's page.
func NewFishToken(ctx context.Context, userID string) (*FishToken, error) {
	minted, err := client.Auth.Tokens.Create(ctx, &fishaudio.CreateEphemeralTokenParams{
		Scopes:     []string{"stt:write"},
		TTLSeconds: fishaudio.Value(60),
		// A session on the token ends after this; the default, 3600, would end
		// a realtime speech-to-text session after 1 hour of its 3.
		MaxSessionDurationSeconds: fishaudio.Value(14400),
		AllowedOrigins:            fishaudio.Value([]string{"https://app.example.com"}),
		EndUserID:                 fishaudio.Value(userID),
	})
	if err != nil {
		return nil, err
	}
	return &FishToken{Token: minted.Token, ExpiresAt: minted.ExpiresAt}, nil
}
```

The page then opens realtime speech-to-text with the token:

<!-- example: skip runs in a browser and fetches a token from your own backend -->
```javascript
const res = await fetch("/api/fish-token", { method: "POST" });
if (!res.ok) throw new Error(`No token: HTTP ${res.status}`);
const { token } = await res.json();
const ws = new WebSocket("wss://api.fish.audio/v1/asr/realtime?model=transcribe-stream-2", ["bearer", token]);
```

Mint a new token for every connection and every retry: the first request spends the token, also when it then fails with a 429 or 5xx. A mint whose answer was lost cannot be looked up: mint a new token; the lost one expires unused. The browser side, the close codes and the errors are in [One-Time Tokens](https://docs.fish.audio/developer-guide/getting-started/ephemeral-tokens). Printing or logging the result with `fmt` or `log/slog` shows the token as `[redacted]` (the result itself: inside a map, slice or struct, slog's JSON handler encodes it as JSON, with the token); `minted.Token` holds it, and `minted.Header` the response headers.

## Quick Start

```go
package main

import (
	"context"
	"fmt"
	"log"
	"os"

	fishaudio "github.com/fishaudio/fish-audio-go"
)

func main() {
	client := fishaudio.NewClient() // reads from FISH_API_KEY
	defer client.Close()

	audio, err := client.TTS.Convert(context.Background(), &fishaudio.ConvertParams{
		Text: "Hello, world!",
	})
	if err != nil {
		log.Fatal(err)
	}

	if err := os.WriteFile("output.mp3", audio, 0644); err != nil {
		log.Fatal(err)
	}
	fmt.Println("Saved output.mp3")
}
```

## Core Features

### Text-to-Speech

**With custom voice:**

```go
audio, err := client.TTS.Convert(ctx, &fishaudio.ConvertParams{
	Text:        "Custom voice",
	ReferenceID: "802e3bc2b27e49c2995d23ef70e6ac89",
})
```

**With speed control:**

```go
audio, err := client.TTS.Convert(ctx, &fishaudio.ConvertParams{
	Text:  "Speaking faster!",
	Speed: 1.5, // 1.5x speed
})
```

**Language of the text:**

```go
// On s2.1-pro, "$300" is read as pesos with es-MX and as dólares with es.
// s3-pro, the default, normalizes a regional tag with its base language and
// reads this "$300" as pesos with es and es-MX alike.
audio, err := client.TTS.Convert(ctx, &fishaudio.ConvertParams{
	Text:     "La entrada cuesta $300.",
	Language: "es-MX",
	Model:    fishaudio.ModelS21Pro,
})
```

`Language` is a BCP-47 tag such as `en`, `es-MX` or `zh-CN`. It only changes how numbers, dates, units and symbols are spelled out before synthesis; it does not change the voice or accent. It is also available on `StreamParams` and `TTSConfig`; a value on the params overrides the config, and an empty one uses the config. When neither sets it, the API detects the language of each chunk, which is also the right choice for text that mixes languages; `"auto"` asks for detection even when the config sets a language. On `StreamWebSocket` it applies to the whole session. See [supported normalization languages](https://docs.fish.audio/features/text-to-speech#supported-normalization-languages).

**Choosing a model:**

```go
// Defaults to fishaudio.ModelS3Pro ("s3-pro") when Model is not set
audio, err := client.TTS.Convert(ctx, &fishaudio.ConvertParams{
	Text:  "Hello with Drama 3!",
	Model: fishaudio.ModelDrama3,
})
```

Available models: `ModelS3Pro` (default), `ModelS3ProFree` (the same model at $0 under fair-use limits), `ModelS21Pro`, `ModelDrama3`, `ModelS2Pro` and `ModelS1` (`s1`, retired: requests that specify it may be served and billed as another model; use `ModelS3Pro` instead). `ModelS21ProFree` (`s2.1-pro-free`) is replaced by `ModelS3ProFree`, the free tier of S3 Pro; use `ModelS3ProFree` instead.

The `s2.1-pro` default and the `ModelS21Pro`, `ModelS21ProFree` and `ModelDrama3` constants are not in v1.1.1 or earlier; v1.1.0 and v1.1.1 default to `s2-pro`. In those releases, pass the model as a string, for example `Model: "drama-3"`.

`ModelS3Pro`, `ModelS3ProFree` and the `s3-pro` default are not in v1.2.x or earlier; v1.2.x defaults to `s2.1-pro`. In those releases, pass `Model: "s3-pro"`. To keep `s2.1-pro` in later releases, set `Model: fishaudio.ModelS21Pro`.

**Output format:** set `Format` to `fishaudio.AudioFormatMP3` (the default), `AudioFormatWAV`, `AudioFormatPCM` or `AudioFormatOpus`.

**Reusable configuration:**

```go
config := &fishaudio.TTSConfig{
	Prosody:     &fishaudio.Prosody{Speed: 1.2, Volume: -5},
	ReferenceID: "933563129e564b19a115bedd57b7406a",
	Format:      fishaudio.AudioFormatWAV,
	Latency:     fishaudio.LatencyBalanced, // LatencyLow: earlier first audio on s3-pro
}

// Reuse across generations
audio1, _ := client.TTS.Convert(ctx, &fishaudio.ConvertParams{Text: "First message", Config: config})
audio2, _ := client.TTS.Convert(ctx, &fishaudio.ConvertParams{Text: "Second message", Config: config})
```

**Chunk-by-chunk streaming:**

```go
stream, err := client.TTS.Stream(ctx, &fishaudio.StreamParams{
	Text: "Long content to stream...",
})
if err != nil {
	log.Fatal(err)
}
defer stream.Close()

out, err := os.Create("stream.mp3")
if err != nil {
	log.Fatal(err)
}
defer out.Close()

for stream.Next() {
	chunk := stream.Bytes() // each chunk as it arrives
	if _, err := out.Write(chunk); err != nil {
		log.Fatal(err)
	}
}
if err := stream.Err(); err != nil {
	log.Fatal(err)
}

// Or collect all chunks at once
whole, err := client.TTS.Stream(ctx, &fishaudio.StreamParams{Text: "Hello!"})
if err != nil {
	log.Fatal(err)
}
audio, err := whole.Collect()
if err != nil {
	log.Fatal(err) // the audio is incomplete
}
if err := os.WriteFile("hello.mp3", audio, 0644); err != nil {
	log.Fatal(err)
}
```

**Word timestamps:**

`ConvertWithTimestamps` returns the audio together with the time each word is spoken, for captions, highlighting words during playback, or editing on a timeline. It takes the same params as `Convert` and calls [`POST /v1/tts/stream/with-timestamp`](https://docs.fish.audio/api-reference/endpoint/openapi-v1/text-to-speech-stream-with-timestamps).

```go
result, err := client.TTS.ConvertWithTimestamps(ctx, &fishaudio.ConvertParams{
	Text: "Hello! Welcome to Fish Audio.",
})
if err != nil {
	log.Fatal(err)
}
// result.Audio is the whole MP3 file.
for _, s := range result.Segments {
	fmt.Printf("%.2f-%.2f  %s\n", s.Start, s.End, s.Text)
}
if d, ok := result.Duration.Get(); ok {
	fmt.Printf("%.2f seconds\n", d)
}
```

- `Start` and `End` are seconds from the start of `result.Audio`, also for long text that is generated in several chunks.
- A segment is usually one word without punctuation; text without spaces, such as Chinese, comes one character per segment. When the API cannot time the text (only a sound tag such as `[sigh]`), the audio is complete but `Segments` is empty and `Duration` is absent.

To use audio and timings while they arrive, call `StreamWithTimestamps`. Each event carries the next piece of audio in `Event().Audio`, which can be empty, and `Segments()` returns the timings received so far:

```go
stream, err := client.TTS.StreamWithTimestamps(ctx, &fishaudio.StreamParams{
	Text:   "A long passage...",
	Format: fishaudio.AudioFormatOpus,
})
if err != nil {
	log.Fatal(err)
}
defer stream.Close()
for stream.Next() {
	_ = stream.Event().Audio // play or save it here
	if segments := stream.Segments(); len(segments) > 0 {
		latest := segments[len(segments)-1]
		fmt.Printf("timed up to %.2f s: %s\n", latest.End, latest.Text)
	}
}
if err := stream.Err(); err != nil {
	log.Fatal(err)
}
```

- Call `Segments()` again after each event instead of keeping an earlier copy: later events can still correct the last entries. An event is yours to change; that does not change `Segments()`.
- `Close`, from any goroutine, or cancelling `ctx` stops the stream and frees the connection; `Next` returns false after it, also for events already received. `Collect()` returns the same result as `ConvertWithTimestamps`; call it instead of `Next`, not after. Called after `Next`, it returns an error and leaves the stream open, so still close it. A stream closed before its end never gives a result from `Collect()`. `Close` cancels the request before it closes the body, so it and a `Next` waiting meanwhile return at once, also with timeouts disabled.
- When the stream fails after the response headers, `Err()` (or `Collect`) returns a `*fishaudio.TTSStreamError` whose `Kind` tells what happened: `TTSStreamServerError` (the API reported an error inside the stream), `TTSStreamMalformedEvent` (an event the SDK cannot read), `TTSStreamIncomplete` (the stream stopped in the middle of an event) or `TTSStreamClosed` (`Collect` on a stream closed before its end). Its `TraceID` is the `x-fish-trace-id` header, and `Header` has all the headers. A broken connection is kind `TTSStreamIncomplete` and a cancelled or expired `ctx` kind `TTSStreamClosed`; both wrap the cause, so `errors.Is(err, io.ErrUnexpectedEOF)` or `errors.Is(err, context.Canceled)` still hold. A success answer that is not an event stream is an `*fishaudio.APIError` with its `StatusCode`, `RequestID`, `TraceID`, `ErrorCode` and `Header`, from the call; its body is not read. Other statuses and redirects behave as for `Stream`.
- Both are sent once, as `Stream` is: the SDK does not send them again on 408, 429, 5xx or a lost connection, whatever `WithMaxRetries` says. A redirect is followed by `net/http`, as for every HTTP call: a 307 or 308 sends the request again with the same body, which can bill it twice, and `WithMaxRetries(0)` does not stop that. To stop it, pass `fishaudio.WithHTTPClient(&http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }})`; the redirect is then an `*APIError` with its status, as is a 3xx without a `Location` or a 304 on any HTTP call. Sending one again yourself after the synthesis began can bill it twice too.

[Learn more](https://docs.fish.audio/features/text-to-speech)

### Speech-to-Text

```go
audioData, err := os.ReadFile("audio.wav")
if err != nil {
	log.Fatal(err)
}
result, err := client.ASR.Transcribe(ctx, audioData, &fishaudio.TranscribeParams{
	Model:    fishaudio.ASRModelTranscribe2Pro, // set it: see below
	Language: "en",
})
if err != nil {
	log.Fatal(err)
}

fmt.Println(result.Text)

// Access timestamped segments
for _, seg := range result.Segments {
	fmt.Printf("[%.2fs - %.2fs] %s\n", seg.Start, seg.End, seg.Text)
}
```

Set `Model`. Without it, the SDK sends no model header and the request runs on the API's default model, which the API can change. Models differ in price and in what the text contains, such as speaker markers (`<|speaker:0|>`) and audio-event tags (`[laughter]`). Set a model, for example `Model: fishaudio.ASRModelTranscribe2Pro`, to choose it yourself. `transcribe-1` has been retired: requests that specify it may be served and billed as another model. The SDK prints no warning at run time, either for a request without a model or for one that names `transcribe-1`. See the [migration guide](https://docs.fish.audio/developer-guide/models-pricing/migrate-from-transcribe-1).

**Plain transcript on `transcribe-2-pro`.** The Pro models mark speakers (`<|speaker:0|>`) and sound cues (`[laughter]`) in `Text` by default. Turn both off for the plain text:

<!-- example: continues -->
```go
plain, err := client.ASR.Transcribe(ctx, audioData, &fishaudio.TranscribeParams{
	Model: fishaudio.ASRModelTranscribe2Pro,
	Pro: &fishaudio.ASRProOptions{
		Diarize:        fishaudio.Bool(false), // no speaker markers, no SpeakerTurns
		TagAudioEvents: fishaudio.Bool(false), // no [laughter] or other cues
	},
})
if err != nil {
	log.Fatal(err)
}

fmt.Println(plain.Text)
```

**Pro model options.** They go in `TranscribeParams.Pro`, an `*ASRProOptions`. Leave `Pro` nil, or an option at its zero value, to get the API's default; nothing is sent for it.

| `ASRProOptions` field | API field | Models | Effect |
|---|---|---|---|
| `Diarize` | `diarize` | Pro | `Bool(false)` removes speaker markers and `SpeakerTurns`. Default: on. |
| `TagAudioEvents` | `tag_audio_events` | Pro | `Bool(false)` removes sound and emotion cues. Default: on. |
| `NumSpeakers`, `MinSpeakers`, `MaxSpeakers` | `num_speakers`, `min_speakers`, `max_speakers` | Pro | Best-effort speaker-count hints. Not with `Diarize: Bool(false)`. |
| `TextFormat` | `text_format` | `transcribe-2-pro` | `ASRTextFormatSpoken` writes numbers as words ("twenty-five dollars"); default `ASRTextFormatWritten` ("$25"). With `Keyterms` set, spoken numbers are not always applied and can come back as "$25". |
| `Verbatim` | `verbatim` | `transcribe-2-pro` | `Bool(false)` leaves out filler words, stutters and false starts. Default: kept. |
| `Keyterms` | `keyterms` | `transcribe-2-pro` | Up to 128 names or phrases to spell as listed, in order. Each term has length and character limits, such as no ASCII comma: see the [key-term rules](https://docs.fish.audio/api-reference/endpoint/openapi-v1/speech-to-text#key-terms). |

Other models ignore the fields they do not use. The API checks the values: an invalid one returns `*fishaudio.BadRequestError` (status 400), and its `Body` names the field.

**Speaker turns.** With timestamps included (the SDK's default) and `Diarize` not `Bool(false)`, the Pro models return `result.SpeakerTurns`, who spoke when. It is empty when no speech was found, and nil when the API sent no turns:

<!-- example: continues -->
```go
for _, turn := range result.SpeakerTurns {
	fmt.Printf("[%6.2fs] %s: %s\n", turn.Start, turn.Speaker, turn.Text)
}
```

[Learn more](https://docs.fish.audio/features/speech-to-text)

### Realtime Speech-to-Text

Stream live audio and get the transcript turn by turn, with `transcribe-stream-2` (the default) or `transcribe-stream-1`. Send 16-bit little-endian mono PCM on a channel, 20-40 ms per chunk, and read the events the server sends back:

<!-- example: skip needs your own microphone capture code -->
```go
audio := make(chan []byte)

stream, err := client.ASR.StreamWebSocket(ctx, audio, &fishaudio.ASRRealtimeParams{
	Model:      fishaudio.ASRModelTranscribeStream2,
	SampleRate: 16000,
	Results: &fishaudio.ASRResults{
		Drafts:  fishaudio.Bool(true),  // live drafts while a turn is open
		Diarize: fishaudio.Bool(false), // plain text, without speaker tags
	},
}, nil)
if err != nil {
	log.Fatal(err)
}
defer stream.Close()

go func() {
	defer close(audio) // no more audio: the server commits the last turn and ends the session
	for chunk := range microphone() { // 16-bit mono PCM, 16 kHz, 40 ms per chunk, a new slice each time
		select {
		case audio <- chunk:
		case <-stream.Done(): // the session ended early (an error, ctx, Close): stop sending
			return
		}
	}
}()

for stream.Next() {
	switch e := stream.Event().(type) {
	case *fishaudio.ASRDraftEvent: // the turn so far, not final
		fmt.Println("...", e.Text)
	case *fishaudio.ASRCommittedEvent: // the final transcript of the turn
		if e.Degraded { // the final pass failed: this is the turn's last draft
			fmt.Println(e.Text, "(last draft)")
		} else {
			fmt.Println(e.Text)
		}
	case *fishaudio.ASRErrorEvent: // recoverable: log it and keep reading
		log.Printf("%s: %s", e.ErrorType, e.Message)
	}
}
if err := stream.Err(); err != nil {
	log.Fatal(err)
}
```

**Sending audio.** The SDK reads no audio before `StreamWebSocket` returns, so start the producer after it, as above. Each chunk belongs to the SDK once it is sent: send a new slice every time, not one buffer you read into again (`buf := make([]byte, n)` inside the loop, or copy). The session can end before your audio does; `stream.Done()` is closed then, and a producer that does not select on it blocks on its next send.

**Speaker tags.** By default every transcript starts with a speaker tag, such as `<|speaker:0|> Hello.`; a turn in which someone cuts in can hold several. Set `Results.Diarize` to `fishaudio.Bool(false)`, as above, for plain text. Optional booleans are pointers so that "not set" (the server default) differs from `false`; `fishaudio.Bool` makes one.

**Events.** Each event is its own type: `ASRSessionStartedEvent`, `ASRSpeechStartEvent`, `ASRUserTurnTakenEvent`, `ASRDraftEvent`, `ASREagerEndOfTurnEvent`, `ASRTurnResumedEvent`, `ASRUserBackchannelEvent`, `ASRCommittedEvent`, `ASRVADEvent`, `ASREOTProbEvent`, `ASRConfiguredEvent`, `ASRProgressEvent`, `ASRErrorEvent` (an error the session survived) and `ASRSessionDoneEvent`. Message types the SDK does not know are skipped.

**Models.** `transcribe-stream-2` is the default; set `Model: fishaudio.ASRModelTranscribeStream1` for the earlier model. `transcribe-stream-2` takes five options of its own:

- `Results.TextFormat` is the style for numbers, amounts and times: `ASRTextFormatWritten` (the default, "$25 at 3:30 PM") or `ASRTextFormatSpoken` ("twenty-five dollars at three thirty PM"). `transcribe-stream-1` refuses it with an `invalid_config` error.
- `Results.PrimarySpeaker: fishaudio.Bool(true)` transcribes the person speaking to your agent and leaves out other voices in the background. You can change it during the session with `Configure`. `transcribe-stream-1` refuses it.
- `Results.Verbatim: fishaudio.Bool(false)` leaves out fillers such as "um" and "uh", stutters, accidental repetitions and short false starts; the default, `true`, keeps them. Set it when the session starts; changing it during the session with `Configure` has no effect on the output and may be rejected. `transcribe-stream-1` refuses it, also when it is `true`.
- `Results.DiarizationMode: fishaudio.ASRDiarizationModePro` separates the speakers of a conversation better than `ASRDiarizationModeStandard`, the default, only while `Diarize` is on (the default; the example above turns it off). Pro is a paid add-on: +$0.06 per session hour, billed per second while it is on, and switching back to standard or turning `Diarize` off during the session keeps it for the rest of the session. With pro, speaker numbers in drafts are provisional. You can change it during the session with `Configure`. `transcribe-stream-1` refuses it, also `ASRDiarizationModeStandard`.
- `LanguageHints: fishaudio.Strings("en")` names the language you expect, so accented speech is transcribed in the right language. The server takes one language code at present; more than one, or a code it does not support, is an `invalid_config` error. `transcribe-stream-1` ignores it. Mid-session, `stream.Configure(&fishaudio.ASRConfigureParams{LanguageHints: fishaudio.Strings("ja")})` changes it for the turns that open afterwards and `fishaudio.Strings()` clears it; there an invalid hint does not end the session: the `ASRConfiguredEvent` has `OK` false and the previous hint stays. `ASRConfiguredEvent.Config["language_hints"]` shows the hint in effect (`"ja-JP"` comes back as `"ja"`).

An option you do not set is not sent. `ASRSessionStartedEvent.Config` shows the settings in effect, and its `"model"` is the model serving the session: the API serves a model name it does not know with `transcribe-stream-1`, without an error. When that happens, the SDK logs a warning with `log/slog` that names both.

On both models, `Results.SpeakerTurns: fishaudio.Bool(true)` adds a `SpeakerTurns` list to `ASRDraftEvent`, `ASREagerEndOfTurnEvent` and `ASRCommittedEvent`: one entry per speaker tag in the text, in order, with `Speaker` (such as `"speaker:0"`), `New` (the first time that speaker appears in the session) and `Confidence` when scored (nil otherwise). On `ASREagerEndOfTurnEvent` and `ASRCommittedEvent` each entry also has that speaker's `Text`, and on `ASRCommittedEvent` with `Results.IgnoreTimestamps: fishaudio.Bool(false)` its `Start` and `End` in seconds when words fall in that part. The list is nil when `Diarize` is false and on a degraded commit.

<!-- example: skip uses the audio channel of the microphone example above -->
```go
stream, err := client.ASR.StreamWebSocket(ctx, audio, &fishaudio.ASRRealtimeParams{
	Model: fishaudio.ASRModelTranscribeStream2,
	Results: &fishaudio.ASRResults{
		TextFormat:     fishaudio.ASRTextFormatSpoken,
		PrimarySpeaker: fishaudio.Bool(true),
	},
	LanguageHints: fishaudio.Strings("en"),
}, nil)
```

**Options.** `ASRRealtimeParams` covers the session's settings: `SampleRate` (the server converts it, so do not resample), `TurnDetection` (`auto`, `vad` or `manual` mode, eager end of turn, silence timeout), `Results` (drafts, word timestamps, speaker and sound tags, VAD and end-of-turn events), `Context` (terms to recognize and earlier conversation) and `ClientReferenceID`.

**During the session.** The stream also sends control messages, in order with the audio: `Finalize()` commits the current turn (push-to-talk), `AgentSpeaking(bool)`, `AddContext(...)` and `ReplaceContext(...)` are for voice agents, `Configure(...)` changes settings, and `Keepalive()` keeps an idle session open.

**Ending a session.** Close the audio channel to end normally: the last event is `ASRSessionDoneEvent`. `stream.Close()` or canceling `ctx` ends it at once. The client's `WithTimeout` applies to HTTP requests only, and the SDK sets no limit on a session in progress, so bound the whole session with `ctx`: `ctx, cancel := context.WithTimeout(ctx, time.Minute)` before `StreamWebSocket`. When it fires, `StreamWebSocket` (while connecting) or `stream.Err()` returns an error for which `errors.Is(err, context.DeadlineExceeded)` is true. If your audio source fails, cancel `ctx` with the error (`context.WithCancelCause`) and `stream.Err()` returns it. The SDK sends a WebSocket ping every 20 seconds, which keeps a session open, and billed, while no audio arrives: close the channel when your source stops, or set `WebSocketOptions.PingInterval` to 0 to let the server close idle sessions.

**Errors.** If the server refuses the WebSocket handshake with an HTTP error status, `StreamWebSocket` returns the corresponding error, such as `*AuthenticationError` or `*RateLimitError`. If the server rejects the session configuration, the SDK returns `*ASRRealtimeError`. A connection that cannot be opened (refused, TLS handshake, no answer within 45 s) is a `*WebSocketError` in which `errors.As` finds an `*fishaudio.APIConnectionError`. A session the server ends abnormally makes `stream.Err()` return `*ASRRealtimeError`, with the server's `ErrorType`, `Code`, `RequestID` and the WebSocket `CloseCode`; a lost connection returns `*WebSocketError`. A server close before `ASRSessionDoneEvent`, even with code 1000, is an `*ASRRealtimeError` too, so unless you ended the session yourself (`Close()`), `stream.Err()` is nil only when you have the whole transcript.

[Learn more](https://docs.fish.audio/features/speech-to-text/realtime)

### Real-time Streaming

Stream dynamically generated text for conversational AI and live applications:

```go
textChan := make(chan string)
wsStream, err := client.TTS.StreamWebSocket(ctx, textChan, &fishaudio.StreamParams{
	Latency: fishaudio.LatencyBalanced,
}, nil)
if err != nil {
	log.Fatal(err)
}
defer wsStream.Close() // releases the connection if you stop reading early
// Canceling ctx ends the stream with ctx's error.
stop := context.AfterFunc(ctx, func() { wsStream.CloseWithError(context.Cause(ctx)) })
defer stop()

go func() {
	for _, text := range []string{"Hello, ", "this is ", "streaming!"} { // e.g. tokens from an LLM
		select {
		case textChan <- text:
		case <-wsStream.Done(): // the stream has ended: stop sending
			return
		}
	}
	close(textChan) // all text sent: the stream finishes normally
	// If your text source fails, end the stream with its error instead:
	// wsStream.CloseWithError(err)
}()

out, err := os.Create("reply.mp3") // or send each chunk to your audio player
if err != nil {
	log.Fatal(err)
}
defer out.Close()

for wsStream.Next() {
	chunk := wsStream.Bytes()
	if _, err := out.Write(chunk); err != nil {
		log.Fatal(err)
	}
}
if err := wsStream.Err(); err != nil {
	log.Fatal(err) // the server's or connection's error, ctx's, or your source's
}
```

Closing the text channel tells the API that all text was sent, and the stream finishes normally. Close the text channel after the last chunk so the SDK sends `stop`; if the stream ends first, stop sending when `Done()` closes. While the channel stays open, the API may hold back the audio of short text while it waits for more, so `Next` can wait with no audio. If the source of your text fails, call `wsStream.CloseWithError(err)` instead: the stream ends at once (without waiting for the server), audio not read yet is dropped, and `Err()`, `Collect` and `Read` report `err`, so part of the audio is never mistaken for all of it (an `err` that is `io.EOF` itself reaches `Read` as `io.ErrUnexpectedEOF`; an error that wraps `io.EOF` is returned as it is). If the stream had already ended, `CloseWithError` with a non-nil `err` changes nothing: it keeps how it ended, and audio already received stays readable. `CloseWithError(nil)` is `Close`, which drops audio not read yet, also after the server's finish; to end a stream normally, close the text channel. `CloseWithError` and `Close` are safe from any goroutine. After a failure, `Next` and `Read` still return the audio received before it, then the error; `Collect` returns only the error.

`ctx` covers connecting and sending the start message. Once `StreamWebSocket` has returned, canceling `ctx` does not end the stream by itself, so code that passes a short-lived context just to connect keeps streaming. The example ties the two with `context.AfterFunc`, which calls `CloseWithError(context.Cause(ctx))` when `ctx` ends, so a canceled stream reports `ctx`'s error. A plain `Close()` ends the stream without an error: after it, `Next` returns false, and `Err()` is nil when `Close()` is what ended the stream, as after a complete stream. A stream that had already failed keeps its error.

`wsStream.Done()` is for the producer: it is closed once the stream has ended, for any reason, and the SDK has stopped reading the text channel. The producer selects on it at each send, so it never blocks on a stream that has ended. It is not a signal for the reader: keep reading audio until `Next` returns false, or call `Close()` when you stop. The stream buffers up to 100 unread chunks. When another chunk arrives while 100 wait, the SDK holds it until you read one and reads nothing more from the server meanwhile, so it cannot see the server's finish or error, and `Done()` stays open. Use a new text channel for each stream: `select` picks at random among ready cases, so a producer whose send stays ready (a buffered channel, or another reader) can send more than once after `Done()` is closed, and that text goes to whoever reads the channel next.

#### Voice agents: when the reply pauses

The server starts speaking once it has about 50 characters, and it keeps the last sentence it received until more text, a flush or the end of the text (`stop`) arrives. So when your text pauses, for example an LLM says "One moment." and then runs a tool, that sentence could wait in silence.

`AutoFlush` handles this by default: when text that ends a sentence (`.`, `!`, `?`, `…`, `。` and similar) is followed by 300 ms with no new text, the SDK sends one flush, and the server speaks what it holds. It flushes only at the end of a sentence, not after a digit and a period such as "3."; an abbreviation such as "Dr." just before a pause counts as an end. To turn it off, set `opts.AutoFlush = fishaudio.Bool(false)`.

To flush yourself, send `fishaudio.Flush` on the text channel. It keeps its place among your chunks and is never spoken. Use it when a short line before a tool call ends without punctuation:

<!-- example: skip lines for the text producer of the streaming example above -->
```go
textChan <- "Let me check that for you"
textChan <- fishaudio.Flush // speak it now, while the tool runs
```

Realtime speech-to-text differs here: canceling its `ctx` ends the session (see [Realtime Speech-to-Text](#realtime-speech-to-text)).

[Learn more](https://docs.fish.audio/features/text-to-speech/realtime)

### Voice Cloning

**Instant cloning:**

```go
refAudio, err := os.ReadFile("reference.wav")
if err != nil {
	log.Fatal(err)
}
audio, err := client.TTS.Convert(ctx, &fishaudio.ConvertParams{
	Text: "Cloned voice speaking",
	References: []fishaudio.ReferenceAudio{{
		Audio: refAudio,
		Text:  "Text spoken in reference",
	}},
})
```

**Find a voice ID:** list your own voices, then pass a voice's `ID` as `ReferenceID`. Voices from the public library at [fish.audio](https://fish.audio) work too; the ID is in the voice page's URL. `List` returns one page (10 voices unless you set `PageSize`); set `PageNumber` for the next while `HasMore` is true (`voices.HasMore != nil && *voices.HasMore`). Read `Total` as a count only when `TotalIsExact` is true: when you browse the public voice library, it is a paging hint that stops at about 1,000. Both are `*bool`, nil when the response leaves them out. A scoped API key needs the `models:read` scope for this.

```go
voices, err := client.Voices.List(ctx, &fishaudio.ListVoicesParams{SelfOnly: true})
if err != nil {
	log.Fatal(err)
}
for _, v := range voices.Items {
	fmt.Println(v.ID, v.Title)
}
```

**Persistent voice models:**

```go
// Create a voice model for reuse
sample, err := os.ReadFile("voice_sample.wav")
if err != nil {
	log.Fatal(err)
}
voice, err := client.Voices.Create(ctx, &fishaudio.CreateVoiceParams{
	Title:       "My Voice",
	Voices:      [][]byte{sample},
	Description: "Custom voice clone",
})
if err != nil {
	log.Fatal(err)
}

// Wait until training finishes
for voice.State == fishaudio.ModelStateCreated || voice.State == fishaudio.ModelStateTraining {
	time.Sleep(2 * time.Second)
	if voice, err = client.Voices.Get(ctx, voice.ID); err != nil {
		log.Fatal(err)
	}
}
if voice.State != fishaudio.ModelStateTrained {
	log.Fatalf("voice training ended in state %q", voice.State)
}

// Use the created model
audio, err := client.TTS.Convert(ctx, &fishaudio.ConvertParams{
	Text:        "Using my saved voice",
	ReferenceID: voice.ID,
})
```

[Learn more](https://docs.fish.audio/features/voice-cloning)

## Duplex API

The [Duplex API](https://docs.fish.audio/features/duplex-api) is the voice of an agent you build yourself, with your own LLM: one WebSocket per call carries the caller's audio to Fish Audio, tells you when the caller has finished a turn, takes the text of your answer and speaks it, on the same connection. `client.Duplex.Converse` opens it. Run it on your backend, with your API key; it costs $1.00 per session hour.

This program opens a session, has the agent say one line, and hangs up:

```go
package main

import (
	"context"
	"fmt"
	"log"

	fishaudio "github.com/fishaudio/fish-audio-go"
)

func main() {
	client := fishaudio.NewClient() // reads from FISH_API_KEY
	defer client.Close()

	audio := make(chan []byte) // the caller's audio; none here, so the SDK sends silence
	stream, err := client.Duplex.Converse(context.Background(), audio, &fishaudio.DuplexParams{
		Audio: fishaudio.DuplexAudioConfig{Encoding: fishaudio.DuplexEncodingPCMS16LE, SampleRate: 16000},
	}, nil)
	if err != nil {
		log.Fatal(err)
	}
	defer stream.Close()

	// The agent says one line; then the call ends.
	err = stream.ReplyText("r1", "Hello, thanks for calling.", &fishaudio.DuplexReplyTextOptions{Last: true})
	if err != nil {
		log.Fatal(err)
	}

	var speech []byte
	for stream.Next() {
		switch e := stream.Event().(type) {
		case *fishaudio.DuplexAudioEvent:
			speech = append(speech, e.Data...) // 16-bit mono PCM, 16 kHz, silence included
		case *fishaudio.DuplexReplyDoneEvent:
			fmt.Println("The caller heard:", e.HeardText)
			close(audio) // hang up: the events still on their way arrive, then the session ends normally
		}
	}
	if err := stream.Err(); err != nil {
		log.Fatal(err)
	}
	fmt.Println(len(speech), "bytes of audio")
}
```

A phone line, with your own LLM. Your phone provider streams the caller's audio to your backend; each call gets one session. When the caller pauses (`turn.eager`), your LLM starts at once, and the server holds the speech until the caller has really finished (`turn.committed`). The LLM runs in its own goroutine: the loop keeps reading, because the agent's audio never stops:

<!-- example: skip needs a phone line and your own LLM -->
```go
// Message is one line of your LLM's conversation history.
type Message struct {
	Role, Text string
}

// reply is one answer of your LLM, streamed to the caller.
type reply struct {
	id   string
	stop context.CancelFunc
	mu   sync.Mutex
	// forID is the eager turn the reply answers, until that turn is
	// committed: the server holds the speech until then.
	forID string
	ended bool // canceled or replaced: send nothing more
}

// answerCall runs one phone call. callAudio carries the caller's audio as
// your phone provider sends it: µ-law, 8 kHz, 20 ms per chunk. toCaller sends
// the agent's audio back to the call. llm is your own model: it streams the
// text of its answer to the conversation so far.
func answerCall(ctx context.Context, client *fishaudio.Client, callAudio <-chan []byte, toCaller func(pcm []byte),
	llm func(ctx context.Context, history []Message) <-chan string) error {
	audio := make(chan []byte)
	stream, err := client.Duplex.Converse(ctx, audio, &fishaudio.DuplexParams{
		Audio: fishaudio.DuplexAudioConfig{Encoding: fishaudio.DuplexEncodingMulaw, SampleRate: 8000},
		Voice: &fishaudio.DuplexVoice{ReferenceID: "1c8ce946e6c847e6a3b32a88cce2a1e4"}, // Clara
		Turns: &fishaudio.DuplexTurns{Eager: true},
	}, nil)
	if err != nil {
		return err
	}
	defer stream.Close()
	// Your LLM calls end with the call.
	ctx, endCall := context.WithCancel(ctx)
	defer endCall()

	go func() {
		defer close(audio) // the caller hung up: the session ends normally
		for {
			select {
			case chunk, ok := <-callAudio:
				if !ok {
					return
				}
				select {
				case audio <- chunk:
				case <-stream.Done(): // the session ended first
					return
				}
			case <-stream.Done():
				return
			}
		}
	}()

	// send sends the next piece of r, unless r has ended; the lock keeps a
	// commit or a cancel from slipping in between the check and the send.
	send := func(r *reply, text string, last bool) bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.ended {
			return false
		}
		return stream.ReplyText(r.id, text, &fishaudio.DuplexReplyTextOptions{For: r.forID, Last: last}) == nil
	}
	end := func(r *reply) {
		r.mu.Lock()
		r.ended = true
		r.mu.Unlock()
		r.stop()
	}
	replies := 0
	answer := func(messages []Message, eagerID string) *reply {
		replies++
		llmCtx, stop := context.WithCancel(ctx)
		r := &reply{id: fmt.Sprintf("r%d", replies), stop: stop, forID: eagerID}
		go func() {
			defer stop()
			for text := range llm(llmCtx, messages) {
				if !send(r, text, false) {
					return
				}
			}
			send(r, "", true)
		}()
		return r
	}

	var history []Message
	var current *reply           // the answer to the last committed turn
	eager := map[string]*reply{} // eager ID -> the answer prepared for it
	for stream.Next() {
		switch e := stream.Event().(type) {
		case *fishaudio.DuplexAudioEvent:
			toCaller(e.Data) // 16-bit PCM at 8 kHz: encode it to µ-law for the phone line
		case *fishaudio.DuplexTurnEagerEvent:
			// The caller paused: start your LLM on what they said so far.
			messages := append(history[:len(history):len(history)], Message{"user", e.Text})
			eager[e.EagerID] = answer(messages, e.EagerID)
		case *fishaudio.DuplexTurnResumedEvent:
			// The caller went on speaking: drop that answer.
			if r := eager[e.EagerID]; r != nil {
				end(r)
				_ = stream.CancelReply(r.id)
				delete(eager, e.EagerID)
			}
		case *fishaudio.DuplexTurnCommittedEvent:
			history = append(history, Message{"user", e.Text})
			r := eager[e.ApprovedEagerID]
			for _, other := range eager {
				if other != r {
					end(other) // prepared for a pause the caller went past
				}
			}
			clear(eager)
			if r == nil && e.Kind != "turn" {
				break // an aside: the current answer goes on
			}
			// The new answer replaces the current one. End it first, so
			// none of its text can follow the new answer's.
			if current != nil {
				end(current)
			}
			if r != nil {
				r.mu.Lock()
				r.forID = "" // released: no For from now on
				r.mu.Unlock()
			} else {
				r = answer(history[:len(history):len(history)], "") // nothing prepared: answer now
			}
			current = r
		case *fishaudio.DuplexReplyDoneEvent:
			// What the caller heard, never UnheardText: an interrupted
			// answer was not heard to its end.
			if e.HeardText != "" {
				history = append(history, Message{"assistant", e.HeardText})
			}
		default:
			// Other events, and types newer than this SDK (*fishaudio.DuplexUnknownEvent).
		}
	}
	return stream.Err()
}
```

**History: what the caller heard.** Every reply ends with one `DuplexReplyDoneEvent` with its `ReplyID`, a canceled or replaced reply too. Its `HeardText` is what the caller heard; when they talk over the agent, that is only the start of your text, and `UnheardText` is the rest. Put `HeardText` in your LLM's history, never the text you sent.

**Keep the loop reading.** The agent's audio never stops (it includes silence), so events pile up whenever the loop does not call `Next`: 256 wait in the SDK, then it stops reading and the server closes with 4409. Never call your LLM or a tool inside the loop; start it in a goroutine, as above, or the caller's interruption (`DuplexReplyInterruptedEvent`) reaches you late, behind the queued audio.

**Silence fill.** The caller's audio is the session's clock: after 30 seconds without audio the server ends the session (close code 4408). By default the SDK sends silence whenever your audio falls more than 200 ms behind real time, so a source that pauses, or none at all as in the first program, keeps the session open. It adds nothing while your audio keeps up, nor while listening is paused (`PauseListening`). It only fills gaps: it cannot slow audio that comes faster than real time, and a delay of more than 200 ms becomes added silence, with the late audio still sent after it. So send your audio paced in real time, as a phone line does; for a source that is not, such as a file read at once, set `DuplexParams.DisableSilenceFill`.

**Transcription hints.** Set `Keyterms: []string{"Fish Audio"}` in `DuplexParams` to help recognize names or phrases. After `Converse` returns, use `stream.SetKeyterms(ctx, []string{"New York"})` to replace the list or `stream.SetKeyterms(ctx, nil)` to clear it. Check the returned error as you would for `ReplyText`.

**Audio-only turns.** For an LLM that takes audio, set `DuplexTurns{Transcription: fishaudio.Bool(false)}` and `DuplexParams.DisableSilenceFill`. Turn events then carry `AudioStartMS` and `AudioEndMS`, the turn's place in the caller audio you sent, and `Text` is empty. If your source can go quiet, send silence yourself (the session ends after 30 s without audio) and keep it in your copy, so that the offsets match it.

**Events.** Each event is its own type. `DuplexSessionStartedEvent` comes first, with the session's limits, text rules for your LLM's prompt, and audio formats. `DuplexAudioEvent` is the agent's audio, a continuous stream from the start, silence included. The caller's turns are `DuplexTurnEagerEvent`, `DuplexTurnResumedEvent` (the caller only paused), `DuplexTurnCommittedEvent` and `DuplexTurnDroppedEvent`, and, when `DuplexTurns` asks for them, `DuplexTurnBackchannelEvent`, `DuplexTurnInterimEvent`, `DuplexTurnSpeechStartedEvent` and `DuplexTurnSpeechEndedEvent`. Replies have `DuplexReplyStartedEvent`, `DuplexReplyProgressEvent`, `DuplexReplyInterruptedEvent` and `DuplexReplyDoneEvent`. `DuplexAgentSpeechEvent` is a sound of the agent's own, `DuplexSessionEndingEvent` warns of the time limit (with `SessionEnding`), and `DuplexErrorEvent` is an error the session survived. A message type this version of the SDK does not know arrives as `*fishaudio.DuplexUnknownEvent`, with its `Type` and the whole message in `Raw`; a later version may deliver it as its own type, so keep a `default` branch.

**Sending audio.** Send 20 to 100 ms per chunk, in the encoding and rate of `DuplexParams.Audio` (`mulaw` is 8 kHz only), a new slice each time; each chunk goes out as one frame. Nothing is read from the channel before the server has started the session, which is when `Converse` returns. The session can end before your audio does: select on `stream.Done()` next to each send and receive, as above. During `PauseListening` your audio is still sent, and the server does not listen to it; stop sending if the caller must not be heard.

**Replies.** `ReplyText(replyID, text, opts)` sends the next piece of a reply (reply IDs are 1 to 64 characters); set `Last` on the last one. `For` names the eager turn the reply answers, while that turn is not yet committed; the SDK sends it on the first piece only, so passing the same `For` every time is safe. If the turn is committed before your first piece, leave `For` out, as above. A later piece with another `For` is refused with a `*fishaudio.DuplexError`. `Flush` speaks what has arrived without ending the reply, for a short line before a slow tool call. One call takes at most the session's `DuplexLimits.MaxTextBytes` of text (4,096 bytes unless `DuplexSessionStartedEvent` says otherwise): more is refused with a `*fishaudio.DuplexError`, and the session goes on. A new reply ID replaces the reply being spoken; `CancelReply` stops one.

**Ending a call.** Close the audio channel: the SDK closes the session, the events that are still on their way arrive, and `stream.Err()` is nil, unless the server's close code says otherwise. For a goodbye, read until the `DuplexReplyDoneEvent` with the goodbye's `ReplyID` and let your own playback drain (with the silence fill on, a source that just waits keeps the session open), then close the channel. `stream.Close()` ends the session now: it drops events not yet read, the goodbye's last audio among them, and waits at most a second for the server. Leaving the loop with `break` does not close the session, so always `defer stream.Close()`. Canceling `ctx` ends the session too, and `stream.Err()` then matches the context's error.

**Errors.** A refused connection is returned by `Converse` as `*fishaudio.AuthenticationError` (401), `*fishaudio.PaymentRequiredError` (402), `*fishaudio.PermissionDeniedError` (403) or `*fishaudio.RateLimitError` (429, with `RetryAfter`). An error the session survives, such as `invalid_message`, is a `DuplexErrorEvent`. When the server ends the session with an error or a close code other than 1000, `stream.Err()` is a `*fishaudio.DuplexError` with the server's `Code` (from an error the session could not survive) and the `CloseCode` (4408 idle, 4413 session limit, 4429 busy, ...); a close before the session started is one too, returned by `Converse`. A lost connection is a `*fishaudio.WebSocketError`. The SDK does not reconnect: a new connection is a new session.

[Learn more](https://docs.fish.audio/features/duplex-api)

## Voice agents

`client.Agents` manages [voice agents](https://docs.fish.audio/agents/concepts): it creates and publishes them, starts sessions, reads conversations, runs tests, and more. Package `webhooks` checks that a webhook really comes from Fish Audio. This program does the first steps end to end; it then runs a web server, so it keeps running:

<!-- example: skip runs a web server and creates an agent that stays -->
```go
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"

	fishaudio "github.com/fishaudio/fish-audio-go"
	"github.com/fishaudio/fish-audio-go/webhooks"
)

func main() {
	ctx := context.Background()
	client := fishaudio.NewClient() // reads FISH_API_KEY

	// 1. Create an agent. Config has the fields of its configuration, such
	// as the prompt and the voice; see docs.fish.audio/agents/build/configuration.
	agent, err := client.Agents.Create(ctx, &fishaudio.AgentCreatePayload{
		Name:        "Front desk",
		Description: fishaudio.Value("Answers questions about opening hours"),
		Avatar: fishaudio.Value(fishaudio.AgentAvatar{
			OfOrb: &fishaudio.AgentOrbAvatar{Color1: "#2563eb", Color2: "#22d3ee"},
		}),
		Config: fishaudio.Value(fishaudio.AgentConfigPatch{
			Prompt: fishaudio.Value(fishaudio.AgentPromptPatch{
				SystemPrompt: fishaudio.Value("You answer questions about our opening hours. Be brief."),
			}),
		}),
	})
	if err != nil {
		log.Fatal(err)
	}

	// 2. Update it. An update sends only the fields you set:
	agent, err = client.Agents.Update(ctx, agent.AgentID, &fishaudio.AgentUpdatePayload{
		Name:   fishaudio.Value("Front desk (EN)"),       // set a value
		Avatar: fishaudio.Null[fishaudio.AgentAvatar](), // set null: back to the default avatar
		// Description is left out: unchanged.
	})
	if err != nil {
		log.Fatal(err)
	}

	// 3. Publish it and start a session. In your app, a route of your server
	// does this when a user starts a call, and returns session as JSON: the
	// web SDK joins with its Token at its LivekitURL.
	if _, err := client.Agents.Publish(ctx, agent.AgentID, nil); err != nil {
		log.Fatal(err)
	}
	session, err := client.Agents.Sessions.Create(ctx, &fishaudio.AgentSessionCreatePayload{AgentID: agent.AgentID})
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println("agent", agent.AgentID, "session", session.SessionID)

	// 4. Receive the agent's webhooks.
	http.HandleFunc("/fish/webhooks", handleWebhook)
	log.Fatal(http.ListenAndServe(":8080", nil))
}

func handleWebhook(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 10<<20) // read at most 10 MiB before the check
	body, err := io.ReadAll(r.Body)                  // the raw body: the signature covers its bytes
	if err != nil {
		http.Error(w, "cannot read the body", http.StatusBadRequest)
		return
	}
	event, err := webhooks.Unwrap(body, r.Header, os.Getenv("FISH_WEBHOOK_SECRET"))
	var forged *webhooks.SignatureError
	var malformed *webhooks.PayloadError
	switch {
	case errors.As(err, &forged):
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	case errors.As(err, &malformed):
		http.Error(w, "bad payload", http.StatusBadRequest)
		return
	case err != nil:
		// Such as a missing secret: our fault, and a 5xx makes the platform
		// send the webhook again.
		log.Print(err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	if ended := event.Payload.OfCallEnded; ended != nil {
		reason, _ := ended.EndedReason.Get()
		log.Printf("call %s ended: %s", ended.Session.SessionID, reason)
	}
	// Other events: event.Kind names them, event.Payload.RawJSON() has them.
	w.WriteHeader(http.StatusNoContent)
}
```

Run it with `FISH_API_KEY` set and `FISH_WEBHOOK_SECRET` set to a secret you choose. Then add `https://<your server>/fish/webhooks` with that secret to the agent's [webhooks](https://docs.fish.audio/agents/monitor/webhooks#configure-the-endpoint): on its **Webhooks** page in the console, or in `webhooks.post_call` of its configuration with `client.Agents.Config.Update`, and publish again: sessions started after that send their webhooks. Delete the agent with `client.Agents.Delete(ctx, agentID)` when you are done.

`client.Agents.Get` returns the agent; `client.Agents.Config.Get` returns its configuration (the prompt, the voice and the rest), and `client.Agents.Config.Update` changes the draft, which `Publish` puts live.

Every operation of the [Agent API](https://docs.fish.audio/api-reference/endpoint/agent/create-agent) has a method, named as in the Python and JavaScript SDKs: `agents.sessions.create` is `client.Agents.Sessions.Create`, `agents.tests.batches.get` is `client.Agents.Tests.Batches.Get`. IDs in the path come first, then the parameters, then optional `RequestOptions`.

### Outbound campaigns and the do-not-call list

`client.Agents.Campaigns.Create` makes a draft. Add contacts with `Campaigns.Contacts.Add`, then call `Campaigns.Start` to start or schedule the campaign. `Campaigns.Export(ctx, campaignID)` returns the CSV as a string, with one row per contact; `Campaigns.ExportWithParams` takes a `Status`, an `Outcome` or a `FunnelStep` to export only those contacts.

#### Outcomes

Set `Outcomes` when you create a campaign to say what a call can end with. Each call a person answered is sorted into one of them, or into none, and `Campaigns.GetReport` counts the contacts in each, next to the calls by result, by attempt and by hour.

> **To change `Outcomes`, send each existing outcome back with its `ID`.** `Campaigns.Update` replaces them whole: one without an `ID` becomes a new outcome, also under the same name, and the contacts already sorted under the old one fall to `Other`. Sorting them again is a paid `Campaigns.RejudgeOutcomes`. Names must differ within a campaign, funnel steps included and ignoring case.

Start from what `Campaigns.Get` returns. Its `Outcomes.RawJSON()` has every `ID`:

<!-- example: skip changes a campaign of yours -->
```go
campaign, err := client.Agents.Campaigns.Get(ctx, campaignID)
if err != nil {
	log.Fatal(err)
}
var outcomes fishaudio.CampaignOutcomesInput
if err := json.Unmarshal(campaign.Outcomes.RawJSON(), &outcomes); err != nil {
	log.Fatal(err)
}

others, _ := outcomes.Others.Get()
for i := range others {
	if others[i].Name == "Wrong number" {
		others[i].Prompt = fishaudio.Value("Someone else answered.") // the ID stays, and so do its contacts
	}
}
if !slices.ContainsFunc(others, func(o fishaudio.CampaignOutcomeInput) bool { return o.Name == "Moved away" }) {
	others = append(others, fishaudio.CampaignOutcomeInput{Name: "Moved away"}) // no ID: a new outcome
}
outcomes.Others = fishaudio.Value(others)

campaign, err = client.Agents.Campaigns.Update(ctx, campaignID, &fishaudio.CampaignUpdatePayload{
	Outcomes: fishaudio.Value(outcomes),
})
if err != nil {
	log.Fatal(err)
}
```

> **The filters take an `ID`, never a name.** `Outcome` and `FunnelStep`, in `Campaigns.ExportWithParams` and `Campaigns.Contacts.List`, are the `ID` of an outcome from `campaign.Outcomes` or the report; `Outcome` also takes `other` and `do_not_call`. A name matches nothing: the result has no contacts, and there is no error.

Calls answered before a change of `Outcomes` that were never sorted are sorted then, as far as their content is still kept. A call that was sorted keeps the outcome it had: `Outcomes.Outdated` in the report has the number of these calls and what sorting them again would cost. `Campaigns.RejudgeOutcomes` sorts them again and **charges for each of them**:

<!-- example: skip charges for the calls of a campaign of yours -->
```go
report, err := client.Agents.Campaigns.GetReport(ctx, campaignID)
if err != nil {
	log.Fatal(err)
}
fmt.Printf("%d called, %d answered\n", report.Called, report.Answered)
for _, funnel := range report.Outcomes.Funnels {
	for _, step := range funnel.Steps {
		fmt.Printf("%s: %d\n", step.Name, step.Contacts)
	}
}

if outdated := report.Outcomes.Outdated; outdated.Calls > 0 {
	fmt.Printf("sorting %d calls again costs $%s\n", outdated.Calls, outdated.AmountUSD)
	charged, err := client.Agents.Campaigns.RejudgeOutcomes(ctx, campaignID)
	if err != nil {
		// Nothing was charged when Reason is insufficient_credit (402), account_closed (403),
		// outcomes_changed (409) or billing_maintenance (503).
		log.Fatal(err)
	}
	fmt.Printf("charged $%s for %d calls\n", charged.AmountUSD, charged.Calls)
}
```

`RejudgeOutcomes` returns how many calls it sorts again in `Calls` and what was charged for them in `AmountUSD`. The calls are sorted after the answer: the campaign's `OutcomesJudging` is true until that is done, and the report moves until then. The SDK sends `RejudgeOutcomes` once. If the connection is lost or the call times out, the calls may have been charged and be on their way (when the deadline of your `ctx` passes, the error is only `context deadline exceeded` and does not say so): call `GetReport`, where `Outcomes.Outdated.Calls` is 0 once the request was taken. Asked again for the same outcomes, it charges nothing more and `Calls` is 0.

`client.Agents.DoNotCall` manages the numbers your workspace's outbound calls never dial. Use `Add` and `Remove` with phone numbers, or `Delete` with one entry ID.

### Delete sessions

Pass 1 to 100 session IDs in `AgentSessionDeletePayload.SessionIDs` to `client.Agents.Sessions.Delete`. Check `Results` for the outcome of each ID. Deletion removes the transcript, recording and post-call analysis and cannot be undone.

### Optional fields: `Opt[T]`

A field the API may leave out, or that may be null, is an `Opt[T]`. In a request, it has three states, which an update needs:

| You write | Sent | Means, in an update |
| --- | --- | --- |
| nothing (the zero value) | the field is left out | leave it unchanged, unless another field you send changes it |
| `fishaudio.Value(v)` | `"field": v` | set it to `v` |
| `fishaudio.Null[T]()` | `"field": null` | clear it, where the API documents what null does |

In an agent's `KnowledgeBase`, for example, sending a non-empty list of sources in `KnowledgeSourceIDs` without `Enabled` turns `Enabled` on, also when it was off. To keep it off, send `Enabled: fishaudio.Value(false)` with the list. The comment on `client.Agents.Config.Update` lists the other fields that change together, and the call returns the draft as stored.

The API decides what null does for each field. For an agent's `Avatar`, null goes back to the default avatar, as in the program above. For its `Description`, the API ignores null today: send `fishaudio.Value("")` to clear it.

`Value` takes its type from its argument, so a field of an enum type needs a typed constant, such as `fishaudio.Value(fishaudio.AgentsListParamsPublicationStateLive)`, not a string. A required field is a plain Go type, such as `Name string`.

In a response, read an `Opt` with `Get`, which also says whether it was there, or with `Or` and a default:

<!-- example: skip needs the id of one of your agents -->
```go
agent, err := client.Agents.Get(ctx, agentID)
if err != nil {
	log.Fatal(err)
}
if description, ok := agent.Description.Get(); ok {
	fmt.Println(description)
}
fmt.Println(agent.Description.Or("(no description)"))
fmt.Println(agent.Description.IsNull()) // true when the API sent null
```

Every JSON response object also has `RawJSON()`, the object as the API sent it, with fields and values this version of the SDK does not know. A value of an unexpected type does not fail the call: that field is left at its zero value (or absent), and `RawJSON()` still has it.

A field that holds one of several kinds of object, such as an agent's avatar or an item of a session, has one pointer field per kind, and the one that is set is the kind the API sent: `avatar.OfOrb`, `avatar.OfImage`. A kind this version does not know leaves them all nil, with the object in `RawJSON()`.

### Lists and pages

A list returns its first page. `Items` holds that page; `Iter` goes on through the next pages as you read:

```go
page, err := client.Agents.List(ctx, nil)
if err != nil {
	log.Fatal(err)
}
it := page.Iter()
for it.Next() {
	fmt.Println(it.Current().AgentID, it.Current().Name)
}
if err := it.Err(); err != nil {
	log.Fatal(err)
}
```

With Go 1.23 or later, `page.All()` works with `range`. Your own `go.mod` must then say `go 1.23` or later, or the file that uses it must start with `//go:build go1.23`:

<!-- example: skip needs go 1.23 in the caller's go.mod -->
```go
for agent, err := range page.All() {
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(agent.AgentID, agent.Name)
}
```

`page.NextPage(ctx)` asks for one page at a time and returns nil after the last. The SDK stops when the API says there are no more pages, and when a cursor comes back that it already asked for.

### Files

A knowledge source, a background sound or a disclosure clip is uploaded as a `fishaudio.File`. A file named `.md`, `.markdown`, `.txt` or `.text` is sent as text unless you set `ContentType`; the API refuses a text file sent as binary. The SDK reads the file whole before it sends the request.

With `AgentID`, the source belongs to that agent and is added to its draft: publish to put it live. Without it, the source is shared in your workspace and no agent uses it yet.

<!-- example: skip uploads a file of yours to an agent of yours -->
```go
f, err := os.Open("faq.md")
if err != nil {
	log.Fatal(err)
}
defer f.Close()
source, err := client.Agents.Knowledge.Sources.Create(ctx, &fishaudio.KnowledgeSourcesCreateParams{
	Source:  fishaudio.File{Name: "faq.md", Content: f},
	AgentID: fishaudio.Value(agentID),
})
if err != nil {
	log.Fatal(err)
}
fmt.Println(source.KnowledgeSourceID)
```

A frequency read from a source goes back into `Update` or `CreateFromURL` as a string: `if f, ok := src.RefreshFrequency.Get(); ok { params.RefreshFrequency = fishaudio.Value(string(f)) }`.

### Webhooks, inbound calls and tool requests

`webhooks.Unwrap(body, header, secret)` checks the signature of a webhook or an inbound-call request and returns the event, as in the program above: `event.Kind` is its name, such as `call.ended`, and one field of `event.Payload` is set for the events this version knows (`OfCallEnded`, `OfCallAnalyzed`, `OfPhoneCallDialFinished`, `OfCallLLMFallback`, `OfCallInbound`). Answer an inbound call with a `fishaudio.InboundCallResponse` encoded as JSON. Every field is optional:

<!-- example: skip answers call.inbound in handleWebhook of the program above -->
```go
if event.Payload.OfCallInbound != nil {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(fishaudio.InboundCallResponse{
		DynamicVariables: fishaudio.Value(map[string]any{"name": "Renée"}),
		// Changes to the agent's configuration for this call only.
		Overrides: fishaudio.Value(fishaudio.AgentSessionOverridesPayload{
			Prompt: fishaudio.Value(fishaudio.AgentPromptPatch{FirstMessage: fishaudio.Value("Hi Renée!")}),
		}),
		EndUserID:    fishaudio.Value("customer-42"),                    // your ID for the caller
		Metadata:     fishaudio.Value(map[string]any{"plan": "pro"}),    // yours, stored with the session
		LLMExtraBody: fishaudio.Value(map[string]any{"tenant": "acme"}), // sent to your custom LLM
	})
	return
}
```

A field the API would refuse is left out and the call goes on: the session's `InitWebhookIgnored` lists it.

A [webhook tool](https://docs.fish.audio/agents/build/webhook-tools) sends the body its template makes, so check it with `webhooks.Verify(body, header, secret)`, which returns the body to decode into your own type.

Both need the raw body as it arrived: the signature covers its exact bytes, so a body that was decoded and encoded again does not match. They return a `*webhooks.SignatureError` when the request is not proven to come from Fish Audio (answer 401) and a `*webhooks.PayloadError` when the signature is right but the body is not what they read. While you rotate a secret, pass both. An empty secret is refused, so pass only the ones that are set:

<!-- example: skip replaces the Unwrap line of handleWebhook in the program above -->
```go
var secrets []string
for _, name := range []string{"FISH_WEBHOOK_SECRET", "FISH_WEBHOOK_SECRET_OLD"} {
	if secret := os.Getenv(name); secret != "" {
		secrets = append(secrets, secret)
	}
}
event, err := webhooks.Unwrap(body, r.Header, secrets...)
```

### Test batches

`client.Agents.Tests.Batches.Wait` waits until every run of a batch has finished. A finished batch is not a passed one: compare `Passed` with `RunCount`. The agent needs [tests](https://docs.fish.audio/agents/test/agent-tests) first, and test runs are billed.

<!-- example: skip runs the billed tests of an agent of yours -->
```go
batch, err := client.Agents.Tests.Batches.Create(ctx, agentID, &fishaudio.TestsBatchesCreateParams{All: fishaudio.Value(true)})
if err != nil {
	log.Fatal(err)
}
batch, err = client.Agents.Tests.Batches.Wait(ctx, agentID, batch.BatchID)
if err != nil {
	log.Fatal(err) // a *fishaudio.BatchTimeoutError after 30 minutes, or at ctx's deadline
}
fmt.Printf("%d of %d passed\n", batch.Passed, batch.RunCount)
```

### Retries, timeouts and errors

The SDK sends a read again on 408, 429, 5xx and a failed or lost connection (an `*fishaudio.APIConnectionError` that is not a timeout), twice by default, after the wait the API asks for (up to 60 s; a longer one is returned to you as `APIError.RetryAfter`) or a short backoff. Most writes are sent once. If the connection is lost after a write went out, the error says what the API may have done and what to do for that call: for example, that `Agents.Create` may have created the agent (list your agents before you create it again; with an `ImportID`, a repeat answers 409), that sending `Agents.Update` again is safe, or that `TTS.Convert` may have generated the audio and sending it again may bill it twice. When the effect of a second request is unknown, the error says to check before you send it again. The same holds for `TTS.Convert`, `TTS.Stream`, `TTS.ConvertWithTimestamps`, `TTS.StreamWithTimestamps`, `ASR.Transcribe` and the voice writes; a connection that never opened (refused, host not found, TLS handshake) says nothing of the kind.

`client.Agents.Calls.Create` and `client.Agents.Campaigns.Create` use the same `Idempotency-Key` on every attempt of a request, so a retry never dials twice or creates a second campaign. Pass `RequestOptions{IdempotencyKey: fishaudio.Value(key)}` to keep the key across your own retries.

Set the number of retries with `fishaudio.WithMaxRetries(n)` on the client or `RequestOptions{MaxRetries: fishaudio.Value(n)}` on a call. Each attempt has its own time limit: the client's (`WithTimeout`), or `RequestOptions.Timeout` for one call; a timeout is not sent again. A 409 is a `*fishaudio.ConflictError`, and every `APIError` has the API's `Reason`, the fields that failed validation in `Errors`, `RequestID`, `TraceID` and `ErrorCode` (see [Error Handling](#error-handling)).

### Operations without a method

`client.Request` calls an operation of the API that this version of the SDK has no method for yet, with the client's key, retries (for a GET) and errors. It returns the status, headers and body bytes, so it also works for audio. Escape an id you put in the path with `url.PathEscape`:

```go
resp, err := client.Request(ctx, "GET", "/v1/agent/llm-models", nil)
if err != nil {
	log.Fatal(err)
}
var models map[string]any
if err := resp.JSON(&models); err != nil {
	log.Fatal(err)
}
```

## Resource Clients

| Resource         | Description      | Key Methods                              |
|------------------|------------------|------------------------------------------|
| `client.TTS`     | Text-to-speech   | `Convert()`, `Stream()`, `StreamWebSocket()` |
| `client.ASR`     | Speech recognition | `Transcribe()`, `StreamWebSocket()`      |
| `client.Duplex`  | Duplex API       | `Converse()`; see [Duplex API](#duplex-api) |
| `client.Voices`  | Voice management | `List()`, `Get()`, `Create()`, `Update()`, `Delete()` |
| `client.Account` | Account info     | `GetCredits()`, `GetPackage()`, `GetBillingUsage()` (daily usage and cost of the whole team, with a `billing:read` key) |
| `client.Auth`    | Tokens for browsers and apps | `Tokens.Create()`            |
| `client.Agents`  | Voice agents     | `Create()`, `Publish()`, `Sessions.Create()`, `Sessions.Delete()`, and every operation of the Agent API; see [Voice agents](#voice-agents) |
| `client.Agents.Campaigns` | Outbound campaigns (Beta) | `List()`, `Create()`, `Get()`, `Update()`, `Delete()`, `Start()`, `Pause()`, `Resume()`, `Stop()`, `Export()`, `ExportWithParams()`, `GetReport()`, `RejudgeOutcomes()` |
| `client.Agents.Campaigns.Contacts` | Campaign contacts (Beta) | `List()`, `Add()`, `Get()`, `Delete()`, `Clear()` |
| `client.Agents.DoNotCall` | Workspace do-not-call list | `List()`, `Add()`, `Remove()`, `Delete()` |
| `client.Agents.DataRetention` | How long an agent's conversations are kept | `Get()`, `Update()` (`Hours: fishaudio.Value(0)` deletes after each call, `fishaudio.Null[int]()` follows the team default) |
| `client.Agents.Knowledge.Sources` | Documents and web pages an agent answers from | `Create()` (a file), `CreateFromURL()` (a web page; `RefreshFrequency` reads it again daily or weekly), `Refresh()` to read a web page again, `Get()`, `Update()`, `Delete()`, `List()` |

Check your API credit (a scoped API key needs the `billing:read` scope, which only a team owner or admin can grant):

```go
credits, err := client.Account.GetCredits(ctx, nil)
if err != nil {
	log.Fatal(err)
}
fmt.Println("API credit:", credits.Credit) // a decimal number in a string
```

## Timeouts and long audio

By default (no `WithTimeout`), text to speech over HTTP (`TTS.Stream`, `TTS.Convert`, `TTS.StreamWithTimestamps`, `TTS.ConvertWithTimestamps`) is limited per wait, not in total:

- The final response headers must arrive within `DefaultTimeout` (240 s): connecting, sending the request, redirects and waiting for the headers (and reading the body of an error response, which keeps its status error).
- Once audio is coming, there is no limit on the total: a 30-minute chapter that takes 6 minutes to generate finishes with the default client, as long as each read of the audio returns within 240 s.
- If the server stops sending, the stream ends with a timeout error: each read of the audio, and closing the stream, must return within 240 s, or the SDK cancels the request. Each read that returns starts a fresh 240 s, and between your calls nothing runs, so pausing playback does not cut the stream. Close a stream you stop reading: an abandoned stream stays open until it is closed or its context ends. Read a stream from one goroutine at a time.
- The total time of a call is bounded by its context. To cap it, put a deadline on `ctx`:

```go
ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
defer cancel()

stream, err := client.TTS.Stream(ctx, &fishaudio.StreamParams{Text: longText})
if err != nil {
	return err
}
defer stream.Close()
audio, err := stream.Collect()
```

Every other HTTP request (speech to text, voices, account) is limited to 240 s, response body included. A voice or account read that is sent again gets 240 s for each attempt.

A timeout of this default limit satisfies `errors.Is(err, context.DeadlineExceeded)` (with a context type of your own that passes its deadline on late, it may be reported before the context's error), and `errors.As(err, &netErr)` finds a `net.Error` whose `Timeout()` is true. (A timeout of `WithTimeout(d)` comes from net/http: `Timeout()` is true; `errors.Is(err, context.DeadlineExceeded)` is true on current Go but not on Go 1.22.) A timeout before the response, of this limit, of `WithTimeout(d)`, of `RequestOptions.Timeout` or of opening a WebSocket, is also an `*fishaudio.APIConnectionError` whose `Timeout()` is true; the end of your context's deadline is not. `Collect` and `Convert` return no audio when the stream fails; to keep what arrived, read with `Next` and `Bytes`. The same holds for `ConvertWithTimestamps`; on its stream, read with `Next` and `Event().Audio`. A timeout while reading a timestamp stream is a `*fishaudio.TTSStreamError` of kind `TTSStreamIncomplete` that wraps the timeout error, so `errors.Is` and `errors.As` above still find it.

`WithTimeout(d)` sets one limit on the whole of every HTTP request, response body included, text to speech too: an audio stream that lasts longer than `d` is cut. `WithTimeout(0)` removes the limit; the context then bounds each call. A client passed with `WithHTTPClient` that has its own `Timeout` is used as given, and its `Timeout` also covers the audio; a client without one gets the default behaviour above.

WebSocket streams (`TTS.StreamWebSocket`, realtime transcription) do not use these limits: opening the connection is limited to 45 s, or to the context's deadline if that is sooner, and the SDK puts no limit on an open stream. Like HTTP requests, they go through the proxy set in `HTTPS_PROXY`, unless `NO_PROXY` lists the host.

## Error Handling

```go
import "errors"

audio, err := client.TTS.Convert(ctx, &fishaudio.ConvertParams{Text: "Hello!"})
if err != nil {
	var authErr *fishaudio.AuthenticationError
	var paymentErr *fishaudio.PaymentRequiredError
	var badRequestErr *fishaudio.BadRequestError
	var rateLimitErr *fishaudio.RateLimitError
	var unprocessableErr *fishaudio.UnprocessableEntityError
	var apiErr *fishaudio.APIError
	var connErr *fishaudio.APIConnectionError

	switch {
	case errors.As(err, &authErr):
		fmt.Println("Authentication failed:", authErr)
	case errors.As(err, &paymentErr):
		fmt.Println("No API credit for this model, or the key reached its spend limit:", paymentErr)
	case errors.As(err, &badRequestErr):
		fmt.Printf("Invalid request: %v\n", badRequestErr)
	case errors.As(err, &rateLimitErr):
		fmt.Println("Rate limit exceeded")
	case errors.As(err, &unprocessableErr):
		fmt.Printf("Invalid request: %v\n", unprocessableErr)
	case errors.As(err, &apiErr):
		fmt.Printf("API error: %v\n", apiErr)
	case errors.As(err, &connErr):
		fmt.Println("No answer from the API, the connection failed:", connErr)
	default:
		fmt.Printf("Error: %v\n", err)
	}
}
```

| Status | Type |
| --- | --- |
| 400 | `*BadRequestError` |
| 401 | `*AuthenticationError` |
| 402 | `*PaymentRequiredError` (no API credit for the model, or the key reached its spend limit) |
| 403 | `*PermissionDeniedError` |
| 404 | `*NotFoundError` |
| 409 | `*ConflictError` |
| 422 | `*UnprocessableEntityError` |
| 429 | `*RateLimitError` |
| 500 and above | `*ServerError` |
| any other | `*APIError` |

Every one of them is an `*APIError` for `errors.As`, with the same fields, such as `StatusCode`, `Message`, `Reason`, `TraceID` and `ErrorCode`. Match them with `errors.As`, as above. `PermissionDeniedError` (403) and `UnprocessableEntityError` (422) have these names since v1.19.0; the older names `PermissionError` and `ValidationError` still work: they are the same types.

The SDK sends a read again on 408, 429, 5xx and a failed connection that is not a timeout, twice by default: `Voices.List`, `Voices.Get`, `Account.GetCredits`, `Account.GetPackage`, `Account.GetBillingUsage`, the reads of `client.Agents` and a GET with `Client.Request`. It waits as the API asks (`Retry-After`, up to 60 s; a longer wait is returned as `APIError.RetryAfter`) or a short backoff, and the error you get is that of the last attempt. A context that ends during the wait ends the call with `ctx.Err()`; a voice or account read whose deadline comes before the end of the wait returns the API's error at once instead. A voice or account read whose connection is lost after a success status arrived is not sent again; a read of `client.Agents` is. Text to speech, speech to text and the writes are sent once, except `client.Agents.Calls.Create` and `client.Agents.Campaigns.Create` (see [Retries, timeouts and errors](#retries-timeouts-and-errors)). `fishaudio.WithMaxRetries(n)` sets the number of retries; `WithMaxRetries(0)` turns them off.

When no answer arrived because the connection failed (refused, host not found, TLS handshake, proxy, lost before the response) or timed out, every call returns an error in which `errors.As` finds an `*fishaudio.APIConnectionError`: HTTP calls of every service, and the opening of a WebSocket stream. `Timeout()` tells a timeout apart. It is not returned when your context was canceled or its deadline passed. `errors.Is` then finds `ctx.Err()` for `client.Agents`, `client.Auth` and `Client.Request`, and both `ctx.Err()` and the cause of a context canceled with one (`context.WithCancelCause`) for the opening of a WebSocket stream. In the other HTTP calls, canceled before the response arrives, it finds `ctx.Err()` or, from Go 1.23 and for a context canceled with a cause, sometimes only that cause, depending on the HTTP version and on the moment; canceled while the response is read, it may find neither. So ask the context, not the error: `ctx.Err()` tells that it was canceled, `context.Cause(ctx)` why. `errors.Is` and `errors.As` also find the transport's error inside it, such as `syscall.ECONNREFUSED`, a `*net.OpError` or the `*url.Error`. `client.Agents`, `client.Auth` and `Client.Request` also return it if the connection drops while they read a 2xx response body. A failed connection does not tell whether the API got the request, so send a write again only when doing it twice is safe (see [Retries, timeouts and errors](#retries-timeouts-and-errors)).

`client.Agents`, `client.Auth` and `Client.Request` mask the configured API key in the error text they build, as a best effort. Other calls do not. The underlying error can still contain the key.

**Known limits.** With a custom transport, a SOCKS5 proxy, tracing hooks or an overridden `Authorization` header, the rules above can fail. `Timeout()` can be `false` for a real timeout, as when a SOCKS5 proxy does not answer its greeting. A non-network failure can be reported as a connection error. A transport that turns your canceled request into another error can hide `ctx.Err()`. Error text can contain what the transport or proxy echoed, such as an overridden `Authorization` header. Do not log error text from an untrusted transport alongside secrets.

Even with the default client, an `APIConnectionError` does not always mean the network failed. The base URL may lack a host or use an unsupported scheme. For WebSocket streams, it may have an invalid port or URL escape. Check your base URL before you retry. `client.Agents`, `client.Auth` and `Client.Request` can also report an `APIConnectionError` if Go cannot decompress a 2xx response body. Invalid gzip data is one example.

If you reuse a context canceled with `context.WithCancelCause`, check `ctx.Err()` first because `errors.As` can find an earlier `APIConnectionError` passed as the cause.

**Malformed redirects in Go.** If `net/http` tries to follow a redirect and cannot parse its `Location`, it discards the response. HTTP calls to TTS, ASR, Voices and Account can then report an `APIConnectionError` even though the server answered. The same can happen if the redirect uses a scheme Go does not support, such as `ftp://`. Check the redirect target before you retry. `client.Agents`, `client.Auth` and `Client.Request` report the redirect as an `APIError`.

If the SDK's time limit expires while `client.Agents` or `Client.Request` reads a 4xx or 5xx response body, the call reports a timeout. You get an `APIConnectionError` with `Timeout() == true` instead of the HTTP status. HTTP calls to TTS, ASR, Voices and Account still report the status.

`APIError.Message`, and so the error's text, is the API's own reason, such as `speed must be in [0.5, 2.0]`. From a JSON body of at most 64 KiB it is the first text among, in order: `message`; `detail`; validation entries, as their location and `msg` (`page_size: Must be at least 1`, the first that fit, then `(and N more)`; numbers in a location as sent; a location longer than 100 characters keeps its end); `detail.message`; `detail.code`; `error`; `code`. Other fields of a validation entry, which may hold your input, are never shown, nor is JSON the SDK does not recognize. A body that is not JSON gives its text, such as a proxy's error page, when the response has exactly one `Content-Type` value, which Go's `mime.ParseMediaType` accepts, of type `text/plain` or `text/html`. Everything else gives the HTTP status text, such as `Bad Request`: JSON with none of those fields, a JSON body over 64 KiB (not read, so the work for a message stays small), text that may be JSON, whole or cut: it starts with `{`, `[` or a quote, or is a number, `true`, `false` or `null` once trimmed (so `[warn] upstream refused` gives the status text, and `429 try again` is shown), another, a missing or a malformed `Content-Type`, and a body that is not clean UTF-8 text. The reason is one line of at most 300 characters. A 401 to a request the SDK sent without a key or token, as from `NewClient()` without `FISH_API_KEY` or `WithAPIKey`, adds `No API key was sent: export FISH_API_KEY or pass fishaudio.WithAPIKey.` after it. (A key that a `WithHTTPClient` transport adds reaches HTTP calls only: a WebSocket goes out without it and gets this sentence.) A 401 that says the key is invalid (the code `invalid_api_key`, or the text `Invalid token` or `Invalid CLI access token`) adds `Check your API key, set with FISH_API_KEY or fishaudio.WithAPIKey.` instead, whatever was sent, and a 403 whose `x-fish-required-scope` header names the scope the key or token lacks adds it, such as `Missing scope: tts:write.` That sentence is left out when the API's text already names the scope, and when the header is not one plain scope name (two names of up to 24 lowercase letters or `_` each, joined by `:`). `Body` holds the response body as received.

When the server answers a WebSocket upgrade with an HTTP error status (400 or above), `TTS.StreamWebSocket` and `ASR.StreamWebSocket` return an error in which `errors.As` finds the type for that status, as in the table above, built the same way, from the part of the body that was received: at most its first 1,024 bytes. JSON gives a message only if that part is complete, and text gives an excerpt without a character the cut split. Another response that does not upgrade, such as a proxy's `200` or `302`, gives an `APIError` from `ASR.StreamWebSocket` but only a dial error from `TTS.StreamWebSocket`, so `errors.As` finds no `APIError` there.

When you contact support, include the trace id and the error code. `TraceID` is the `x-fish-trace-id` header. `ErrorCode` is the API's machine-readable code, such as `invalid_api_key`: the `x-fish-error-code` header, else the `reason` or `code` of the body. Either is `""` when the API did not send it. Both come from the response, so only short plain tokens are accepted: anything else gives `""`. `Reason` has the body's value as sent, on an error status only. `ErrorCode` is not taken from the body of an error response over 64 KiB, nor in the body of a refused WebSocket handshake that is 1,024 bytes or more, or whose `Content-Length` does not show that it was received whole (a chunked body). An error with an empty `Body`, such as an answer to `TTS.StreamWithTimestamps` that is not an event stream, has the header's code only. `Header` has all the headers of the response.

<!-- example: continues -->
```go
var apiErr *fishaudio.APIError
if errors.As(err, &apiErr) {
	fmt.Println(apiErr.TraceID, apiErr.ErrorCode)
}
```

### Trace IDs

Responses to speech and transcription requests carry an `x-fish-trace-id` header. Include it when you contact support about a request, also one that succeeded but sounds wrong. An `*fishaudio.APIError` and a `*fishaudio.TTSStreamError` have it as `TraceID`. The stream that `TTS.Stream` returns has the response headers:

```go
stream, err := client.TTS.Stream(ctx, &fishaudio.StreamParams{Text: "Hello!"})
if err != nil {
	return err // the stream could not be opened
}
audio, err := stream.Collect()
traceID := stream.Header.Get("x-fish-trace-id") // also set when Collect fails
if err != nil {
	return fmt.Errorf("trace %s: %w", traceID, err)
}
```

`TTS.StreamWebSocket` and `ASR.StreamWebSocket` return a stream with the same `Header` field (the headers of the handshake response), and `ASR.Transcribe` returns them as `result.Header`, next to `result.RequestID`. `TTS.StreamWithTimestamps` returns a stream with `Header` too, `TTS.ConvertWithTimestamps` returns `result.Header`, and every error of theirs after the headers (`*fishaudio.TTSStreamError`, or the `*fishaudio.APIError` for an answer that is not an event stream) has them in `Header` too. `TTS.Convert` returns only the audio; use `TTS.Stream` and `Collect` when you need the headers. A header the API did not send reads as `""`.

## Tracing

The SDK does not create spans or inject trace headers itself. Your application propagates the W3C `traceparent`.

Every HTTP call goes through the client passed to `WithHTTPClient`, so an `otelhttp` transport covers them all:

<!-- example: skip needs the OpenTelemetry packages -->
```go
otel.SetTextMapPropagator(propagation.TraceContext{})

client := fishaudio.NewClient(fishaudio.WithHTTPClient(&http.Client{
	Transport: otelhttp.NewTransport(http.DefaultTransport),
}))
```

`TTS.StreamWebSocket` and `ASR.StreamWebSocket` do not use that client. Put the trace on their handshake with `WebSocketOptions.Header`. `ctx` must carry a span; without one, `Inject` adds nothing:

<!-- example: skip needs the OpenTelemetry packages -->
```go
h := http.Header{}
propagation.TraceContext{}.Inject(ctx, propagation.HeaderCarrier(h))
opts := fishaudio.DefaultWebSocketOptions()
opts.Header = h
wsStream, err := client.TTS.StreamWebSocket(ctx, textChan, params, opts)
```
