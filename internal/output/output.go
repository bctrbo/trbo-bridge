// Package output writes command results as text for people or as one JSON
// object for the web page and other programs. Every --json result has
// the same envelope: {"ok": true, "data": ...} or {"ok": false, "error": {...}}.
package output

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/bctrbo/trbo-bridge/internal/config"
)

type Envelope struct {
	OK    bool   `json:"ok"`
	Data  any    `json:"data,omitempty"`
	Error *Error `json:"error,omitempty"`
}

type Error struct {
	Code    string              `json:"code"`
	Message string              `json:"message"`
	Fields  []config.FieldError `json:"fields,omitempty"`
}

// Coded errors carry a stable machine-readable code.
type Coded struct {
	Code string
	Err  error
}

func (c *Coded) Error() string { return c.Err.Error() }
func (c *Coded) Unwrap() error { return c.Err }

// Errorf returns an error with a code.
func Errorf(code, format string, a ...any) error {
	return &Coded{Code: code, Err: fmt.Errorf(format, a...)}
}

// Printer writes results in the chosen format.
type Printer struct {
	W    io.Writer
	JSON bool
}

// Result prints a successful result. text is used for human output; when it
// is empty, data is printed as indented JSON anyway.
func (p Printer) Result(data any, text string) error {
	if p.JSON {
		return p.encode(Envelope{OK: true, Data: data})
	}
	if text == "" {
		b, err := json.MarshalIndent(data, "", "  ")
		if err != nil {
			return err
		}
		text = string(b)
	}
	_, err := fmt.Fprintln(p.W, text)
	return err
}

// Fail prints an error. It returns nothing: the caller decides the exit code.
// ErrorOf turns an error into the envelope's error object.
func ErrorOf(err error) *Error {
	e := &Error{Code: "error", Message: err.Error()}
	var ce *Coded
	if errors.As(err, &ce) {
		e.Code = ce.Code
	}
	var ve *config.ValidationError
	if errors.As(err, &ve) {
		e.Code, e.Fields = "invalid_config", ve.Fields
	}
	return e
}

func (p Printer) Fail(err error) {
	e := ErrorOf(err)
	if p.JSON {
		_ = p.encode(Envelope{OK: false, Error: e})
		return
	}
	if len(e.Fields) > 0 {
		fmt.Fprintln(p.W, "error: bridge.yaml is not valid:")
		for _, f := range e.Fields {
			fmt.Fprintf(p.W, "  %s: %s\n", f.Key, f.Message)
		}
		return
	}
	fmt.Fprintln(p.W, "error:", e.Message)
}

func (p Printer) encode(v any) error {
	enc := json.NewEncoder(p.W)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}
