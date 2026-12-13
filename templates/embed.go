// Package templates holds the text templates for every file trbo-bridge
// renders. They start from the DVSwitch templates at the pinned commits (see
// manifest/pins.yaml) and carry only what M0 verified on hardware.
package templates

import "embed"

//go:embed *.tmpl
var FS embed.FS
