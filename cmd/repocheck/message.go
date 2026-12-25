package main

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

var (
	subject = regexp.MustCompile(`^(feat|fix|perf|refactor|test|docs|build|ci|chore|revert)(\([a-z0-9][a-z0-9/-]*\))?!?: [^A-Z\s].*[^.\s]$`)
	tool    = regexp.MustCompile(`(?im)^\s*(co-authored-by|signed-off-by):.*\b(claude|anthropic|openai|chatgpt|codex|copilot|cursor|gemini)\b|generated (with|by) .*\b(claude|chatgpt|codex|copilot|cursor|gemini)\b`)
)

// checkMessage looks at a commit message, or at the title and text of a pull
// request.
func checkMessage(message string) []string {
	var problems []string
	first, rest, _ := strings.Cut(strings.ReplaceAll(strings.TrimSpace(message), "\r\n", "\n"), "\n")
	if !subject.MatchString(first) {
		problems = append(problems, `not "type(scope): summary" (RULES.md §6): `+first)
	}
	if n := utf8.RuneCountInString(first); n > 72 {
		problems = append(problems, "first line is longer than 72 characters: "+first)
	}
	if rest != "" && !strings.HasPrefix(rest, "\n") {
		problems = append(problems, "no empty line after the first: "+first)
	}
	if tool.MatchString(message) {
		problems = append(problems, "attribution to an AI tool: "+first)
	}
	return problems
}
