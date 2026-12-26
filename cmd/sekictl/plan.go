package main

import (
	"encoding/json"

	"github.com/Siddhesh-source/seki/internal/policy"
)

// differences lists what changes from one set to another: + is new, - is gone,
// ~ is different.
func differences(now, next *policy.Set) (lines []string) {
	text := func(v any) string {
		b, _ := json.Marshal(v) // it came from JSON
		return string(b)
	}
	before := map[string]string{}
	for _, p := range now.Policies {
		before[p.ID] = text(p)
	}
	for _, p := range next.Policies {
		old, ok := before[p.ID]
		switch delete(before, p.ID); {
		case !ok:
			lines = append(lines, "+ "+text(p))
		case old != text(p):
			lines = append(lines, "~ "+old, "  "+text(p))
		}
	}
	for _, p := range now.Policies {
		if _, gone := before[p.ID]; gone {
			lines = append(lines, "- "+text(p))
		}
	}
	a, b := *now, *next
	a.Policies, b.Policies = nil, nil
	a.Namespace = b.Namespace
	if text(a) != text(b) {
		lines = append(lines, "~ "+text(a), "  "+text(b))
	}
	return lines
}
