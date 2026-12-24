// Package clock is the hub's only source of time, so tests can move it.
package clock

import (
	"sync/atomic"
	"time"
)

// Clock returns the current time in milliseconds since the Unix epoch.
type Clock interface{ NowMS() int64 }

// System is the wall clock.
type System struct{}

func (System) NowMS() int64 { return time.Now().UnixMilli() }

// Fake is a clock tests advance by hand.
type Fake struct{ ms atomic.Int64 }

// NewFake starts at the given time.
func NewFake(startMS int64) *Fake { f := &Fake{}; f.ms.Store(startMS); return f }

func (f *Fake) NowMS() int64 { return f.ms.Load() }

// Advance moves the clock forward.
func (f *Fake) Advance(d time.Duration) { f.ms.Add(d.Milliseconds()) }

// Set moves the clock to an absolute time.
func (f *Fake) Set(ms int64) { f.ms.Store(ms) }
