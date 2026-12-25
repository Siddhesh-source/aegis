package main

import (
	"fmt"
	"os"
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
				path := filepath.Join(root, name)
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
					t.Fatal(err)
				}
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
