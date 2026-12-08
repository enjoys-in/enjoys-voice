package serial

import (
	"runtime"
	"sync"
	"testing"
	"time"
)

func TestOrderAndNoIdleGoroutine(t *testing.T) {
	before := runtime.NumGoroutine()
	var q Queue
	var mu sync.Mutex
	var got []int
	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		wg.Add(1)
		q.Go(func() {
			defer wg.Done()
			mu.Lock()
			got = append(got, i)
			mu.Unlock()
		})
	}
	wg.Wait()
	for i, v := range got {
		if v != i {
			t.Fatalf("out of order at %d: %v", i, got[:i+1])
		}
	}
	// The worker exits once drained.
	deadline := time.Now().Add(time.Second)
	for runtime.NumGoroutine() > before && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if n := runtime.NumGoroutine(); n > before {
		t.Fatalf("idle queue still holds goroutines: %d > %d", n, before)
	}
}

func TestPauseResume(t *testing.T) {
	var q Queue
	q.Pause()
	ran := make(chan struct{}, 1)
	q.Go(func() { ran <- struct{}{} })
	select {
	case <-ran:
		t.Fatal("ran while paused")
	case <-time.After(50 * time.Millisecond):
	}
	q.Resume()
	select {
	case <-ran:
	case <-time.After(time.Second):
		t.Fatal("did not run after resume")
	}
}

func TestCloseDrainsQueuedAndRejectsNew(t *testing.T) {
	var q Queue
	q.Pause()
	ran := make(chan struct{}, 1)
	q.Go(func() { ran <- struct{}{} })
	q.Close() // lifts the pause and runs what was queued
	select {
	case <-ran:
	case <-time.After(time.Second):
		t.Fatal("queued task dropped by Close")
	}
	if q.Go(func() {}) {
		t.Fatal("Go accepted a task after Close")
	}
}

func TestPanicRecovered(t *testing.T) {
	recovered := make(chan any, 1)
	q := Queue{OnPanic: func(r any) { recovered <- r }}
	q.Go(func() { panic("boom") })
	done := make(chan struct{})
	q.Go(func() { close(done) })
	if r := <-recovered; r != "boom" {
		t.Fatalf("recovered %v", r)
	}
	<-done
}
