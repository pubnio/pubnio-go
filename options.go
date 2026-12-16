package pubnio

import (
	"crypto/rand"
	"fmt"
	"net/http"
	"time"
)

// callOptions are the per-call settings a RequestOption changes.
type callOptions struct {
	key             string
	workspaceID     string
	uploadProfileID *string
	timeout         *time.Duration
	retries         *int
	maxPages        int
	header          http.Header
}

// RequestOption changes one call.
type RequestOption func(*callOptions)

func newCall(options []RequestOption) *callOptions {
	call := &callOptions{header: http.Header{}}
	for _, option := range options {
		option(call)
	}
	return call
}

// WithIdempotencyKey sets the Idempotency-Key of a write. Without one, a
// random key is generated, sent, and attached to any APIError, so a retried
// write replays the first result instead of acting twice. Pass a stable key
// when the same request can be sent from more than one process, for example a
// row ID. The server replays a key for 24 hours; a changed body returns 409.
func WithIdempotencyKey(key string) RequestOption {
	return func(c *callOptions) { c.key = key }
}

// WithWorkspace sends the call to another workspace than the one the service
// is bound to. It is required on the root client's workspace operations.
func WithWorkspace(workspaceID string) RequestOption {
	return func(c *callOptions) { c.workspaceID = workspaceID }
}

// WithUploadProfile selects the owner profile when Media.Upload starts a session.
// Supply it when a restricted key can access multiple profiles.
func WithUploadProfile(profileID string) RequestOption {
	return func(c *callOptions) { c.uploadProfileID = &profileID }
}

// WithCallTimeout bounds each attempt of this call. Zero disables the bound.
func WithCallTimeout(timeout time.Duration) RequestOption {
	return func(c *callOptions) { c.timeout = &timeout }
}

// WithCallRetries sets how many times this call is retried, from 0 to 5.
func WithCallRetries(retries int) RequestOption {
	return func(c *callOptions) { c.retries = &retries }
}

// WithCallHeader adds a header to this call.
func WithCallHeader(key, value string) RequestOption {
	return func(c *callOptions) { c.header.Set(key, value) }
}

// WithMaxPages bounds how many pages a Pages or Items iterator reads. Zero
// reads every page.
func WithMaxPages(pages int) RequestOption {
	return func(c *callOptions) { c.maxPages = pages }
}

// idempotencyKey returns the call's key, generating a version 4 UUID when the
// caller gave none.
func (c *callOptions) idempotencyKey() string {
	if c.key == "" {
		c.key = newUUID()
	}
	return c.key
}

func newUUID() string {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		// crypto/rand does not fail on supported platforms.
		panic(fmt.Sprintf("pubnio: cannot read random bytes: %v", err))
	}
	id[6] = id[6]&0x0f | 0x40
	id[8] = id[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", id[0:4], id[4:6], id[6:8], id[8:10], id[10:16])
}
