package storage

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/Siddhesh-source/seki/internal/algorithm"
	"github.com/Siddhesh-source/seki/internal/policy"
)

// RedisOptions say where Redis is. One address is a single server. With
// Master, the addresses are those of Sentinel. With Cluster, they are some
// nodes of a cluster.
type RedisOptions struct {
	Addrs    []string
	Master   string
	Cluster  bool
	Username string
	Password string
	TLS      *tls.Config
	Pool     int           // connections to each server
	Timeout  time.Duration // for one answer
}

// Redis offers the standard profile.
type Redis struct {
	client  redis.UniversalClient
	scripts *algorithm.Scripts
	cluster bool
}

// OpenRedis returns a Redis that has passed its check.
func OpenRedis(ctx context.Context, o RedisOptions) (*Redis, error) {
	r, err := NewRedis(o)
	if err != nil {
		return nil, err
	}
	if err := r.Check(ctx); err != nil {
		return nil, errors.Join(err, r.Close())
	}
	return r, nil
}

// NewRedis connects when it is used first.
func NewRedis(o RedisOptions) (*Redis, error) {
	if len(o.Addrs) == 0 || o.Pool < 1 || o.Timeout <= 0 {
		return nil, errors.New("redis needs an address, a pool size and a timeout")
	}
	if o.Cluster && o.Master != "" {
		return nil, errors.New("redis is a cluster or has a Sentinel, not both")
	}
	all := &redis.UniversalOptions{
		Addrs: o.Addrs, MasterName: o.Master, IsClusterMode: o.Cluster,
		Username: o.Username, Password: o.Password, TLSConfig: o.TLS,
		PoolSize: o.Pool, DialTimeout: o.Timeout, ReadTimeout: o.Timeout, WriteTimeout: o.Timeout, PoolTimeout: o.Timeout,
		ContextTimeoutEnabled: true,
		MaxRetries:            -1, // see algorithm.Scripts.Decide
	}
	return &Redis{client: redis.NewUniversalClient(all), scripts: algorithm.NewScripts(""), cluster: o.Cluster}, nil
}

// Check implements Backend. Redis must never evict state: that would hand out
// fresh limits.
//
// It also opens all connections, one after the other. A first burst of
// requests that has to open them would take its own delay for that of Redis.
func (r *Redis) Check(ctx context.Context) error {
	return r.primaries(ctx, func(ctx context.Context, c *redis.Client) error {
		info, err := memory(ctx, c)
		if err != nil {
			return err
		}
		switch v, ok := info["maxmemory_policy"]; {
		case !ok:
			return fmt.Errorf("%w: Redis does not tell its maxmemory-policy", ErrUnsafe)
		case v != "noeviction":
			return fmt.Errorf("%w: maxmemory-policy is %s, so Redis may forget limits; set it to noeviction", ErrUnsafe, v)
		}
		return connect(ctx, c)
	})
}

func memory(ctx context.Context, c *redis.Client) (map[string]string, error) {
	text, err := c.Info(ctx, "memory").Result()
	if err != nil {
		return nil, fmt.Errorf("redis: %w", err)
	}
	info := map[string]string{}
	for line := range strings.Lines(text) {
		if name, v, ok := strings.Cut(strings.TrimSpace(line), ":"); ok {
			info[name] = v
		}
	}
	return info, nil
}

// Fullness is the part of its memory that the fullest primary uses. At 1, no
// limit can start any more.
func (r *Redis) Fullness(ctx context.Context) (fullest float64, err error) {
	var mu sync.Mutex
	err = r.primaries(ctx, func(ctx context.Context, c *redis.Client) error {
		info, err := memory(ctx, c)
		if err != nil {
			return err
		}
		used, err := strconv.ParseFloat(info["used_memory"], 64)
		if err != nil {
			return fmt.Errorf("redis: used_memory: %w", err)
		}
		most, _ := strconv.ParseFloat(info["maxmemory"], 64)
		if most == 0 { // no limit of its own: then that of the machine
			if most, err = strconv.ParseFloat(info["total_system_memory"], 64); err != nil {
				return fmt.Errorf("redis: total_system_memory: %w", err)
			}
		}
		mu.Lock()
		defer mu.Unlock()
		fullest = max(fullest, used/most)
		return nil
	})
	return fullest, err
}

// primaries does something with each of them, in a cluster at the same time.
func (r *Redis) primaries(ctx context.Context, do func(context.Context, *redis.Client) error) error {
	switch c := r.client.(type) {
	case *redis.ClusterClient:
		var checked atomic.Int64
		err := c.ForEachMaster(ctx, func(ctx context.Context, c *redis.Client) error {
			checked.Add(1)
			return do(ctx, c)
		})
		if err == nil && checked.Load() == 0 {
			err = errors.New("redis: the cluster has no primaries")
		}
		return err
	case *redis.Client:
		return do(ctx, c)
	}
	return fmt.Errorf("redis: unexpected client %T", r.client)
}

// connect fills the pool of a client.
func connect(ctx context.Context, c *redis.Client) error {
	for range c.Options().PoolSize {
		conn := c.Conn()
		defer conn.Close() // back to the pool, but only when all are open
		if err := conn.Ping(ctx).Err(); err != nil {
			return fmt.Errorf("redis: open all connections: %w", err)
		}
	}
	return nil
}

// Client is the connection itself, for places.
func (r *Redis) Client() redis.Scripter { return r.client }

// Decide implements Backend.
func (r *Redis) Decide(ctx context.Context, q algorithm.Request) (algorithm.Answer, error) {
	return r.scripts.Decide(ctx, r.client, q)
}

// GiveBack implements Backend.
func (r *Redis) GiveBack(ctx context.Context, q algorithm.Request, a algorithm.Answer) (bool, error) {
	return r.scripts.GiveBack(ctx, r.client, q, a)
}

// Profile implements Backend.
func (r *Redis) Profile() policy.Profile { return policy.Standard }

// OnePartition implements Backend.
func (r *Redis) OnePartition() bool { return r.cluster }

// Close implements Backend.
func (r *Redis) Close() error { return r.client.Close() }
