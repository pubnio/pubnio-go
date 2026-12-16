package pubnio

import (
	"context"
	"errors"
)

// AdUpdateInput proposes exactly one campaign budget or patch for owner review.
type AdUpdateInput struct {
	Budget           *AdBudget
	Patch            *AdEntityPatch
	ExpectedRevision *int
	Note             *string
}

// AdUpdateResult reports pending_approval for a pending change. A replay
// preserves an owner's subsequent decision.
type AdUpdateResult struct {
	AdChange
}

// Update requests owner approval without changing spend. Use PreviewChange
// for a dry run or UpdateEntity for other entity levels.
func (s *AdsService) Update(ctx context.Context, accountID, campaignID string, body *AdUpdateInput, opts ...RequestOption) (*AdUpdateResult, error) {
	if body == nil || (body.Budget == nil) == (body.Patch == nil) {
		return nil, errors.New("pubnio: supply exactly one campaign budget or patch")
	}
	action := AdChangeDraftActionUpdate
	if body.Budget != nil {
		action = AdChangeDraftActionSetBudget
	}
	change, err := s.UpdateEntity(ctx, &AdChangeDraft{
		AccountID: accountID, EntityID: campaignID, Level: LevelCampaign, Action: action,
		Budget: body.Budget, Patch: body.Patch, ExpectedRevision: body.ExpectedRevision, Note: body.Note,
	}, opts...)
	if err != nil {
		return nil, err
	}
	result := &AdUpdateResult{AdChange: *change}
	if result.Status == "pending" {
		result.Status = "pending_approval"
		if result.ApprovalURL == nil {
			result.ApprovalURL = &result.ReviewURL
		}
	}
	return result, nil
}
