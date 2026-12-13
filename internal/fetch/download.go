package fetch

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"time"
)

// MaxSize caps any single download.
const MaxSize = 64 << 20

// Downloader fetches pinned files. Rewrite, if set, maps each URL (tests point
// it at a local server).
type Downloader struct {
	Client  *http.Client
	Rewrite func(string) string
}

// NewDownloader returns a downloader with sane timeouts.
func NewDownloader() *Downloader {
	return &Downloader{Client: &http.Client{Timeout: 5 * time.Minute}}
}

// Get downloads url and returns its bytes only if their sha256 is want.
func (d *Downloader) Get(ctx context.Context, url, want string) ([]byte, error) {
	if d.Rewrite != nil {
		url = d.Rewrite(url)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "trbo-bridge")
	resp, err := d.Client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s: %s", url, resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, MaxSize+1))
	if err != nil {
		return nil, fmt.Errorf("GET %s: %w", url, err)
	}
	if len(data) > MaxSize {
		return nil, fmt.Errorf("GET %s: larger than %d bytes", url, MaxSize)
	}
	sum := sha256.Sum256(data)
	if got := hex.EncodeToString(sum[:]); got != want {
		return nil, fmt.Errorf("GET %s: sha256 %s, pinned %s: refusing to install", url, got, want)
	}
	return data, nil
}

// ForArch returns the DVSwitch files and the md380-emu deb for an arch.
func (p Pins) ForArch(arch string) ([]File, *Deb, error) {
	var files []File
	for _, f := range p.Files {
		if f.Arch == arch {
			files = append(files, f)
		}
	}
	var deb *Deb
	for i := range p.MD380Emu.Debs {
		if p.MD380Emu.Debs[i].Arch == arch {
			deb = &p.MD380Emu.Debs[i]
		}
	}
	if len(files) == 0 || deb == nil {
		return nil, nil, fmt.Errorf("no pinned files for %s (supported: amd64, arm64)", arch)
	}
	return files, deb, nil
}

// DebURL is the download URL of a pinned md380-emu deb.
func (p Pins) DebURL(d Deb) string { return p.MD380Emu.Base + d.Path }
