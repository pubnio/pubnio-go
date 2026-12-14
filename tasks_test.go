package pubnio

import (
	"encoding/json"
	"net/http"
	"testing"
)

func TestTaskShortcuts(t *testing.T) {
	var calls []string
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.Path)
		query := r.URL.Query()
		if query.Get("workspaceId") != workspace {
			t.Errorf("workspace missing: %v", query)
		}
		switch r.URL.Path {
		case "/api/v1/integrations/facebook/connect":
			if r.Method != "POST" || query.Get("profileId") != "profile" {
				t.Errorf("connect: %s %s", r.Method, r.URL)
			}
			writeJSON(w, 200, `{"url":"https://example.com/authorize"}`)
		case "/api/v1/ads/delivery-issues/diagnose":
			if r.Method != "GET" || query.Get("level") != "campaign" || query.Get("accountId") != "a" || query.Get("entityId") != "c" {
				t.Errorf("diagnose: %s %s", r.Method, r.URL)
			}
			writeJSON(w, 200, `{"verdict":"paused"}`)
		default:
			if r.Method != "POST" || r.Header.Get("Idempotency-Key") == "" {
				t.Errorf("expected keyed POST at %s", r.URL)
			}
			switch r.URL.Path {
			case "/api/v1/ads":
				writeJSON(w, 202, `{"operationId":"op"}`)
			case "/api/v1/ads/boosts":
				writeJSON(w, 202, `{"boostId":"boost"}`)
			case "/api/v1/ads/campaigns":
				writeJSON(w, 202, `{"planId":"plan"}`)
			case "/api/v1/ads/accounts/a/campaigns/c/pause":
				writeJSON(w, 202, `{"id":"pause"}`)
			default:
				t.Errorf("unexpected %s", r.URL)
			}
		}
	}).Workspace(workspace)
	ctx := t.Context()
	if v, err := client.Accounts.Connect(ctx, "facebook", &AccountsConnectParams{ProfileID: Ptr("profile")}); err != nil || v.URL != "https://example.com/authorize" {
		t.Fatalf("connect: %v %v", v, err)
	}
	ads := client.Ads
	if v, err := ads.Create(ctx, &AdCreateAdInput{AccountID: "a", BudgetMinor: 1000}); err != nil || v.OperationID != "op" {
		t.Fatalf("create: %v %v", v, err)
	}
	if v, err := ads.Boost(ctx, &AdCreateBoostInput{AccountID: "a", PostID: "p", BudgetMinor: 1000}); err != nil || v.BoostID != "boost" {
		t.Fatalf("boost: %v %v", v, err)
	}
	for _, input := range []AdCreateCampaignInput{&AdLaunchInput{Name: "Compact"}, &AdCampaignPlan{Name: "Full"}} {
		if v, err := ads.CreateCampaign(ctx, input); err != nil || v.PlanID != "plan" {
			t.Fatalf("campaign: %v %v", v, err)
		}
	}
	if v, err := ads.Pause(ctx, "a", "c", nil); err != nil || v.ID != "pause" {
		t.Fatalf("pause: %v %v", v, err)
	}
	if v, err := ads.Diagnose(ctx, &AdsDiagnoseParams{AccountID: "a", EntityID: "c", Level: "campaign"}); err != nil || v.Verdict != "paused" {
		t.Fatalf("diagnose: %v %v", v, err)
	}
	if len(calls) != 7 {
		t.Errorf("expected one call per task, got %v", calls)
	}
}

func TestTaskUpdateRequiresReview(t *testing.T) {
	var actions []string
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/api/v1/ads/changes" || r.URL.Query().Get("workspaceId") != workspace {
			t.Errorf("unexpected %s %s", r.Method, r.URL)
		}
		var body AdChangeDraft
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		if got := r.Header.Get("Idempotency-Key"); got != "review-"+body.Action {
			t.Errorf("unexpected idempotency key %q", got)
		}
		actions = append(actions, body.Action)
		if body.AccountID != "a" || body.EntityID != "c" || body.Level != "campaign" || body.ExpectedRevision == nil || *body.ExpectedRevision != 4 {
			t.Errorf("unexpected change %+v", body)
		}
		switch body.Action {
		case "set_budget":
			if body.Budget == nil || body.Budget.AmountMinor != 500 || body.Patch != nil {
				t.Errorf("budget: %+v", body)
			}
			writeJSON(w, 202, `{"id":"change","status":"pending","reviewUrl":"https://example.com/review"}`)
		case "update":
			if body.Patch == nil || body.Patch.Name == nil || *body.Patch.Name != "New name" || body.Budget != nil {
				t.Errorf("patch: %+v", body)
			}
			writeJSON(w, 202, `{"id":"edit","status":"approved","reviewUrl":"https://example.com/review"}`)
		default:
			t.Errorf("unsupported action: %s", body.Action)
		}
	})
	update := func(key string, body *AdUpdateInput) (*AdUpdateResult, error) {
		return client.Ads.Update(t.Context(), "a", "c", body, WithWorkspace(workspace), WithIdempotencyKey(key))
	}
	budget := &AdBudget{AmountMinor: 500, Currency: "USD", Kind: "daily"}
	patch := &AdEntityPatch{Name: Ptr("New name")}
	for _, invalid := range []*AdUpdateInput{nil, {}, {Budget: budget, Patch: patch}} {
		if _, err := update("invalid", invalid); err == nil {
			t.Error("expected local error")
		}
	}
	if len(actions) != 0 {
		t.Fatal("invalid update sent")
	}
	if v, err := update("review-set_budget", &AdUpdateInput{Budget: budget, ExpectedRevision: Ptr(4)}); err != nil || v.Status != "pending_approval" || v.ApprovalURL == nil || *v.ApprovalURL != "https://example.com/review" || v.ID != "change" {
		t.Fatalf("budget: %v %v", v, err)
	}
	if v, err := update("review-update", &AdUpdateInput{Patch: patch, ExpectedRevision: Ptr(4)}); err != nil || v.Status != "approved" || v.ApprovalURL != nil || v.ID != "edit" {
		t.Fatalf("patch: %v %v", v, err)
	}
	if len(actions) != 2 {
		t.Errorf("expected one request per valid update, got %v", actions)
	}
}
