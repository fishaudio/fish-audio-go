//go:build !race

package fishaudio

// raceEnabled reports whether the tests run with -race. The race detector
// makes sync.Pool drop items, so allocation counts are not stable under it.
const raceEnabled = false
