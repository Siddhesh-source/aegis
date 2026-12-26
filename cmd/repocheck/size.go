package main

import (
	"fmt"
	"os/exec"
	"strconv"
	"strings"
)

// maxAdded is how many lines one commit may add, without what tools write.
const maxAdded = 200

// checkSize says if a commit is too large to review at once.
func checkSize(root, commit string) (string, error) {
	out, err := exec.Command("git", "-C", root, "show", "--numstat", "--format=", commit, "--").Output()
	if err != nil {
		return "", fmt.Errorf("git show %s: %w", commit, err)
	}
	added := 0
	for line := range strings.Lines(string(out)) {
		cells := strings.SplitN(strings.TrimSpace(line), "\t", 3)
		if len(cells) != 3 || generated(cells[2]) {
			continue
		}
		n, _ := strconv.Atoi(cells[0]) // "-" for a binary file
		added += n
	}
	if added > maxAdded {
		return fmt.Sprintf("adds %d lines, at most %d (RULES.md §6): split it", added, maxAdded), nil
	}
	return "", nil
}

func generated(path string) bool {
	return strings.HasSuffix(path, ".pb.go") || strings.HasSuffix(path, "go.sum") || strings.HasPrefix(path, "bench/results/")
}
