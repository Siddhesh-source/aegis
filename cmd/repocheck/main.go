// Command repocheck enforces the rules of this repository that a program can
// check. It proves that evidence exists and that numbers meet their targets,
// not that the evidence is good. Reviewers do that.
//
//	repocheck                   documents, requirements, targets and results
//	repocheck commits <range>   messages of the commits in a Git range
//	repocheck message           one message, from standard input
//	repocheck regressions <commit>  results against those of an older commit
package main

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
)

func main() {
	problems, err := run(os.Args[1:], os.Stdin)
	if err != nil {
		fmt.Fprintln(os.Stderr, "repocheck:", err)
		os.Exit(2)
	}
	for _, p := range problems {
		fmt.Println(p)
	}
	if len(problems) > 0 {
		os.Exit(1)
	}
}

func run(args []string, in io.Reader) ([]string, error) {
	switch {
	case len(args) == 0:
		return checkRepository(".")
	case len(args) == 1 && args[0] == "message":
		text, err := io.ReadAll(in)
		return checkMessage(string(text)), err
	case len(args) == 3 && args[0] == "proposal":
		text, err := io.ReadAll(in)
		return checkProposal(args[1], args[2], string(text)), err
	case len(args) == 2 && args[0] == "regressions":
		return checkRegressions(".", args[1])
	case len(args) == 3 && args[0] == "size":
		return checkPullRequest(".", args[1], args[2])
	case len(args) == 2 && args[0] == "commits":
		out, err := exec.Command("git", "log", "--no-merges", "-z", "--format=%h%n%B", args[1], "--").Output()
		if err != nil {
			return nil, fmt.Errorf("git log %s: %w", args[1], err)
		}
		var problems []string
		for commit := range strings.SplitSeq(strings.Trim(string(out), "\x00"), "\x00") {
			hash, message, _ := strings.Cut(commit, "\n")
			for _, p := range checkMessage(message) {
				problems = append(problems, hash+": "+p)
			}
			if hash == "" {
				continue // an empty range
			}
			p, err := checkSize(".", hash)
			if err != nil {
				return nil, err
			}
			if p != "" {
				problems = append(problems, hash+": "+p)
			}
		}
		return problems, nil
	}
	return nil, fmt.Errorf("usage: repocheck [commits <range> | size <base>...<head> <branch> | message | proposal <branch> <base> | regressions <commit>]")
}
