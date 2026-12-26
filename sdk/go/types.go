package seki

import "time"

// Request is one question.
type Request struct {
	ID          string // makes it safe to ask again, so only then the client does
	Namespace   string // only if the credential is good for several
	Descriptors map[string]string
	Cost        int64    // 1 if not set
	Fallback    Fallback // instead of the one of the client
}

func (r Request) check() error {
	if r.Fallback.mode == "" {
		return nil
	}
	return r.Fallback.check()
}

// Decision is the answer. The numbers are those of the limit that decides.
type Decision struct {
	Allowed       bool
	Reason        string // more can be added: go by Allowed
	Limit         int64
	Remaining     int64
	RetryAfter    time.Duration
	PolicyID      string
	PolicyVersion int64
	Limits        []Limit
	Degraded      bool // a failure mode decided, here or in the service
}

// Limit is what one policy says.
type Limit struct {
	PolicyID   string
	Rule       string
	Allowed    bool
	Limit      int64
	Remaining  int64
	RetryAfter time.Duration
	ResetAfter time.Duration
	Degraded   bool
}

// NoNode is the reason of a decision by the Fallback.
const NoNode = "NO_NODE"
