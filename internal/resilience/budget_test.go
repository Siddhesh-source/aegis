package resilience

import (
	"testing"
	"testing/synctest"
	"time"
)

func TestBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := NewBudget(10, 10*time.Second)
		b.Spend(9)
		if w := b.Wait(); w != 0 {
			t.Errorf("one is left, but wait %v", w)
		}
		b.Spend(3) // two more than there were
		if w := b.Wait(); w != 3*time.Second {
			t.Errorf("wait %v, want 3s", w)
		}
		time.Sleep(3 * time.Second)
		if w := b.Wait(); w != 0 {
			t.Errorf("after the wait: wait %v", w)
		}
		time.Sleep(time.Hour)
		b.Spend(10)
		if b.Wait() == 0 {
			t.Error("a long pause gave more than the budget")
		}
	})
}
