package seki

import (
	"sync/atomic"
	"time"
)

const (
	patience = 5           // calls in a row that nobody answers
	pause    = time.Second // then nobody asks for so long, and after that one does
)

// silence notices when no node answers, so that not every call waits for its
// whole timeout.
type silence struct {
	failed atomic.Int64 // in a row
	until  atomic.Int64 // ns since start
	start  time.Time
}

// ask reports whether a call may be made. After a pause, one caller goes ahead
// and the others wait for what it finds.
func (s *silence) ask() bool {
	if s.failed.Load() < patience {
		return true
	}
	now, until := int64(time.Since(s.start)), s.until.Load()
	return now >= until && s.until.CompareAndSwap(until, now+int64(pause))
}

func (s *silence) heard() { s.failed.Store(0) }

func (s *silence) missed() {
	s.until.Store(int64(time.Since(s.start) + pause))
	s.failed.Add(1)
}
