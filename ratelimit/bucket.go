package ratelimit

import (
	"time"

	"golang.org/x/time/rate"
)

// bucket is the capacity left for one key.
type bucket struct {
	key      string
	tokens   *rate.Limiter
	fullAt   time.Time
	position int // index in the refillQueue
}

// take takes one token, or returns how long until there is one and takes nothing.
func (b *bucket) take(now time.Time) (wait time.Duration) {
	reservation := b.tokens.ReserveN(now, 1)
	wait = reservation.DelayFrom(now)
	if wait > 0 {
		reservation.CancelAt(now)
	}
	return wait
}

// refillQueue is a container/heap with the bucket that is full soonest at the front.
type refillQueue []*bucket

func (q refillQueue) Len() int           { return len(q) }
func (q refillQueue) Less(i, j int) bool { return q[i].fullAt.Before(q[j].fullAt) }

func (q refillQueue) Swap(i, j int) {
	q[i], q[j] = q[j], q[i]
	q[i].position = i
	q[j].position = j
}

// Push is called by container/heap; use heap.Push.
func (q *refillQueue) Push(x any) {
	b := x.(*bucket)
	b.position = len(*q)
	*q = append(*q, b)
}

// Pop is called by container/heap; use heap.Pop.
func (q *refillQueue) Pop() any {
	last := len(*q) - 1
	b := (*q)[last]
	(*q)[last] = nil // let the bucket be garbage collected
	*q = (*q)[:last]
	return b
}
