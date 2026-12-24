package frigate

import (
	"sync"
	"time"
)

// Wait before an event that couldn't be sent is tried again. It doubles with
// every failure, so an outage doesn't make the bot download and re-encode the
// same clips over and over.
const (
	firstFailureDelay = time.Minute
	maxFailureDelay   = 30 * time.Minute
)

type failure struct {
	delay time.Duration
	retry time.Time
}

var (
	failures   = make(map[string]failure)
	failuresMu sync.Mutex
)

// recordFailure notes that an event couldn't be sent and returns how long to
// wait before the next attempt.
func recordFailure(eventID string) time.Duration {
	failuresMu.Lock()
	defer failuresMu.Unlock()

	now := time.Now()
	for id, f := range failures {
		// Events that Frigate no longer returns never succeed or fail again.
		if now.Sub(f.retry) > 24*time.Hour {
			delete(failures, id)
		}
	}

	delay := firstFailureDelay
	if previous, ok := failures[eventID]; ok {
		delay = min(previous.delay*2, maxFailureDelay)
	}
	failures[eventID] = failure{delay: delay, retry: now.Add(delay)}
	return delay
}

// waitsAfterFailure reports whether it is too early to try an event again.
func waitsAfterFailure(eventID string) bool {
	failuresMu.Lock()
	defer failuresMu.Unlock()
	f, ok := failures[eventID]
	return ok && time.Now().Before(f.retry)
}

func clearFailures(eventID string) {
	failuresMu.Lock()
	defer failuresMu.Unlock()
	delete(failures, eventID)
}
