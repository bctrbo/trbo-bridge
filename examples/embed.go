// Package examples embeds the commented example bridge.yaml; the install
// wizard fills it in, so a generated bridge.yaml keeps the explanations.
package examples

import _ "embed"

//go:embed bridge.yaml
var Bridge []byte
