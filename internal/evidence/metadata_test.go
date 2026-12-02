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
		{"grok product missing raw kind", "grok", "product:api", provenanceMetadata([]string{"GetGrokCreditsConfigResponse.credits_config.field_7"}, "", WindowCategoryRestriction, productOne), false},
		{"grok product missing source and raw kind", "grok", "product:api", provenanceMetadata(nil, "", WindowCategoryRestriction, productOne), false},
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

func TestWindowMetadataProvenanceValidCodexProviderIdentifierPrecedence(t *testing.T) {
	unknown := WindowApplicability{Kind: ApplicabilityUnknown}
	metadata := func(providerID string, identifiers ...ProviderIdentifier) *WindowMetadata {
		result := provenanceMetadata([]string{"additional_rate_limits[0].rate_limit.primary_window"}, providerID, WindowCategoryRestriction, unknown)
		result.ProviderIdentifiers = identifiers
		return result
	}
	tests := []struct {
		name     string
		metadata *WindowMetadata
		want     bool
	}{
		{"metered feature match", metadata("gpt-test", ProviderIdentifier{Field: "metered_feature", Value: "gpt-test"}, ProviderIdentifier{Field: "limit_name", Value: "Test model"}), true},
		{"metered feature mismatch", metadata("gpt-test", ProviderIdentifier{Field: "metered_feature", Value: "other-model"}, ProviderIdentifier{Field: "limit_name", Value: "gpt-test"}), false},
		{"limit name fallback match", metadata("Test model", ProviderIdentifier{Field: "limit_name", Value: "Test model"}), true},
		{"limit name fallback mismatch", metadata("gpt-test", ProviderIdentifier{Field: "limit_name", Value: "Test model"}), false},
		{"duplicate metered feature", metadata("gpt-test", ProviderIdentifier{Field: "metered_feature", Value: "gpt-test"}, ProviderIdentifier{Field: "metered_feature", Value: "gpt-test"}), false},
		{"invalid field", metadata("gpt-test", ProviderIdentifier{Field: "model", Value: "gpt-test"}), false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := WindowMetadataProvenanceValid("codex", "model_gpt-test_window_3600", test.metadata); got != test.want {
				t.Fatalf("valid=%v want %v", got, test.want)
			}
		})
	}
}

func TestWindowMetadataProvenanceValidEmptySourceStillValidatesIdentifiers(t *testing.T) {
	unknown := WindowApplicability{Kind: ApplicabilityUnknown}
	metadata := func(providerID string, identifiers ...ProviderIdentifier) *WindowMetadata {
		result := provenanceMetadata(nil, providerID, WindowCategoryRestriction, unknown)
		result.ProviderIdentifiers = identifiers
		return result
	}
	for _, test := range []struct {
		name     string
		metadata *WindowMetadata
		want     bool
	}{
		{"legitimate distinct raw fields", metadata("gpt-test", ProviderIdentifier{Field: "metered_feature", Value: "gpt-test"}, ProviderIdentifier{Field: "limit_name", Value: "Test model"}), true},
		{"conflict", metadata("gpt-test", ProviderIdentifier{Field: "metered_feature", Value: "other-model"}, ProviderIdentifier{Field: "limit_name", Value: "Test model"}), false},
		{"duplicate field", metadata("gpt-test", ProviderIdentifier{Field: "metered_feature", Value: "gpt-test"}, ProviderIdentifier{Field: "metered_feature", Value: "gpt-test"}), false},
		{"unknown field", metadata("gpt-test", ProviderIdentifier{Field: "model", Value: "gpt-test"}), false},
		{"wrong window category", provenanceMetadata(nil, "", WindowCategoryBalance, unknown), false},
		{"established pool", func() *WindowMetadata {
			result := provenanceMetadata(nil, "", WindowCategoryRestriction, unknown)
			result.Pool = WindowPool{Status: PoolStatusEstablished, ID: "arbitrary"}
			return result
		}(), false},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := WindowMetadataProvenanceValid("codex", "model_gpt-test_window_3600", test.metadata); got != test.want {
				t.Fatalf("valid=%v want %v", got, test.want)
			}
		})
	}
}

func TestWindowMetadataProvenanceValidEmptySourceRejectsAffirmativeApplicability(t *testing.T) {
	for _, kind := range []ApplicabilityKind{ApplicabilityAccount, ApplicabilityProduct, ApplicabilityFeature} {
		metadata := provenanceMetadata(nil, "", WindowCategoryRestriction, WindowApplicability{Kind: kind, Subject: "subject"})
		if kind == ApplicabilityAccount {
			metadata.Applicability.Subject = ""
		}
		if WindowMetadataProvenanceValid("devin", "daily", metadata) {
			t.Fatalf("empty source accepted %s applicability", kind)
		}
	}
	grokProduct := provenanceMetadata(nil, "1", WindowCategoryRestriction, WindowApplicability{Kind: ApplicabilityProduct, Subject: "1"})
	if WindowMetadataProvenanceValid("grok", "product:api", grokProduct) {
		t.Fatal("empty source accepted grok product applicability")
	}
}
