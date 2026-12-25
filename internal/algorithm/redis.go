package algorithm

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

//go:embed lua
var lua embed.FS

// Client is a Redis client of any kind.
type Client interface {
	Process(ctx context.Context, cmd redis.Cmder) error
}

// once is a command that the client may not repeat. A cluster client repeats
// commands after a timeout or a lost connection, whatever MaxRetries says, and
// that would count twice. It still follows a redirect to another node: then
// nothing has run yet.
type once struct{ *redis.Cmd }

func (once) NoRetry() bool { return true }

func runOnce(ctx context.Context, c Client, s script, keys []string, args []any) *redis.Cmd {
	call := func(name, body string) *redis.Cmd {
		all := make([]any, 0, 3+len(keys)+len(args))
		all = append(all, name, body, len(keys))
		for _, k := range keys {
			all = append(all, k)
		}
		cmd := redis.NewCmd(ctx, append(all, args...)...)
		cmd.SetFirstKeyPos(3)
		if err := c.Process(ctx, once{cmd}); err != nil && cmd.Err() == nil {
			cmd.SetErr(err)
		}
		return cmd
	}
	cmd := call("evalsha", s.Hash())
	if redis.HasErrorPrefix(cmd.Err(), "NOSCRIPT") { // nothing ran
		cmd = call("eval", s.body)
	}
	return cmd
}

// Scripts are the two things that Redis does for Aegis.
type Scripts struct {
	decide, giveBack script
}

type script struct {
	*redis.Script
	body string
}

// NewScripts puts the scripts together. A replay adds Lua code that replaces
// the clock; servers add nothing.
func NewScripts(extra string) *Scripts {
	common := read("prelude")
	for _, name := range []string{"fixed_window", "token_bucket", "sliding_counter", "sliding_log", "leaky_bucket", "gcra"} {
		common += read(name)
	}
	whole := func(last string) script {
		body := common + extra + read(last)
		return script{redis.NewScript(body), body}
	}
	return &Scripts{decide: whole("decide"), giveBack: whole("return")}
}

func read(name string) string {
	b, err := lua.ReadFile("lua/" + name + ".lua")
	if err != nil {
		panic(err) // the program was built without its scripts
	}
	return string(b)
}

// Count is one limit and the key under which it counts.
type Count struct {
	Key   string
	Limit Limit
}

// Request asks for several limits at once: all of them count, or none.
type Request struct {
	Counts []Count
	Cost   int64

	// Record is the key where this decision is remembered for a minute, so
	// that a repetition gets the same answer. Asks identifies what is asked
	// for; it has no spaces. Both are empty for a request without an ID.
	Record, Asks string
}

// Decision is the answer of one limit.
type Decision struct {
	Allowed   bool
	Remaining int64 // what is left for a request right now
	Retry     int64 // after a refusal: microseconds until the same request fits, if nobody else asks
	Reset     int64 // microseconds until nothing counts any more
	At        int64 // when it was judged; never goes back for one key, except with GCRA
}

// Answer is the decision for a whole request.
type Answer struct {
	Allowed  bool // every limit allowed it, and it was counted on every one
	Repeated bool // it was decided before, and nothing was counted now
	Returned bool // it was counted before and given back
	Limits   []Decision
}

// ErrConflict means that a request ID was used for a different request.
var ErrConflict = errors.New("the request ID was used for something else")

// Validate says why a request can never be decided.
func (r Request) Validate() error {
	if len(r.Counts) == 0 {
		return invalid("a request without limits")
	}
	if (r.Record == "") != (r.Asks == "") {
		return invalid("a record needs to say what was asked for")
	}
	for _, c := range r.Counts {
		if err := errors.Join(c.Limit.Validate(), c.Limit.validateCost(r.Cost)); err != nil {
			return err
		}
	}
	return nil
}

func (r Request) keys() []string {
	keys := make([]string, 0, len(r.Counts)+1)
	for _, c := range r.Counts {
		keys = append(keys, c.Key+":"+c.Limit.Tag())
	}
	if r.Record != "" {
		keys = append(keys, r.Record)
	}
	return keys
}

// Decide checks and counts in a single atomic step.
//
// After a lost answer nobody knows whether the request was counted. So it is
// never sent again here; the caller may do so if the request has a record.
func (s *Scripts) Decide(ctx context.Context, rdb Client, r Request) (Answer, error) {
	if err := r.Validate(); err != nil {
		return Answer{}, err
	}
	// This clock only guesses which edges the script will need. Redis decides,
	// and asks for others if the guess was wrong.
	around := make([]int64, len(r.Counts))
	for i := range around {
		around[i] = time.Now().UnixMicro()
	}
	for range 3 * len(around) {
		reply, err := runOnce(ctx, rdb, s.decide, r.keys(), r.decideArgs(around)).Int64Slice()
		if err != nil {
			return Answer{}, fmt.Errorf("decide: %w", err)
		}
		if len(reply) == 3 && reply[0] == -1 && reply[1] >= 1 && reply[1] <= int64(len(around)) {
			around[reply[1]-1] = reply[2]
			continue
		}
		return r.Parse(reply)
	}
	return Answer{}, errors.New("the clock of the backend moves too fast")
}

// GiveBack takes back an answer that was counted. It does so at most once, and
// not at all if the record is gone. It reports whether it gave anything back.
func (s *Scripts) GiveBack(ctx context.Context, rdb Client, r Request, a Answer) (bool, error) {
	if err := r.Validate(); err != nil {
		return false, err
	}
	if r.Record == "" || !a.Allowed || len(a.Limits) != len(r.Counts) {
		return false, invalid("only a counted request with a record can be given back")
	}
	n, err := runOnce(ctx, rdb, s.giveBack, r.keys(), r.returnArgs(a)).Int64()
	if err != nil {
		return false, fmt.Errorf("give back: %w", err)
	}
	return n == 1, nil
}

// Load sends the scripts to Redis, for use with Send and SendBack.
func (s *Scripts) Load(ctx context.Context, rdb redis.Scripter) error {
	return errors.Join(s.decide.Load(ctx, rdb).Err(), s.giveBack.Load(ctx, rdb).Err())
}

// Send adds a decision to a pipeline. The edges of calendar windows are those
// around the given times.
func (s *Scripts) Send(ctx context.Context, p redis.Scripter, r Request, around []int64, extra ...any) *redis.Cmd {
	return s.decide.EvalSha(ctx, p, r.keys(), append(r.decideArgs(around), extra...)...)
}

// SendBack adds the return of a decision to a pipeline.
func (s *Scripts) SendBack(ctx context.Context, p redis.Scripter, r Request, a Answer, extra ...any) *redis.Cmd {
	return s.giveBack.EvalSha(ctx, p, r.keys(), append(r.returnArgs(a), extra...)...)
}

func (r Request) returnArgs(a Answer) []any {
	args := []any{r.Asks, r.Cost}
	for i, c := range r.Counts {
		own := c.Limit.args(a.Limits[i].At)
		args = append(append(args, string(c.Limit.Kind), a.Limits[i].At, len(own)), own...)
	}
	return args
}

func (r Request) decideArgs(around []int64) []any {
	args := []any{r.Asks, r.Cost}
	for i, c := range r.Counts {
		own := c.Limit.args(around[i])
		args = append(append(args, string(c.Limit.Kind), len(own)), own...)
	}
	return args
}

func (l Limit) args(around int64) []any {
	switch l.Kind {
	case TokenBucket, LeakyBucket:
		gain, unit := l.parts()
		return []any{gain, unit, l.Burst}
	case GCRA:
		return []any{l.interval(), l.interval() * l.Burst}
	case FixedWindow:
		args := []any{l.Count, l.Period, l.Offset}
		if l.Calendar != "" {
			for _, e := range l.edges(around) {
				args = append(args, e)
			}
		}
		return args
	case SlidingCounter:
		return []any{l.Count, l.Period, l.slot()}
	default:
		return []any{l.Count, l.Period}
	}
}

// Parse reads the reply of the script.
func (r Request) Parse(reply []int64) (Answer, error) {
	if len(reply) == 1 && reply[0] == -2 {
		return Answer{}, ErrConflict
	}
	if len(reply) != 2+5*len(r.Counts) || reply[0] < 0 || reply[0] > 2 {
		return Answer{}, fmt.Errorf("unexpected reply of %d numbers", len(reply))
	}
	a := Answer{Allowed: reply[1] == 1 && reply[0] != 2, Repeated: reply[0] > 0, Returned: reply[0] == 2}
	for n := reply[2:]; len(n) > 0; n = n[5:] {
		a.Limits = append(a.Limits, Decision{Allowed: n[0] == 1, Remaining: n[1], Retry: n[2], Reset: n[3], At: n[4]})
	}
	return a, nil
}
