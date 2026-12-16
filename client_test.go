package pubnio

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const workspace = "11111111-1111-4111-8111-111111111111"

// newTestClient returns a client for a test server whose retries do not sleep.
func newTestClient(t *testing.T, handler http.HandlerFunc, options ...ClientOption) *Client {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	client, err := NewClient("pubnio_sk_test", append([]ClientOption{WithBaseURL(server.URL)}, options...)...)
	if err != nil {
		t.Fatal(err)
	}
	client.transport.after = func(time.Duration) <-chan time.Time {
		ready := make(chan time.Time, 1)
		ready <- time.Now()
		return ready
	}
	return client
}

func writeJSON(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body)
}

func encodeJSON(value any) string {
	encoded, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return string(encoded)
}

func validPostCreated(t *testing.T, id string) string {
	t.Helper()
	return encodeJSON(PostCreated{
		PostID: id, IsDraft: false, Revision: 1, Text: "x",
		Media: []MediaInput{}, Targets: []PublishTarget{}, ScheduledAt: nil,
		Deliveries: []DeliveryStatus{}, Status: "draft", Approval: nil,
		CreatedAt: "2026-01-01T00:00:00Z", UpdatedAt: "2026-01-01T00:00:00Z",
	})
}

func validPublishWait(settled bool) string {
	return encodeJSON(PublishWait{
		Settled: settled,
		Post:    PublishStatus{PostID: "p1", Status: "published", Targets: []DeliveryStatus{}, Approval: nil},
	})
}

func TestRequestCarriesAuthVersionAndClientHeaders(t *testing.T) {
	var seen *http.Request
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		seen = r
		writeJSON(w, 200, `{"workspaces":[]}`)
	})
	if _, err := client.Workspaces.List(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := seen.Header.Get("Authorization"); got != "Bearer pubnio_sk_test" {
		t.Errorf("Authorization = %q", got)
	}
	if got := seen.Header.Get(APIVersionHeader); got != APIVersion {
		t.Errorf("%s = %q, want %q", APIVersionHeader, got, APIVersion)
	}
	if !strings.HasPrefix(seen.Header.Get("User-Agent"), "pubnio-go/") {
		t.Errorf("User-Agent = %q", seen.Header.Get("User-Agent"))
	}
	if !strings.HasPrefix(seen.Header.Get("X-PubNio-Client"), "go/") {
		t.Errorf("X-PubNio-Client = %q", seen.Header.Get("X-PubNio-Client"))
	}
}

func TestCreateSendsWorkspaceBodyAndGeneratedKey(t *testing.T) {
	var query string
	var key string
	var body map[string]any
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		query, key = r.URL.RawQuery, r.Header.Get("Idempotency-Key")
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/posts" {
			t.Errorf("%s %s", r.Method, r.URL.Path)
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		writeJSON(w, 201, validPostCreated(t, "p1"))
	})
	post, err := client.Workspace(workspace).Posts.Create(context.Background(), &CreatePost{
		Text:      Ptr("Launch day"),
		Platforms: []Provider{"x"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if query != "workspaceId="+workspace {
		t.Errorf("query = %q", query)
	}
	if key == "" {
		t.Fatal("no Idempotency-Key was sent")
	}
	if post.Created == nil || post.Created.IdempotencyKey == nil || *post.Created.IdempotencyKey != key {
		t.Errorf("result key = %v, sent %q", post.Created, key)
	}
	if body["text"] != "Launch day" || body["isDraft"] != nil {
		t.Errorf("body = %v", body)
	}
	if post.PostID != "p1" {
		t.Errorf("PostID = %q", post.PostID)
	}
}

func TestExplicitIdempotencyKeyIsSent(t *testing.T) {
	var key string
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		key = r.Header.Get("Idempotency-Key")
		writeJSON(w, 201, validPostCreated(t, "p1"))
	})
	_, err := client.Workspace(workspace).Posts.Create(context.Background(), &CreatePost{Text: Ptr("x")}, WithIdempotencyKey("row-42"))
	if err != nil {
		t.Fatal(err)
	}
	if key != "row-42" {
		t.Errorf("key = %q", key)
	}
}

func TestWorkspaceOperationWithoutWorkspaceFails(t *testing.T) {
	client := newTestClient(t, func(http.ResponseWriter, *http.Request) {
		t.Error("the request should not be sent")
	})
	_, err := client.Posts.Create(context.Background(), &CreatePost{})
	if !errors.Is(err, ErrWorkspaceRequired) {
		t.Fatalf("err = %v", err)
	}
	var seen string
	client = newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		seen = r.URL.Query().Get("workspaceId")
		writeJSON(w, 201, validPostCreated(t, "p1"))
	})
	if _, err := client.Posts.Create(context.Background(), &CreatePost{}, WithWorkspace("other")); err != nil {
		t.Fatal(err)
	}
	if seen != "other" {
		t.Errorf("workspaceId = %q", seen)
	}
}

func TestPathParametersAreEscapedAndQueryIsTyped(t *testing.T) {
	var uri string
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		uri = r.URL.EscapedPath() + "?" + r.URL.RawQuery
		writeJSON(w, 200, validPublishWait(true))
	})
	_, err := client.Workspace(workspace).Posts.WaitOnce(context.Background(), "a/b", &PostsWaitOnceParams{WaitSeconds: Ptr(7)})
	if err != nil {
		t.Fatal(err)
	}
	if want := "/api/v1/posts/a%2Fb/wait?waitSeconds=7&workspaceId=" + workspace; uri != want {
		t.Errorf("uri = %q, want %q", uri, want)
	}
}

func TestProblemBecomesTypedError(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Request-Id", "req_1")
		writeJSON(w, 422, `{
			"type":"https://pubnio.com/docs/problems/invalid-publication/",
			"status":422,"title":"Invalid publication","detail":"The post cannot be published.",
			"nextAction":"Fix the issues and resend.",
			"issues":[{"code":"caption_too_long","path":["text"],"message":"too long","limit":280,"actual":300}],
			"candidates":[{"accountId":"a1"}],
			"retryAfterSeconds":3,"currentRevision":4}`)
	})
	_, err := client.Workspace(workspace).Posts.Create(context.Background(), &CreatePost{Text: Ptr("x")})
	apiErr, ok := AsAPIError(err)
	if !ok {
		t.Fatalf("err = %T %v", err, err)
	}
	if apiErr.Status != 422 || apiErr.Code != "invalid_publication" || apiErr.RequestID != "req_1" {
		t.Errorf("error = %+v", apiErr)
	}
	if apiErr.NextAction != "Fix the issues and resend." || apiErr.IdempotencyKey == "" {
		t.Errorf("error = %+v", apiErr)
	}
	if len(apiErr.Issues) != 1 || apiErr.Issues[0].Code != "caption_too_long" || *apiErr.Issues[0].Limit != 280 {
		t.Errorf("issues = %+v", apiErr.Issues)
	}
	if len(apiErr.Candidates) != 1 || apiErr.RetryAfterSeconds == nil || *apiErr.RetryAfterSeconds != 3 || *apiErr.CurrentRevision != 4 {
		t.Errorf("error = %+v", apiErr)
	}
	if !IsProblem(err, ProblemInvalidPublication) || IsProblem(err, ProblemInvalidCursor) {
		t.Errorf("IsProblem matched the wrong type")
	}
	if apiErr.Retryable() {
		t.Error("a 422 is not retryable")
	}
	if !strings.Contains(apiErr.Error(), "The post cannot be published.") {
		t.Errorf("message = %q", apiErr.Error())
	}
}

func TestNonJSONProblemKeepsTheBody(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(502)
		_, _ = io.WriteString(w, "bad gateway")
	}, WithRetries(0))
	_, err := client.Workspaces.List(context.Background())
	apiErr, ok := AsAPIError(err)
	if !ok || apiErr.Status != 502 || string(apiErr.Body) != "bad gateway" || apiErr.Problem != nil {
		t.Fatalf("err = %#v", err)
	}
	if !apiErr.Retryable() {
		t.Error("a 502 is retryable")
	}
}

func TestReadsRetryRetryableStatuses(t *testing.T) {
	var calls atomic.Int32
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) < 3 {
			w.Header().Set("Retry-After", "1")
			writeJSON(w, 503, `{"title":"Unavailable"}`)
			return
		}
		writeJSON(w, 200, `{"workspaces":[]}`)
	})
	if _, err := client.Workspaces.List(context.Background()); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 3 {
		t.Errorf("calls = %d, want 3", calls.Load())
	}
}

func TestRetriesAreBounded(t *testing.T) {
	var calls atomic.Int32
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		writeJSON(w, 500, `{}`)
	}, WithRetries(1))
	_, err := client.Workspaces.List(context.Background())
	if apiErr, ok := AsAPIError(err); !ok || apiErr.Status != 500 {
		t.Fatalf("err = %v", err)
	}
	if calls.Load() != 2 {
		t.Errorf("calls = %d, want 2", calls.Load())
	}
}

func TestKeyedWritesRetryWithTheSameKey(t *testing.T) {
	var keys []string
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		keys = append(keys, r.Header.Get("Idempotency-Key"))
		if len(keys) == 1 {
			writeJSON(w, 429, `{}`)
			return
		}
		writeJSON(w, 201, validPostCreated(t, "p1"))
	})
	if _, err := client.Workspace(workspace).Posts.Create(context.Background(), &CreatePost{Text: Ptr("x")}); err != nil {
		t.Fatal(err)
	}
	if len(keys) != 2 || keys[0] == "" || keys[0] != keys[1] {
		t.Errorf("keys = %v", keys)
	}
}

func TestUnsafeWritesAreNeverRetried(t *testing.T) {
	var calls atomic.Int32
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		writeJSON(w, 503, `{}`)
	})
	_, err := client.Workspace(workspace).Media.UploadDirect(context.Background(), []byte("png"), &MediaUploadDirectParams{MimeType: "image/png"})
	if _, ok := AsAPIError(err); !ok {
		t.Fatalf("err = %v", err)
	}
	if calls.Load() != 1 {
		t.Errorf("calls = %d, want 1", calls.Load())
	}
}

func TestUploadSendsTheRawBody(t *testing.T) {
	var contentType, mime string
	var got []byte
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		contentType, mime = r.Header.Get("Content-Type"), r.URL.Query().Get("mimeType")
		got, _ = io.ReadAll(r.Body)
		writeJSON(w, 201, `{"mediaId":"m1","status":"ready"}`)
	})
	if _, err := client.Workspace(workspace).Media.UploadDirect(context.Background(), []byte("png-bytes"), &MediaUploadDirectParams{MimeType: "image/png"}); err != nil {
		t.Fatal(err)
	}
	if contentType != "application/octet-stream" || mime != "image/png" || string(got) != "png-bytes" {
		t.Errorf("content type %q, mime %q, body %q", contentType, mime, got)
	}
}

func TestTimeoutIsTypedAndNotRetried(t *testing.T) {
	var calls atomic.Int32
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		time.Sleep(200 * time.Millisecond)
		writeJSON(w, 200, `{}`)
	}, WithTimeout(30*time.Millisecond))
	_, err := client.Workspaces.List(context.Background())
	var timeout *TimeoutError
	if !errors.As(err, &timeout) {
		t.Fatalf("err = %T %v", err, err)
	}
	if calls.Load() != 1 {
		t.Errorf("calls = %d, want 1", calls.Load())
	}
}

func TestCanceledContextIsReturnedAsIs(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, `{}`)
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := client.Workspaces.List(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}

func TestConnectionFailureIsTypedAndRetriedForReads(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	url := server.URL
	server.Close()
	client, err := NewClient("k", WithBaseURL(url), WithRetries(2))
	if err != nil {
		t.Fatal(err)
	}
	var sleeps int
	client.transport.after = func(time.Duration) <-chan time.Time {
		sleeps++
		ready := make(chan time.Time, 1)
		ready <- time.Now()
		return ready
	}
	_, err = client.Workspaces.List(context.Background())
	var connection *ConnectionError
	if !errors.As(err, &connection) {
		t.Fatalf("err = %T %v", err, err)
	}
	if sleeps != 2 {
		t.Errorf("sleeps = %d, want 2", sleeps)
	}
}

func TestBadSuccessBodyIsADecodeError(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, `not json`)
	})
	_, err := client.Workspaces.List(context.Background())
	var decode *DecodeError
	if !errors.As(err, &decode) || decode.Status != 200 {
		t.Fatalf("err = %T %v", err, err)
	}
}

func TestRedirectsAreNotFollowed(t *testing.T) {
	var followed atomic.Bool
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		followed.Store(true)
	}))
	defer other.Close()
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL, http.StatusFound)
	}, WithRetries(0))
	_, err := client.Workspaces.List(context.Background())
	if apiErr, ok := AsAPIError(err); !ok || apiErr.Status != 302 {
		t.Fatalf("err = %v", err)
	}
	if followed.Load() {
		t.Error("the redirect was followed")
	}
}

func TestNullableSendsNullOnlyWhenAsked(t *testing.T) {
	encode := func(value any) string {
		encoded, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		return string(encoded)
	}
	if got := encode(UpdatePost{Text: Ptr("Edited")}); got != `{"text":"Edited"}` {
		t.Errorf("left out: %s", got)
	}
	if got := encode(UpdatePost{ScheduledAt: Null[string]()}); got != `{"scheduledAt":null}` {
		t.Errorf("null: %s", got)
	}
	if got := encode(UpdatePost{ScheduledAt: Some("2026-12-02T15:00:00Z")}); got != `{"scheduledAt":"2026-12-02T15:00:00Z"}` {
		t.Errorf("value: %s", got)
	}
	if got := encode(UpdatePost{Targets: []CreatePostTarget{}}); got != `{"targets":[]}` {
		t.Errorf("an empty slice clears targets: %s", got)
	}
	var decoded UpdatePost
	if err := json.Unmarshal([]byte(`{"scheduledAt":null}`), &decoded); err != nil {
		t.Fatal(err)
	}
	if !decoded.ScheduledAt.Set || !decoded.ScheduledAt.Null {
		t.Errorf("decoded = %+v", decoded.ScheduledAt)
	}
}

func postSummary(id string) PostSummary {
	return PostSummary{PostID: id, IsDraft: false, Status: "published", ApprovalStatus: nil, TextPreview: "x", Revision: 1}
}

func listPage(w http.ResponseWriter, ids []string, more bool, cursor string) {
	rows := make([]PostSummary, 0, len(ids))
	for _, id := range ids {
		rows = append(rows, postSummary(id))
	}
	page := `{"data":` + encodeJSON(rows) + `,"hasMore":` + map[bool]string{true: "true", false: "false"}[more]
	if cursor != "" {
		page += `,"nextCursor":"` + cursor + `"`
	}
	writeJSON(w, 200, page+`}`)
}

func TestItemsFollowCursorsAcrossPages(t *testing.T) {
	var cursors []string
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		cursors = append(cursors, r.URL.Query().Get("cursor"))
		if got := r.URL.Query().Get("limit"); got != "2" {
			t.Errorf("limit = %q", got)
		}
		switch r.URL.Query().Get("cursor") {
		case "":
			listPage(w, []string{"a", "b"}, true, "c1")
		case "c1":
			listPage(w, []string{"c"}, false, "")
		}
	})
	var ids []string
	for post, err := range client.Workspace(workspace).Posts.ListItems(context.Background(), &PostsListParams{Limit: Ptr(2)}) {
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, post.PostID)
	}
	if strings.Join(ids, ",") != "a,b,c" || strings.Join(cursors, ",") != ",c1" {
		t.Errorf("ids %v, cursors %v", ids, cursors)
	}
}

func TestPagesStopOnBreakAndMaxPages(t *testing.T) {
	var calls atomic.Int32
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		listPage(w, []string{"p" + string(rune('0'+n))}, true, "c"+string(rune('0'+n)))
	})
	posts := client.Workspace(workspace).Posts
	pages := 0
	for _, err := range posts.ListPages(context.Background(), nil, WithMaxPages(2)) {
		if err != nil {
			t.Fatal(err)
		}
		pages++
	}
	if pages != 2 || calls.Load() != 2 {
		t.Errorf("pages %d, calls %d", pages, calls.Load())
	}
	calls.Store(0)
	for _, err := range posts.ListPages(context.Background(), nil) {
		if err != nil {
			t.Fatal(err)
		}
		break
	}
	if calls.Load() != 1 {
		t.Errorf("calls after break = %d, want 1", calls.Load())
	}
}

func TestRepeatedCursorEndsWithAPaginationError(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		listPage(w, []string{"a"}, true, "same")
	})
	var last error
	for _, err := range client.Workspace(workspace).Posts.ListItems(context.Background(), nil) {
		last = err
	}
	var pagination *PaginationError
	if !errors.As(last, &pagination) {
		t.Fatalf("err = %v", last)
	}
}

func TestHasMoreWithoutACursorIsAPaginationError(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		listPage(w, []string{"a"}, true, "")
	})
	var last error
	for _, err := range client.Workspace(workspace).Posts.ListItems(context.Background(), nil) {
		last = err
	}
	var pagination *PaginationError
	if !errors.As(last, &pagination) {
		t.Fatalf("err = %v", last)
	}
}

func TestPostWaitChainsReadsUntilSettled(t *testing.T) {
	var waits []string
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		waits = append(waits, r.URL.Query().Get("waitSeconds"))
		if len(waits) < 3 {
			writeJSON(w, 200, validPublishWait(false))
			return
		}
		writeJSON(w, 200, validPublishWait(true))
	})
	result, err := client.Workspace(workspace).Posts.Wait(context.Background(), "p1", 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if !result.Settled || len(waits) != 3 {
		t.Errorf("settled %v after %v", result.Settled, waits)
	}
	if waits[0] == "0" || waits[0] == "" {
		t.Errorf("the first read should ask the server to hold: %v", waits)
	}
}

func TestPostWaitWithZeroTimeoutReadsOnce(t *testing.T) {
	var calls atomic.Int32
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Query().Get("waitSeconds") != "0" {
			t.Errorf("waitSeconds = %q", r.URL.Query().Get("waitSeconds"))
		}
		writeJSON(w, 200, validPublishWait(false))
	})
	result, err := client.Workspace(workspace).Posts.Wait(context.Background(), "p1", 0)
	if err != nil || result.Settled || calls.Load() != 1 {
		t.Fatalf("result %+v err %v calls %d", result, err, calls.Load())
	}
}

func TestNewClientRejectsBadConfiguration(t *testing.T) {
	for name, option := range map[string]ClientOption{
		"base URL": WithBaseURL("pubnio.com"),
		"retries":  WithRetries(6),
		"timeout":  WithTimeout(-time.Second),
		"version":  WithAPIVersion(" "),
	} {
		if _, err := NewClient("k", option); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestCreateCampaignAcceptsFullAndCompactInputs(t *testing.T) {
	var bodies []map[string]any
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		bodies = append(bodies, body)
		writeJSON(w, 202, `{"planId":"id","status":"queued","targets":[]}`)
	})
	ads := client.Workspace(workspace).Ads
	if _, err := ads.CreateCampaign(context.Background(), &AdCampaignPlan{
		Name: "Original", Objective: "sales", Targets: []AdCampaignPlanTarget{},
		AdGroups: []AdCampaignPlanAdGroup{{Name: "Group", Ads: []AdCampaignPlanAd{}}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := ads.CreateCampaign(context.Background(), &AdLaunchInput{
		Name: "Compact", Objective: "sales",
		DailyBudget: AdLaunchInputDailyBudget{AmountMinor: 500, Currency: "USD"},
		Targets:     []AdLaunchTarget{}, Creatives: []AdCampaignPlanCreative{},
	}); err != nil {
		t.Fatal(err)
	}
	if len(bodies) != 2 || bodies[0]["adGroups"] == nil || bodies[0]["dailyBudget"] != nil || bodies[1]["dailyBudget"] == nil || bodies[1]["adGroups"] != nil {
		t.Fatalf("unexpected campaign bodies: %v", bodies)
	}
}

func TestConversionsDiagnoseRetainsOptionsAndSupportsSetup(t *testing.T) {
	var queries []string
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		queries = append(queries, r.URL.Query().Encode())
		writeJSON(w, 200, encodeJSON(ConversionDiagnosis{
			Findings: []ConversionFinding{}, Destinations: []ConversionDestinationHealth{}, Caveats: []string{},
		}))
	})
	opts := []RequestOption{WithWorkspace(workspace)}
	if _, err := client.Conversions.Diagnose(context.Background(), opts...); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Workspace(workspace).Conversions.DiagnoseWithParams(context.Background(), &ConversionsDiagnoseParams{Include: Ptr(ConversionsDiagnoseInclude("setup")), TagHostname: Ptr("t.example.com")}); err != nil {
		t.Fatal(err)
	}
	if len(queries) != 2 || queries[0] != "workspaceId="+workspace || queries[1] != "include=setup&tagHostname=t.example.com&workspaceId="+workspace {
		t.Fatalf("queries: %v", queries)
	}
}
