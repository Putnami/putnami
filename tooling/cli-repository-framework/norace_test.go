//go:build !race

package repositoryframework

// raceEnabled is false when this test binary runs without the race detector.
const raceEnabled = false
