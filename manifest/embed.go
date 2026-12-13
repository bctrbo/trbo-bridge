// Package manifest embeds pins.yaml, the pinned list of third-party files.
package manifest

import _ "embed"

//go:embed pins.yaml
var Pins []byte
