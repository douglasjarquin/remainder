package evidence

import "testing"

func provenanceMetadata(sources []string, providerID string, category WindowCategory, applicability WindowApplicability) *WindowMetadata {
	return &WindowMetadata{SourceIdentifiers: sources, ProviderIdentifier: providerID, Category: category, Applicability: applicability, Pool: WindowPool{Status: PoolStatusUnknown}}
}

func TestWindowMetadataProvenanceValidStrictProviderFamilies(t *testing.T) {
	unknown := WindowApplicability{Kind: ApplicabilityUnknown}
	productOne := WindowApplicability{Kind: ApplicabilityProduct, Subject: "1"}
	tests := []struct {
		name     string
		provider Provider
		id       WindowID
		metadata *WindowMetadata
		want     bool
	}{
		{"codex code review exact", "codex", "code_review_weekly", provenanceMetadata([]string{"code_review_rate_limit.primary_window"}, "", WindowCategoryRestriction, WindowApplicability{Kind: ApplicabilityFeature, Subject: "code_review"}), true},
		{"codex code review on model", "codex", "model_gpt_window_3600", provenanceMetadata([]string{"code_review_rate_limit.primary_window"}, "", WindowCategoryRestriction, unknown), false},
		{"codex code review on base", "codex", "weekly", provenanceMetadata([]string{"code_review_rate_limit.primary_window"}, "", WindowCategoryRestriction, unknown), false},
		{"codex base on model", "codex", "model_gpt_window_3600", provenanceMetadata([]string{"rate_limit.primary_window"}, "", WindowCategoryRestriction, unknown), false},
		{"codex base on generic base window", "codex", "window_3600", provenanceMetadata([]string{"rate_limit.primary_window"}, "", WindowCategoryRestriction, unknown), true},
		{"codex additional requires unknown applicability", "codex", "model_gpt_window_3600", provenanceMetadata([]string{"additional_rate_limits[0].rate_limit.primary_window"}, "", WindowCategoryRestriction, WindowApplicability{Kind: ApplicabilityFeature, Subject: "code_review"}), false},
		{"grok product exact", "grok", "product:api", provenanceMetadata([]string{"GetGrokCreditsConfigResponse.credits_config.field_7"}, "1", WindowCategoryRestriction, productOne), true},
		{"grok replaced raw kind", "grok", "product:api", provenanceMetadata([]string{"GetGrokCreditsConfigResponse.credits_config.field_7"}, "99", WindowCategoryRestriction, productOne), false},
		{"grok mismatched raw kind and subject", "grok", "product:api", provenanceMetadata([]string{"GetGrokCreditsConfigResponse.credits_config.field_7"}, "2", WindowCategoryRestriction, productOne), false},
		{"grok product applicability on unknown kind", "grok", "product:unknown_99", provenanceMetadata([]string{"GetGrokCreditsConfigResponse.credits_config.field_7"}, "99", WindowCategoryRestriction, WindowApplicability{Kind: ApplicabilityProduct, Subject: "99"}), false},
		{"grok unfamiliar kind can remain unknown", "grok", "product:unknown_99", provenanceMetadata([]string{"GetGrokCreditsConfigResponse.credits_config.field_7"}, "99", WindowCategoryRestriction, unknown), true},
		{"grok shared raw product kind", "grok", "credits", provenanceMetadata([]string{"GetGrokCreditsConfigResponse.credits_config.field_1"}, "1", WindowCategoryRestriction, unknown), false},
		{"grok prepaid product applicability", "grok", "prepaid", provenanceMetadata([]string{"GetGrokCreditsConfigResponse.credits_config.field_12"}, "", WindowCategoryBalance, productOne), false},
		{"grok raw kind without source path", "grok", "product:api", provenanceMetadata(nil, "99", WindowCategoryRestriction, unknown), false},
		{"devin daily exact", "devin", "daily", provenanceMetadata([]string{"userStatus.planStatus.dailyQuotaRemainingPercent"}, "", WindowCategoryRestriction, WindowApplicability{Kind: ApplicabilityAccount}), true},
		{"devin daily source on acu", "devin", "acu", provenanceMetadata([]string{"userStatus.planStatus.dailyQuotaRemainingPercent"}, "", WindowCategoryRestriction, unknown), false},
		{"devin credit source on daily", "devin", "daily", provenanceMetadata([]string{"userStatus.planStatus.usedPromptCredits"}, "", WindowCategoryBalance, unknown), false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := WindowMetadataProvenanceValid(test.provider, test.id, test.metadata); got != test.want {
				t.Fatalf("valid=%v want %v", got, test.want)
			}
		})
	}
}
