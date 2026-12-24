//go:build !race

package business

// raceEnabled reports whether the tests run under the race detector,
// which makes JSON-heavy tests several times slower.
const raceEnabled = false
