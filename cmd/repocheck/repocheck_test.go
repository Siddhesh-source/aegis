package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestMessages(t *testing.T) {
	for message, want := range map[string]string{
		"feat(gcra): add the script":                          "",
		"fix!: refuse a cost of zero\n\nIt was counted.":      "",
		"docs: explain CLAUDE.md":                             "",
		"Add the script":                                      "type(scope)",
		"feat: Add the script":                                "type(scope)",
		"feat: add the script.":                               "type(scope)",
		"feature: add the script":                             "type(scope)",
		"feat: " + strings.Repeat("a", 70):                    "72 characters",
		"feat: " + strings.Repeat("a", 60) + " (#12345)":      "",
		"feat: add\nmore":                                     "no empty line",
		"feat: add\n\nCo-Authored-By: Claude <a@b.example>":   "AI tool",
		"feat: add\n\nGenerated with [Claude Code](x)":        "AI tool",
		"feat: add\n\nCo-authored-by: A Person <a@b.example>": "",
	} {
		got := strings.Join(checkMessage(message), "\n")
		if (want == "") != (got == "") || !strings.Contains(got, want) {
			t.Errorf("%q: got %q, want %q", message, got, want)
		}
	}
}

func TestProposals(t *testing.T) {
	for _, c := range []struct{ head, base, text, want string }{
		{"feat/5-new-keys", "main", "Part of #5.", ""},
		{"feat/5-share", "feat/5-new-keys", "Part of #5.\n\nStacked on #26", ""},
		{"feat/5-share", "feat/5-new-keys", "Part of #5.", "Stacked on"},
		{"feat/5-share", "ticket/5-resilience", "Part of #5.", ""},
		{"ticket/5-resilience", "main", "Closes #5.", ""},
		{"feat/5-new-keys", "main", "Part of #55.", "issue #5"},
		{"feat/new-keys", "main", "Part of #5.", "branch"},
		{"feature/5-new-keys", "main", "Part of #5.", "branch"},
		{"dependabot/go_modules/x-1.2", "main", "Bumps x.", ""},
	} {
		got := strings.Join(checkProposal(c.head, c.base, "feat: add it\n\n"+c.text), "\n")
		if (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
			t.Errorf("%+v: got %q", c, got)
		}
	}
}

func TestThisRepository(t *testing.T) {
	problems, err := checkRepository("../..")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range problems {
		t.Error(p)
	}
}

// good is a small repository in which T1 is Done and everything about it holds.
func good() map[string]string {
	phase, rows := "", ""
	for n := 1; n <= tickets; n++ {
		phase += fmt.Sprintf("## T%d: Name\n\nStatus: **%s** · Needs: none\n\n", n, map[bool]string{true: "Done", false: "Planned"}[n == 1])
	}
	phase += "| B01 | `speed` | ≥ 1,000 x/s | all |\n| B02 | `excess` | ≤ 0 count | all |\n"
	for n := 1; n <= 19; n++ {
		rows += fmt.Sprintf("| A%02d | Scenario | 13 | T2 | Planned | |\n", n)
	}
	res := func(id, runs string) string {
		return `{"target":"` + id + `","commit":"` + strings.Repeat("a", 40) + `","date":"d","machine":"m","topology":"t","command":"c","offered":1,"runs":[` + runs + `],"raw":"bench/raw.txt"}`
	}
	return map[string]string{
		"PHASE.md":             phase,
		"docs/TRACEABILITY.md": "| R-1 | It works | 1 | T1 | Proven | [test](proof.md) |\n" + rows,
		"docs/proof.md":        "proof",
		"bench/targets.json": `[{"id":"B01","ticket":"T1","metric":"speed","unit":"x/s","kind":"min","value":1000,"source":"ours","workload":"all"},
			{"id":"B02","ticket":"T1","metric":"excess","unit":"count","kind":"max","value":0,"source":"ours","workload":"all"}]`,
		"bench/raw.txt":          "raw",
		"bench/results/B01.json": res("B01", "900,1000,1100"),
		"bench/results/B02.json": res("B02", "0,0,0"),
	}
}

func TestEvidenceIsEnforced(t *testing.T) {
	for name, c := range map[string]struct {
		file, old, new string // an empty old removes the file
		want           string
	}{
		"nothing wrong":        {"docs/proof.md", "proof", "still proof", ""},
		"missing result":       {"bench/results/B01.json", "", "", "target B01 is not met"},
		"median misses":        {"bench/results/B01.json", "1000,", "999,", "target B01 is not met"},
		"one run violates":     {"bench/results/B02.json", "0,0,0", "0,0,1", "target B02 is not met"},
		"two runs":             {"bench/results/B01.json", "900,", "", "at least three runs"},
		"no raw output":        {"bench/raw.txt", "", "", "raw output is missing"},
		"short commit":         {"bench/results/B01.json", "aaaa", "", "incomplete"},
		"requirement open":     {"docs/TRACEABILITY.md", "Proven", "Planned", "R-1 is not Proven"},
		"no evidence":          {"docs/TRACEABILITY.md", "[test](proof.md)", "trust me", "without a link"},
		"evidence is gone":     {"docs/proof.md", "", "", "broken link proof.md"},
		"evidence is outside":  {"docs/TRACEABILITY.md", "(proof.md)", "(https://a.example)", "without a link"},
		"unknown status":       {"docs/TRACEABILITY.md", "Proven", "Nearly", "unknown status"},
		"scenario dropped":     {"docs/TRACEABILITY.md", "| A07 |", "| A06 |", "scenario A07 is missing"},
		"ticket dropped":       {"PHASE.md", "## T9:", "## Later:", "T9 has no heading"},
		"target moved quietly": {"bench/targets.json", "1000", "500", "B01 differs from targets.json"},
		"benchmark dropped":    {"PHASE.md", "| B02 |", "| - |", "B02 is missing"},
	} {
		t.Run(name, func(t *testing.T) {
			files := good()
			if c.old == "" {
				delete(files, c.file)
			} else {
				if !strings.Contains(files[c.file], c.old) {
					t.Fatalf("%s does not contain %q", c.file, c.old)
				}
				files[c.file] = strings.Replace(files[c.file], c.old, c.new, 1)
			}
			root := t.TempDir()
			for name, text := range files {
				write(t, root, name, text)
			}
			problems, err := checkRepository(root)
			if err != nil {
				t.Fatal(err)
			}
			got := strings.Join(problems, "\n")
			if (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}

func TestRegressionsBlock(t *testing.T) {
	root := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		c := exec.Command("git", append([]string{"-C", root, "-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)...)
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	save := func(id, machine, runs string) {
		t.Helper()
		write(t, root, "bench/results/"+id+".json", `{"machine":"`+machine+`","runs":[`+runs+`]}`)
	}
	write(t, root, "bench/targets.json", good()["bench/targets.json"])
	save("B01", "m", "2000,2000,2000")
	save("B02", "m", "0,0,0")
	git("init", "-q")
	git("add", ".")
	git("commit", "-q", "-m", "accepted")

	for name, c := range map[string]struct{ id, machine, runs, want string }{
		"a little worse":  {"B01", "m", "1801,1801,1801", ""},
		"much worse":      {"B01", "m", "1799,1799,1799", "10% worse"},
		"better":          {"B01", "m", "9000,9000,9000", ""},
		"another machine": {"B01", "other", "1000,1000,1000", ""},
		"a new violation": {"B02", "m", "0,1,0", "10% worse"},
	} {
		save("B01", "m", "2000,2000,2000")
		save("B02", "m", "0,0,0")
		save(c.id, c.machine, c.runs)
		problems, err := checkRegressions(root, "HEAD")
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(problems, "\n"); (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
			t.Errorf("%s: got %q, want %q", name, got, c.want)
		}
	}
	save("B02", "m", "0,0,0")
	if err := os.Remove(filepath.Join(root, "bench", "results", "B01.json")); err != nil {
		t.Fatal(err)
	}
	if problems, err := checkRegressions(root, "HEAD"); err != nil || len(problems) != 1 {
		t.Errorf("a removed result: %q, %v", problems, err)
	}
	if _, err := checkRegressions(root, "nothing"); err == nil {
		t.Error("an unknown commit was accepted")
	}
}

func TestCommitSize(t *testing.T) {
	root := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		args = append([]string{"-C", root, "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s", args, out)
		}
	}
	git("init", "-q")
	lines := func(n int) string { return strings.Repeat("a line\n", n) }
	for _, c := range []struct {
		files map[string]string
		large bool
	}{
		{map[string]string{"a.go": lines(120), "b.go": lines(80)}, false},
		{map[string]string{"c.go": lines(120), "d.go": lines(81)}, true},
		{map[string]string{"e.pb.go": lines(900), "go.sum": lines(900), "sdk/package-lock.json": lines(900), "bench/results/B01.json": lines(900)}, false},
	} {
		for name, text := range c.files {
			write(t, root, name, text)
		}
		git("add", ".")
		git("commit", "-q", "-m", "change")
		if p, err := checkSize(root, "HEAD"); err != nil || (p != "") != c.large {
			t.Errorf("got %q %v, want a problem: %v", p, err, c.large)
		}
	}
}

func TestPullRequestSize(t *testing.T) {
	root := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("git", append([]string{"-C", root, "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	commit := func(name string, lines int) {
		write(t, root, name, strings.Repeat("x\n", lines))
		git("add", ".")
		git("commit", "-q", "-m", "change")
	}
	git("init", "-q")
	commit("old.go", 150)
	git("tag", "base")
	commit("old.go", 0) // removed lines count as well
	commit("a.go", 200)
	commit("b.go", 50)
	commit("bench/results/B01.json", 900)
	for i, large := range []bool{false, true} {
		if p, err := checkPullRequest(root, "base...HEAD", "feat/1-x"); err != nil || (len(p) > 0) != large {
			t.Errorf("got %q %v, want a problem: %v", p, err, large)
		}
		commit("c.go", i+1)
	}

	git("tag", "slices")
	write(t, root, "d.go", strings.Repeat("x\n", 300))
	git("add", ".")
	git("commit", "-q", "-m", "feat: add d (#7)")
	if p, err := checkSize(root, "HEAD"); err != nil || p != "" {
		t.Errorf("a squashed pull request: got %q %v", p, err)
	}
	for commits, want := range map[string]int{"slices...HEAD": 0, "slices~1...HEAD": 1} {
		if p, err := checkPullRequest(root, commits, "ticket/1-x"); err != nil || len(p) != want {
			t.Errorf("a ticket with %s: got %q %v, want %d problems", commits, p, err, want)
		}
	}
}

func write(t *testing.T, root, name, text string) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}
