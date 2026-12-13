package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ValidateSecret checks a server password before it is stored. It ends up on
// one line of MMDVM_Bridge.ini, so control characters and surrounding spaces
// are refused.
func ValidateSecret(s string) error {
	if s == "" {
		return errors.New("password is empty")
	}
	if strings.TrimSpace(s) != s {
		return errors.New("password must not start or end with spaces")
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return errors.New("password must not contain control characters")
		}
	}
	return nil
}

// ReadSecret reads the server password. The file holds the password alone,
// optionally followed by one newline.
func ReadSecret(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	s := strings.TrimSuffix(strings.TrimSuffix(string(data), "\n"), "\r")
	if err := ValidateSecret(s); err != nil {
		return "", fmt.Errorf("%s: %w", path, err)
	}
	return s, nil
}

// WriteSecret stores the password with mode 0600, replacing the file
// atomically so a reader never sees a partial password.
func WriteSecret(path, secret string) error {
	if err := ValidateSecret(secret); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".secret-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.WriteString(secret + "\n"); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
