package fishaudio

// The request parameter types callers may compare with == or use as map
// keys. Adding a slice, map or func field to one of them breaks those
// callers' builds; these lines make that fail here first.
var (
	_ = TranscribeParams{} == TranscribeParams{}
	_ = ASRRealtimeParams{} == ASRRealtimeParams{}
	_ = ASRResults{} == ASRResults{}
	_ = ASRTurnDetection{} == ASRTurnDetection{}
	_ = ASRContextItem{} == ASRContextItem{}
	_ = Prosody{} == Prosody{}
	_ = GetCreditsParams{} == GetCreditsParams{}
)
