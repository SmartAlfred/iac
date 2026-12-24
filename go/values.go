package alf

import (
	"bytes"
	"encoding/json"
)

// Opt is a setting that may be left out of a request. Its zero value is left out; [Set] gives it a
// value, and [Null] sends null, which clears a setting that can be cleared.
type Opt[T any] struct {
	value T
	state uint8 // 0 left out, 1 null, 2 set
}

// Set is a setting with a value.
func Set[T any](value T) Opt[T] { return Opt[T]{value: value, state: 2} }

// Null clears a setting: Port: alf.Null[int]().
func Null[T any]() Opt[T] { return Opt[T]{state: 1} }

// Get is the value, and whether there is one.
func (o Opt[T]) Get() (T, bool) { return o.value, o.state == 2 }

// IsZero says whether it's left out.
func (o Opt[T]) IsZero() bool { return o.state == 0 }

// MarshalJSON writes the value, or null.
func (o Opt[T]) MarshalJSON() ([]byte, error) {
	if o.state != 2 {
		return []byte("null"), nil
	}
	return json.Marshal(o.value)
}

// UnmarshalJSON reads a value, or null.
func (o *Opt[T]) UnmarshalJSON(data []byte) error {
	if isNull(data) {
		*o = Null[T]()
		return nil
	}
	var v T
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	*o = Set(v)
	return nil
}

// Command is what a container runs: [CommandLine], [CommandArgs], or [CommandNone] to go back to
// the image's own. Its zero value is left out.
type Command struct {
	line string
	args []string
	null bool
	set  bool
}

// CommandNone clears a command.
var CommandNone = Command{null: true, set: true}

// CommandLine is a command as one line, like "npm start".
func CommandLine(line string) Command { return Command{line: line, set: true} }

// CommandArgs is a command as its words, like "npm", "start".
func CommandArgs(args ...string) Command {
	return Command{args: append([]string{}, args...), set: true}
}

// IsZero says whether it's left out.
func (c Command) IsZero() bool { return !c.set }

// MarshalJSON writes it as the API takes it.
func (c Command) MarshalJSON() ([]byte, error) {
	switch {
	case c.null || !c.set:
		return []byte("null"), nil
	case c.args != nil:
		return json.Marshal(c.args)
	}
	return json.Marshal(c.line)
}

// PrivateAccess is who in its project may connect to something: [AccessProject], [AccessNone] or
// [AccessOnly]. Its zero value is left out of a request.
type PrivateAccess struct {
	word string
	only []string
}

var (
	// AccessProject lets everything in the project connect (the default).
	AccessProject = PrivateAccess{word: "project"}
	// AccessNone lets nothing connect.
	AccessNone = PrivateAccess{word: "none"}
)

// AccessOnly lets these connect: services by name, and groups as "group:<name>".
func AccessOnly(names ...string) PrivateAccess {
	return PrivateAccess{only: append([]string{}, names...)}
}

// Word is "project" or "none", or "" when it's a list.
func (p PrivateAccess) Word() string { return p.word }

// Only is the names that may connect, or nil when it's a word.
func (p PrivateAccess) Only() []string { return append([]string(nil), p.only...) }

// IsZero says whether it's left out.
func (p PrivateAccess) IsZero() bool { return p.word == "" && p.only == nil }

// MarshalJSON writes it as the API takes it.
func (p PrivateAccess) MarshalJSON() ([]byte, error) {
	if p.only != nil {
		return json.Marshal(p.only)
	}
	if p.word == "" {
		return []byte("null"), nil
	}
	return json.Marshal(p.word)
}

// UnmarshalJSON reads what the API answers.
func (p *PrivateAccess) UnmarshalJSON(data []byte) error {
	*p = PrivateAccess{}
	if isNull(data) {
		return nil
	}
	if data[0] == '[' {
		p.only = []string{}
		return json.Unmarshal(data, &p.only)
	}
	return json.Unmarshal(data, &p.word)
}

// Result is what a tool answers: JSON, whose fields can differ from the REST API's.
type Result json.RawMessage

// Decode reads it into a struct or map of yours, like [json.Unmarshal].
func (r Result) Decode(into any) error {
	if err := json.Unmarshal(r, into); err != nil {
		return &Error{Code: "unexpected_answer", Message: "The answer isn't what was expected: " + err.Error(), Details: json.RawMessage(r), cause: err}
	}
	return nil
}

func (r Result) String() string { return string(r) }

// MarshalJSON writes it as it is.
func (r Result) MarshalJSON() ([]byte, error) { return json.RawMessage(r).MarshalJSON() }

func isNull(data []byte) bool { return bytes.Equal(bytes.TrimSpace(data), []byte("null")) }
