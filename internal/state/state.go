// Package state records what trbo-bridge changed on the machine, so that a
// rerun can skip finished work, apply can restart only what changed, and
// uninstall can put everything back. It lives in /etc/trbo-bridge/state.json.
package state

import (
	"encoding/json"
	"errors"
	"io/fs"
	"time"

	"github.com/bctrbo/trbo-bridge/internal/system"
)

const (
	Path      = "/etc/trbo-bridge/state.json"
	BackupDir = "/etc/trbo-bridge/backup"
)

// File is one file trbo-bridge wrote.
type File struct {
	SHA256 string `json:"sha256"`           // what we wrote
	Backup string `json:"backup,omitempty"` // copy of what was there before, if anything
	Owner  string `json:"owner,omitempty"`  // owner of the original, for restore
	Kind   string `json:"kind"`             // rendered | binary | edited
	// OrigLines are the lines an "edited" file had before our change, restored on uninstall.
	OrigLines []string `json:"orig_lines,omitempty"`
}

// State is the whole record.
type State struct {
	Version   string          `json:"version"`
	Updated   time.Time       `json:"updated"`
	Files     map[string]File `json:"files"`
	Dirs      []string        `json:"dirs,omitempty"`     // directories we created, removed on uninstall if empty
	Packages  []string        `json:"packages,omitempty"` // apt packages we installed (never removed: others may need them)
	Completed []string        `json:"completed,omitempty"`
}

// Load reads state.json, or returns an empty state if there is none.
func Load(s *system.System) (*State, error) {
	data, err := s.ReadFile(Path)
	if errors.Is(err, fs.ErrNotExist) {
		return &State{Files: map[string]File{}}, nil
	}
	if err != nil {
		return nil, err
	}
	var st State
	if err := json.Unmarshal(data, &st); err != nil {
		return nil, err
	}
	if st.Files == nil {
		st.Files = map[string]File{}
	}
	return &st, nil
}

// Save writes state.json (0600: it names backups of root-owned files).
func (st *State) Save(s *system.System) error {
	st.Updated = s.Now().UTC()
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return s.WriteFile(Path, append(data, '\n'), 0o600, "root:root")
}

// AddDir records a directory we created.
func (st *State) AddDir(d string) {
	for _, x := range st.Dirs {
		if x == d {
			return
		}
	}
	st.Dirs = append(st.Dirs, d)
}

// AddPackage records an apt package we installed.
func (st *State) AddPackage(p string) {
	for _, x := range st.Packages {
		if x == p {
			return
		}
	}
	st.Packages = append(st.Packages, p)
}
