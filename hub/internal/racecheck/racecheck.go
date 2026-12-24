// Package racecheck lets tests that assert a time ceiling stay honest under the race detector, which makes
// regular-expression work roughly twenty times slower. It is only ever imported by tests.
package racecheck

import "time"

// Ceiling returns d, scaled up when the race detector is on. The ceilings in the tests that use it are there to
// catch super-linear behaviour (seconds became minutes), not to measure speed.
func Ceiling(d time.Duration) time.Duration {
	if Enabled {
		return d * 20
	}
	return d
}
