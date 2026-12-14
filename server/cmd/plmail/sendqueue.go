package main

import (
	"context"
	"log"
	"time"
)

// This file times the send queue's worker: the loop that turns a recorded send into
// a message on the wire, and stops when the process does (issue #171).

// sendQueueEvery is how often the queue looks for a send. It is shorter than the
// undo window, so a client that cancels in time really does.
const sendQueueEvery = 30 * time.Second

// sendQueueLoop drains the queue until ctx is done: one pass at once, so a send
// queued before this process started is not held for a tick, then one per
// interval. The pass gets the loop's context, so a cancelled context stops the
// pass it interrupted as well as the loop, and a test can end both without
// waiting out a real shutdown (issue #171).
func sendQueueLoop(ctx context.Context, every time.Duration, pass func(context.Context) error) {
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		if err := pass(ctx); err != nil {
			log.Printf("sendqueue: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
