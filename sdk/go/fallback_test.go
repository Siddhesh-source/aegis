package seki

import (
	"fmt"
	"testing"
	"time"
)

func TestLocalIsBounded(t *testing.T) {
	f := Local(1, time.Hour)
	for i := range most + 10 {
		if d := f.decide(Request{Descriptors: map[string]string{"user": fmt.Sprint(i)}}); d.Allowed != (i < most) {
			t.Fatalf("caller %d: %+v", i, d)
		}
	}
	for name, f := range map[string]Fallback{"nothing": {}, "a limit of 0": Local(0, time.Hour)} {
		if f.check() == nil {
			t.Errorf("%s was chosen, and that is accepted", name)
		}
	}
}
