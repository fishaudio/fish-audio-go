package fishaudio

import (
	"fmt"

	"github.com/vmihailenco/msgpack/v5"
)

// DuplexEncoding is the encoding of the caller's audio in a Duplex session.
type DuplexEncoding string

const (
	// DuplexEncodingPCMS16LE is 16-bit signed little-endian mono PCM.
	DuplexEncodingPCMS16LE DuplexEncoding = "pcm_s16le"
	// DuplexEncodingMulaw is 8-bit G.711 µ-law, as on a phone line, at
	// 8000 Hz only. The SDK does not check the rate; the server refuses
	// others.
	DuplexEncodingMulaw DuplexEncoding = "mulaw"
)

// DuplexOwnSpeech chooses whether the agent makes sounds of its own, such as
// breaths, between replies.
type DuplexOwnSpeech string

const (
	// DuplexOwnSpeechNatural lets the agent breathe and backchannel. This is
	// the server's default.
	DuplexOwnSpeechNatural DuplexOwnSpeech = "natural"
	// DuplexOwnSpeechQuiet keeps the agent silent between replies.
	DuplexOwnSpeechQuiet DuplexOwnSpeech = "quiet"
)

// DuplexEagerness controls how long the server waits to end an audio-only turn.
type DuplexEagerness string

const (
	// DuplexEagernessDefault favors lower latency.
	DuplexEagernessDefault DuplexEagerness = "default"
	// DuplexEagernessLow waits longer before ending a turn.
	DuplexEagernessLow DuplexEagerness = "low"
)

// DuplexParams are the settings of a Duplex session: the fields of
// session.start, and whether the SDK fills gaps in the caller's audio with
// silence. A zero value is left out of session.start, so the server's default
// applies: every zero value is the API's default or not a valid value.
type DuplexParams struct {
	// Audio is the format of the caller's audio. Encoding and SampleRate are
	// required.
	Audio DuplexAudioConfig
	// Voice is the voice of the agent; nil means the server's default voice.
	Voice *DuplexVoice
	// Language is the language the agent speaks: en, zh, ja, es, pt, fr, de
	// or ko. Empty means the server's default, en. When enabled, transcription
	// follows the language the caller speaks.
	Language string
	// Keyterms are words or phrases that help transcribe the caller.
	// An empty slice is omitted. Use SetKeyterms to replace them mid-call.
	Keyterms []string `msgpack:"keyterms,omitempty" json:"keyterms,omitempty"`
	// Turns chooses which turn events the server sends besides
	// turn.committed, and can turn transcription off for audio-only turn
	// detection. turn.eager (Eager) is the one a voice agent wants.
	Turns *DuplexTurns
	// OwnSpeech chooses whether the agent breathes and backchannels on its
	// own. Empty means the server's default, natural.
	OwnSpeech DuplexOwnSpeech
	// Backchannel tunes how readily the agent backchannels.
	Backchannel *DuplexBackchannel
	// Playback tells the server how much audio your side buffers before
	// the caller hears it, so that heard_text is right on an interruption.
	Playback *DuplexPlayback
	// SessionEnding sends DuplexSessionEndingEvent 120 s and 30 s before
	// the session's time limit.
	SessionEnding bool

	// DisableSilenceFill turns off the SDK's silence fill. It is not sent.
	// The caller's audio is the session's clock, and the server closes the
	// session with 4408 after 30 s without it. While the fill is on, when
	// the audio sent falls more than 200 ms behind real time (since
	// session.started, or since ResumeListening after a pause), the SDK
	// sends silence of 20 to 100 ms to catch up. It never adds silence while
	// your audio keeps up with real time, nor while listening is paused.
	//
	// The fill only fills gaps: it cannot slow a source that runs ahead of
	// real time, nor repair jitter. A delay of more than 200 ms becomes
	// added silence, and the late audio is still sent after it. Pace your
	// audio in real time; for a source that is bursty or faster than real
	// time, such as a file read without pacing, turn the fill off.
	DisableSilenceFill bool
}

// DuplexAudioConfig is the format of the caller's audio and of the agent's.
type DuplexAudioConfig struct {
	// Encoding of the caller's audio. Required.
	Encoding DuplexEncoding
	// SampleRate of the caller's audio in Hz: 8000, 16000, 24000, 44100 or
	// 48000. Required.
	SampleRate int
	// OutputSampleRate of the agent's audio in Hz, which is always 16-bit
	// mono PCM. 0 means the same as SampleRate.
	OutputSampleRate int
	// NoiseCancellation asks the server to denoise the caller's audio before
	// it listens. DuplexSessionStartedEvent.NoiseCancellation says whether it
	// is on.
	NoiseCancellation bool
}

// DuplexVoice is the voice of the agent.
type DuplexVoice struct {
	// ReferenceID is the ID of a voice in the Fish Audio voice library, 1
	// to 128 characters.
	ReferenceID string
}

// DuplexTurns configures turn detection. The server leaves each switch off
// unless set, except Transcription, which defaults to true.
//
// AudioStartMS and AudioEndMS count milliseconds from the first input sample.
// They count every frame the SDK sends, including any silence it adds.
// To slice your own audio, set DuplexParams.DisableSilenceFill to true and
// send any silence yourself: your code never sees the silence the SDK adds.
type DuplexTurns struct {
	// Eager sends DuplexTurnEagerEvent as soon as the caller pauses, and
	// DuplexTurnResumedEvent if they go on, so that your LLM can start early.
	Eager bool
	// Backchannel sends DuplexTurnBackchannelEvent when the caller says
	// "mm-hm" while the agent speaks.
	Backchannel bool
	// Interim sends DuplexTurnInterimEvent drafts when transcription is on.
	Interim bool
	// SpeechStarted sends DuplexTurnSpeechStartedEvent and
	// DuplexTurnSpeechEndedEvent for each sound of the caller.
	SpeechStarted bool
	// Transcription controls speech-to-text. Use Bool(false) for audio-only turns.
	Transcription *bool
	// Eagerness is accepted only when Transcription is Bool(false): with
	// transcription on, the server refuses the session
	// (invalid_session_start).
	Eagerness DuplexEagerness
}

// DuplexBackchannel tunes the agent's backchannels.
type DuplexBackchannel struct {
	// Strength is how readily the agent backchannels, 1 to 10. 0 means the
	// server's default.
	Strength int
}

// DuplexPlayback describes your playback.
type DuplexPlayback struct {
	// DelayMS is the audio your side buffers before the caller hears it, 0 to
	// 2000 ms.
	DelayMS int
}

// DuplexReplyTextOptions are the optional fields of a reply.text message.
type DuplexReplyTextOptions struct {
	// For names the eager_id or turn_id the reply answers. On an eager_id,
	// the server prepares the speech and holds it until turn.committed
	// approves it. It belongs on the first frame of a reply only; the SDK
	// leaves the same For off later frames of the reply ID, so passing it
	// every time is safe. A For other than the first frame's (one where the
	// first frame had none included) is refused with a *DuplexError, and
	// nothing is sent. Leaving For out of a later frame is always fine.
	For string
	// Flush speaks the text received so far without ending the reply, for
	// a short line before a slow tool call.
	Flush bool
	// Last marks the end of the reply's text.
	Last bool
}

// The session.start message. Only the fields given are sent: the server
// refuses keys it does not know, and applies its defaults to those left out.
type duplexStartMessage struct {
	Type          string            `msgpack:"type"`
	Audio         duplexStartAudio  `msgpack:"audio"`
	Voice         *duplexStartVoice `msgpack:"voice,omitempty"`
	Language      string            `msgpack:"language,omitempty"`
	Keyterms      []string          `msgpack:"keyterms,omitempty" json:"keyterms,omitempty"`
	Turns         *duplexStartTurns `msgpack:"turns,omitempty"`
	OwnSpeech     DuplexOwnSpeech   `msgpack:"own_speech,omitempty"`
	Backchannel   *duplexStrength   `msgpack:"backchannel,omitempty"`
	Playback      *duplexDelay      `msgpack:"playback,omitempty"`
	SessionEnding bool              `msgpack:"session_ending,omitempty"`
}

type duplexStartAudio struct {
	Encoding          DuplexEncoding `msgpack:"encoding"`
	SampleRate        int            `msgpack:"sample_rate"`
	OutputSampleRate  int            `msgpack:"output_sample_rate,omitempty"`
	NoiseCancellation bool           `msgpack:"noise_cancellation,omitempty"`
}

type duplexStartVoice struct {
	ReferenceID string `msgpack:"reference_id"`
}

type duplexStartTurns struct {
	Eager         bool   `msgpack:"eager,omitempty"`
	Backchannel   bool   `msgpack:"backchannel,omitempty"`
	Interim       bool   `msgpack:"interim,omitempty"`
	SpeechStarted bool   `msgpack:"speech_started,omitempty"`
	Transcription *bool  `msgpack:"transcription,omitempty"`
	Eagerness     string `msgpack:"eagerness,omitempty"`
}

type duplexStrength struct {
	Strength int `msgpack:"strength"`
}

type duplexDelay struct {
	DelayMS int `msgpack:"delay_ms"`
}

// newDuplexStartMessage builds session.start from params. A nested object
// with nothing to send is left out.
func newDuplexStartMessage(params *DuplexParams) *duplexStartMessage {
	m := &duplexStartMessage{
		Type: "session.start",
		Audio: duplexStartAudio{
			Encoding:          params.Audio.Encoding,
			SampleRate:        params.Audio.SampleRate,
			OutputSampleRate:  params.Audio.OutputSampleRate,
			NoiseCancellation: params.Audio.NoiseCancellation,
		},
		Language:      params.Language,
		Keyterms:      params.Keyterms,
		OwnSpeech:     params.OwnSpeech,
		SessionEnding: params.SessionEnding,
	}
	if v := params.Voice; v != nil && v.ReferenceID != "" {
		m.Voice = &duplexStartVoice{ReferenceID: v.ReferenceID}
	}
	if t := params.Turns; t != nil && *t != (DuplexTurns{}) {
		m.Turns = &duplexStartTurns{
			Eager: t.Eager, Backchannel: t.Backchannel, Interim: t.Interim, SpeechStarted: t.SpeechStarted,
			Transcription: t.Transcription, Eagerness: string(t.Eagerness),
		}
	}
	if b := params.Backchannel; b != nil && b.Strength != 0 {
		m.Backchannel = &duplexStrength{Strength: b.Strength}
	}
	if p := params.Playback; p != nil && p.DelayMS != 0 {
		m.Playback = &duplexDelay{DelayMS: p.DelayMS}
	}
	return m
}

// Messages the client sends after session.start.

type duplexAudioMessage struct {
	Type string `msgpack:"type"`
	Data []byte `msgpack:"data"`
}

type duplexReplyTextMessage struct {
	Type    string `msgpack:"type"`
	ReplyID string `msgpack:"reply_id"`
	Text    string `msgpack:"text"`
	For     string `msgpack:"for,omitempty"`
	Flush   bool   `msgpack:"flush,omitempty"`
	Last    bool   `msgpack:"last,omitempty"`
}

type duplexReplyCancelMessage struct {
	Type    string `msgpack:"type"`
	ReplyID string `msgpack:"reply_id"`
}

type duplexKeytermsMessage struct {
	Type     string   `msgpack:"type"`
	Keyterms []string `msgpack:"keyterms"`
}

type duplexTypeMessage struct {
	Type string `msgpack:"type"`
}

// DuplexEvent is a message from the server in a Duplex session. Use a type
// switch on the concrete types, such as *DuplexTurnCommittedEvent.
type DuplexEvent interface {
	// EventType returns the message type on the wire, such as
	// "turn.committed".
	EventType() string
}

// In the events below, a string field the server leaves out or sends as null
// is "". A number or bool field whose zero is a real value is a pointer, nil
// when it was left out or null.

// DuplexLimits are the limits of a session. A limit the server leaves out is
// 0.
type DuplexLimits struct {
	MaxSessionS     int `msgpack:"max_session_s"`
	IdleS           int `msgpack:"idle_s"`
	MaxTextBytes    int `msgpack:"max_text_bytes"`
	MaxHeldBytes    int `msgpack:"max_held_bytes"`
	MaxHeldS        int `msgpack:"max_held_s"`
	MaxMessageBytes int `msgpack:"max_message_bytes"`
}

// DuplexTextRules say how your LLM should write text for the voice, for its
// prompt.
type DuplexTextRules struct {
	// Numbers is "spoken" (write numbers as words) or "written".
	Numbers string `msgpack:"numbers"`
	// AckInT false means: do not open replies with "Okay" or "Sure", the
	// voice adds its own acknowledgement.
	AckInT *bool `msgpack:"ack_in_t"`
	// Avoid lists punctuation to leave out, such as "colon".
	Avoid []string `msgpack:"avoid"`
}

// DuplexStartedAudio is the audio format in effect.
type DuplexStartedAudio struct {
	Encoding         DuplexEncoding `msgpack:"encoding"`
	SampleRate       int            `msgpack:"sample_rate"`
	OutputSampleRate int            `msgpack:"output_sample_rate"`
}

// DuplexNoiseCancellation says whether the caller's audio is denoised, and
// the listening delay that adds.
type DuplexNoiseCancellation struct {
	On      *bool `msgpack:"on"`
	DelayMS *int  `msgpack:"delay_ms"`
}

// DuplexAgentSnapshot is the agent's state when a turn event was sent.
type DuplexAgentSnapshot struct {
	ReplyID string `msgpack:"reply_id"`
	// State is "idle", "pending", "speaking", "interrupted", "completed",
	// "partial" or "failed".
	State     string `msgpack:"state"`
	HeardText string `msgpack:"heard_text"`
	// Basis is "aligned" or "estimated".
	Basis string `msgpack:"basis"`
}

// DuplexSessionStartedEvent is always the first event: the session is live,
// with these limits, text rules and audio formats.
type DuplexSessionStartedEvent struct {
	Seq               int                     `msgpack:"seq"`
	SessionID         string                  `msgpack:"session_id"`
	Limits            DuplexLimits            `msgpack:"limits"`
	TextRules         DuplexTextRules         `msgpack:"text_rules"`
	Audio             DuplexStartedAudio      `msgpack:"audio"`
	NoiseCancellation DuplexNoiseCancellation `msgpack:"noise_cancellation"`
}

// DuplexAudioEvent is the agent's audio: 16-bit little-endian mono PCM at
// the output sample rate, silence included.
type DuplexAudioEvent struct {
	Seq  int    `msgpack:"seq"`
	Data []byte `msgpack:"data"`
}

// DuplexTurnEagerEvent: the caller paused and has probably finished. Start
// your LLM on Text or the audio slice and answer with ReplyText(...,
// For: EagerID).
type DuplexTurnEagerEvent struct {
	Seq      int    `msgpack:"seq"`
	EagerID  string `msgpack:"eager_id"`
	TurnID   string `msgpack:"turn_id"`
	Text     string `msgpack:"text"` // Empty when transcription is off.
	Language string `msgpack:"language"`
	// AudioStartMS and AudioEndMS mark the audio-only turn in the input
	// stream, including silence added by the SDK; nil when transcription is
	// on. See DuplexTurns.
	AudioStartMS *int                `msgpack:"audio_start_ms"`
	AudioEndMS   *int                `msgpack:"audio_end_ms"`
	Agent        DuplexAgentSnapshot `msgpack:"agent"`
}

// DuplexTurnResumedEvent: the caller went on speaking after a
// DuplexTurnEagerEvent; the eager turn will not be committed.
type DuplexTurnResumedEvent struct {
	Seq     int    `msgpack:"seq"`
	EagerID string `msgpack:"eager_id"`
}

// DuplexTurnCommittedEvent is the caller's final turn.
type DuplexTurnCommittedEvent struct {
	Seq      int    `msgpack:"seq"`
	TurnID   string `msgpack:"turn_id"`
	Text     string `msgpack:"text"` // Empty when transcription is off.
	Language string `msgpack:"language"`
	// AudioStartMS and AudioEndMS mark the audio-only turn in the input
	// stream, including silence added by the SDK; nil when transcription is
	// on. See DuplexTurns.
	AudioStartMS *int `msgpack:"audio_start_ms"`
	AudioEndMS   *int `msgpack:"audio_end_ms"`
	// Kind is "turn" or "aside"; an aside does not cancel a committed reply.
	Kind string `msgpack:"kind"`
	// ApprovedEagerID is the eager turn this commits, whose held reply is
	// released.
	ApprovedEagerID string              `msgpack:"approved_eager_id"`
	LeadMS          *int                `msgpack:"lead_ms"`
	Agent           DuplexAgentSnapshot `msgpack:"agent"`
}

// DuplexTurnDroppedEvent: a sound of the caller was not a turn.
type DuplexTurnDroppedEvent struct {
	Seq    int    `msgpack:"seq"`
	TurnID string `msgpack:"turn_id"`
	// Reason is "nonuser", "filler", "backchannel", "echo", "no_commit" or
	// "asr_lost".
	Reason string              `msgpack:"reason"`
	Agent  DuplexAgentSnapshot `msgpack:"agent"`
}

// DuplexTurnBackchannelEvent: the caller said "mm-hm" while the agent spoke.
type DuplexTurnBackchannelEvent struct {
	Seq  int    `msgpack:"seq"`
	Text string `msgpack:"text"` // Empty when transcription is off.
	AtMS int    `msgpack:"at_ms"`
}

// DuplexTurnInterimEvent is a draft of the caller's turn.
type DuplexTurnInterimEvent struct {
	Seq      int    `msgpack:"seq"`
	TurnID   string `msgpack:"turn_id"`
	Text     string `msgpack:"text"`
	Language string `msgpack:"language"`
}

// DuplexTurnSpeechStartedEvent: the server started tracking a sound of the
// caller, which may not become a turn.
type DuplexTurnSpeechStartedEvent struct {
	Seq    int    `msgpack:"seq"`
	TurnID string `msgpack:"turn_id"`
	AtMS   int    `msgpack:"at_ms"`
	// AudioStartMS marks the start in the input stream, including silence
	// added by the SDK; nil when transcription is on. AtMS is on the
	// session's output clock instead. See DuplexTurns.
	AudioStartMS *int `msgpack:"audio_start_ms"`
}

// DuplexTurnSpeechEndedEvent: that sound ended.
type DuplexTurnSpeechEndedEvent struct {
	Seq    int    `msgpack:"seq"`
	TurnID string `msgpack:"turn_id"`
}

// DuplexReplyStartedEvent: the agent started speaking a reply.
type DuplexReplyStartedEvent struct {
	Seq     int    `msgpack:"seq"`
	ReplyID string `msgpack:"reply_id"`
	AtMS    int    `msgpack:"at_ms"`
}

// DuplexReplyProgressEvent says how much of a reply has been spoken.
type DuplexReplyProgressEvent struct {
	Seq         int    `msgpack:"seq"`
	ReplyID     string `msgpack:"reply_id"`
	SpokenChars int    `msgpack:"spoken_chars"`
	Basis       string `msgpack:"basis"`
}

// DuplexReplyInterruptedEvent: a reply stopped before its end. Stop playing
// the audio you queued for it.
type DuplexReplyInterruptedEvent struct {
	Seq     int    `msgpack:"seq"`
	ReplyID string `msgpack:"reply_id"`
	// By is "caller", "client" or "replaced".
	By        string `msgpack:"by"`
	HeardText string `msgpack:"heard_text"`
	Basis     string `msgpack:"basis"`
	Final     bool   `msgpack:"final"`
}

// DuplexReplyDoneEvent ends every reply. Put HeardText, never UnheardText,
// in your LLM's history: it is what the caller heard.
type DuplexReplyDoneEvent struct {
	Seq     int    `msgpack:"seq"`
	ReplyID string `msgpack:"reply_id"`
	// Status is "completed", "interrupted", "partial", "replaced",
	// "rejected" or "failed".
	Status      string `msgpack:"status"`
	Reason      string `msgpack:"reason"`
	By          string `msgpack:"by"`
	HeardText   string `msgpack:"heard_text"`
	UnheardText string `msgpack:"unheard_text"`
	HeardChars  int    `msgpack:"heard_chars"`
	Basis       string `msgpack:"basis"`
	AudioEndMS  *int   `msgpack:"audio_end_ms"`
}

// DuplexAgentSpeechEvent: the agent made a sound of its own, kind
// "backchannel" or "own".
type DuplexAgentSpeechEvent struct {
	Seq     int    `msgpack:"seq"`
	Kind    string `msgpack:"kind"`
	StartMS int    `msgpack:"start_ms"`
	EndMS   int    `msgpack:"end_ms"`
}

// DuplexSessionEndingEvent: the session reaches its time limit in InS
// seconds.
type DuplexSessionEndingEvent struct {
	Seq int `msgpack:"seq"`
	InS int `msgpack:"in_s"`
}

// DuplexErrorEvent is an error the session survived, such as
// "invalid_message". An error that ends the session is not delivered as an
// event: the stream ends with a *DuplexError.
type DuplexErrorEvent struct {
	Seq         int    `msgpack:"seq"`
	Code        string `msgpack:"code"`
	Message     string `msgpack:"message"`
	Recoverable bool   `msgpack:"recoverable"`
	Lane        string `msgpack:"lane"`
}

func (*DuplexSessionStartedEvent) EventType() string    { return "session.started" }
func (*DuplexAudioEvent) EventType() string             { return "audio" }
func (*DuplexTurnEagerEvent) EventType() string         { return "turn.eager" }
func (*DuplexTurnResumedEvent) EventType() string       { return "turn.resumed" }
func (*DuplexTurnCommittedEvent) EventType() string     { return "turn.committed" }
func (*DuplexTurnDroppedEvent) EventType() string       { return "turn.dropped" }
func (*DuplexTurnBackchannelEvent) EventType() string   { return "turn.backchannel" }
func (*DuplexTurnInterimEvent) EventType() string       { return "turn.interim" }
func (*DuplexTurnSpeechStartedEvent) EventType() string { return "turn.speech_started" }
func (*DuplexTurnSpeechEndedEvent) EventType() string   { return "turn.speech_ended" }
func (*DuplexReplyStartedEvent) EventType() string      { return "reply.started" }
func (*DuplexReplyProgressEvent) EventType() string     { return "reply.progress" }
func (*DuplexReplyInterruptedEvent) EventType() string  { return "reply.interrupted" }
func (*DuplexReplyDoneEvent) EventType() string         { return "reply.done" }
func (*DuplexAgentSpeechEvent) EventType() string       { return "agent.speech" }
func (*DuplexSessionEndingEvent) EventType() string     { return "session.ending" }
func (*DuplexErrorEvent) EventType() string             { return "error" }

// newDuplexEvent returns an empty event for a message type, or nil for a type
// this SDK does not know.
func newDuplexEvent(messageType string) DuplexEvent {
	switch messageType {
	case "session.started":
		return &DuplexSessionStartedEvent{}
	case "audio":
		return &DuplexAudioEvent{}
	case "turn.eager":
		return &DuplexTurnEagerEvent{}
	case "turn.resumed":
		return &DuplexTurnResumedEvent{}
	case "turn.committed":
		return &DuplexTurnCommittedEvent{}
	case "turn.dropped":
		return &DuplexTurnDroppedEvent{}
	case "turn.backchannel":
		return &DuplexTurnBackchannelEvent{}
	case "turn.interim":
		return &DuplexTurnInterimEvent{}
	case "turn.speech_started":
		return &DuplexTurnSpeechStartedEvent{}
	case "turn.speech_ended":
		return &DuplexTurnSpeechEndedEvent{}
	case "reply.started":
		return &DuplexReplyStartedEvent{}
	case "reply.progress":
		return &DuplexReplyProgressEvent{}
	case "reply.interrupted":
		return &DuplexReplyInterruptedEvent{}
	case "reply.done":
		return &DuplexReplyDoneEvent{}
	case "agent.speech":
		return &DuplexAgentSpeechEvent{}
	case "session.ending":
		return &DuplexSessionEndingEvent{}
	case "error":
		return &DuplexErrorEvent{}
	}
	return nil
}

// DuplexUnknownEvent is a server message of a type this version of the SDK
// does not know. A later version that knows the type delivers it as its own
// type instead, so handle events with a default branch.
type DuplexUnknownEvent struct {
	// Type is the message's type on the wire.
	Type string
	// Raw is the whole message, as decoded from MessagePack.
	Raw map[string]any
}

// EventType returns the message's type on the wire.
func (e *DuplexUnknownEvent) EventType() string { return e.Type }

// decodeDuplexEvent decodes one server frame. It returns a nil event and no
// error for a frame to skip: not a MessagePack map, or no string type. A type
// the SDK does not know is a *DuplexUnknownEvent. A known event whose fields
// do not decode is an error.
func decodeDuplexEvent(data []byte) (DuplexEvent, error) {
	// A map starts with fixmap, map16 or map32. The check comes first
	// because a struct also decodes from an array, field by field.
	if len(data) == 0 {
		return nil, nil
	}
	if c := data[0]; (c < 0x80 || c > 0x8f) && c != 0xde && c != 0xdf {
		return nil, nil
	}
	var envelope struct {
		Type interface{} `msgpack:"type"`
	}
	if err := msgpack.Unmarshal(data, &envelope); err != nil {
		return nil, nil
	}
	messageType, ok := envelope.Type.(string)
	if !ok {
		return nil, nil
	}
	event := newDuplexEvent(messageType)
	if event == nil {
		var raw map[string]any
		if err := msgpack.Unmarshal(data, &raw); err != nil {
			return nil, nil
		}
		return &DuplexUnknownEvent{Type: messageType, Raw: raw}, nil
	}
	if err := msgpack.Unmarshal(data, event); err != nil {
		return nil, fmt.Errorf("failed to decode %s message: %w", messageType, err)
	}
	return event, nil
}
