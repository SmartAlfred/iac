package alf

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode"
)

type transport struct {
	token      string
	base       string
	timeout    time.Duration
	maxRetries int
	http       *http.Client
	rpcID      atomic.Int64
}

// ids are what goes into a path's {placeholders}, in order.
type ids []string

// call sends a request whose answer is JSON.
func call[T any](ctx context.Context, t *transport, method, path string, in ids, query, body any) (*T, error) {
	data, err := t.request(ctx, method, path, in, query, body)
	if err != nil {
		return nil, err
	}
	out := new(T)
	if err := json.Unmarshal(data, out); err != nil {
		// The request was carried out, so what could be read comes along: making a thing twice is worse.
		return out, &Error{Code: "unexpected_answer", Message: method + " " + path + " was carried out, but its answer isn't what was expected: " + err.Error(), Details: raw(data), cause: err}
	}
	return out, nil
}

// request sends a request to the REST API and answers with the body as it is.
func (t *transport) request(ctx context.Context, method, path string, in ids, query, body any) ([]byte, error) {
	path, err := fill(path, in)
	if err != nil {
		return nil, err
	}
	q, err := encodeQuery(query)
	if err != nil {
		return nil, err
	}
	var payload []byte
	if body != nil {
		if payload, err = json.Marshal(body); err != nil {
			return nil, &Error{Code: "invalid_argument", Message: err.Error(), cause: err}
		}
	}
	return t.send(ctx, method, path, q, payload, method == http.MethodGet)
}

// tool calls a tool of the MCP server and answers with its text.
func (t *transport) tool(ctx context.Context, name string, input any, readOnly bool) (Result, error) {
	rpc := map[string]any{"jsonrpc": "2.0", "id": t.rpcID.Add(1), "method": "tools/call", "params": map[string]any{"name": name, "arguments": input}}
	payload, err := json.Marshal(rpc)
	if err != nil {
		return nil, &Error{Code: "invalid_argument", Message: err.Error(), cause: err}
	}
	data, err := t.send(ctx, http.MethodPost, "/mcp", "", payload, readOnly)
	if err != nil {
		return nil, err
	}
	var answer struct {
		Error  json.RawMessage `json:"error"`
		Result *struct {
			IsError bool `json:"isError"`
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
	}
	if err := json.Unmarshal(data, &answer); err != nil {
		return nil, &Error{Code: "unexpected_answer", Message: name + ": the answer isn't what was expected: " + err.Error(), Details: raw(data), cause: err}
	}
	if len(answer.Error) > 0 && !isNull(answer.Error) {
		var e struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(answer.Error, &e)
		return nil, &Error{Code: "mcp_error", Message: e.Message, Details: answer.Error}
	}
	if answer.Result == nil {
		return nil, &Error{Code: "unexpected_answer", Message: name + ": the answer has no result", Details: raw(data)}
	}
	var text strings.Builder
	for _, c := range answer.Result.Content {
		text.WriteString(c.Text)
	}
	if answer.Result.IsError {
		return nil, &Error{Code: "tool_error", Message: text.String()}
	}
	return Result(text.String()), nil
}

// send sends a request, again where that can't do a thing twice: after a 429 (it was turned away),
// and for reads (safe) also after a lost connection or a gateway error.
func (t *transport) send(ctx context.Context, method, path, query string, payload []byte, safe bool) ([]byte, error) {
	for attempt := 0; ; attempt++ {
		status, header, data, err := t.once(ctx, method, path, query, payload)
		if err != nil {
			if ctx.Err() != nil {
				code := "canceled"
				if errors.Is(ctx.Err(), context.DeadlineExceeded) {
					code = "timeout"
				}
				return nil, &Error{Code: code, Message: fmt.Sprintf("%s %s: %v", method, path, ctx.Err()), cause: ctx.Err()}
			}
			if safe && attempt < t.maxRetries {
				if err := pause(ctx, attempt, ""); err != nil {
					return nil, err
				}
				continue
			}
			if errors.Is(err, context.DeadlineExceeded) {
				return nil, &Error{Code: "timeout", Message: fmt.Sprintf("%s %s took too long (over %s)", method, path, t.timeout), cause: err}
			}
			var u *url.Error
			if errors.As(err, &u) {
				err = u.Err // Without the method and address, which are said already.
			}
			return nil, &Error{Code: "connection_error", Message: fmt.Sprintf("Couldn't reach %s: %v", t.base, err), cause: err}
		}
		if status >= 200 && status < 300 {
			return data, nil
		}
		again := status == http.StatusTooManyRequests || (safe && slices.Contains([]int{502, 503, 504}, status))
		if again && attempt < t.maxRetries {
			if err := pause(ctx, attempt, header.Get("Retry-After")); err != nil {
				return nil, err
			}
			continue
		}
		return nil, refused(status, data)
	}
}

func (t *transport) once(ctx context.Context, method, path, query string, payload []byte) (int, http.Header, []byte, error) {
	ctx, cancel := context.WithTimeout(ctx, t.timeout)
	defer cancel()
	address := t.base + path
	if query != "" {
		address += "?" + query
	}
	var body io.Reader
	if payload != nil {
		body = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, address, body)
	if err != nil {
		return 0, nil, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+t.token)
	req.Header.Set("Accept", "application/json, text/event-stream;q=0.9, */*;q=0.8")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := t.http.Do(req)
	if err != nil {
		return 0, nil, nil, err
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	return res.StatusCode, res.Header, data, err
}

// pause waits before trying again: as long as the API asked (at most a minute), or a bit longer
// each time.
func pause(ctx context.Context, attempt int, retryAfter string) error {
	wait := 500 * time.Millisecond << attempt
	if s, err := strconv.ParseFloat(retryAfter, 64); err == nil && s >= 0 {
		wait = time.Duration(min(s, 60) * float64(time.Second))
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		code := "canceled"
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			code = "timeout"
		}
		return &Error{Code: code, Message: ctx.Err().Error(), cause: ctx.Err()}
	}
}

// fill puts ids into a path. An empty one, or "..", would make it another endpoint's path; one with
// a space in it is some other argument in the wrong place.
func fill(path string, in ids) (string, error) {
	var out strings.Builder
	for _, id := range in {
		before, rest, _ := strings.Cut(path, "{")
		name, after, _ := strings.Cut(rest, "}")
		if id == "" || id == "." || id == ".." || strings.ContainsFunc(id, unicode.IsSpace) {
			return "", &Error{Code: "invalid_argument", Message: fmt.Sprintf("%s isn't an id: %q", name, id)}
		}
		out.WriteString(before + url.PathEscape(id))
		path = after
	}
	return out.String() + path, nil
}

// encodeQuery writes a query struct's fields, by their names in JSON.
func encodeQuery(query any) (string, error) {
	if query == nil {
		return "", nil
	}
	data, err := json.Marshal(query)
	if err != nil {
		return "", &Error{Code: "invalid_argument", Message: err.Error(), cause: err}
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return "", &Error{Code: "invalid_argument", Message: err.Error(), cause: err}
	}
	values := url.Values{}
	for name, value := range fields {
		var s string
		if isNull(value) {
			continue
		}
		if json.Unmarshal(value, &s) != nil {
			s = string(value) // A number, true or false.
		}
		values.Set(name, s)
	}
	return values.Encode(), nil
}

func refused(status int, data []byte) *Error {
	var answer struct {
		Error struct {
			Code    any             `json:"code"`
			Message string          `json:"message"`
			Details json.RawMessage `json:"details"`
		} `json:"error"`
	}
	if json.Unmarshal(data, &answer) == nil && answer.Error.Message != "" {
		code, ok := answer.Error.Code.(string)
		if !ok {
			code = fmt.Sprintf("http_%d", status)
		}
		return &Error{Status: status, Code: code, Message: answer.Error.Message + wrongFields(answer.Error.Details), Details: answer.Error.Details}
	}
	// Not the API's own answer: a gateway's page, say.
	return &Error{Status: status, Code: fmt.Sprintf("http_%d", status), Message: strings.TrimSpace(fmt.Sprintf("The API answered %d %s", status, http.StatusText(status))) + ", without saying why", Details: raw(data)}
}

// wrongFields says what's wrong with which field, a line each.
func wrongFields(details json.RawMessage) string {
	var d struct {
		FormErrors  []string            `json:"formErrors"`
		FieldErrors map[string][]string `json:"fieldErrors"`
	}
	if len(details) == 0 || json.Unmarshal(details, &d) != nil {
		return ""
	}
	var out strings.Builder
	for _, e := range d.FormErrors {
		out.WriteString("\n  " + e)
	}
	names := make([]string, 0, len(d.FieldErrors))
	for name := range d.FieldErrors {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		out.WriteString("\n  " + name + ": " + strings.Join(d.FieldErrors[name], "; "))
	}
	return out.String()
}

// raw is an answer as Details: as it is when it's JSON, else as a JSON string.
func raw(data []byte) json.RawMessage {
	if json.Valid(data) {
		return data
	}
	s, _ := json.Marshal(string(data))
	return s
}
