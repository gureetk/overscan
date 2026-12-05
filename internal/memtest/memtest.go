// SPDX-License-Identifier: AGPL-3.0-or-later

// Package memtest measures the memory that code takes, for tests that hold
// a reader of what comes from outside to a bound on it.
package memtest

import (
	"runtime"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"time"
)

// Peak runs fn and returns the most heap in use while it ran, above what
// was in use before it, in MiB. It looks every millisecond, so it can miss
// memory that is held for less than that; what a decoder builds up is held
// for longer.
func Peak(fn func()) float64 {
	runtime.GC()
	debug.FreeOSMemory()
	base := heapInUse()
	var peak atomic.Uint64
	peak.Store(base)
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		tick := time.NewTicker(time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-stop:
				return
			case <-tick.C:
			}
			if n := heapInUse(); n > peak.Load() {
				peak.Store(n)
			}
		}
	})
	fn()
	if n := heapInUse(); n > peak.Load() {
		peak.Store(n)
	}
	close(stop)
	wg.Wait()
	return float64(peak.Load()-base) / (1 << 20)
}

// Allocated runs fn and returns how much it allocated, in MiB, freed or
// not. Other goroutines' allocations meanwhile count too.
func Allocated(fn func()) float64 {
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	fn()
	runtime.ReadMemStats(&after)
	return float64(after.TotalAlloc-before.TotalAlloc) / (1 << 20)
}

func heapInUse() uint64 {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return m.HeapInuse
}
