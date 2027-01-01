# Changelog

## [1.19.0](https://github.com/fishaudio/fish-audio-go/compare/v1.18.1...v1.19.0) (2027-01-01)


### Features

* PermissionDeniedError and UnprocessableEntityError; the old names stay as aliases ([#146](https://github.com/fishaudio/fish-audio-go/issues/146)) ([10c3c40](https://github.com/fishaudio/fish-audio-go/commit/10c3c4039da32f4f8f6b654e1b54d1463923a4d8))


### Bug Fixes

* an ended text-to-speech stream takes no waiting text ([#144](https://github.com/fishaudio/fish-audio-go/issues/144)) ([e8c7dd7](https://github.com/fishaudio/fish-audio-go/commit/e8c7dd78fa7b796694b3377eca5c4399f94f1f9a))

## [1.18.1](https://github.com/fishaudio/fish-audio-go/compare/v1.18.0...v1.18.1) (2026-12-28)


### Bug Fixes

* a call canceled while its answer is read never returns a cut answer as success ([#139](https://github.com/fishaudio/fish-audio-go/issues/139)) ([592218a](https://github.com/fishaudio/fish-audio-go/commit/592218aa8e6d691281ceca914166b415dae9de9e))
* a refused API key and a missing scope say so in the error ([#138](https://github.com/fishaudio/fish-audio-go/issues/138)) ([b2bf941](https://github.com/fishaudio/fish-audio-go/commit/b2bf941e771f02c480aab071c555dee72eb9bbec))
* Speed no longer drops the volume of Config.Prosody ([#140](https://github.com/fishaudio/fish-audio-go/issues/140)) ([b57a2b8](https://github.com/fishaudio/fish-audio-go/commit/b57a2b886dccb8fa999647fd14ebec5ba666733a))

## [1.18.0](https://github.com/fishaudio/fish-audio-go/compare/v1.17.0...v1.18.0) (2026-12-24)


### Features

* read a campaign's report, and sort its calls again after its outcomes change ([#134](https://github.com/fishaudio/fish-audio-go/issues/134)) ([3441e34](https://github.com/fishaudio/fish-audio-go/commit/3441e34599912406af24cbd30b88aae68e805cc3))

## [1.17.0](https://github.com/fishaudio/fish-audio-go/compare/v1.16.0...v1.17.0) (2026-12-24)


### Features

* send voice and account reads again on 408, 429, 5xx and a failed connection ([#130](https://github.com/fishaudio/fish-audio-go/issues/130)) ([407bb61](https://github.com/fishaudio/fish-audio-go/commit/407bb61a1c63cce0395b81a0569d414696bf7f78))


### Bug Fixes

* a 401 to a request sent without a key says how to give one ([#131](https://github.com/fishaudio/fish-audio-go/issues/131)) ([fb1526d](https://github.com/fishaudio/fish-audio-go/commit/fb1526df95b99a8221f398d0dd1b7d86de0919f2))

## [1.16.0](https://github.com/fishaudio/fish-audio-go/compare/v1.15.0...v1.16.0) (2026-12-23)


### Features

* **errors:** add TraceID and ErrorCode to APIError, and TraceID to TTSStreamError ([#124](https://github.com/fishaudio/fish-audio-go/issues/124)) ([7af34f4](https://github.com/fishaudio/fish-audio-go/commit/7af34f4325126a852b4fd027de7655fa7ddafd93))


### Bug Fixes

* an unfollowed redirect is an error, not audio ([#128](https://github.com/fishaudio/fish-audio-go/issues/128)) ([8a3207d](https://github.com/fishaudio/fish-audio-go/commit/8a3207d7ed1094d06b740ef7ff3462efbfdad04e))
* **errors:** a code or trace id with the API key in it is empty ([#126](https://github.com/fishaudio/fish-audio-go/issues/126)) ([da2d816](https://github.com/fishaudio/fish-audio-go/commit/da2d8160c79ddae72a77bcf279e9a442ccccd783))
* report a context canceled with io.EOF as its cause instead of returning part of the answer ([#129](https://github.com/fishaudio/fish-audio-go/issues/129)) ([98d396f](https://github.com/fishaudio/fish-audio-go/commit/98d396f30977f9bd6add4a0949cf6485aef39ca7))

## [1.15.0](https://github.com/fishaudio/fish-audio-go/compare/v1.14.0...v1.15.0) (2026-12-22)


### Features

* **asr:** change language_hints mid-session with configure ([#120](https://github.com/fishaudio/fish-audio-go/issues/120)) ([b3314fe](https://github.com/fishaudio/fish-audio-go/commit/b3314fe0b56bb54e3ef1bde6b999c04b9ad302db))
* **tts:** text to speech with word timestamps ([#122](https://github.com/fishaudio/fish-audio-go/issues/122)) ([08af073](https://github.com/fishaudio/fish-audio-go/commit/08af0736e1b936cccbbc9b1a2dd799c860c4ac1d))

## [1.14.0](https://github.com/fishaudio/fish-audio-go/compare/v1.13.0...v1.14.0) (2026-12-21)


### Features

* **account:** add GetBillingUsage for GET /v1/billing/usage ([#116](https://github.com/fishaudio/fish-audio-go/issues/116)) ([e62317f](https://github.com/fishaudio/fish-audio-go/commit/e62317f3c5a9aee6fa4bcfa79549fc5b5a8b8042))
* **agents:** data retention, knowledge sources from a web page, campaign time zones ([#117](https://github.com/fishaudio/fish-audio-go/issues/117)) ([58bcb5b](https://github.com/fishaudio/fish-audio-go/commit/58bcb5b62ba1dfa63b73d218b9095339ffa90edf))
* **asr:** realtime SpeakerTurns ([#115](https://github.com/fishaudio/fish-audio-go/issues/115)) ([d1b89f0](https://github.com/fishaudio/fish-audio-go/commit/d1b89f0921d12e76ffa47a32e9738cd79807943a))
* **asr:** Verbatim and DiarizationMode for transcribe-stream-2 ([#114](https://github.com/fishaudio/fish-audio-go/issues/114)) ([ed9ab0a](https://github.com/fishaudio/fish-audio-go/commit/ed9ab0a0b7afaf4926a3dd985847b85be0ef0115))

## [1.13.0](https://github.com/fishaudio/fish-audio-go/compare/v1.12.0...v1.13.0) (2026-12-18)


### Features

* transfer destination keys and connected line, transcript language, and samples that name transcribe-stream-2 ([#112](https://github.com/fishaudio/fish-audio-go/issues/112)) ([7a60b56](https://github.com/fishaudio/fish-audio-go/commit/7a60b56db8d84956e5b8a40d9cdd9c9f4f53e56d))

## [1.12.0](https://github.com/fishaudio/fish-audio-go/compare/v1.11.0...v1.12.0) (2026-12-17)


### Features

* **agents:** campaigns, do-not-call list and batch session delete ([#108](https://github.com/fishaudio/fish-audio-go/issues/108)) ([7189658](https://github.com/fishaudio/fish-audio-go/commit/7189658cb73723f3c90b47ae1221f4190328adb2))
* **duplex:** audio-only turn detection ([#107](https://github.com/fishaudio/fish-audio-go/issues/107)) ([2431771](https://github.com/fishaudio/fish-audio-go/commit/243177198012e4cd7bcc85df099e92b083acbc09))
* **duplex:** set and update transcription keyterms ([#109](https://github.com/fishaudio/fish-audio-go/issues/109)) ([103c004](https://github.com/fishaudio/fish-audio-go/commit/103c0047e44ccedc0fad420f3a7f763ed83a0d87))


### Bug Fixes

* never print the API key from Duplex or the base URL ([#105](https://github.com/fishaudio/fish-audio-go/issues/105)) ([dd41d25](https://github.com/fishaudio/fish-audio-go/commit/dd41d2520161942ef574d3ff39599995e57726bd))

## [1.11.0](https://github.com/fishaudio/fish-audio-go/compare/v1.10.0...v1.11.0) (2026-12-15)


### Features

* **agents:** set a custom LLM endpoint's response timeout (llm.custom.response_timeout_ms) ([#100](https://github.com/fishaudio/fish-audio-go/issues/100)) ([00a384d](https://github.com/fishaudio/fish-audio-go/commit/00a384df864c47919179a5a920016f25698ab17c))
* **voices:** return the paging fields of the voice list (has_more, total_is_exact, window_limited, max_offset, accessible_upper_bound) ([#102](https://github.com/fishaudio/fish-audio-go/issues/102)) ([77c4b2c](https://github.com/fishaudio/fish-audio-go/commit/77c4b2c444f49b869653b9b1bd46fbbd579f4a99))


### Bug Fixes

* refuse invalid headers as input errors on HTTP and WebSocket calls ([#103](https://github.com/fishaudio/fish-audio-go/issues/103)) ([c1f5c78](https://github.com/fishaudio/fish-audio-go/commit/c1f5c781d383dc512a33430ce38bb92ce9644d75))

## [1.10.0](https://github.com/fishaudio/fish-audio-go/compare/v1.9.0...v1.10.0) (2026-12-14)


### Features

* add the Duplex API (client.Duplex.Converse) ([#96](https://github.com/fishaudio/fish-audio-go/issues/96)) ([39e0ace](https://github.com/fishaudio/fish-audio-go/commit/39e0ace5b88f0cdf73ad4126ee1bfda8aede52b1))
* **agents:** disclosure clips, the call.llm_fallback webhook and callback fields on sessions ([#95](https://github.com/fishaudio/fish-audio-go/issues/95)) ([786c41d](https://github.com/fishaudio/fish-audio-go/commit/786c41d2c3f9bebd2c29fad8ec8335afa3d5f366))
* mint ephemeral tokens with client.Auth.Tokens.Create ([#94](https://github.com/fishaudio/fish-audio-go/issues/94)) ([9f7a812](https://github.com/fishaudio/fish-audio-go/commit/9f7a8121ad76ab4494f98e3155e0a73fc72ba952))

## [1.9.0](https://github.com/fishaudio/fish-audio-go/compare/v1.8.3...v1.9.0) (2026-12-14)


### Features

* `APIConnectionError` is the one error type for a call that got no answer from the API because the connection failed or timed out, in every call family (Agents, `Client.Request`, HTTP text to speech and speech to text, voices, account, and opening a WebSocket stream); find it with `errors.As`, and `Timeout()` tells a timeout apart. A canceled context or a passed deadline is not one: that error stays the context's; nor is a redirect net/http stops at. Error text, `errors.Is` / `errors.As` for `*url.Error`, `net.Error`, `*net.OpError`, `*WebSocketError` and the context errors, and retries are unchanged. These errors are now a `FishAudioError` in every family, and `os.IsTimeout` is true for the SDK's own timeouts of TTS, ASR, voices and account. `Voices.Create` / `Voices.Update` still return a `*url.Error` and `ASR.StreamWebSocket` a `*WebSocketError`; their `Err` field now holds the `*APIConnectionError`, around the error it held before ([b4834a2](https://github.com/fishaudio/fish-audio-go/commit/b4834a2e3db0265c8d69cab61f6fbe7e85a9d9ec))


### Bug Fixes

* an invalid header name or value, a reserved WebSocket header and a bad compression answer to the upgrade are reported as what they are, not as a connection error, and Agents does not send such a request again ([81b8846](https://github.com/fishaudio/fish-audio-go/commit/81b8846267b2db96b0dbb0950d410f921c7a439e))
* realtime speech to text keeps its own copy of the error event that ends a session, so editing the event you received cannot change `stream.Err()` ([81b8846](https://github.com/fishaudio/fish-audio-go/commit/81b8846267b2db96b0dbb0950d410f921c7a439e))
* the SDK no longer changes an error it did not create when it keeps the API key out of an Agents or `Client.Request` message, which was a data race when calls shared an error ([81b8846](https://github.com/fishaudio/fish-audio-go/commit/81b8846267b2db96b0dbb0950d410f921c7a439e))

## [1.8.3](https://github.com/fishaudio/fish-audio-go/compare/v1.8.2...v1.8.3) (2026-12-11)


### Bug Fixes

* the message of a lost connection on a write now says what to do for that kind of call (created / updated / deleted / billed / keyed). This changes the message of every write, `client.Agents` and `Client.Request` included: their old ending "The API may have processed the request: check before you send it again" is replaced by the sentence for the kind, or by one that names the method and path. `TTS`, `ASR` and the voice writes now carry a note at all; before they had none. Message text only: error types, `errors.Is` / `errors.As` and retries are unchanged. For `Voices.Create` and `Voices.Update`, the `Err` of the returned `*url.Error` is now a wrapper around the old error, which `errors.Is` and `errors.As` still find ([#88](https://github.com/fishaudio/fish-audio-go/issues/88)) ([95b5c5a](https://github.com/fishaudio/fish-audio-go/commit/95b5c5a8fcfc7bbd2e7ec44290a8d31916a1af6e))

## [1.8.2](https://github.com/fishaudio/fish-audio-go/compare/v1.8.1...v1.8.2) (2026-12-11)


### Bug Fixes

* **agents:** header values in responses are masked ([#83](https://github.com/fishaudio/fish-audio-go/issues/83)) ([78587e8](https://github.com/fishaudio/fish-audio-go/commit/78587e8f20a2faff394443274e909ffb5c4a8883))

## [1.8.1](https://github.com/fishaudio/fish-audio-go/compare/v1.8.0...v1.8.1) (2026-12-11)


### Bug Fixes

* **agents:** credentials are masked when a response is printed; doc comments without markdown backticks ([#79](https://github.com/fishaudio/fish-audio-go/issues/79)) ([837a275](https://github.com/fishaudio/fish-audio-go/commit/837a275d568729d601d718be7f51af5f7213f5a5))

## [1.8.0](https://github.com/fishaudio/fish-audio-go/compare/v1.7.1...v1.8.0) (2026-12-11)


### Features

* **agents:** the Agent API: a method for each of its 92 operations, Opt[T] for optional and nullable fields, pages, file uploads, Client.Request and Tests.Batches.Wait ([ac8547f](https://github.com/fishaudio/fish-audio-go/commit/ac8547fcf6886e0a972590ac55539ac4a1739a39))
* **errors:** a 409 is a ConflictError; errors.As with *APIError still matches it, so only a type assertion on *APIError changes ([ac8547f](https://github.com/fishaudio/fish-audio-go/commit/ac8547fcf6886e0a972590ac55539ac4a1739a39))
* **errors:** APIError has Reason, Errors, RetryAfter and RequestID; RequestOptions has AdditionalBodyParams, MaxRetries and IdempotencyKey ([ac8547f](https://github.com/fishaudio/fish-audio-go/commit/ac8547fcf6886e0a972590ac55539ac4a1739a39))
* **webhooks:** verify webhooks, inbound-call requests and webhook-tool requests ([ac8547f](https://github.com/fishaudio/fish-audio-go/commit/ac8547fcf6886e0a972590ac55539ac4a1739a39))


### Bug Fixes

* **client:** surrounding whitespace is trimmed from the API key, and with no key no Authorization header is sent ([ac8547f](https://github.com/fishaudio/fish-audio-go/commit/ac8547fcf6886e0a972590ac55539ac4a1739a39))

## [1.7.1](https://github.com/fishaudio/fish-audio-go/compare/v1.7.0...v1.7.1) (2026-12-10)


### Bug Fixes

* hide the API key when the client is printed, return APIError for a 200 that is not a JSON object ([#74](https://github.com/fishaudio/fish-audio-go/issues/74)) ([2142356](https://github.com/fishaudio/fish-audio-go/commit/2142356f2b34eaed8981a8fd18728354d7258f4e))
* **tts:** long audio is no longer cut at the default timeout ([#73](https://github.com/fishaudio/fish-audio-go/issues/73)) ([c607a02](https://github.com/fishaudio/fish-audio-go/commit/c607a027bcb356803a97fb29fc69202bf826a99f))

## [1.7.0](https://github.com/fishaudio/fish-audio-go/compare/v1.6.0...v1.7.0) (2026-12-09)


### Features

* **errors:** BadRequestError for 400 and PaymentRequiredError for 402 ([#64](https://github.com/fishaudio/fish-audio-go/issues/64)) ([738207c](https://github.com/fishaudio/fish-audio-go/commit/738207c22cf5292f035fafffc5bb3140f8d86e5a))


### Bug Fixes

* realtime streams honour the proxy, time out, and survive a refused CONNECT ([#61](https://github.com/fishaudio/fish-audio-go/issues/61)) ([9bd87b0](https://github.com/fishaudio/fish-audio-go/commit/9bd87b02e1aff4ada51f5b1e3252d3b6cf7c06af))
* **voices:** a title search lists the best match first ([#66](https://github.com/fishaudio/fish-audio-go/issues/66)) ([4799893](https://github.com/fishaudio/fish-audio-go/commit/4799893a4efb7405cf88a3b30016e17be2fcb2f7))

## [1.6.0](https://github.com/fishaudio/fish-audio-go/compare/v1.5.0...v1.6.0) (2026-12-06)


### Features

* **asr:** transcribe-stream-2 is the default realtime model, and a warning when another model serves the session ([#59](https://github.com/fishaudio/fish-audio-go/issues/59)) ([a3edc5b](https://github.com/fishaudio/fish-audio-go/commit/a3edc5bba110f4e3a77c9270abded429430a35d4))
* **asr:** transcribe-stream-2 with TextFormat, PrimarySpeaker and LanguageHints ([#57](https://github.com/fishaudio/fish-audio-go/issues/57)) ([00092d7](https://github.com/fishaudio/fish-audio-go/commit/00092d7a1a44a4f357df76cba6e8fb49fb0b23e2))

## [1.5.0](https://github.com/fishaudio/fish-audio-go/compare/v1.4.1...v1.5.0) (2026-12-05)


### Features

* **tts:** flush realtime text when the source pauses after a sentence ([#52](https://github.com/fishaudio/fish-audio-go/issues/52)) ([4daaffc](https://github.com/fishaudio/fish-audio-go/commit/4daaffc1c2534ec8d36558402fed3b771bc469c8))

## [1.4.1](https://github.com/fishaudio/fish-audio-go/compare/v1.4.0...v1.4.1) (2026-12-04)


### Bug Fixes

* **tts:** reject a nil text channel in StreamWebSocket ([#49](https://github.com/fishaudio/fish-audio-go/issues/49)) ([fe9e415](https://github.com/fishaudio/fish-audio-go/commit/fe9e4150d3d9c1c11b3a59f785cce5bce6e987aa))

## [1.4.0](https://github.com/fishaudio/fish-audio-go/compare/v1.3.2...v1.4.0) (2026-12-03)


### Features

* **asr:** add the Pro model options and speaker turns to Transcribe ([#41](https://github.com/fishaudio/fish-audio-go/issues/41)) ([f341ae3](https://github.com/fishaudio/fish-audio-go/commit/f341ae370c002343a60b5fd6d0aa009cf53e6824))
* **tts:** CloseWithError and Done on the realtime TTS stream ([a03c32d](https://github.com/fishaudio/fish-audio-go/commit/a03c32d3dfb2ee4abcc7a9b13c18e2e72eeb09b2))


### Bug Fixes

* **errors:** one bounded line for API error messages, without validation input ([#45](https://github.com/fishaudio/fish-audio-go/issues/45)) ([a805140](https://github.com/fishaudio/fish-audio-go/commit/a8051402c9e5ed2a8e431fb6ee29954f838e29e2))
* TTS Convert and Stream reject nil params; voice IDs stay in one path segment ([#44](https://github.com/fishaudio/fish-audio-go/issues/44)) ([fc3d07f](https://github.com/fishaudio/fish-audio-go/commit/fc3d07fddc36b253a9642746860d234ceb76bdab))
* **voices:** send texts and tags as one form field per item ([#43](https://github.com/fishaudio/fish-audio-go/issues/43)) ([6aefa32](https://github.com/fishaudio/fish-audio-go/commit/6aefa3243758a406dd5e9c39eb10473507dacb57))

## [1.3.2](https://github.com/fishaudio/fish-audio-go/compare/v1.3.1...v1.3.2) (2026-12-03)


### Bug Fixes

* Go playtest findings (instant cloning 400, ASR handshake headers, startup race) ([#38](https://github.com/fishaudio/fish-audio-go/issues/38)) ([15cb822](https://github.com/fishaudio/fish-audio-go/commit/15cb82284f53a82bce93a5164ce22f71ca92ecaa))

## [1.3.1](https://github.com/fishaudio/fish-audio-go/compare/v1.3.0...v1.3.1) (2026-12-02)


### Bug Fixes

* **tts:** add LatencyLow ([#36](https://github.com/fishaudio/fish-audio-go/issues/36)) ([a1253ab](https://github.com/fishaudio/fish-audio-go/commit/a1253ab5ccc8937a87db3b4aeef84e055157a5e2))

## [1.3.0](https://github.com/fishaudio/fish-audio-go/compare/v1.2.0...v1.3.0) (2026-12-02)


### Features

* add s3-pro and make it the default model ([#34](https://github.com/fishaudio/fish-audio-go/issues/34)) ([439864f](https://github.com/fishaudio/fish-audio-go/commit/439864fb70596a4614a8b674e790f0f87ede275e))
* **asr:** add realtime speech-to-text ([#14](https://github.com/fishaudio/fish-audio-go/issues/14)) ([925ffcb](https://github.com/fishaudio/fish-audio-go/commit/925ffcb3b6798d123ab7ae54621f2135ab825032))
* **errors:** expose response headers on APIError ([#27](https://github.com/fishaudio/fish-audio-go/issues/27)) ([af3e2e6](https://github.com/fishaudio/fish-audio-go/commit/af3e2e6eee9ff2578e813122bf30986b8f8e6ddc))
* expose response headers on streams and transcription results ([#28](https://github.com/fishaudio/fish-audio-go/issues/28)) ([3c598ab](https://github.com/fishaudio/fish-audio-go/commit/3c598ab02f7a3cc0322ed4114f8857bbf69eb9bf))
* **tts:** accept extra handshake headers in WebSocketOptions ([#26](https://github.com/fishaudio/fish-audio-go/issues/26)) ([390dfbc](https://github.com/fishaudio/fish-audio-go/commit/390dfbc6c71f3b0792dfe886d29688a0077ad69e))
* **tts:** add Language option for text normalization ([#23](https://github.com/fishaudio/fish-audio-go/issues/23)) ([69a7d46](https://github.com/fishaudio/fish-audio-go/commit/69a7d4690adf5642fda5f8f3de18d121a59d4d28))


### Bug Fixes

* never modify the client passed with WithHTTPClient; stop calling t.Fatal from test handlers ([#30](https://github.com/fishaudio/fish-audio-go/issues/30)) ([f72e50a](https://github.com/fishaudio/fish-audio-go/commit/f72e50a3036a923e284196d236b16567c4fe666d))
* **tts:** release the WebSocket on Close and report streams that end early ([#25](https://github.com/fishaudio/fish-audio-go/issues/25)) ([fd5534e](https://github.com/fishaudio/fish-audio-go/commit/fd5534e5dee9e33faf30462bfa5d6399a8ce5f2d))
* **tts:** treat a zero MaxMessageSize as the 10 MiB default ([#33](https://github.com/fishaudio/fish-audio-go/issues/33)) ([e2ba026](https://github.com/fishaudio/fish-audio-go/commit/e2ba02694849393ed801cf3df8f42b9a2707c21a))

## [1.2.0](https://github.com/fishaudio/fish-audio-go/compare/v1.1.1...v1.2.0) (2026-11-27)


### Features

* add s2.1-pro, s2.1-pro-free and drama-3 models; default to s2.1-pro ([#15](https://github.com/fishaudio/fish-audio-go/issues/15)) ([e8e5e05](https://github.com/fishaudio/fish-audio-go/commit/e8e5e051dd0d01a041a72bd63f1689c9aedb0ff7))
* send User-Agent fish-audio-go/&lt;version&gt;, also on the TTS WebSocket ([#22](https://github.com/fishaudio/fish-audio-go/issues/22)) ([b22fb12](https://github.com/fishaudio/fish-audio-go/commit/b22fb1284b24a30512622893bf5a0a19c585cdf1))

## [1.1.1](https://github.com/fishaudio/fish-audio-go/compare/v1.1.0...v1.1.1) (2026-11-24)


### Bug Fixes

* preserve final bytes in HTTP audio streams ([#12](https://github.com/fishaudio/fish-audio-go/issues/12)) ([093b6ac](https://github.com/fishaudio/fish-audio-go/commit/093b6accf9d140848a5d1152902a6cbae479b8f9))

## [1.1.0](https://github.com/fishaudio/fish-audio-go/compare/v1.0.0...v1.1.0) (2026-03-10)


### Features

* add s2-pro and set as new default while deprecating 1.5/1.6 ([8ac3496](https://github.com/fishaudio/fish-audio-go/commit/8ac349613303bd724608769e30224449cb98e923))
