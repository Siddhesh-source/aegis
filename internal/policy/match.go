package policy

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Siddhesh-source/seki/internal/algorithm"
)

// ErrInvalid means that a request can never be decided as it is.
var ErrInvalid = errors.New("invalid request")

// Applied is one limit that a request has to pass.
type Applied struct {
	Policy *Policy
	Rule   string // empty for the numbers of the policy itself
	Exempt bool   // nothing is counted
	Limit  algorithm.Limit
	Local  algorithm.Limit // what one node may give out alone, in mode local
	Key    string          // where it counts; the part in braces is the partition
	Share  float64         // of an adaptive limit that can be used now, or 0

	Competitor *Competitor // if others compete for this limit
}

// NoPolicyAllows reports what happens to a request that no policy matches.
func (c *Compiled) NoPolicyAllows() bool { return c.set.NoPolicy != "refuse" }

// NewKeys is how many limits may start in a window through one node.
func (c *Compiled) NewKeys() (limit int64, window time.Duration) {
	if n := c.set.NewKeys; n != nil {
		return n.Limit, time.Duration(n.Window)
	}
	return 500_000, time.Hour
}

// MaxAge is how old the policies may get, or 0.
func (c *Compiled) MaxAge() time.Duration { return time.Duration(c.set.MaxAge) }

// Match returns every policy that applies to a request, with the most specific
// rule of each. The credential comes from the connection, never from the
// request itself.
func (c *Compiled) Match(descriptors map[string]string, credential string) ([]Applied, error) {
	if len(descriptors) > MaxDescriptors {
		return nil, fmt.Errorf("%w: at most %d descriptors", ErrInvalid, MaxDescriptors)
	}
	values := make(map[string]string, len(descriptors))
	for name, value := range descriptors {
		if err := checkName(name); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrInvalid, err)
		}
		v, err := c.set.canonical(name, value)
		if err != nil {
			// The name is known to be short text, but it comes from the caller.
			return nil, fmt.Errorf("%w: descriptor %q: %w", ErrInvalid, name, err)
		}
		values[name] = v
	}
	var out []Applied
	for _, p := range c.policies {
		if p.Required {
			for name := range p.Match {
				if _, ok := values[name]; !ok {
					return nil, fmt.Errorf("%w: policy %s requires the descriptor %q", ErrInvalid, p.ID, name)
				}
			}
		}
		for _, r := range p.rules {
			if !r.matches(values, credential) {
				continue
			}
			if len(out) == MaxMatching {
				return nil, fmt.Errorf("%w: more than %d policies match", ErrInvalid, MaxMatching)
			}
			out = append(out, Applied{Policy: p.Policy, Rule: r.name, Exempt: r.exempt, Limit: r.limit, Local: r.local, Key: c.key(p.Policy, r, values), Competitor: c.competitor(p.Policy, values)})
			break
		}
	}
	return out, nil
}

func (r rule) matches(values map[string]string, credential string) bool {
	if r.credential != "" && r.credential != credential {
		return false
	}
	for name, want := range r.match {
		if got, ok := values[name]; !ok || want != anyValue && want != got {
			return false
		}
	}
	return true
}

// key names the state of one rule for these values. The partition is a hash
// tag of Redis Cluster: all keys of one partition live in one slot.
func (c *Compiled) key(p *Policy, r rule, values map[string]string) string {
	partition := []string{"partition", c.set.Namespace}
	if c.shadow != 0 {
		partition = append(partition, "shadow", strconv.FormatInt(c.shadow, 10))
	}
	if p.Partition != "" {
		partition = append(partition, p.Partition, values[p.Partition])
	}
	own := []string{"limit", c.set.Namespace, p.ID, r.name}
	for _, name := range r.names {
		if p.Shares != nil && name == p.Shares.By {
			continue // its values compete for one limit
		}
		own = append(own, name, values[name])
	}
	return "seki:{" + c.digest(partition) + "}:" + c.digest(own)
}

// Shadow returns the same policies with keys of their own.
func (c *Compiled) Shadow(version int64) *Compiled {
	own := *c
	own.shadow = version
	return &own
}

// Cohort gives a value its place from 0 to 9,999 in the trial of a version. The
// place never changes, so a share that grows keeps those who are in. Without a
// value there is no place.
func (c *Compiled) Cohort(by, value string, version int64) (place int, ok bool) {
	v, err := c.set.canonical(by, value)
	if err != nil || value == "" {
		return 0, false
	}
	h := c.digest([]string{"cohort", c.set.Namespace, strconv.FormatInt(version, 10), by, v})
	n, _ := strconv.ParseUint(h[:15], 16, 64) // digits of a hash
	return int(n % 10_000), true
}

// digest is a keyed hash of 128 bits. Without the secret, nobody who reads the
// backend can test a guess of a user or an address.
func (c *Compiled) digest(parts []string) string {
	h := hmac.New(sha256.New, c.hash)
	h.Write(encode(parts))
	return hex.EncodeToString(h.Sum(nil)[:16])
}

// encode writes the length before each part, so that "a:b"+"c" never equals
// "a"+"b:c".
func encode(parts []string) []byte {
	var b []byte
	for _, p := range parts {
		b = binary.AppendUvarint(b, uint64(len(p)))
		b = append(b, p...)
	}
	return b
}

// Record names the place that remembers a decision by its request ID, in the
// partition of a key that Match returned.
func (c *Compiled) Record(key, id string) string {
	return key[:strings.Index(key, "}")+1] + ":r:" + c.digest([]string{"request", c.set.Namespace, id})
}

// Asks identifies what a request asks for: the limits that it counts on, and
// how much. A request ID may only be used for the same again.
func (c *Compiled) Asks(applied []Applied, cost int64) string {
	parts := []string{"asks", strconv.FormatInt(cost, 10)}
	for _, a := range applied {
		parts = append(parts, a.Key)
	}
	return c.digest(parts)
}
