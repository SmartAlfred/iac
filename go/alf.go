// Package alf runs Alf (https://runalf.com) projects from code: services, databases, buckets,
// domains, computers, environments and deployments.
//
// Each endpoint of the REST API is a method of [Client], with types; each tool of the MCP server
// is one of Client.Tools.
//
//	client, err := alf.New() // reads ALF_TOKEN
//	web, err := client.CreateService(ctx, projectID, alf.CreateServiceRequest{
//		Name:  "web",
//		Image: alf.Set("nginx:1.27"),
//		Port:  alf.Set(80),
//	})
package alf

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"
)

// Client is Alf from code. Make one with [New]. It may be used by several goroutines at once.
type Client struct {
	// Tools has every tool of Alf's MCP server.
	Tools *Tools

	transport *transport
}

// Option changes how a [Client] works.
type Option func(*transport)

// WithToken uses this token (sat_…, from Settings → Tokens) instead of the ALF_TOKEN environment
// variable.
func WithToken(token string) Option { return func(t *transport) { t.token = token } }

// WithBaseURL uses another address than the ALF_API_URL environment variable or
// https://api.runalf.com.
func WithBaseURL(url string) Option { return func(t *transport) { t.base = url } }

// WithTimeout is how long one request may take. Default 2 minutes.
func WithTimeout(d time.Duration) Option { return func(t *transport) { t.timeout = d } }

// WithMaxRetries is how often a request that is safe to send again is tried again. Default 2.
func WithMaxRetries(n int) Option { return func(t *transport) { t.maxRetries = n } }

// WithHTTPClient sends requests with this client, for a proxy or for tests.
func WithHTTPClient(c *http.Client) Option { return func(t *transport) { t.http = c } }

// New makes a client. Without [WithToken] it takes the token from the ALF_TOKEN environment
// variable, and fails when there is none.
func New(options ...Option) (*Client, error) {
	t := &transport{token: os.Getenv("ALF_TOKEN"), base: os.Getenv("ALF_API_URL"), timeout: 2 * time.Minute, maxRetries: 2, http: http.DefaultClient}
	for _, o := range options {
		o(t)
	}
	if t.token == "" {
		return nil, &Error{Code: "no_token", Message: "No token: pass WithToken or set ALF_TOKEN"}
	}
	if t.base == "" {
		t.base = "https://api.runalf.com"
	}
	t.base = strings.TrimRight(t.base, "/")
	return &Client{Tools: &Tools{transport: t}, transport: t}, nil
}

// Error is anything the API or a tool refused, with the API's own words, or a request that got no
// answer. Find it with [errors.As].
type Error struct {
	// Message says what went wrong and, for a refused request, with which field.
	Message string
	// Code is what went wrong, for a program: not_found, validation_error, tool_error, timeout, …
	Code string
	// Status is the HTTP status, or 0 when there is none (tools say why in words only).
	Status int
	// Details has more about it, where there is more: for a 422, each field and what's wrong with it.
	Details json.RawMessage

	cause error
}

func (e *Error) Error() string { return "alf: " + e.Message }

// Unwrap is what caused it, such as [context.Canceled].
func (e *Error) Unwrap() error { return e.cause }

// FinishedDeployment is what [Client.WaitForDeployment] answers.
type FinishedDeployment struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Done   bool   `json:"done"`
	// URL is the service's address, once live.
	URL     *string `json:"url"`
	LogTail string  `json:"log_tail"`
	// Raw is the whole answer. More fields can appear at any time.
	Raw Result `json:"-"`
}

// DeploymentFailedError is a deployment that failed: Deployment.LogTail has the end of its log.
type DeploymentFailedError struct {
	Deployment *FinishedDeployment
}

func (e *DeploymentFailedError) Error() string { return e.err().Error() }

// Unwrap makes it an [*Error] too, with the code deployment_failed.
func (e *DeploymentFailedError) Unwrap() error { return e.err() }

func (e *DeploymentFailedError) err() *Error {
	return &Error{Code: "deployment_failed", Message: fmt.Sprintf("Deployment %s failed\n%s", e.Deployment.ID, e.Deployment.LogTail), Details: json.RawMessage(e.Deployment.Raw)}
}

// WaitForDeployment waits until a deployment is live (or, for a candidate, ready to promote; or
// replaced by a newer one: see Status). It fails with a [*DeploymentFailedError] when the
// deployment does, and with an [*Error] with the code timeout when it isn't done before ctx's
// deadline, or within 15 minutes if ctx has none.
func (c *Client) WaitForDeployment(ctx context.Context, deploymentID string) (*FinishedDeployment, error) {
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 15*time.Minute)
		defer cancel()
	}
	late := func() error {
		return &Error{Code: "timeout", Message: "Deployment " + deploymentID + " isn't done in time", cause: context.DeadlineExceeded}
	}
	end, _ := ctx.Deadline()
	for {
		left := time.Until(end)
		if left <= 0 {
			return nil, late()
		}
		seconds := min(int(left/time.Second)+1, 50)
		raw, err := c.Tools.WaitForDeployment(ctx, WaitForDeploymentInput{DeploymentID: deploymentID, TimeoutS: Set(seconds)})
		if errors.Is(ctx.Err(), context.DeadlineExceeded) && err != nil {
			return nil, late()
		}
		if err != nil {
			return nil, err
		}
		d := &FinishedDeployment{Raw: raw}
		if err := raw.Decode(d); err != nil {
			return nil, err
		}
		if d.Status == "failed" {
			return nil, &DeploymentFailedError{Deployment: d}
		}
		if d.Done {
			return d, nil
		}
	}
}
