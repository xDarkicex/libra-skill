// Package output renders libra-skill's command output.
//
// Every --json reply is one envelope, and the envelope is versioned: a caller
// that understands protocol version "1" can read every command's reply
// without knowing the command. Text output is for humans; agents get JSON.
//
// The printer writes through a buffered writer and flushes once per reply, so
// a command that answers with a thousand rows costs one write to stdout
// rather than a thousand.
package output

import (
	"bufio"
	"encoding/json"
	"io"
)

// ProtocolVersion is the version of the machine-readable envelope.
//
// SPEC.md fixes it at "1" (§13.1). It changes only when the envelope's shape
// changes in a way a caller would have to notice.
const ProtocolVersion = "1"

// Envelope is the versioned reply every command returns.
//
// The key set is fixed: protocol_version, command, ok, data. A session-scoped
// reply adds session_id and session_revision; a failed reply adds error.
type Envelope struct {
	ProtocolVersion string   `json:"protocol_version"`
	Command         string   `json:"command"`
	OK              bool     `json:"ok"`
	SessionID       string   `json:"session_id,omitempty"`
	SessionRevision int64    `json:"session_revision,omitempty"`
	Data            any      `json:"data"`
	Error           *Failure `json:"error,omitempty"`
}

// Failure is the error body of a failed envelope.
type Failure struct {
	Code    int    `json:"code"`
	Kind    string `json:"kind"`
	Message string `json:"message"`
}

// Result is what a command produced.
//
// Data is the payload the envelope carries. Text is the human rendering; when
// it is empty the printer renders Data as indented JSON, so a command that
// has no opinion about human output still prints something readable.
type Result struct {
	SessionID       string
	SessionRevision int64
	Data            any
	Text            string
}

// Printer writes command output, as JSON or as text.
type Printer struct {
	out *bufio.Writer
	err *bufio.Writer
	js  bool
}

// NewPrinter returns a printer that writes replies to out and failures to
// errOut.
func NewPrinter(out, errOut io.Writer, asJSON bool) *Printer {
	return &Printer{
		out: bufio.NewWriter(out),
		err: bufio.NewWriter(errOut),
		js:  asJSON,
	}
}

// JSON reports whether the printer emits JSON.
func (p *Printer) JSON() bool { return p.js }

// OK writes a successful reply.
//
// In JSON mode the envelope goes to stdout. In text mode the human rendering
// goes to stdout.
func (p *Printer) OK(command string, res Result) error {
	if p.js {
		if err := p.writeEnvelope(p.out, Envelope{
			ProtocolVersion: ProtocolVersion,
			Command:         command,
			OK:              true,
			SessionID:       res.SessionID,
			SessionRevision: res.SessionRevision,
			Data:            payload(res.Data),
		}); err != nil {
			return err
		}
		return p.out.Flush()
	}
	return p.writeText(p.out, res)
}

// Fail writes a failed reply.
//
// Failures go to stderr in both modes: stdout stays clean for the reply a
// caller pipes somewhere else.
func (p *Printer) Fail(command string, code int, kind, message string) error {
	return p.FailWithData(command, code, kind, message, nil)
}

// FailWithData writes a failed reply that still carries structured payload
// data (such as a child script's exit_code, stdout, and stderr).
func (p *Printer) FailWithData(command string, code int, kind, message string, data any) error {
	failure := &Failure{Code: code, Kind: kind, Message: message}
	if p.js {
		if err := p.writeEnvelope(p.err, Envelope{
			ProtocolVersion: ProtocolVersion,
			Command:         command,
			OK:              false,
			Data:            payload(data),
			Error:           failure,
		}); err != nil {
			return err
		}
		return p.err.Flush()
	}
	if _, err := p.err.WriteString(kind + ": " + message + "\n"); err != nil {
		return err
	}
	return p.err.Flush()
}

// writeText writes the human rendering of a result.
func (p *Printer) writeText(out *bufio.Writer, res Result) error {
	text := res.Text
	if text == "" {
		encoded, err := json.MarshalIndent(payload(res.Data), "", "  ")
		if err != nil {
			return err
		}
		text = string(encoded)
	}
	if _, err := out.WriteString(text + "\n"); err != nil {
		return err
	}
	return out.Flush()
}

// writeEnvelope writes an envelope as indented JSON.
func (p *Printer) writeEnvelope(out *bufio.Writer, envelope Envelope) error {
	encoder := json.NewEncoder(out)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	return encoder.Encode(envelope)
}

// payload normalizes an absent payload into an empty object, so the envelope
// always carries a JSON object under "data" rather than a null.
func payload(data any) any {
	if data == nil {
		return map[string]any{}
	}
	return data
}
