package resilience

import (
	"sync"
	"time"
)

// Budget limits how much new state one namespace may create through this node.
// It may be overdrawn by the requests that are under way, and pays that back.
type Budget struct {
	mu    sync.Mutex
	most  float64
	left  float64
	every time.Duration // to earn one
	last  time.Time
}

// NewBudget returns a full budget of n in each window.
func NewBudget(n int64, window time.Duration) *Budget {
	return &Budget{most: float64(n), left: float64(n), every: max(1, window/time.Duration(n)), last: time.Now()}
}

func (b *Budget) earn() {
	now := time.Now()
	b.left = min(b.most, b.left+float64(now.Sub(b.last))/float64(b.every))
	b.last = now
}

// Wait is zero if there is something left, else the time until there is.
func (b *Budget) Wait() time.Duration {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.earn()
	if b.left >= 1 {
		return 0
	}
	return max(1, time.Duration((1-b.left)*float64(b.every)))
}

// Spend takes n away.
func (b *Budget) Spend(n int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.earn()
	b.left -= float64(n)
}
