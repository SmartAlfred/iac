package alf_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	alf "github.com/SmartAlfred/iac/go"
)

type sent struct{ method, uri, body, auth string }

type reply struct {
	status int
	body   string
	header map[string]string
}

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// client is a client whose requests are kept and answered with replies, in order (the last one
// again and again).
func client(t *testing.T, replies ...reply) (*alf.Client, *[]sent) {
	t.Helper()
	got := &[]sent{}
	answer := func(r *http.Request) (*http.Response, error) {
		if err := r.Context().Err(); err != nil {
			return nil, err
		}
		var body []byte
		if r.Body != nil {
			body, _ = io.ReadAll(r.Body)
		}
		next := replies[min(len(*got), len(replies)-1)]
		*got = append(*got, sent{r.Method, r.URL.RequestURI(), string(body), r.Header.Get("Authorization")})
		if next.status == 0 {
			return nil, errors.New("connection reset")
		}
		header := http.Header{}
		for k, v := range next.header {
			header.Set(k, v)
		}
		return &http.Response{StatusCode: next.status, Header: header, Body: io.NopCloser(strings.NewReader(next.body)), Request: r}, nil
	}
	c, err := alf.New(alf.WithToken("sat_test"), alf.WithBaseURL("https://api.test/"), alf.WithHTTPClient(&http.Client{Transport: transport(answer)}))
	if err != nil {
		t.Fatal(err)
	}
	return c, got
}

func ok(body string) reply { return reply{status: 200, body: body} }

func tool(text string, isError bool) reply {
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{"content": []any{map[string]any{"type": "text", "text": text}}, "isError": isError}})
	return ok(string(body))
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func equal[T comparable](t *testing.T, got, want T) {
	t.Helper()
	if got != want {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func refusal(t *testing.T, err error, code string) *alf.Error {
	t.Helper()
	var e *alf.Error
	if !errors.As(err, &e) || e.Code != code {
		t.Fatalf("got %#v, want the code %s", err, code)
	}
	return e
}

var ctx = context.Background()

func TestEveryEndpointAndToolHasAMethod(t *testing.T) {
	read := func(name string, into any) {
		data, err := os.ReadFile("../spec/" + name)
		if err != nil {
			t.Skip("only in the repository: ", err)
		}
		must(t, json.Unmarshal(data, into))
	}
	flat := func(s string) string { return strings.ToLower(strings.ReplaceAll(s, "_", "")) }
	methods := func(v any) map[string]bool {
		out := map[string]bool{}
		for i := range reflect.TypeOf(v).NumMethod() {
			out[flat(reflect.TypeOf(v).Method(i).Name)] = true
		}
		return out
	}
	var spec struct {
		Paths map[string]map[string]struct{ OperationID string }
	}
	read("openapi.json", &spec)
	var tools []struct{ Name string }
	read("tools.json", &tools)
	have := methods(&alf.Client{})
	for _, item := range spec.Paths {
		for _, op := range item {
			if op.OperationID != "" && !have[flat(op.OperationID)] {
				t.Error("no method for", op.OperationID)
			}
		}
	}
	have = methods(&alf.Tools{})
	for _, tool := range tools {
		if !have[flat(tool.Name)] {
			t.Error("no method for the tool", tool.Name)
		}
	}
}

func TestEndpoint(t *testing.T) {
	c, got := client(t, ok(`{"id":"svc_1","name":"web","url":null,"private_access":["api"]}`))
	s, err := c.CreateService(ctx, "prj/1", alf.CreateServiceRequest{Name: "web", Image: alf.Set("nginx"), Port: alf.Null[int](), Env: map[string]string{}})
	must(t, err)
	equal(t, s.ID, "svc_1")
	equal(t, s.URL, nil)
	equal(t, strings.Join(s.PrivateAccess.Only(), ","), "api")
	// Null is sent; what's left out isn't; an empty map is.
	equal(t, (*got)[0], sent{"POST", "/api/v1/projects/prj%2F1/services", `{"name":"web","image":"nginx","port":null,"env":{}}`, "Bearer sat_test"})

	_, err = c.SearchServiceLogs(ctx, "svc_1", &alf.SearchServiceLogsQuery{From: alf.Set("2026-01-01T00:00:00Z"), Errors: alf.Set(true), Limit: alf.Set(5)})
	must(t, err)
	equal(t, (*got)[1].uri, "/api/v1/services/svc_1/logs/search?errors=true&from=2026-01-01T00%3A00%3A00Z&limit=5")
	_, err = c.ListCopies(ctx, "svc_1", nil)
	must(t, err)
	equal(t, (*got)[2].uri, "/api/v1/services/svc_1/copies")
	_, err = c.PutCopy(ctx, "svc_1", "anna", alf.PutCopyRequest{})
	must(t, err)
	equal(t, (*got)[3].body, "{}")
	_, err = c.OpenCopyIPPort(ctx, "svc_1", "anna", alf.OpenCopyIPPortRequest{Port: 25, Allow: []string{"anywhere"}})
	must(t, err)
	equal(t, (*got)[4], sent{"POST", "/api/v1/services/svc_1/copies/anna/ip/ports", `{"port":25,"allow":["anywhere"]}`, "Bearer sat_test"})
}

func TestValuesOfSeveralKinds(t *testing.T) {
	for want, v := range map[string]alf.UpdateServiceRequest{
		`{}`:                                   {},
		`{"command":"npm start"}`:              {Command: alf.CommandLine("npm start")},
		`{"command":["npm","start"]}`:          {Command: alf.CommandArgs("npm", "start")},
		`{"command":null}`:                     {Command: alf.CommandNone},
		`{"private_access":"none"}`:            {PrivateAccess: alf.AccessNone},
		`{"private_access":["api","group:w"]}`: {PrivateAccess: alf.AccessOnly("api", "group:w")},
		`{"private_access":[]}`:                {PrivateAccess: alf.AccessOnly()},
		`{"copies":null}`:                      {Copies: alf.Null[string]()},
		`{"copies":"by_key"}`:                  {Copies: alf.Set("by_key")},
		`{"entrypoint":["sh"]}`:                {Entrypoint: alf.CommandArgs("sh")},
		`{"always_on":false}`:                  {AlwaysOn: alf.Set(false)},
	} {
		got, err := json.Marshal(v)
		must(t, err)
		equal(t, string(got), want)
	}
}

func TestAnIDThatWouldMakeAnotherPathIsRefused(t *testing.T) {
	c, got := client(t, ok(`{}`))
	for _, id := range []string{"", ".", "..", "echo hello"} {
		refusal(t, c.DeleteProject(ctx, id), "invalid_argument")
		refusal(t, c.DeleteCopy(ctx, "svc_1", id), "invalid_argument")
	}
	equal(t, len(*got), 0)
}

func TestTool(t *testing.T) {
	c, got := client(t, tool(`{"id":"prj_1"}`, false), tool(`{"level":"info"}`, false), tool("Service not found", true))
	made, err := c.Tools.CreateProject(ctx, alf.CreateProjectInput{Name: "shop"})
	must(t, err)
	var p struct{ ID string }
	must(t, made.Decode(&p))
	equal(t, p.ID, "prj_1")
	equal(t, (*got)[0].uri, "/mcp")
	equal(t, (*got)[0].body, `{"id":1,"jsonrpc":"2.0","method":"tools/call","params":{"arguments":{"name":"shop"},"name":"create_project"}}`)
	logs, err := c.Tools.GetLogs(ctx, alf.GetLogsInput{ServiceID: "svc_1"})
	must(t, err)
	equal(t, logs, `{"level":"info"}`)
	_, err = c.Tools.Whoami(ctx)
	equal(t, refusal(t, err, "tool_error").Message, "Service not found")
}

func TestTextAndEmptyAnswers(t *testing.T) {
	c, _ := client(t, reply{status: 204}, reply{status: 200, header: map[string]string{"Content-Type": "text/plain"}}, ok("a = 1"))
	must(t, c.DeleteService(ctx, "svc_1"))
	logs, err := c.GetLogs(ctx, "svc_1", nil)
	must(t, err)
	equal(t, logs, "")
	file, err := c.GetProjectFile(ctx, "prj_1")
	must(t, err)
	equal(t, file, "a = 1")
}

func TestErrorsSayWhatTheAPISaid(t *testing.T) {
	c, _ := client(t,
		reply{status: 422, body: `{"error":{"code":"validation_error","message":"Invalid request body","details":{"formErrors":["Say what to change"],"fieldErrors":{"name":["Too long","No spaces"],"image":["Required"]}}}}`},
		reply{status: 500, body: "<html>"})
	_, err := c.GetProject(ctx, "p")
	e := refusal(t, err, "validation_error")
	equal(t, e.Status, 422)
	equal(t, e.Message, "Invalid request body\n  Say what to change\n  image: Required\n  name: Too long; No spaces")
	_, err = c.GetProject(ctx, "p")
	equal(t, refusal(t, err, "http_500").Status, 500)
}

func TestAnUnexpectedAnswerStillComesAlong(t *testing.T) {
	c, _ := client(t, ok(`{"id":"prj_1","name":7}`))
	p, err := c.CreateProject(ctx, "org_1", alf.CreateProjectRequest{})
	refusal(t, err, "unexpected_answer")
	equal(t, p.ID, "prj_1")
}

func TestTryingAgain(t *testing.T) {
	now := map[string]string{"Retry-After": "0"}
	c, _ := client(t, reply{503, `{}`, now}, ok(`{"id":"p"}`))
	p, err := c.GetProject(ctx, "p")
	must(t, err)
	equal(t, p.ID, "p")

	c, got := client(t, reply{503, `{}`, now})
	_, err = c.DeployService(ctx, "s", alf.DeployServiceRequest{})
	refusal(t, err, "http_503")
	equal(t, len(*got), 1)

	c, got = client(t, reply{429, `{}`, now}, ok(`{"id":"d"}`))
	_, err = c.DeployService(ctx, "s", alf.DeployServiceRequest{})
	must(t, err)
	equal(t, len(*got), 2)
	equal(t, (*got)[1].body, "{}")

	c, got = client(t, reply{})
	_, err = c.Tools.Deploy(ctx, alf.DeployInput{})
	refusal(t, err, "connection_error")
	equal(t, len(*got), 1)
}

func TestTheContextEndsIt(t *testing.T) {
	c, _ := client(t, reply{429, `{}`, map[string]string{"Retry-After": "60"}})
	short, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	_, err := c.GetProject(short, "p")
	refusal(t, err, "timeout")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	over, cancel := context.WithCancel(ctx)
	cancel()
	_, err = c.GetProject(over, "p")
	refusal(t, err, "canceled")
}

func TestWaitForDeployment(t *testing.T) {
	c, got := client(t, tool(`{"id":"dep_1","status":"building","done":false}`, false), tool(`{"id":"dep_1","status":"live","done":true,"url":"https://x"}`, false))
	d, err := c.WaitForDeployment(ctx, "dep_1")
	must(t, err)
	equal(t, d.Status, "live")
	equal(t, *d.URL, "https://x")
	equal(t, len(*got), 2)

	c, _ = client(t, tool(`{"id":"dep_1","status":"failed","done":true,"log_tail":"boom"}`, false))
	_, err = c.WaitForDeployment(ctx, "dep_1")
	var failed *alf.DeploymentFailedError
	if !errors.As(err, &failed) || !strings.Contains(err.Error(), "boom") {
		t.Fatal(err)
	}
	refusal(t, err, "deployment_failed")

	c, _ = client(t, tool(`{"id":"dep_1","status":"building","done":false}`, false))
	short, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	_, err = c.WaitForDeployment(short, "dep_1")
	refusal(t, err, "timeout")
}

func TestNoToken(t *testing.T) {
	t.Setenv("ALF_TOKEN", "")
	_, err := alf.New()
	refusal(t, err, "no_token")
}
