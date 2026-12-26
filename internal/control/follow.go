package control

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Follower keeps a node at the newest revision of every namespace.
type Follower struct {
	Store  *Store
	Folder string        // where the last good snapshots are
	Name   string        // of the node, in the propagation status
	Every  time.Duration // how often it asks; a notification is only quicker
	Log    *slog.Logger

	// Prepare checks a snapshot completely and changes nothing. swap puts it
	// into force at once.
	Prepare func(*Snapshot) (swap func(), err error)

	runs     map[string]int64  // namespace to revision
	problems map[string]string // why a namespace is not at the newest
	told     map[string]int64  // what the store knows of this node
	toldWhat string
	toldAt   time.Time
	ear      *pgxpool.Conn // gets notifications

	confirmed sync.Map // namespace to the time.Time when it was at the newest
}

// Confirmed is when a namespace was last known to be at the newest revision.
func (f *Follower) Confirmed(namespace string) time.Time {
	at, _ := f.confirmed.Load(namespace)
	t, _ := at.(time.Time)
	return t
}

// Oldest is the time since a namespace was confirmed, for the one that waits
// longest.
func (f *Follower) Oldest() (age time.Duration) {
	f.confirmed.Range(func(_, at any) bool {
		age = max(age, time.Since(at.(time.Time)))
		return true
	})
	return age
}

// confirm remembers the time in the file as well, for the next start.
func (f *Follower) confirm(namespace string) {
	now := time.Now()
	f.confirmed.Store(namespace, now)
	// Without a file there is nothing to remember it for.
	_ = os.Chtimes(filepath.Join(f.Folder, namespace+".snapshot"), now, now)
}

// Start puts the snapshots on disk into force, then those of the store. It
// fails only if there is neither.
func (f *Follower) Start(ctx context.Context) error {
	f.runs, f.problems = map[string]int64{}, map[string]string{}
	files, err := filepath.Glob(filepath.Join(f.Folder, "*.snapshot"))
	if err != nil {
		return err
	}
	for _, path := range files {
		s, err := load(path)
		var file os.FileInfo
		if err == nil {
			file, err = os.Stat(path)
		}
		if err == nil {
			f.confirmed.Store(s.Namespace, file.ModTime())
			err = f.enforce(s)
		}
		if err != nil {
			f.Log.Error("left out a snapshot", "file", path, "error", err)
		}
	}
	limited, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := f.ask(limited); err != nil {
		if len(f.runs) == 0 {
			return fmt.Errorf("no policies: there is no good snapshot in %s, and the store does not answer: %w", f.Folder, err)
		}
		f.Log.Error("starting with the policies on disk", "error", err)
	}
	return nil
}

// Run follows the store until ctx ends. Without it, everything stays as it is.
func (f *Follower) Run(ctx context.Context) {
	away := false
	for {
		f.wait(ctx)
		if ctx.Err() != nil {
			break
		}
		limited, cancel := context.WithTimeout(ctx, 5*time.Second)
		err := f.ask(limited)
		cancel()
		if err != nil && !away && ctx.Err() == nil {
			f.Log.Error("the store of policies is away, going on with the last ones", "error", err)
		} else if err == nil && away {
			f.Log.Info("the store of policies is back")
		}
		away = err != nil
	}
	f.deafen()
}

// wait returns after a notification, or after Every.
func (f *Follower) wait(ctx context.Context) {
	limited, cancel := context.WithTimeout(ctx, f.Every)
	defer cancel()
	err := f.listen(limited)
	if err == nil {
		_, err = f.ear.Conn().WaitForNotification(limited)
	}
	if err != nil && limited.Err() == nil {
		f.deafen()
		<-limited.Done()
	}
}

func (f *Follower) listen(ctx context.Context) (err error) {
	if f.ear != nil && !f.ear.Conn().IsClosed() {
		return nil
	}
	f.deafen()
	if f.ear, err = f.Store.pool.Acquire(ctx); err != nil {
		return err
	}
	_, err = f.ear.Exec(ctx, "LISTEN seki_control")
	return err
}

// deafen closes the connection: the pool must not give it to others.
func (f *Follower) deafen() {
	if f.ear != nil {
		_ = f.ear.Conn().Close(context.Background()) // it is of no more use
		f.ear.Release()
		f.ear = nil
	}
}

// ask compares this node with the store, and catches up.
func (f *Follower) ask(ctx context.Context) error {
	all, err := f.Store.newest(ctx)
	if err != nil {
		return err
	}
	for _, s := range all {
		if s.Revision == f.runs[s.Namespace] {
			delete(f.problems, s.Namespace)
			f.confirm(s.Namespace)
			continue
		}
		err := f.catchUp(ctx, s)
		if ctx.Err() != nil {
			return err
		}
		if err == nil {
			f.Log.Info("changed policies", "namespace", s.Namespace, "revision", s.Revision, "active", s.Active, "trial", s.Trial)
			f.confirm(s.Namespace)
			delete(f.problems, s.Namespace)
		} else if problem := fmt.Sprintf("%s: revision %d: %v", s.Namespace, s.Revision, err); f.problems[s.Namespace] != problem {
			f.Log.Error("kept the old policies", "problem", problem)
			f.problems[s.Namespace] = problem
		}
	}
	return f.tell(ctx)
}

func (f *Follower) catchUp(ctx context.Context, s State) (err error) {
	if now := f.runs[s.Namespace]; s.Revision < now {
		return fmt.Errorf("the store has lost changes: this node is at %d", now)
	}
	snapshot := &Snapshot{State: s}
	if s.Active != 0 {
		if snapshot.ActiveDocument, err = f.Store.Document(ctx, s.Namespace, s.Active); err != nil {
			return err
		}
	}
	if s.Trial != 0 {
		if snapshot.TrialDocument, err = f.Store.Document(ctx, s.Namespace, s.Trial); err != nil {
			return err
		}
	}
	return f.enforce(snapshot)
}

// enforce checks a snapshot, saves it and puts it into force, in this order.
func (f *Follower) enforce(s *Snapshot) error {
	if s.Active != 0 {
		swap, err := f.Prepare(s)
		if err != nil {
			return err
		}
		if err := s.save(f.Folder); err != nil {
			// Better new policies now than old ones because a disk is full.
			f.Log.Error("could not save the policies for the next start", "namespace", s.Namespace, "error", err)
		}
		swap()
	}
	f.runs[s.Namespace] = s.Revision
	return nil
}

// tell says what this node runs, after a change and now and then.
func (f *Follower) tell(ctx context.Context) error {
	var problems []error
	for _, name := range slices.Sorted(maps.Keys(f.problems)) {
		problems = append(problems, errors.New(f.problems[name]))
	}
	what := ""
	if err := errors.Join(problems...); err != nil {
		what = err.Error()
	}
	if maps.Equal(f.told, f.runs) && f.told != nil && what == f.toldWhat && time.Since(f.toldAt) < 10*time.Second {
		return nil
	}
	if err := f.Store.report(ctx, f.Name, f.runs, what); err != nil {
		return err
	}
	f.told, f.toldWhat, f.toldAt = maps.Clone(f.runs), what, time.Now()
	return nil
}
