package pubnio

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// ErrWorkspaceRequired is returned when a workspace operation has no
// workspace: call it on client.Workspace(id), or pass WithWorkspace(id).
var ErrWorkspaceRequired = errors.New("pubnio: a workspace ID is required; use client.Workspace(id) or WithWorkspace(id)")

// Every PubNio problem type is the URL of its docs page:
// https://pubnio.com/docs/problems/<slug>/, trailing slash included.
var problemTypePattern = regexp.MustCompile(`^https://pubnio\.com/docs/problems/([a-z0-9]+(?:-[a-z0-9]+)*)/$`)

// APIError is an RFC 9457 problem returned by the PubNio API. It carries the
// stable fields an agent needs to recover without parsing prose: Code,
// NextAction, Candidates, and the Issues that name what to fix.
type APIError struct {
	// Status is the HTTP status.
	Status int
	// Type is the problem type URL; compare it with IsProblem.
	Type string
	// Code is the stable machine-readable code, such as "invalid_cursor".
	Code   string
	Title  string
	Detail string
	// Param names the request parameter at fault, when there is one.
	Param string
	// NextAction says what to do next, in a sentence.
	NextAction string
	// Candidates lists the choices for an ambiguous request.
	Candidates []map[string]any
	// RequestID identifies the request for support.
	RequestID string
	// IdempotencyKey is the key the request was sent with, when it had one.
	IdempotencyKey    string
	SupportedVersions []string
	// RetryAfterSeconds is how long to wait before retrying, when the
	// problem says.
	RetryAfterSeconds *float64
	// Issues lists the validation problems with a post.
	Issues []PostIssue
	// CurrentRevision and CurrentAttemptID carry the state a conflict lost to.
	CurrentRevision  *int
	CurrentAttemptID string
	// Problem is the decoded body, or nil when the body was not JSON.
	Problem map[string]any
	// Body is the raw response body.
	Body []byte
}

// Error returns the problem's detail, falling back to its title.
func (e *APIError) Error() string {
	text := e.Detail
	if text == "" {
		text = e.Title
	}
	if text == "" {
		text = "PubNio request failed"
	}
	message := fmt.Sprintf("pubnio: %s (HTTP %d", text, e.Status)
	if e.Code != "" {
		message += ", " + e.Code
	}
	return message + ")"
}

// Retryable reports whether sending the same request again can succeed: a
// timeout, an early-request, a rate limit, or a server failure.
func (e *APIError) Retryable() bool {
	return retryableStatus(e.Status)
}

// IsProblem reports whether the error is the given problem type. Only a
// PubNio problem type URL matches, never "about:blank".
func (e *APIError) IsProblem(problem ProblemType) bool {
	return problemTypePattern.MatchString(string(problem)) && e.Type == string(problem)
}

// ConnectionError means the request did not reach PubNio before a response
// arrived.
type ConnectionError struct {
	Err error
}

func (e *ConnectionError) Error() string { return "pubnio: could not reach PubNio: " + e.Err.Error() }
func (e *ConnectionError) Unwrap() error { return e.Err }

// TimeoutError means the request timed out. Timeouts are never retried
// automatically, because the request may have been applied.
type TimeoutError struct {
	Err error
}

func (e *TimeoutError) Error() string { return "pubnio: request timed out" }
func (e *TimeoutError) Unwrap() error { return e.Err }

// DecodeError means a successful response did not match the API contract.
type DecodeError struct {
	Status    int
	RequestID string
	Err       error
}

func (e *DecodeError) Error() string {
	return "pubnio: the response does not match the API contract: " + e.Err.Error()
}
func (e *DecodeError) Unwrap() error { return e.Err }

// PaginationError means a cursor list could not be followed safely.
type PaginationError struct {
	Message string
}

func (e *PaginationError) Error() string { return "pubnio: " + e.Message }

// AsAPIError returns the APIError in err's chain, if there is one.
func AsAPIError(err error) (*APIError, bool) {
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return apiErr, true
	}
	return nil, false
}

// IsProblem reports whether err is an APIError of the given problem type.
func IsProblem(err error, problem ProblemType) bool {
	apiErr, ok := AsAPIError(err)
	return ok && apiErr.IsProblem(problem)
}

func retryableStatus(status int) bool {
	return slices.Contains(retryableStatuses, status) || status >= retryableServerErrorFrom
}

// codeFromType derives "invalid_cursor" from the problem type URL.
func codeFromType(problemType string) string {
	match := problemTypePattern.FindStringSubmatch(problemType)
	if match == nil {
		return ""
	}
	return strings.ReplaceAll(match[1], "-", "_")
}

func stringField(body map[string]any, key string) string {
	value, _ := body[key].(string)
	return value
}

func numberField(body map[string]any, key string) *float64 {
	value, ok := body[key].(float64)
	if !ok {
		return nil
	}
	return &value
}

// newAPIError builds the typed error for a non-2xx response.
func newAPIError(status int, body []byte, requestID, idempotencyKey string) *APIError {
	apiErr := &APIError{Status: status, Body: body, RequestID: requestID}
	var problem map[string]any
	if err := json.Unmarshal(body, &problem); err == nil && problem != nil {
		apiErr.Problem = problem
		apiErr.Type = stringField(problem, "type")
		apiErr.Code = stringField(problem, "code")
		apiErr.Title = stringField(problem, "title")
		apiErr.Detail = stringField(problem, "detail")
		apiErr.Param = stringField(problem, "param")
		apiErr.NextAction = stringField(problem, "nextAction")
		apiErr.CurrentAttemptID = stringField(problem, "currentAttemptId")
		apiErr.RetryAfterSeconds = numberField(problem, "retryAfterSeconds")
		if revision := numberField(problem, "currentRevision"); revision != nil {
			value := int(*revision)
			apiErr.CurrentRevision = &value
		}
		if id := stringField(problem, "requestId"); id != "" {
			apiErr.RequestID = id
		}
		if key := stringField(problem, "idempotencyKey"); key != "" {
			idempotencyKey = key
		}
		if candidates, ok := problem["candidates"].([]any); ok {
			for _, candidate := range candidates {
				if item, ok := candidate.(map[string]any); ok {
					apiErr.Candidates = append(apiErr.Candidates, item)
				}
			}
		}
		if versions, ok := problem["supportedVersions"].([]any); ok {
			for _, version := range versions {
				if text, ok := version.(string); ok {
					apiErr.SupportedVersions = append(apiErr.SupportedVersions, text)
				}
			}
		}
		if raw, ok := problem["issues"]; ok {
			// A malformed issues list leaves Issues empty; Problem keeps it.
			encoded, _ := json.Marshal(raw)
			_ = json.Unmarshal(encoded, &apiErr.Issues)
		}
	}
	if apiErr.Code == "" {
		apiErr.Code = codeFromType(apiErr.Type)
	}
	apiErr.IdempotencyKey = idempotencyKey
	return apiErr
}
