package main

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

var (
	subject = regexp.MustCompile(`^(feat|fix|perf|refactor|test|docs|build|ci|chore|revert)(\([a-z0-9][a-z0-9/-]*\))?!?: [^A-Z\s].*[^.\s]$`)
	branch  = regexp.MustCompile(`^(feat|fix|perf|refactor|test|docs|build|ci|chore|revert|ticket)/([1-9][0-9]*)-[a-z0-9]+(-[a-z0-9]+)*$`)
	merged  = regexp.MustCompile(` \(#[1-9][0-9]*\)\s*$`) // GitHub adds it to a squashed pull request
	stacked = regexp.MustCompile(`(?im)^stacked on #[1-9][0-9]*\b`)
	tool    = regexp.MustCompile(`(?im)^\s*(co-authored-by|signed-off-by):.*\b(claude|anthropic|openai|chatgpt|codex|copilot|cursor|gemini)\b|generated (with|by) .*\b(claude|chatgpt|codex|copilot|cursor|gemini)\b`)
)

// checkProposal looks at the branches, the title and the text of a pull request.
func checkProposal(head, base, message string) []string {
	problems := checkMessage(message)
	if strings.HasPrefix(head, "dependabot/") {
		return problems // it names its branches itself
	}
	if m := branch.FindStringSubmatch(head); m == nil {
		problems = append(problems, `branch is not "type/issue-short-name" (RULES.md §6): `+head)
	} else if !regexp.MustCompile("#" + m[2] + `\b`).MatchString(message) {
		problems = append(problems, "the text does not name issue #"+m[2]+" of its branch")
	}
	if base != "main" && !strings.HasPrefix(base, "ticket/") && !stacked.MatchString(message) {
		problems = append(problems, `it goes into `+base+`, but has no line "Stacked on #number" (RULES.md §6)`)
	}
	return problems
}

// checkMessage looks at a commit message, or at the title and text of a pull
// request.
func checkMessage(message string) []string {
	var problems []string
	first, rest, _ := strings.Cut(strings.ReplaceAll(strings.TrimSpace(message), "\r\n", "\n"), "\n")
	if !subject.MatchString(first) {
		problems = append(problems, `not "type(scope): summary" (RULES.md §6): `+first)
	}
	if n := utf8.RuneCountInString(merged.ReplaceAllString(first, "")); n > 72 {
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
