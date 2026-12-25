// Package evidence writes the results that repocheck reads.
package evidence

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const folder = "bench/results/"

// Result is one accepted result. bench/README.md describes the fields.
type Result struct {
	Target   string    `json:"target"`
	Commit   string    `json:"commit"`
	Date     string    `json:"date"`
	Machine  string    `json:"machine"`
	Topology string    `json:"topology"`
	Command  string    `json:"command"`
	Offered  float64   `json:"offered,omitempty"`
	Runs     []float64 `json:"runs"`
	Raw      string    `json:"raw"`
}

// Commit names the commit that is measured. Changed files would make that a
// lie, so they are an error.
func Commit() (string, error) {
	changed, err := exec.Command("git", "status", "--porcelain").Output()
	if err != nil {
		return "", fmt.Errorf("git status: %w", err)
	}
	if len(changed) > 0 {
		return "", errors.New("commit first: a result belongs to a commit")
	}
	hash, err := exec.Command("git", "rev-parse", "HEAD").Output()
	return strings.TrimSpace(string(hash)), err
}

// Save writes a result and its raw output.
func Save(r Result, raw any) error {
	r.Date = time.Now().UTC().Format(time.DateOnly)
	r.Raw = folder + "raw/" + r.Target + ".json"
	return errors.Join(SaveRaw(r.Target, raw), save(folder+r.Target+".json", r))
}

// SaveRaw writes only the raw output, for a study without a target.
func SaveRaw(name string, raw any) error { return save(folder+"raw/"+name+".json", raw) }

func save(path string, v any) error {
	path = filepath.FromSlash(path)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	return errors.Join(Write(f, v), f.Close())
}

// Write prints v as indented JSON.
func Write(w io.Writer, v any) error {
	e := json.NewEncoder(w)
	e.SetIndent("", "  ")
	return e.Encode(v)
}
