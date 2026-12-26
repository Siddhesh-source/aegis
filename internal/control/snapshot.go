package control

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// Snapshot is all that a node needs to run a namespace at one revision.
type Snapshot struct {
	State
	ActiveDocument string `json:"active_document"`
	TrialDocument  string `json:"trial_document,omitempty"`
}

// save replaces the file of a namespace. After a crash there is the old one or
// the new one, never a part.
func (s *Snapshot) save(folder string) error {
	text, err := json.Marshal(s)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(text)
	f, err := os.CreateTemp(folder, "new-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name()) // gone already if all went well
	_, err = fmt.Fprintf(f, "%x\n%s", sum, text)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(folder, s.Namespace+".snapshot"))
}

// load reads a file that save wrote, and trusts nothing else.
func load(path string) (*Snapshot, error) {
	all, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	sum, text, _ := bytes.Cut(all, []byte("\n"))
	if h := sha256.Sum256(text); hex.EncodeToString(h[:]) != string(sum) {
		return nil, fmt.Errorf("%s is damaged", path)
	}
	var s Snapshot
	return &s, json.Unmarshal(text, &s)
}
