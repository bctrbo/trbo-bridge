// Package fetch reads the pinned manifest and (from M2) downloads and
// verifies the files it lists.
package fetch

import (
	"fmt"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/bctrbo/trbo-bridge/manifest"
)

type Repo struct {
	Repo   string `yaml:"repo" json:"repo"`
	Commit string `yaml:"commit" json:"commit"`
}

type File struct {
	Repo    string `yaml:"repo" json:"repo"`
	Path    string `yaml:"path" json:"path"`
	Arch    string `yaml:"arch" json:"arch"`
	Install string `yaml:"install" json:"install"`
	SHA256  string `yaml:"sha256" json:"sha256"`
}

type Deb struct {
	Arch     string            `yaml:"arch" json:"arch"`
	Version  string            `yaml:"version" json:"version"`
	Path     string            `yaml:"path" json:"path"`
	SHA256   string            `yaml:"sha256" json:"sha256"`
	Contents map[string]string `yaml:"contents" json:"contents"`
}

type Pins struct {
	DVSwitch struct {
		AnalogBridge Repo   `yaml:"analog_bridge" json:"analog_bridge"`
		MMDVMBridge  Repo   `yaml:"mmdvm_bridge" json:"mmdvm_bridge"`
		URL          string `yaml:"url" json:"url"`
	} `yaml:"dvswitch" json:"dvswitch"`
	Files    []File `yaml:"files" json:"files"`
	MD380Emu struct {
		Base string `yaml:"base" json:"base"`
		Debs []Deb  `yaml:"debs" json:"debs"`
	} `yaml:"md380_emu" json:"md380_emu"`
}

var (
	shaRe    = regexp.MustCompile(`^[0-9a-f]{64}$`)
	commitRe = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

// LoadPins parses the embedded manifest and checks that every hash and commit
// is well formed.
func LoadPins() (Pins, error) {
	var p Pins
	dec := yaml.NewDecoder(strings.NewReader(string(manifest.Pins)))
	dec.KnownFields(true)
	if err := dec.Decode(&p); err != nil {
		return Pins{}, fmt.Errorf("pins.yaml: %w", err)
	}
	for _, r := range []Repo{p.DVSwitch.AnalogBridge, p.DVSwitch.MMDVMBridge} {
		if !commitRe.MatchString(r.Commit) {
			return Pins{}, fmt.Errorf("pins.yaml: bad commit for %s", r.Repo)
		}
	}
	for _, f := range p.Files {
		if !shaRe.MatchString(f.SHA256) {
			return Pins{}, fmt.Errorf("pins.yaml: bad sha256 for %s", f.Path)
		}
		if f.Repo != "analog_bridge" && f.Repo != "mmdvm_bridge" {
			return Pins{}, fmt.Errorf("pins.yaml: unknown repo %q for %s", f.Repo, f.Path)
		}
	}
	for _, d := range p.MD380Emu.Debs {
		if !shaRe.MatchString(d.SHA256) {
			return Pins{}, fmt.Errorf("pins.yaml: bad sha256 for %s", d.Path)
		}
		for path, sum := range d.Contents {
			if !shaRe.MatchString(sum) {
				return Pins{}, fmt.Errorf("pins.yaml: bad sha256 for %s in %s", path, d.Path)
			}
		}
	}
	return p, nil
}

// URL returns the download URL of a pinned DVSwitch file.
func (p Pins) URL(f File) string {
	r := p.DVSwitch.AnalogBridge
	if f.Repo == "mmdvm_bridge" {
		r = p.DVSwitch.MMDVMBridge
	}
	return strings.NewReplacer("{repo}", r.Repo, "{commit}", r.Commit, "{path}", f.Path).Replace(p.DVSwitch.URL)
}
