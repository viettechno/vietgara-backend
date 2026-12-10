package booking_test

import "sync/atomic"

// counter hands out numbers that no other call of the run got.
type counter struct{ n atomic.Int64 }

func newCounter(from int64) *counter {
	c := &counter{}
	c.n.Store(from)

	return c
}

func (c *counter) next() int { return int(c.n.Add(1)) }
