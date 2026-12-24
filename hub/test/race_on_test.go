//go:build race

package test

// slowdown is how much slower code runs under the race detector (instrumented regexp matching is ~20x slower).
const slowdown = 25
