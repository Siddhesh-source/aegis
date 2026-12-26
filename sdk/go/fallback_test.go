package seki

import (
	"fmt"
	"testing"
	"time"
)

func TestLocalIsBounded(t *testing.T) {
	f, err := newFallback(Local(1, time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	for i := range most + 10 {
		if d := f.decide(Request{Descriptors: map[string]string{"user": fmt.Sprint(i)}}); d.Allowed != (i < most) {
			t.Fatalf("caller %d: %+v", i, d)
		}
	}
	if _, err := newFallback(Fallback{}); err == nil {
		t.Error("nothing was chosen, and that is accepted")
	}
}
