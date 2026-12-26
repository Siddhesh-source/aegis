// Package limit protects HTTP handlers and gRPC services with Seki.
package limit

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	seki "github.com/Siddhesh-source/seki/sdk/go"
)

// HTTP is a middleware.
type HTTP struct {
	Client *seki.Client

	// Request says what a request counts as. With false it is not limited, as
	// for a health check.
	Request func(*http.Request) (_ seki.Request, limited bool)

	// Draft12 adds RateLimit and RateLimit-Policy as in revision 12 of
	// draft-ietf-httpapi-ratelimit-headers. It is not a standard, and other
	// revisions use other names. It tells callers which policies there are.
	Draft12 bool

	Log *slog.Logger // slog.Default() if not set
}

// Handler asks before next runs. A used-up quota is a 429. If nobody knows the
// quota and the failure mode refuses, that is not the fault of the caller: 503.
func (h HTTP) Handler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q, limited := h.Request(r)
		if !limited {
			next.ServeHTTP(w, r)
			return
		}
		d, err := h.Client.Decide(r.Context(), q)
		if err != nil {
			if r.Context().Err() == nil {
				report(h.Log, err)
				refuse(w, http.StatusInternalServerError)
			}
			return // else nobody waits for an answer
		}
		if h.Draft12 {
			draft12(w.Header(), d)
		}
		if d.Allowed {
			next.ServeHTTP(w, r)
			return
		}
		if d.RetryAfter > 0 {
			w.Header().Set("Retry-After", strconv.FormatInt(seconds(d.RetryAfter), 10))
		}
		switch d.Reason {
		case "QUOTA_EXCEEDED":
			refuse(w, http.StatusTooManyRequests)
		case "NO_POLICY":
			refuse(w, http.StatusForbidden)
		default:
			refuse(w, http.StatusServiceUnavailable)
		}
	})
}

// refuse answers for this caller at this moment, so nobody may keep it.
func refuse(w http.ResponseWriter, status int) {
	w.Header().Set("Cache-Control", "no-store")
	http.Error(w, http.StatusText(status), status)
}

// report logs a misuse: the program asks for something that can never work.
func report(log *slog.Logger, err error) {
	if log == nil {
		log = slog.Default()
	}
	code := ""
	if e := (*seki.Error)(nil); errors.As(err, &e) {
		code = e.Code
	}
	log.Error("seki refuses to decide", "code", code, "error", err)
}

// seconds rounds up: whoever comes back then is not too early.
func seconds(d time.Duration) int64 { return int64((d + time.Second - 1) / time.Second) }

func draft12(h http.Header, d seki.Decision) {
	var policies, state []string
	for _, l := range d.Limits {
		if l.Degraded { // the numbers are not those of the quota
			continue
		}
		name := strconv.Quote(l.PolicyID) // letters, digits, dots, dashes and underscores
		policies = append(policies, fmt.Sprintf("%s;q=%d", name, l.Limit))
		state = append(state, fmt.Sprintf("%s;a=%d;w=%d", name, l.Remaining, seconds(l.ResetAfter)))
	}
	if len(policies) > 0 {
		h.Set("RateLimit-Policy", strings.Join(policies, ", "))
		h.Set("RateLimit", strings.Join(state, ", "))
	}
}
