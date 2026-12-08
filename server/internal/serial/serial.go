// Package serial provides an ordered task queue whose worker goroutine exists
// only while there is work, so an idle owner (a dialog or media endpoint in a
// long call) costs no goroutine.
package serial

import "sync"

// Queue runs submitted tasks one at a time, in submission order.
// The zero value is ready to use.
type Queue struct {
	// OnPanic, if set, is called with the value of a panicking task; the
	// queue keeps running. Without it a panic propagates.
	OnPanic func(any)

	mu      sync.Mutex
	tasks   []func()
	running bool
	paused  int
	closed  bool
}

// Go queues fn. It reports false (and drops fn) once the queue is closed.
func (q *Queue) Go(fn func()) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return false
	}
	q.tasks = append(q.tasks, fn)
	q.startLocked()
	return true
}

// Pause stops tasks from starting until a matching Resume. Pauses nest.
func (q *Queue) Pause() {
	q.mu.Lock()
	q.paused++
	q.mu.Unlock()
}

// Resume undoes one Pause.
func (q *Queue) Resume() {
	q.mu.Lock()
	if q.paused > 0 {
		q.paused--
	}
	q.startLocked()
	q.mu.Unlock()
}

// Close rejects new tasks. Tasks already queued still run (and pauses are
// lifted) so owners can answer or clean up whatever was pending.
func (q *Queue) Close() {
	q.mu.Lock()
	q.closed = true
	q.paused = 0
	q.startLocked()
	q.mu.Unlock()
}

func (q *Queue) startLocked() {
	if !q.running && q.paused == 0 && len(q.tasks) > 0 {
		q.running = true
		go q.drain()
	}
}

func (q *Queue) drain() {
	for {
		q.mu.Lock()
		if q.paused > 0 || len(q.tasks) == 0 {
			q.running = false
			if len(q.tasks) == 0 {
				q.tasks = nil // release the backing array
			}
			q.mu.Unlock()
			return
		}
		fn := q.tasks[0]
		q.tasks[0] = nil
		q.tasks = q.tasks[1:]
		q.mu.Unlock()
		q.run(fn)
	}
}

func (q *Queue) run(fn func()) {
	if q.OnPanic != nil {
		defer func() {
			if r := recover(); r != nil {
				q.OnPanic(r)
			}
		}()
	}
	fn()
}
