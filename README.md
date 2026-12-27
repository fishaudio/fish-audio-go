<picture>
  <source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/fishaudio/fish-audio-go/refs/heads/main/.github/assets/banner-dark.svg" />
  <img alt="Fish Audio Go SDK" src="https://raw.githubusercontent.com/fishaudio/fish-audio-go/refs/heads/main/.github/assets/banner-light.svg" />
</picture>

# Fish Audio Go SDK

[![GitHub Release](https://img.shields.io/github/v/release/fishaudio/fish-audio-go)](https://github.com/fishaudio/fish-audio-go/releases)
[![Go Reference](https://pkg.go.dev/badge/github.com/fishaudio/fish-audio-go.svg)](https://pkg.go.dev/github.com/fishaudio/fish-audio-go)
[![Go version](https://img.shields.io/github/go-mod/go-version/fishaudio/fish-audio-go)](https://github.com/fishaudio/fish-audio-go/blob/main/go.mod)
[![codecov](https://codecov.io/gh/fishaudio/fish-audio-go/branch/main/graph/badge.svg)](https://codecov.io/gh/fishaudio/fish-audio-go)
[![License](https://img.shields.io/github/license/fishaudio/fish-audio-go)](https://github.com/fishaudio/fish-audio-go/blob/main/LICENSE)

The official Go library for the [Fish Audio](https://fish.audio/?utm_source=sdk_readme&utm_medium=referral&utm_campaign=go&utm_content=intro) API: text-to-speech, speech-to-text, voice cloning and voice agents.

**[Docs](https://docs.fish.audio/overview/capabilities?utm_source=sdk_readme&utm_medium=referral&utm_campaign=go&utm_content=nav)** · [SDK guide](https://github.com/fishaudio/fish-audio-go/blob/main/docs/guide.md) · [API reference](https://pkg.go.dev/github.com/fishaudio/fish-audio-go) · [Get an API key](https://fish.audio/app/api-keys/?utm_source=sdk_readme&utm_medium=referral&utm_campaign=go&utm_content=nav) · [Migrate from ElevenLabs](https://docs.fish.audio/developer-guide/compat/migrate-from-elevenlabs?utm_source=sdk_readme&utm_medium=referral&utm_campaign=go&utm_content=nav) · [Discord](https://discord.gg/dF9Db2Tt3Y)

> **New: [S3 Pro](https://fish.audio/s3-pro/?utm_source=sdk_readme&utm_medium=referral&utm_campaign=go&utm_content=promo)**, our newest text-to-speech model, is the default in this SDK. Leave `Model` out and you get it.

## Install

In a new directory, run `go mod init example.com/hello` first. Then add the SDK:

```bash
go get github.com/fishaudio/fish-audio-go
```

Requires Go 1.22 or later.

## Quick start

Get an API key from [fish.audio/app/api-keys](https://fish.audio/app/api-keys/?utm_source=sdk_readme&utm_medium=referral&utm_campaign=go&utm_content=quickstart) and set it as `FISH_API_KEY`:

```bash
export FISH_API_KEY=your_api_key_here
```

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

	// Generate audio (MP3 by default) and save it to a file
	audio, err := client.TTS.Convert(context.Background(), &fishaudio.ConvertParams{
		Text: "Hello, world!",
		// Model: fishaudio.ModelS3ProFree, // free under fair-use limits; see below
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

Save it as `main.go` next to `go.mod` and run `go run .`.

S3 Pro uses API credit, and on a $0 balance the call above returns a `*fishaudio.PaymentRequiredError` (HTTP 402). To try it for free, uncomment the `Model` line: `ModelS3ProFree` is the same model, free under fair-use limits.

The [SDK guide](https://github.com/fishaudio/fish-audio-go/blob/main/docs/guide.md#authentication) covers passing the key in code, and [Text-to-speech](https://github.com/fishaudio/fish-audio-go/blob/main/docs/guide.md#text-to-speech) covers voices and models.

## Building with an AI coding assistant?

Give your assistant the Fish Audio docs skills, which describe the SDKs and the API:

```bash
npx skills add fishaudio/docs
```

Or point it at [docs.fish.audio/llms.txt](https://docs.fish.audio/llms.txt), or connect it to the docs MCP server at `https://docs.fish.audio/mcp`.

## What you can do

| Feature | In this SDK | Read more |
|---|---|---|
| Text-to-speech, with word timestamps | `client.TTS.Convert()`, `client.TTS.Stream()`, `client.TTS.ConvertWithTimestamps()`, `client.TTS.StreamWithTimestamps()` | [Guide](https://github.com/fishaudio/fish-audio-go/blob/main/docs/guide.md#text-to-speech) · [Docs](https://docs.fish.audio/features/text-to-speech?utm_source=sdk_readme&utm_medium=referral&utm_campaign=go&utm_content=features) |
| Speech-to-text | `client.ASR.Transcribe()` | [Guide](https://github.com/fishaudio/fish-audio-go/blob/main/docs/guide.md#speech-to-text) · [Docs](https://docs.fish.audio/features/speech-to-text?utm_source=sdk_readme&utm_medium=referral&utm_campaign=go&utm_content=features) |
| Real-time text-to-speech | `client.TTS.StreamWebSocket()` | [Guide](https://github.com/fishaudio/fish-audio-go/blob/main/docs/guide.md#real-time-streaming) · [Docs](https://docs.fish.audio/features/text-to-speech/realtime?utm_source=sdk_readme&utm_medium=referral&utm_campaign=go&utm_content=features) |
| Real-time speech-to-text | `client.ASR.StreamWebSocket()` | [Guide](https://github.com/fishaudio/fish-audio-go/blob/main/docs/guide.md#realtime-speech-to-text) · [Docs](https://docs.fish.audio/features/speech-to-text/realtime?utm_source=sdk_readme&utm_medium=referral&utm_campaign=go&utm_content=features) |
| Voice conversations with your own LLM (Duplex API) | `client.Duplex.Converse()` | [Guide](https://github.com/fishaudio/fish-audio-go/blob/main/docs/guide.md#duplex-api) · [Docs](https://docs.fish.audio/features/duplex-api?utm_source=sdk_readme&utm_medium=referral&utm_campaign=go&utm_content=features) |
| Voice cloning and your voices | `client.Voices.Create()`, `client.Voices.List()` | [Guide](https://github.com/fishaudio/fish-audio-go/blob/main/docs/guide.md#voice-cloning) · [Docs](https://docs.fish.audio/features/voice-cloning?utm_source=sdk_readme&utm_medium=referral&utm_campaign=go&utm_content=features) |
| Voice agents | `client.Agents.Create()`, `client.Agents.Sessions.Create()`, `webhooks.Unwrap()` | [Guide](https://github.com/fishaudio/fish-audio-go/blob/main/docs/guide.md#voice-agents) · [Docs](https://docs.fish.audio/agents/concepts?utm_source=sdk_readme&utm_medium=referral&utm_campaign=go&utm_content=features) |
| Tokens for browsers and apps | `client.Auth.Tokens.Create()` | [Guide](https://github.com/fishaudio/fish-audio-go/blob/main/docs/guide.md#tokens-for-browsers-and-apps) · [Docs](https://docs.fish.audio/developer-guide/getting-started/ephemeral-tokens?utm_source=sdk_readme&utm_medium=referral&utm_campaign=go&utm_content=features) |
| Account credit and billing usage | `client.Account.GetCredits()`, `client.Account.GetBillingUsage()` | [Guide](https://github.com/fishaudio/fish-audio-go/blob/main/docs/guide.md#resource-clients) · [Docs](https://docs.fish.audio/api-reference/endpoint/billing/get-billing-usage?utm_source=sdk_readme&utm_medium=referral&utm_campaign=go&utm_content=features) |
| Timeouts and long audio | `fishaudio.WithTimeout()` | [Guide](https://github.com/fishaudio/fish-audio-go/blob/main/docs/guide.md#timeouts-and-long-audio) |
| Errors, trace IDs, tracing | `*fishaudio.APIError` and its typed errors | [Errors](https://github.com/fishaudio/fish-audio-go/blob/main/docs/guide.md#error-handling) · [Trace IDs](https://github.com/fishaudio/fish-audio-go/blob/main/docs/guide.md#trace-ids) · [Tracing](https://github.com/fishaudio/fish-audio-go/blob/main/docs/guide.md#tracing) · [Docs](https://docs.fish.audio/api-reference/errors?utm_source=sdk_readme&utm_medium=referral&utm_campaign=go&utm_content=features) |

## Errors

If the API returns an HTTP error status, use `errors.As` to match `*fishaudio.APIError` or a specific type such as `*fishaudio.RateLimitError`. If the connection fails or times out before a response, `errors.As` finds an `*fishaudio.APIConnectionError`. If your context ends the call, check the context error or its cause instead.

The SDK already sends a read (voices, account, `client.Agents`, a GET with `Client.Request`) again on 408, 429, 5xx or a failed connection that is not a timeout, twice by default; `fishaudio.WithMaxRetries(0)` turns that off. Text to speech, speech to text and most writes are sent once. So the error you get is the last attempt's:

```go
voices, err := client.Voices.List(ctx, nil)
var rateErr *fishaudio.RateLimitError
var connErr *fishaudio.APIConnectionError
switch {
case errors.As(err, &rateErr):
	return fmt.Errorf("rate limited, wait %v: %w", rateErr.RetryAfter.Or(0), err)
case errors.As(err, &connErr):
	return fmt.Errorf("no answer from the API (timeout: %v): %w", connErr.Timeout(), err)
case err != nil:
	return err
}
fmt.Println(len(voices.Items), "voices on this page")
```

More in the [guide](https://github.com/fishaudio/fish-audio-go/blob/main/docs/guide.md#error-handling).

## Coming from ElevenLabs?

Calling the ElevenLabs API from Go over HTTP? Point your requests at `https://api.fish.audio/compat/elevenlabs` and send your Fish Audio API key in the `xi-api-key` header. Your ElevenLabs `model_id` values keep working there; voice IDs become your Fish voice IDs (or `default`). The [migration guide](https://docs.fish.audio/developer-guide/compat/migrate-from-elevenlabs?utm_source=sdk_readme&utm_medium=referral&utm_campaign=go&utm_content=migrate) lists what is supported. Or switch to this SDK: `ReferenceID` takes the place of the ElevenLabs voice ID.

## Contributing · Support · License

[Contributing](https://github.com/fishaudio/fish-audio-go/blob/main/CONTRIBUTING.md) · [Issues](https://github.com/fishaudio/fish-audio-go/issues) · [Discord](https://discord.gg/dF9Db2Tt3Y) · Licensed under [Apache-2.0](https://github.com/fishaudio/fish-audio-go/blob/main/LICENSE)
