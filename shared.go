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
	// LatencyLow gives earlier first audio on s3-pro. On s3-pro-free it is
	// accepted without error and runs at balanced latency; s2.1-pro showed no
	// speed-up either.
	LatencyLow LatencyMode = "low"
)

// PaginatedResponse is one page of a list, such as Voices.List. The paging
// fields after Items are nil when the response does not include them.
type PaginatedResponse[T any] struct {
	// Total is the number of items in this result, only when TotalIsExact
	// points to true (a title search of the public library sorted by "score"
	// keeps at most its 200 best matches, and counts those). Otherwise it is a
	// paging hint, not a count: when you browse the public voice library, or
	// search it sorted by "task_count", it stops at about 1,000 (for example
	// 1020 with PageSize 30), however many voices match.
	Total int `json:"total"`
	// Items are the items of this page.
	Items []T `json:"items"`
	// HasMore tells whether you can request the next page. It is false on the
	// last page you can reach, even when more items match (see
	// WindowLimited). Use it, not Total, to stop paging: go on only while it
	// is non-nil and true. nil when the response does not say.
	HasMore *bool `json:"has_more,omitempty"`
	// TotalIsExact is true when Total is the exact number of items in this
	// result.
	TotalIsExact *bool `json:"total_is_exact,omitempty"`
	// WindowLimited is true when items of this result lie past the window
	// that paging can reach (see MaxOffset), or when this page starts at or
	// past MaxOffset. To reach them, narrow the query, for example with Title.
	WindowLimited *bool `json:"window_limited,omitempty"`
	// MaxOffset is the zero-based item offset a page must start before; a
	// page that starts at or past it has no items. nil when the list sets no
	// such limit.
	MaxOffset *int `json:"max_offset,omitempty"`
	// AccessibleUpperBound is the most items you can reach by paging with
	// this page size. nil when the list sets no such limit.
	AccessibleUpperBound *int `json:"accessible_upper_bound,omitempty"`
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
	// Deprecated: s1 has been retired, and requests that specify it may be
	// served and billed as another model. Use ModelS3Pro instead.
	ModelS1 Model = "s1"
	// ModelS2Pro is the previous-generation S2 Pro model.
	ModelS2Pro Model = "s2-pro"
	// ModelS21Pro is the S2.1 Pro model, the SDK default in v1.2.x.
	ModelS21Pro Model = "s2.1-pro"
	// ModelS21ProFree is the free S2.1 Pro model. ModelS3ProFree, the free
	// tier of S3 Pro, replaces it. Use ModelS3ProFree instead.
	ModelS21ProFree Model = "s2.1-pro-free"
	// ModelDrama3 is the Drama 3 model.
	ModelDrama3 Model = "drama-3"
	// ModelS3Pro is the S3 Pro model and the SDK default.
	ModelS3Pro Model = "s3-pro"
	// ModelS3ProFree is the free tier of S3 Pro: the same model at $0 under
	// fair-use limits, for testing and prototyping.
	ModelS3ProFree Model = "s3-pro-free"
)
