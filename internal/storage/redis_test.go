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
