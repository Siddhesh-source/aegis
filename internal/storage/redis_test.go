package storage_test

import (
	"strings"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/Siddhesh-source/seki/internal/storage"
	"github.com/Siddhesh-source/seki/internal/testenv"
)

// After the check, no request has to open a connection.
func TestCheckOpensAllConnections(t *testing.T) {
	b := testenv.Redis(t)
	const pool = 30
	r, err := storage.OpenRedis(t.Context(), storage.RedisOptions{Addrs: []string{b.Addr}, Pool: pool, Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	c := redis.NewClient(&redis.Options{Addr: b.Addr})
	defer c.Close()
	list, err := c.ClientList(t.Context()).Result()
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(list, "\n") - 1; n != pool { // one is c
		t.Errorf("%d connections are open, want %d", n, pool)
	}
}

// Fullness is of the memory that Redis may use.
func TestFullness(t *testing.T) {
	b := testenv.Redis(t)
	r, err := storage.OpenRedis(t.Context(), storage.RedisOptions{Addrs: []string{b.Addr}, Pool: 2, Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if v, err := r.Fullness(t.Context()); err != nil || v <= 0 || v > .05 {
		t.Errorf("of the whole machine: %v %v", v, err)
	}
	b.Config(t, "maxmemory", "4mb")
	if v, err := r.Fullness(t.Context()); err != nil || v < .1 || v > 1 {
		t.Errorf("of 4 MB: %v %v", v, err)
	}
	b.Cut(t)
	if _, err := r.Fullness(t.Context()); err == nil {
		t.Error("an answer from nowhere")
	}
}
