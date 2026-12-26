package main

import (
	"fmt"
	"os/exec"
	"strconv"
	"strings"
)

// Largest sizes that a reviewer can still read with care, in lines, without
// what tools write.
const (
	maxAdded   = 200 // by one commit
	maxChanged = 400 // by a pull request, added and removed
)

// checkSize says if a commit is too large.
func checkSize(root, commit string) (string, error) {
	added, _, err := count(root, "show", "--format=", commit)
	if err == nil && added > maxAdded {
		return fmt.Sprintf("adds %d lines, at most %d (RULES.md §6): split it", added, maxAdded), nil
	}
	return "", err
}

// checkPullRequest says if all changes of a branch together are too large.
func checkPullRequest(root, commits string) ([]string, error) {
	added, removed, err := count(root, "diff", commits)
	if err == nil && added+removed > maxChanged {
		return []string{fmt.Sprintf("the pull request changes %d lines, at most %d (RULES.md §6): split it", added+removed, maxChanged)}, nil
	}
	return nil, err
}

func count(root string, git ...string) (added, removed int, err error) {
	args := append([]string{"-C", root, git[0], "--numstat"}, git[1:]...)
	out, err := exec.Command("git", append(args, "--")...).Output()
	if err != nil {
		return 0, 0, fmt.Errorf("git %v: %w", git, err)
	}
	for line := range strings.Lines(string(out)) {
		cells := strings.SplitN(strings.TrimSpace(line), "\t", 3)
		if len(cells) != 3 || generated(cells[2]) {
			continue
		}
		plus, _ := strconv.Atoi(cells[0]) // "-" for a binary file
		minus, _ := strconv.Atoi(cells[1])
		added, removed = added+plus, removed+minus
	}
	return added, removed, nil
}

func generated(path string) bool {
	return strings.HasSuffix(path, ".pb.go") || strings.HasSuffix(path, "go.sum") || strings.HasPrefix(path, "bench/results/")
}
