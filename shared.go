package fishaudio

// AudioFormat specifies the output audio format.
type AudioFormat string

const (
	AudioFormatMP3  AudioFormat = "mp3"
	AudioFormatWAV  AudioFormat = "wav"
	AudioFormatPCM  AudioFormat = "pcm"
	AudioFormatOpus AudioFormat = "opus"
)

// LatencyMode specifies the generation latency mode.
type LatencyMode string

const (
	LatencyNormal   LatencyMode = "normal"
	LatencyBalanced LatencyMode = "balanced"
	// LatencyLow gives earlier first audio on s3-pro. It is not available on
	// s3-pro-free, which accepts it without a speed-up; s2.1-pro showed no
	// speed-up either.
	LatencyLow LatencyMode = "low"
)

// PaginatedResponse wraps paginated API responses.
type PaginatedResponse[T any] struct {
	Total int `json:"total"`
	Items []T `json:"items"`
}

// Visibility specifies the visibility of a voice model.
type Visibility string

const (
	VisibilityPublic  Visibility = "public"
	VisibilityUnlist  Visibility = "unlist"
	VisibilityPrivate Visibility = "private"
)

// TrainMode specifies the training mode for voice models.
type TrainMode string

const (
	TrainModeFast TrainMode = "fast"
)

// ModelState specifies the state of a voice model.
type ModelState string

const (
	ModelStateCreated  ModelState = "created"
	ModelStateTraining ModelState = "training"
	ModelStateTrained  ModelState = "trained"
	ModelStateFailed   ModelState = "failed"
)

// Model specifies the TTS model to use.
type Model string

const (
	// Deprecated: Use ModelS3Pro instead.
	ModelSpeech15 Model = "speech-1.5"
	// Deprecated: Use ModelS3Pro instead.
	ModelSpeech16 Model = "speech-1.6"
	// ModelS1 is the S1 model.
	//
	// Deprecated: s1 retires on 2026-12-31; after that date, requests that
	// specify it are served by s3-pro. Use ModelS3Pro instead.
	ModelS1 Model = "s1"
	// ModelS2Pro is the previous-generation S2 Pro model.
	ModelS2Pro Model = "s2-pro"
	// ModelS21Pro is the S2.1 Pro model, the SDK default in v1.2.x.
	ModelS21Pro Model = "s2.1-pro"
	// ModelS21ProFree is the earlier name of ModelS3ProFree. The API still
	// accepts it and serves it with s3-pro-free. Use ModelS3ProFree instead.
	ModelS21ProFree Model = "s2.1-pro-free"
	// ModelDrama3 is the Drama 3 model.
	ModelDrama3 Model = "drama-3"
	// ModelS3Pro is the S3 Pro model and the SDK default.
	ModelS3Pro Model = "s3-pro"
	// ModelS3ProFree is the free tier of S3 Pro: the same model at $0 under
	// fair-use limits, for testing and prototyping.
	ModelS3ProFree Model = "s3-pro-free"
)
