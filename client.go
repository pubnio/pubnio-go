// Package pubnio is the Go client for the PubNio social publishing API.
//
// It has a method for every operation an API key can call, generated from
// the same HTTP contract as the TypeScript and Python SDKs, with typed
// request and response structs, typed errors, retries for requests that are
// safe to repeat, idempotency keys on writes, cursor pagination as Go
// iterators, bounded waits, and Standard Webhooks verification.
//
//	client, err := pubnio.NewClient(os.Getenv("PUBNIO_API_KEY"))
//	if err != nil {
//		log.Fatal(err)
//	}
//	workspace := client.Workspace(workspaceID)
//	post, err := workspace.Posts.Create(ctx, &pubnio.CreatePost{
//		Text:      pubnio.Ptr("Launch day"),
//		Platforms: []pubnio.Provider{pubnio.ProviderX},
//	})
package pubnio

import (
	"fmt"
	"net/http"
	"net/url"
	"runtime/debug"
	"strings"
	"time"
)

const (
	// DefaultBaseURL is the PubNio origin.
	DefaultBaseURL = "https://pubnio.com"
	// DefaultTimeout bounds each attempt of a request. Large media gets its
	// own, longer deadline through WithCallTimeout.
	DefaultTimeout = 60 * time.Second
	// DefaultRetries is how many times a request that is safe to repeat is
	// retried after a retryable failure.
	DefaultRetries = 2

	maxRetries = 5
	maxTimeout = time.Hour

	modulePath = "github.com/pubnio/pubnio-go"
)

// sdkVersion is the module version the program was built with, or "dev".
func sdkVersion() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return "dev"
	}
	for _, dep := range info.Deps {
		if dep.Path == modulePath && dep.Version != "" {
			return dep.Version
		}
	}
	if info.Main.Path == modulePath && info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	return "dev"
}

type clientConfig struct {
	baseURL    string
	httpClient *http.Client
	timeout    time.Duration
	retries    int
	headers    http.Header
	version    string
	sleep      func(time.Duration) <-chan time.Time
}

// ClientOption configures NewClient.
type ClientOption func(*clientConfig)

// WithBaseURL sets the PubNio origin. The default is https://pubnio.com.
func WithBaseURL(baseURL string) ClientOption {
	return func(c *clientConfig) { c.baseURL = baseURL }
}

// WithHTTPClient sets the HTTP client, for a proxy, a tracing transport, or a
// test server. Redirects are never followed.
func WithHTTPClient(httpClient *http.Client) ClientOption {
	return func(c *clientConfig) { c.httpClient = httpClient }
}

// WithTimeout bounds each attempt of a request. Zero disables the bound.
func WithTimeout(timeout time.Duration) ClientOption {
	return func(c *clientConfig) { c.timeout = timeout }
}

// WithRetries sets how many times a repeatable request is retried, from 0 to 5.
func WithRetries(retries int) ClientOption {
	return func(c *clientConfig) { c.retries = retries }
}

// WithHeader adds a header to every request.
func WithHeader(key, value string) ClientOption {
	return func(c *clientConfig) { c.headers.Set(key, value) }
}

// WithAPIVersion sends a different API version than APIVersion.
func WithAPIVersion(version string) ClientOption {
	return func(c *clientConfig) { c.version = version }
}

// NewClient creates a client that authenticates with a workspace API key.
// An empty key makes unauthenticated calls.
func NewClient(apiKey string, options ...ClientOption) (*Client, error) {
	config := &clientConfig{
		baseURL: DefaultBaseURL,
		timeout: DefaultTimeout,
		retries: DefaultRetries,
		headers: http.Header{},
		version: APIVersion,
		sleep:   time.After,
	}
	for _, option := range options {
		option(config)
	}
	baseURL := strings.TrimRight(config.baseURL, "/")
	parsed, err := url.Parse(baseURL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return nil, fmt.Errorf("pubnio: the base URL must start with http:// or https://, got %q", config.baseURL)
	}
	if config.retries < 0 || config.retries > maxRetries {
		return nil, fmt.Errorf("pubnio: retries must be between 0 and %d", maxRetries)
	}
	if config.timeout < 0 || config.timeout > maxTimeout {
		return nil, fmt.Errorf("pubnio: the timeout must be between 0 and %s", maxTimeout)
	}
	if strings.TrimSpace(config.version) == "" {
		return nil, fmt.Errorf("pubnio: the API version must not be empty")
	}
	httpClient := config.httpClient
	if httpClient == nil {
		httpClient = &http.Client{}
	}
	// A redirect would resend the Authorization header to another origin.
	noRedirects := *httpClient
	noRedirects.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	version := sdkVersion()
	return newClient(&transport{
		baseURL:   baseURL,
		apiKey:    apiKey,
		http:      &noRedirects,
		timeout:   config.timeout,
		retries:   config.retries,
		header:    config.headers,
		version:   strings.TrimSpace(config.version),
		userAgent: "pubnio-go/" + version,
		client:    "go/" + version,
		after:     config.sleep,
	}), nil
}

// service is what every generated service embeds: the client, and the
// workspace a Workspace binds it to.
type service struct {
	client      *Client
	workspaceID string
}

// workspace resolves the workspace for a call: the call's WithWorkspace, else
// the one the service is bound to.
func (s service) workspace(call *callOptions) (string, error) {
	if call.workspaceID != "" {
		return call.workspaceID, nil
	}
	if s.workspaceID != "" {
		return s.workspaceID, nil
	}
	return "", ErrWorkspaceRequired
}
