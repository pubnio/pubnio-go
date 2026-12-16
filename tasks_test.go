package pubnio

import (
	"encoding/json"
	"net/http"
	"testing"
)

func validAdChangeJSON(id, status, action, reviewURL string) string {
	return encodeJSON(AdChange{
		ID: id, AccountID: "a", Status: AdChangeStatus(status), Source: "request",
		Action: AdChangeAction(action), Level: "campaign", EntityID: "c", EntityName: "c",
		RequestedBy: AdChangeRequestedBy{Type: "user", ID: "u"}, ReviewURL: reviewURL,
	})
}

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
			writeJSON(w, 200, `{"attemptId":"attempt","url":"https://example.com/authorize"}`)
		case "/api/v1/ads/delivery-issues/diagnose":
			if r.Method != "GET" || query.Get("level") != "campaign" || query.Get("accountId") != "a" || query.Get("entityId") != "c" {
				t.Errorf("diagnose: %s %s", r.Method, r.URL)
			}
			writeJSON(w, 200, encodeJSON(AdDeliveryDiagnosis{
				AccountID: "a", Provider: "meta_ads", Level: "campaign", EntityID: "c",
				Verdict: "paused", Freshness: AdFreshness{Status: "fresh"},
				Path: []AdDeliveryDiagnosisPath{}, Issues: []AdDeliveryIssue{}, NextActions: []string{},
			}))
		default:
			if r.Method != "POST" || r.Header.Get("Idempotency-Key") == "" {
				t.Errorf("expected keyed POST at %s", r.URL)
			}
			switch r.URL.Path {
			case "/api/v1/ads":
				writeJSON(w, 200, encodeJSON(AdCreatedAd{
					PlanID: "plan", OperationID: "op", OperationStatus: "queued",
					Budget: AdBudget{Currency: "USD", Kind: "daily"}, AccountID: "a",
					Provider: "meta_ads", Objective: "sales", Issues: []AdIssue{},
				}))
			case "/api/v1/ads/boosts":
				writeJSON(w, 200, encodeJSON(AdCreatedBoost{
					BoostID: "boost", PostID: "p", AccountID: "a", Provider: "meta_ads",
					Objective: "sales", Issues: []AdIssue{},
				}))
			case "/api/v1/ads/campaigns":
				writeJSON(w, 202, `{"planId":"plan","status":"queued","targets":[]}`)
			case "/api/v1/ads/accounts/a/campaigns/c/pause":
				writeJSON(w, 200, encodeJSON(AdOperation{
					ID: "pause", AccountID: "a", Kind: "campaign.pause", Status: "queued",
					Step: "queued", Input: map[string]any{}, Result: map[string]any{}, Issues: []AdIssue{},
				}))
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
	for _, input := range []AdCreateCampaignInput{&AdLaunchInput{Name: "Compact", Objective: "sales"}, &AdCampaignPlan{Name: "Full", Objective: "sales"}} {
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
	var actions []AdChangeDraftAction
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/api/v1/ads/changes" || r.URL.Query().Get("workspaceId") != workspace {
			t.Errorf("unexpected %s %s", r.Method, r.URL)
		}
		var body AdChangeDraft
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		if got := r.Header.Get("Idempotency-Key"); got != "review-"+string(body.Action) {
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
			writeJSON(w, 200, validAdChangeJSON("change", "pending", "set_budget", "https://example.com/review"))
		case "update":
			if body.Patch == nil || body.Patch.Name == nil || *body.Patch.Name != "New name" || body.Budget != nil {
				t.Errorf("patch: %+v", body)
			}
			writeJSON(w, 200, validAdChangeJSON("edit", "approved", "update", "https://example.com/review"))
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
