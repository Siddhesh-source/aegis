// Package fair divides one limit among those who compete for it. It only says
// who has to wait: the limit itself still decides after it, and cannot be
// lifted from here.
package fair

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/Siddhesh-source/seki/internal/algorithm"
)

//go:embed fair.lua
var lua string

// Shares are kept in one Redis.
type Shares struct {
	client redis.Scripter
	script *redis.Script
	call   func(context.Context, func(context.Context) error) error
}

// New returns shares in this Redis. call makes a call to it, if it is there.
func New(c redis.Scripter, call func(context.Context, func(context.Context) error) error) *Shares {
	return &Shares{c, redis.NewScript(lua), call}
}

// Ask is a request of one member.
type Ask struct {
	Key     string // of the limit
	Memo    string // remembers a request with an ID, or empty
	Member  string
	Cost    int64
	Weight  float64
	Reserve float64 // a part of the limit that nobody else gets
	// Reserved is the sum of all reserves, also of members who are quiet.
	Reserved float64
	Limit    algorithm.Limit
}

// Answer says whether a member may go on to the limit itself.
type Answer struct {
	Allowed bool
	Left    int64         // for this member in this round
	Wait    time.Duration // until the next round
}

// round is the time in which the burst of a limit refills, but at least a
// second, and what refills in it.
func round(l algorithm.Limit) (length time.Duration, capacity float64) {
	perMicro := float64(l.Count) / float64(l.Period)
	micros := max(1e6, float64(l.Burst)/perMicro)
	return time.Duration(micros) * time.Microsecond, micros * perMicro
}

func (s *Shares) run(ctx context.Context, a Ask, want int, args ...any) (n []int64, err error) {
	keys := []string{a.Key + ":f"}
	if a.Memo != "" {
		keys = append(keys, a.Memo)
	}
	err = s.call(ctx, func(ctx context.Context) error {
		if n, err = s.script.Run(ctx, s.client, keys, args...).Int64Slice(); err == nil && len(n) != want {
			err = errors.New("unexpected reply")
		}
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("fair shares: %w", err)
	}
	return n, nil
}

// Take asks for a part of the member's share.
func (s *Shares) Take(ctx context.Context, a Ask) (Answer, error) {
	length, capacity := round(a.Limit)
	n, err := s.run(ctx, a, 3, "take", a.Member, a.Cost, a.Weight, a.Reserve, a.Reserved, capacity, length.Microseconds())
	if err != nil {
		return Answer{}, err
	}
	return Answer{n[0] == 1, n[1], time.Duration(n[2]) * time.Microsecond}, nil
}

// Back returns what was taken and not used, because something else refused.
func (s *Shares) Back(ctx context.Context, a Ask) error {
	_, err := s.run(ctx, a, 1, "back", a.Member, a.Cost)
	return err
}
