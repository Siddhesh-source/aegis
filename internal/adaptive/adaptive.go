// Package adaptive lowers limits while the service behind them struggles. The
// limit of the policy is the ceiling, and nothing here can lift it.
package adaptive

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

//go:embed adaptive.lua
var lua string

// Rule says how a limit follows a signal, for which high is bad.
type Rule struct {
	Target         float64
	Floor, Default float64 // shares of the limit
	Pause, Stale   time.Duration
}

// beat is how often a node reads the shares that it uses.
const beat = 500 * time.Millisecond

// Shares are those that this node uses. All nodes read the same from Redis.
type Shares struct {
	client redis.Scripter
	script *redis.Script
	call   func(context.Context, func(context.Context) error) error

	mu   sync.Mutex
	used map[string]*used
}

type used struct {
	rule  Rule
	share float64
	read  time.Time
	asked time.Time
}

// New returns shares in this Redis. call makes a call to it, if it is there.
func New(c redis.Scripter, call func(context.Context, func(context.Context) error) error) *Shares {
	return &Shares{client: c, script: redis.NewScript(lua), call: call, used: map[string]*used{}}
}

func (s *Shares) run(ctx context.Context, key string, r Rule, extra ...any) (share float64, err error) {
	args := append([]any{millionths(r.Default), millionths(r.Floor), r.Pause.Microseconds(), r.Stale.Microseconds()}, extra...)
	err = s.call(ctx, func(ctx context.Context) error {
		n, err := s.script.Run(ctx, s.client, []string{key}, args...).Int64Slice()
		if err == nil && (len(n) != 2 || n[0] < 1 || n[0] > 1e6) {
			err = errors.New("unexpected reply")
		}
		if err != nil {
			return fmt.Errorf("adaptive: %w", err)
		}
		share = float64(n[0]) / 1e6
		return nil
	})
	return share, err
}

func millionths(share float64) int64 { return int64(share * 1e6) }

// Report takes a signal, and returns the share that follows from it.
func (s *Shares) Report(ctx context.Context, key string, r Rule, signal float64) (float64, error) {
	return s.run(ctx, key, r, strconv.FormatFloat(signal, 'g', -1, 64), strconv.FormatFloat(r.Target, 'g', -1, 64))
}

// Share is how much of its limit a policy may use now. It never waits. Until
// Redis was read, and if it was not read for too long, it is the default.
func (s *Shares) Share(key string, r Rule) float64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	u := s.used[key]
	if u == nil || u.rule != r {
		u = &used{rule: r, share: r.Default, read: now}
		s.used[key] = u
	}
	u.asked = now
	if now.Sub(u.read) >= r.Stale {
		return r.Default
	}
	return u.share
}

// Run reads the shares again and again, until ctx ends.
func (s *Shares) Run(ctx context.Context) {
	tick := time.NewTicker(beat)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			s.refresh(ctx)
		}
	}
}

func (s *Shares) refresh(ctx context.Context) {
	rules := map[string]Rule{}
	s.mu.Lock()
	for key, u := range s.used {
		if time.Since(u.asked) > time.Minute {
			delete(s.used, key)
			continue
		}
		rules[key] = u.rule
	}
	s.mu.Unlock()
	for key, r := range rules {
		sent := time.Now()
		share, err := s.run(ctx, key, r)
		if err != nil {
			return // the others would not fare better; Share knows how old they are
		}
		s.mu.Lock()
		if u := s.used[key]; u != nil && u.rule == r {
			u.share, u.read = share, sent
		}
		s.mu.Unlock()
	}
}
