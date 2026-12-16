// Command publish posts to X from a workspace, waits for the delivery to
// settle, and lists recent posts.
//
//	PUBNIO_API_KEY=pubnio_sk_... go run ./examples/publish "CSV exports are live."
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"time"

	pubnio "github.com/pubnio/pubnio-go"
)

func main() {
	if len(os.Args) < 2 {
		log.Fatal("usage: publish <text>")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	client, err := pubnio.NewClient(os.Getenv("PUBNIO_API_KEY"))
	if err != nil {
		log.Fatal(err)
	}

	// A workspace API key belongs to one workspace.
	workspaces, err := client.Workspaces.List(ctx)
	if err != nil {
		log.Fatal(err)
	}
	if len(workspaces.Workspaces) == 0 {
		log.Fatal("the API key sees no workspace")
	}
	workspace := client.Workspace(workspaces.Workspaces[0].ID)

	// Create sends an Idempotency-Key, so a retried request returns the first
	// result instead of posting twice. Pass pubnio.WithIdempotencyKey to
	// choose the key yourself.
	post, err := workspace.Posts.Create(ctx, &pubnio.CreatePost{
		Text:      pubnio.Ptr(os.Args[1]),
		Platforms: []pubnio.Provider{pubnio.ProviderX},
	})
	if err != nil {
		report(err)
		os.Exit(1)
	}
	key := ""
	if post.Created != nil && post.Created.IdempotencyKey != nil {
		key = *post.Created.IdempotencyKey
	}
	if post.Accepted != nil {
		key = post.Accepted.IdempotencyKey
	}
	fmt.Println("accepted", post.PostID, "key", key)

	// Wait chains server-side waits until every delivery settles or the
	// timeout passes. Only a target marked "published" confirms publication.
	result, err := workspace.Posts.Wait(ctx, post.PostID, time.Duration(pubnio.PublishWaitDefaultSeconds)*time.Second)
	if err != nil {
		report(err)
		os.Exit(1)
	}
	fmt.Println("settled:", result.Settled, "status:", result.Post.Status)
	for _, target := range result.Post.Targets {
		fmt.Println(" ", target.Provider, target.Status)
		if target.NextAction != nil {
			fmt.Println("   next:", *target.NextAction)
		}
	}

	// ListItems follows nextCursor across pages; break stops fetching.
	count := 0
	for summary, err := range workspace.Posts.ListItems(ctx, &pubnio.PostsListParams{Limit: pubnio.Ptr(25)}) {
		if err != nil {
			report(err)
			os.Exit(1)
		}
		fmt.Println(summary.PostID, summary.Status, summary.TextPreview)
		if count++; count == 5 {
			break
		}
	}
}

// report prints the fields an agent or a person needs to recover.
func report(err error) {
	var apiErr *pubnio.APIError
	if !errors.As(err, &apiErr) {
		log.Print(err)
		return
	}
	log.Printf("%s (HTTP %d, %s, request %s)", apiErr.Detail, apiErr.Status, apiErr.Code, apiErr.RequestID)
	if apiErr.NextAction != "" {
		log.Print("next: ", apiErr.NextAction)
	}
	for _, issue := range apiErr.Issues {
		log.Print("issue: ", issue.Code, " ", issue.Message)
	}
	if apiErr.IsProblem(pubnio.ProblemIdempotencyConflict) {
		log.Print("the same key was reused with a different body")
	}
}
