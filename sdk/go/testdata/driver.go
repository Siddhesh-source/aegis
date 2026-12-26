// Command driver lets a test use this SDK as an installed module: a question
// on each line, and an answer.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"
	"time"

	seki "github.com/Siddhesh-source/seki/sdk/go"
)

type object = map[string]any

type request struct {
	RequestID   string `json:"request_id"`
	Namespace   string
	Descriptors map[string]string
	Cost        *int64
}

func (q request) sdk(own seki.Fallback) seki.Request {
	r := seki.Request{Fallback: own, ID: q.RequestID, Namespace: q.Namespace, Descriptors: q.Descriptors}
	if q.Cost != nil {
		if r.Cost = *q.Cost; r.Cost == 0 {
			r.Cost = -1 // as wrong, and 0 stands for none in Go
		}
	}
	return r
}

func answer(d seki.Decision, err error) object {
	if e := (*seki.Error)(nil); errors.As(err, &e) {
		return object{"error": object{"code": e.Code, "message": e.Message}}
	} else if err != nil {
		log.Fatal(err)
	}
	limits := make([]object, len(d.Limits))
	for i, l := range d.Limits {
		limits[i] = object{"policy_id": l.PolicyID, "rule": l.Rule, "allowed": l.Allowed, "limit": l.Limit, "remaining": l.Remaining,
			"retry_after_ms": l.RetryAfter.Milliseconds(), "reset_after_ms": l.ResetAfter.Milliseconds(), "degraded": l.Degraded}
	}
	return object{"decision": object{"allowed": d.Allowed, "reason": d.Reason, "policy_id": d.PolicyID, "policy_version": d.PolicyVersion, "limit": d.Limit,
		"remaining": d.Remaining, "retry_after_ms": d.RetryAfter.Milliseconds(), "degraded": d.Degraded, "limits": limits}}
}

func main() {
	fallbacks := map[string]seki.Fallback{"open": seki.Open(), "closed": seki.Closed(), "local": seki.Local(2, time.Hour)}
	clients := map[string]*seki.Client{}
	out := json.NewEncoder(os.Stdout)
	for in := bufio.NewScanner(os.Stdin); in.Scan(); {
		var q struct {
			URL, Token, Fallback, Own string
			Timeout                   int64 `json:"timeout_ms"`
			Request                   request
			Items                     []request
		}
		if err := json.Unmarshal(in.Bytes(), &q); err != nil {
			log.Fatal(err)
		}
		name := q.Token + " " + q.Fallback
		if clients[name] == nil {
			c, err := seki.New(seki.Options{Address: q.URL, Token: q.Token, Plaintext: true, Fallback: fallbacks[q.Fallback], Timeout: time.Duration(q.Timeout) * time.Millisecond})
			if err != nil {
				log.Fatal(err)
			}
			clients[name] = c
		}
		result := object{}
		if q.Items == nil {
			result = answer(clients[name].Decide(context.Background(), q.Request.sdk(fallbacks[q.Own])))
		} else {
			items := make([]seki.Request, len(q.Items))
			for i, r := range q.Items {
				items[i] = r.sdk(fallbacks[q.Own])
			}
			if all, err := clients[name].DecideBatch(context.Background(), items); err != nil {
				result = answer(seki.Decision{}, err)
			} else {
				results := make([]object, len(all))
				for i, r := range all {
					results[i] = answer(r.Decision, r.Err)
				}
				result["results"] = results
			}
		}
		if err := out.Encode(result); err != nil {
			log.Fatal(err)
		}
	}
}
