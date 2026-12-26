package rig

import (
	"io"
	"net"
	"testing"
	"time"
)

// A long wire delays every question by the same time, also when many are under
// way, and a cut one carries nothing.
func TestLongWire(t *testing.T) {
	echo, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echo.Close()
	go func() {
		for {
			c, err := echo.Accept()
			if err != nil {
				return
			}
			go func() { _, _ = io.Copy(c, c); c.Close() }()
		}
	}()
	w, err := NewWire(t.Context(), echo.Addr().String(), 100*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	c, err := net.Dial("tcp", w.Addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	one := make([]byte, 1)
	ask := func() {
		t.Helper()
		if _, err := c.Write(one); err != nil {
			t.Fatal(err)
		}
	}
	ask()
	if _, err := io.ReadFull(c, one); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	for range 10 {
		ask()
		time.Sleep(5 * time.Millisecond)
	}
	if _, err := io.ReadFull(c, make([]byte, 10)); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d < 140*time.Millisecond || d > 300*time.Millisecond {
		t.Errorf("ten questions within 50 ms took %s", d)
	}
	w.Cut(true)
	_ = c.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := c.Read(one); err == nil {
		t.Error("a cut wire carries something")
	}
}
