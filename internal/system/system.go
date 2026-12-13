// Package system is the only place that touches the machine: files under a
// root directory and external commands. Tests use a temporary root and a fake
// runner, so every install step can be exercised without a real ASL3 box.
package system

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Runner runs external commands.
type Runner interface {
	Run(ctx context.Context, name string, args ...string) (string, error)
}

// ExecRunner runs real commands. Output is stdout and stderr combined.
type ExecRunner struct{}

func (ExecRunner) Run(ctx context.Context, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	var buf bytes.Buffer
	cmd.Stdout, cmd.Stderr = &buf, &buf
	err := cmd.Run()
	if err != nil {
		return buf.String(), fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(lastLines(buf.String(), 5)))
	}
	return buf.String(), nil
}

func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// System is a root directory plus a runner. Paths given to its methods are
// absolute paths on the target ("/etc/asterisk/modules.conf"); they are
// resolved under Root.
type System struct {
	Root string // "/" on a real box
	Run  Runner
	// Chown is false in tests (no root privileges).
	Chown bool
	Now   func() time.Time
}

// Real returns the System for the live machine.
func Real() *System {
	return &System{Root: "/", Run: ExecRunner{}, Chown: true, Now: time.Now}
}

// P resolves a target path under Root.
func (s *System) P(path string) string {
	return filepath.Join(s.Root, filepath.FromSlash(path))
}

func (s *System) ReadFile(path string) ([]byte, error) { return os.ReadFile(s.P(path)) }

func (s *System) Exists(path string) bool {
	_, err := os.Lstat(s.P(path))
	return err == nil
}

// HashFile returns the sha256 of a file, or "" if it does not exist.
func (s *System) HashFile(path string) (string, error) {
	f, err := os.Open(s.P(path))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// HashBytes is the sha256 of data, hex.
func HashBytes(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// WriteFile replaces a file atomically with the given mode and owner
// ("user:group"; empty keeps the default).
func (s *System) WriteFile(path string, data []byte, mode fs.FileMode, owner string) error {
	full := s.P(path)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(full), "."+filepath.Base(full)+".trbo-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := s.chown(tmp.Name(), owner); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), full)
}

func (s *System) chown(full, owner string) error {
	if !s.Chown || owner == "" {
		return nil
	}
	uname, gname, _ := strings.Cut(owner, ":")
	u, err := user.Lookup(uname)
	if err != nil {
		return fmt.Errorf("owner %s: %w", owner, err)
	}
	gid := u.Gid
	if gname != "" {
		g, err := user.LookupGroup(gname)
		if err != nil {
			return fmt.Errorf("owner %s: %w", owner, err)
		}
		gid = g.Gid
	}
	uid, _ := strconv.Atoi(u.Uid)
	gidN, _ := strconv.Atoi(gid)
	return os.Chown(full, uid, gidN)
}

// MkdirAll creates a directory on the target.
func (s *System) MkdirAll(path string, mode fs.FileMode) error {
	return os.MkdirAll(s.P(path), mode)
}

// Remove deletes a file; a missing file is not an error.
func (s *System) Remove(path string) error {
	err := os.Remove(s.P(path))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// RemoveAll deletes a tree; a missing tree is not an error.
func (s *System) RemoveAll(path string) error { return os.RemoveAll(s.P(path)) }

// CopyFile copies src to dst, keeping src's mode.
func (s *System) CopyFile(src, dst string) error {
	data, err := os.ReadFile(s.P(src))
	if err != nil {
		return err
	}
	st, err := os.Stat(s.P(src))
	if err != nil {
		return err
	}
	return s.WriteFile(dst, data, st.Mode().Perm(), "")
}

// Backup copies an existing file into backupDir, keeping its full path, and
// returns the backup's path. It never overwrites an earlier backup: the
// first backup is the original state of the system.
func (s *System) Backup(path, backupDir string) (string, error) {
	dst := filepath.ToSlash(filepath.Join(backupDir, path))
	if s.Exists(dst) {
		return dst, nil
	}
	if err := s.CopyFile(path, dst); err != nil {
		return "", err
	}
	return dst, nil
}

// Owner returns a file's owner as "user:group" names, or "" if unknown.
func (s *System) Owner(path string) string {
	st, err := os.Stat(s.P(path))
	if err != nil {
		return ""
	}
	return ownerOf(st)
}
