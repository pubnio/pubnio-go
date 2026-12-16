# PubNio Go SDK

`github.com/pubnio/pubnio-go` is the Go client for the PubNio social
publishing API. It has a method for every operation an API key can call,
generated from the same HTTP contract as the TypeScript and Python SDKs, with
typed request and response structs, typed errors, retries for requests that are
safe to repeat, idempotency keys on writes, cursor pagination as Go iterators,
bounded waits, and Standard Webhooks verification. It depends only on the
standard library.

```sh
go get github.com/pubnio/pubnio-go
```

Go 1.24 or newer is required.

## Quick start

```go
client, err := pubnio.NewClient(os.Getenv("PUBNIO_API_KEY"))
if err != nil {
	log.Fatal(err)
}
workspaces, err := client.Workspaces.List(ctx)
if err != nil {
	log.Fatal(err)
}
workspace := client.Workspace(workspaces.Workspaces[0].ID)

post, err := workspace.Posts.Create(ctx, &pubnio.CreatePost{
	Text:      pubnio.Ptr("Launch day"),
	Platforms: []pubnio.Provider{pubnio.ProviderX},
})
if err != nil {
	log.Fatal(err)
}
result, err := workspace.Posts.Wait(ctx, post.PostID, 60*time.Second)
```

A complete program is in [`examples/publish`](./examples/publish/main.go).

## Shape

- **Services.** `client.Posts`, `client.Media`, `client.Queues`, and so on hold
  the operations. `client.Workspace(id)` returns the same services bound to one
  workspace, so a call does not repeat its ID. On the root client, pass
  `pubnio.WithWorkspace(id)` per call.
- **Methods.** Path IDs are positional strings. A JSON body is a pointer to a
  generated struct (`*pubnio.CreatePost`). Query parameters are one params
  struct (`*pubnio.PostsListParams`); nil means none. The last arguments are
  `pubnio.RequestOption`s.
- **Enums.** A string enum is a named string type with one constant per value
  (`pubnio.ProviderX`, `pubnio.PostStatePublished`). JSON encoding and decoding reject
  values outside the contract.
- **Strict decode.** Every generated response struct rejects unknown fields,
  missing required fields, and null outside the contract; an object union must
  match one variant. A mismatch is a `*DecodeError`.
- **Union results.** `posts.create` returns `*pubnio.PostsCreateResult`:
  `Created` holds a `*pubnio.PostCreated` for `201`, or `Accepted` holds a
  `*pubnio.PublishAccepted` for `202`; `PostID` is set on both.
- **Optional fields.** Optional scalars are pointers: `pubnio.Ptr("text")`. A
  nil slice or map is left out of the request, and an empty one is sent, so
  `Targets: []pubnio.CreatePostTarget{}` clears a draft's targets. A field the
  API also accepts as `null` is `pubnio.Nullable[T]`: leave it zero to omit it,
  `pubnio.Some(v)` to send a value, `pubnio.Null[T]()` to send `null`.
- **Operations only a signed-in person can call** (creating workspaces, API
  keys, webhook endpoints) are not on the SDK, which authenticates with a
  workspace API key.

## Ads

Call `workspace.Ads.Create`, `Boost`, or `CreateCampaign` directly. Validation
runs on submission. New campaigns start paused and an owner activates spend.
`CreateCampaign` accepts a compact `*pubnio.AdLaunchInput` or a full
`*pubnio.AdCampaignPlan` with explicit ad groups.

Use `Update` to request a campaign budget or edit for owner approval.

```go
change, err := workspace.Ads.Update(ctx, accountID, campaignID, &pubnio.AdUpdateInput{
	Budget: &pubnio.AdBudget{AmountMinor: 2500, Currency: "USD", Kind: "daily"},
})
if err != nil {
	return err
}
if change.Status == "pending_approval" && change.ApprovalURL != nil {
	fmt.Println(*change.ApprovalURL)
}
```

For an ad group or individual ad, pass a full `*pubnio.AdChangeDraft` to
`UpdateEntity`. Use `Diagnose` to check delivery and `Pause` to stop a campaign.

## Pagination

Every cursor list has `...Pages` and `...Items` iterators (Go 1.23 range over
func). Filters stay applied on every page. A repeated cursor ends the sequence
with a `*pubnio.PaginationError` instead of looping.

```go
for post, err := range workspace.Posts.ListItems(ctx, &pubnio.PostsListParams{Limit: pubnio.Ptr(50)}) {
	if err != nil {
		return err
	}
	fmt.Println(post.PostID, post.Status)
}
```

`pubnio.WithMaxPages(n)` bounds the pages read.

## Retries, timeouts, and idempotency

```go
client, err := pubnio.NewClient(key,
	pubnio.WithTimeout(60*time.Second), // per attempt
	pubnio.WithRetries(2),
)
```

Reads retry on connection failures, `408`, `425`, `429`, and `5xx`, with
250 ms and 500 ms backoff, and honor `Retry-After` on `429` and `503` (capped
at a minute). A write retries only when it carries an `Idempotency-Key` or the
server replays it safely on its own; every other write is never retried. A
request timeout is never retried, because the request may have been applied.
Redirects are not followed, so the API key never leaves the PubNio origin.

Every write that accepts an `Idempotency-Key` generates one when you pass none
and returns it as `IdempotencyKey` on `posts.create`, `posts.publish`, and
`media.import`. Pass `pubnio.WithIdempotencyKey("row-42")` when the same
request can be sent from more than one process. A failed write keeps the key on
the error.

## Errors

```go
post, err := workspace.Posts.Create(ctx, body)
var apiErr *pubnio.APIError
if errors.As(err, &apiErr) {
	fmt.Println(apiErr.Status, apiErr.Code, apiErr.NextAction, apiErr.RequestID)
	for _, issue := range apiErr.Issues {
		fmt.Println(issue.Code, issue.Message)
	}
	if apiErr.IsProblem(pubnio.ProblemIdempotencyConflict) { /* ... */ }
}
```

`*APIError` carries `Status`, `Code`, `Title`, `Detail`, `Param`, `NextAction`,
`Candidates`, `Issues`, `RequestID`, `IdempotencyKey`, `SupportedVersions`,
`RetryAfterSeconds`, the decoded `Problem`, and the raw `Body`.
`Retryable()` says whether sending the request again can succeed. A
`ProblemType` constant exists for every problem the contract declares.
Transport failures are `*ConnectionError` and `*TimeoutError`, a success body
that does not match the contract is a `*DecodeError`, and a canceled context
returns the context's own error, so `errors.Is(err, context.Canceled)` works.

## Media uploads

```go
intake, err := workspace.Media.Upload(ctx, content, pubnio.WithIdempotencyKey("asset-42"))
```

`Upload` takes a byte slice. For a restricted key with multiple profiles, pass
`pubnio.WithUploadProfile(profileID)` alongside `WithIdempotencyKey`.
Retry with the same profile, key, and bytes to resume:
the helper checks the stored SHA-256 digest of each received part before
sending the rest. Use `Media.Wait` if the intake is still processing.
`UploadDirect` sends a small file in one request.

## Webhooks

```go
event, err := pubnio.VerifyWebhook(secret, rawBody, r.Header, pubnio.DefaultWebhookTolerance)
if err != nil {
    return err
}
if data, ok := event.Data.(*pubnio.WebhookPostPublishedData); ok {
    fmt.Println(data.PostID, data.Revision)
}
```

`VerifyWebhook` implements Standard Webhooks: HMAC-SHA256 over
`<webhook-id>.<webhook-timestamp>.<body>`, a five-minute timestamp tolerance,
several `v1` signatures, and a constant-time comparison. Pass the raw body
exactly as received. A failure is a `*WebhookVerificationError` whose message
never includes the secret or body. Missing required payload fields fail
verification with `invalid_payload`. Deduplicate deliveries by `event.ID`.

## Development

Files ending in `_gen.go` are generated from the PubNio API contract and are
replaced on each release; do not edit them by hand. The handwritten runtime is
`client.go`, `options.go`, `transport.go`, `errors.go`, `pagination.go`,
`tasks.go`, `upload.go`, `wait.go`, `webhooks.go`, `nullable.go`, and `strict.go`. Run
`go vet ./...` and `go test -race ./...` before sending a change.
