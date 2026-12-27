package selfupdate

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

const (
	// Dir holds the download, the previous version and the state file. Only
	// root can enter it: the previous version includes the panel's database.
	Dir = "/usr/local/lib/layte/update"
	// StatePath is the state file.
	StatePath = Dir + "/state.json"
	// Unit is the transient service an update runs in. The fixed name also
	// means that two can't run at once.
	Unit = "layte-self-update"
)

// Status of an update.
const (
	Running   = "running"
	Succeeded = "succeeded"
	Failed    = "failed"
)

// State is the last update: running, or how it ended.
type State struct {
	Status string `json:"status"`
	From   string `json:"from"`
	To     string `json:"to"`
	Step   string `json:"step,omitempty"` // what is being done, while running
	Error  string `json:"error,omitempty"`
	// RolledBack: the new version was installed, then replaced by the old one.
	RolledBack bool       `json:"rolled_back,omitempty"`
	StartedAt  time.Time  `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
}

// Finish marks the update as ended; a nil err means it succeeded.
func (s *State) Finish(err error, now time.Time) {
	now = now.UTC()
	s.Status, s.Step, s.FinishedAt = Succeeded, "", &now
	if err != nil {
		s.Status, s.Error = Failed, err.Error()
	}
}

// loadState and saveState are the updater's side of the state file. (The
// agent goes through its own system.FS.)
func loadState(file string) (State, error) {
	var s State
	b, err := os.ReadFile(file)
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal(b, &s); err != nil {
		return s, fmt.Errorf("read %s: %w", file, err)
	}
	return s, nil
}

func saveState(file string, s State) error {
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return writeAtomic(file, b, 0o600)
}

// writeAtomic writes a temp file next to name and renames it over name, so a
// reader (or a crash) sees the old content or the new, never half of it.
func writeAtomic(name string, data []byte, perm os.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(name), ".layte-tmp-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name()) // fails harmlessly after the rename
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Chmod(perm); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), name)
}
