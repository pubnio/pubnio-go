package pubnio

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// replay says whether the request may be sent again after an ambiguous
// failure. The contract declares it per operation.
type replay int

const (
	// replayNever is a write with no idempotency: it is never retried.
	replayNever replay = iota
	// replaySafe is a read, or a write the server replays safely on its own.
	replaySafe
	// replayKeyed is a write that declares an Idempotency-Key; it is retried
	// because every attempt carries the same key.
	replayKeyed
)

// maxRetryAfter bounds how long a Retry-After header can make a retry wait.
const maxRetryAfter = 60 * time.Second

type request struct {
	operation      string
	method         string
	path           string
	query          url.Values
	body           any
	content        []byte
	contentType    string
	replay         replay
	idempotencyKey string
	raw            bool
}

type transport struct {
	baseURL   string
	apiKey    string
	http      *http.Client
	timeout   time.Duration
	retries   int
	header    http.Header
	version   string
	userAgent string
	client    string
	after     func(time.Duration) <-chan time.Time
}

func (t *transport) newHTTPRequest(ctx context.Context, req *request, call *callOptions, payload []byte) (*http.Request, error) {
	target := t.baseURL + req.path
	if len(req.query) > 0 {
		target += "?" + req.query.Encode()
	}
	var reader io.Reader
	if payload != nil {
		reader = bytes.NewReader(payload)
	}
	httpReq, err := http.NewRequestWithContext(ctx, req.method, target, reader)
	if err != nil {
		return nil, err
	}
	for key, values := range t.header {
		httpReq.Header[key] = append([]string(nil), values...)
	}
	for key, values := range call.header {
		httpReq.Header[key] = append([]string(nil), values...)
	}
	if t.apiKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+t.apiKey)
	}
	httpReq.Header.Set(APIVersionHeader, t.version)
	httpReq.Header.Set("User-Agent", t.userAgent)
	if httpReq.Header.Get("X-PubNio-Client") == "" {
		httpReq.Header.Set("X-PubNio-Client", t.client)
	}
	httpReq.Header.Set("Accept", "application/json")
	if payload != nil {
		httpReq.Header.Set("Content-Type", req.contentType)
	}
	if req.idempotencyKey != "" {
		httpReq.Header.Set("Idempotency-Key", req.idempotencyKey)
	}
	return httpReq, nil
}

// send performs one request with the retry policy and decodes the success
// body into out: a struct, slice, or map pointer, or *[]byte for a raw body.
func (t *transport) send(ctx context.Context, req *request, call *callOptions, out any) error {
	var payload []byte
	switch {
	case req.body != nil:
		encoded, err := json.Marshal(req.body)
		if err != nil {
			return err
		}
		payload = encoded
		req.contentType = "application/json"
	case req.content != nil:
		payload = req.content
	}
	timeout, retries := t.timeout, t.retries
	if call.timeout != nil {
		timeout = *call.timeout
	}
	if call.retries != nil {
		retries = *call.retries
	}
	if retries < 0 || retries > maxRetries {
		return errors.New("pubnio: retries must be between 0 and 5")
	}
	mayRetry := req.replay == replaySafe || (req.replay == replayKeyed && req.idempotencyKey != "")

	for attempt := 0; ; attempt++ {
		status, header, body, err := t.attempt(ctx, req, call, payload, timeout)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return ctxErr
			}
			var timedOut *TimeoutError
			if errors.As(err, &timedOut) {
				return err
			}
			if mayRetry && attempt < retries {
				if err := t.wait(ctx, backoff(attempt)); err != nil {
					return err
				}
				continue
			}
			return err
		}
		if status >= 200 && status < 300 {
			return decode(status, header, body, out)
		}
		if mayRetry && retryableStatus(status) && attempt < retries {
			delay := backoff(attempt)
			if after := retryAfter(status, header); after > delay {
				delay = after
			}
			if err := t.wait(ctx, delay); err != nil {
				return err
			}
			continue
		}
		key := req.idempotencyKey
		if echoed := header.Get("Idempotency-Key"); echoed != "" {
			key = echoed
		}
		return newAPIError(status, body, header.Get("X-Request-Id"), key)
	}
}

// attempt sends the request once and reads the whole response.
func (t *transport) attempt(ctx context.Context, req *request, call *callOptions, payload []byte, timeout time.Duration) (int, http.Header, []byte, error) {
	attemptCtx := ctx
	if timeout > 0 {
		var cancel context.CancelFunc
		attemptCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	httpReq, err := t.newHTTPRequest(attemptCtx, req, call, payload)
	if err != nil {
		return 0, nil, nil, &ConnectionError{Err: err}
	}
	response, err := t.http.Do(httpReq)
	if err != nil {
		return 0, nil, nil, classify(ctx, attemptCtx, err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		return 0, nil, nil, classify(ctx, attemptCtx, err)
	}
	return response.StatusCode, response.Header, body, nil
}

// classify names a transport failure. A deadline set by the client's own
// timeout is a TimeoutError; the caller's context ending is left to the caller.
func classify(parent, attempt context.Context, err error) error {
	if parent.Err() != nil {
		return parent.Err()
	}
	var netErr net.Error
	if errors.Is(attempt.Err(), context.DeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout()) {
		return &TimeoutError{Err: err}
	}
	return &ConnectionError{Err: err}
}

func decode(status int, header http.Header, body []byte, out any) error {
	if raw, ok := out.(*[]byte); ok {
		*raw = body
		return nil
	}
	if out == nil {
		return nil
	}
	if len(bytes.TrimSpace(body)) == 0 {
		return &DecodeError{Status: status, RequestID: header.Get("X-Request-Id"), Err: errors.New("empty response body")}
	}
	if err := json.Unmarshal(body, out); err != nil {
		return &DecodeError{Status: status, RequestID: header.Get("X-Request-Id"), Err: err}
	}
	return nil
}

func backoff(attempt int) time.Duration {
	return time.Duration(250*math.Pow(2, float64(attempt))) * time.Millisecond
}

// retryAfter reads Retry-After from a 429 or 503, as seconds or an HTTP date.
func retryAfter(status int, header http.Header) time.Duration {
	if status != http.StatusTooManyRequests && status != http.StatusServiceUnavailable {
		return 0
	}
	value := strings.TrimSpace(header.Get("Retry-After"))
	if value == "" {
		return 0
	}
	var delay time.Duration
	if seconds, err := strconv.ParseFloat(value, 64); err == nil {
		if math.IsNaN(seconds) || math.IsInf(seconds, 0) || seconds < 0 {
			return 0
		}
		delay = time.Duration(seconds * float64(time.Second))
	} else if when, err := http.ParseTime(value); err == nil {
		delay = time.Until(when)
	} else {
		return 0
	}
	if delay < 0 {
		return 0
	}
	return min(delay, maxRetryAfter)
}

func (t *transport) wait(ctx context.Context, delay time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.after(delay):
		return nil
	}
}
