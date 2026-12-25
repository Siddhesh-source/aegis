package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

type target struct {
	ID       string  `json:"id"`
	Ticket   string  `json:"ticket"`
	Metric   string  `json:"metric"`
	Unit     string  `json:"unit"`
	Kind     string  `json:"kind"` // min or max
	Value    float64 `json:"value"`
	Source   string  `json:"source"`
	Workload string  `json:"workload"`
}

type result struct {
	Target   string    `json:"target"`
	Commit   string    `json:"commit"`
	Date     string    `json:"date"`
	Machine  string    `json:"machine"`
	Topology string    `json:"topology"`
	Command  string    `json:"command"`
	Offered  float64   `json:"offered"`
	Runs     []float64 `json:"runs"`
	Raw      string    `json:"raw"`
}

type requirement struct{ id, ticket, status, evidence string }

var (
	ticketHead   = regexp.MustCompile(`(?m)^## (T\d+): .+\n\nStatus: \*\*([^*]+)\*\*`)
	link         = regexp.MustCompile(`\]\(([^)\s]+)\)`)
	fullHash     = regexp.MustCompile(`^[0-9a-f]{40}$`)
	benchmarkRow = regexp.MustCompile(`(?m)^\| (B\d+) \|.*$`)
)

const tickets = 10

func checkRepository(root string) ([]string, error) {
	var problems []string
	report := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }

	if err := checkLinks(root, report); err != nil {
		return nil, err
	}

	phase, err := os.ReadFile(filepath.Join(root, "PHASE.md"))
	if err != nil {
		return nil, err
	}
	status := map[string]string{}
	for _, m := range ticketHead.FindAllStringSubmatch(string(phase), -1) {
		status[m[1]] = m[2]
		if !slices.Contains([]string{"Planned", "In progress", "Done"}, m[2]) {
			report("PHASE.md: %s has an unknown status %q", m[1], m[2])
		}
	}
	for n := 1; n <= tickets; n++ {
		if status[fmt.Sprintf("T%d", n)] == "" {
			report("PHASE.md: T%d has no heading with a status", n)
		}
	}

	targets, err := readTargets(root)
	if err != nil {
		return nil, err
	}
	known := map[string]bool{}
	for _, t := range targets {
		if known[t.ID] {
			report("targets.json: %s appears twice", t.ID)
		}
		known[t.ID] = true
		if status[t.Ticket] == "" || t.Metric == "" || t.Unit == "" || t.Source == "" || t.Workload == "" || (t.Kind != "min" && t.Kind != "max") {
			report("targets.json: %s is incomplete", t.ID)
		}
		met, why := checkResult(root, t)
		if why != "" {
			report("%s: %s", t.ID, why)
		}
		if status[t.Ticket] == "Done" && !met {
			report("%s is Done, but target %s is not met", t.Ticket, t.ID)
		}
	}
	listed := map[string]bool{}
	for _, m := range benchmarkRow.FindAllStringSubmatch(string(phase), -1) {
		listed[m[1]] = true
		i := slices.IndexFunc(targets, func(t target) bool { return t.ID == m[1] })
		if i < 0 || !strings.Contains(strings.ReplaceAll(m[0], ",", ""), fmt.Sprintf(" %v %s |", targets[i].Value, targets[i].Unit)) {
			report("PHASE.md: %s differs from targets.json", m[1])
		}
	}
	for id := range known {
		if !listed[id] {
			report("PHASE.md: %s is missing", id)
		}
	}

	requirements, err := readRequirements(root)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for _, r := range requirements {
		if seen[r.id] {
			report("TRACEABILITY.md: %s appears twice", r.id)
		}
		seen[r.id] = true
		if status[r.ticket] == "" {
			report("TRACEABILITY.md: %s has no ticket", r.id)
		}
		switch r.status {
		case "Planned":
			if status[r.ticket] == "Done" {
				report("%s is Done, but %s is not Proven", r.ticket, r.id)
			}
		case "Proven":
			// checkLinks has made sure that a link leads somewhere.
			if m := link.FindStringSubmatch(r.evidence); m == nil || strings.Contains(m[1], "://") {
				report("TRACEABILITY.md: %s is Proven without a link to evidence in this repository", r.id)
			}
		default:
			report("TRACEABILITY.md: %s has an unknown status %q", r.id, r.status)
		}
	}
	for n := 1; n <= 19; n++ {
		if id := fmt.Sprintf("A%02d", n); !seen[id] {
			report("TRACEABILITY.md: scenario %s is missing", id)
		}
	}
	slices.Sort(problems)
	return problems, nil
}

func readTargets(root string) ([]target, error) {
	var targets []target
	err := readJSON(filepath.Join(root, "bench", "targets.json"), &targets)
	if err == nil && len(targets) == 0 {
		err = errors.New("targets.json is empty")
	}
	return targets, err
}

func readRequirements(root string) ([]requirement, error) {
	text, err := os.ReadFile(filepath.Join(root, "docs", "TRACEABILITY.md"))
	if err != nil {
		return nil, err
	}
	var rows []requirement
	for line := range strings.Lines(string(text)) {
		cells := strings.Split(strings.Trim(strings.TrimSpace(line), "|"), "|")
		if len(cells) != 6 {
			continue
		}
		for i := range cells {
			cells[i] = strings.TrimSpace(cells[i])
		}
		if cells[0] == "ID" || strings.HasPrefix(cells[0], "-") {
			continue
		}
		rows = append(rows, requirement{cells[0], cells[3], cells[4], cells[5]})
	}
	return rows, nil
}

// checkResult says whether the accepted result meets t. A result that is
// missing is no problem in itself; one that is incomplete is.
func checkResult(root string, t target) (met bool, problem string) {
	var r result
	err := readJSON(filepath.Join(root, "bench", "results", t.ID+".json"), &r)
	if errors.Is(err, fs.ErrNotExist) {
		return false, ""
	}
	if err != nil {
		return false, err.Error()
	}
	if r.Target != t.ID || !fullHash.MatchString(r.Commit) || r.Date == "" || r.Machine == "" || r.Topology == "" || r.Command == "" || r.Raw == "" {
		return false, "result is incomplete (bench/README.md)"
	}
	if !filepath.IsLocal(r.Raw) {
		return false, "raw output must be inside the repository"
	}
	if _, err := os.Stat(filepath.Join(root, r.Raw)); err != nil {
		return false, "raw output is missing"
	}
	if len(r.Runs) < 3 {
		return false, "result needs at least three runs"
	}
	if t.Kind == "min" {
		return t.of(r) >= t.Value, ""
	}
	return t.of(r) <= t.Value, ""
}

// of is the number that counts: the median of the runs, or the worst where
// one violation is too many.
func (t target) of(r result) float64 {
	runs := slices.Sorted(slices.Values(r.Runs))
	if t.Kind == "max" && t.Value == 0 {
		return math.Max(math.Abs(runs[0]), math.Abs(runs[len(runs)-1]))
	}
	return (runs[(len(runs)-1)/2] + runs[len(runs)/2]) / 2
}

// worse says why the new result may not replace the old one. Results from
// different machines or topologies cannot be compared.
func (t target) worse(old, now result) string {
	if old.Machine != now.Machine || old.Topology != now.Topology || len(old.Runs) == 0 || len(now.Runs) == 0 {
		return ""
	}
	before, after := t.of(old), t.of(now)
	if t.Kind == "min" && after < before*0.9 || t.Kind == "max" && after > before*1.1 {
		return fmt.Sprintf("%s: %v is more than 10%% worse than the accepted %v", t.ID, after, before)
	}
	return ""
}

// checkRegressions compares the results with those of an older commit.
func checkRegressions(root, base string) ([]string, error) {
	targets, err := readTargets(root)
	if err != nil {
		return nil, err
	}
	if err := exec.Command("git", "-C", root, "cat-file", "-e", base+"^{commit}").Run(); err != nil {
		return nil, fmt.Errorf("no commit %s: %w", base, err)
	}
	var problems []string
	for _, t := range targets {
		path := "bench/results/" + t.ID + ".json"
		text, err := exec.Command("git", "-C", root, "show", base+":"+path).Output()
		if err != nil {
			continue // it had no result
		}
		var old, now result
		if err := json.Unmarshal(text, &old); err != nil {
			return nil, fmt.Errorf("%s in %s: %w", path, base, err)
		}
		if err := readJSON(filepath.Join(root, filepath.FromSlash(path)), &now); err != nil {
			problems = append(problems, t.ID+": the accepted result is gone: "+err.Error())
			continue
		}
		if p := t.worse(old, now); p != "" {
			problems = append(problems, p)
		}
	}
	return problems, nil
}

func checkLinks(root string, report func(string, ...any)) error {
	return filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (d.Name() == ".git" || d.Name() == "node_modules") {
			return filepath.SkipDir
		}
		if d.IsDir() || filepath.Ext(path) != ".md" {
			return nil
		}
		text, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, m := range link.FindAllStringSubmatch(string(text), -1) {
			to, _, _ := strings.Cut(m[1], "#")
			if to == "" || strings.Contains(to, "://") || strings.HasPrefix(to, "mailto:") {
				continue
			}
			if _, err := os.Stat(filepath.Join(filepath.Dir(path), filepath.FromSlash(to))); err != nil {
				report("%s: broken link %s", filepath.ToSlash(path), m[1])
			}
		}
		return nil
	})
}

func readJSON(path string, into any) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	d := json.NewDecoder(f)
	d.DisallowUnknownFields()
	if err := d.Decode(into); err != nil {
		return fmt.Errorf("%s: %w", filepath.Base(path), err)
	}
	return nil
}
