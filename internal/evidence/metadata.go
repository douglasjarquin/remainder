package evidence

import "strings"

// MaxSerializedMetadataStringBytes is the shared pre-serialization bound for
// JSON v2 and cache-sidecar metadata strings. Longer values are omitted before
// either representation is written; they are not truncated.
const MaxSerializedMetadataStringBytes = 512

func serializedMetadataString(value string) bool {
	return len(value) <= MaxSerializedMetadataStringBytes
}

// SanitizeWindowMetadataForSerialization returns a copy using the single
// pre-serialization bounds policy shared by live JSON v2 rendering and cache
// sidecar persistence. Only over-limit optional identifier values are omitted;
// contradictory or partially bounded relationships fall back to unknown.
func SanitizeWindowMetadataForSerialization(metadata *WindowMetadata) *WindowMetadata {
	if metadata == nil {
		return nil
	}
	result := *metadata
	result.SourceIdentifiers = nil
	for _, identifier := range metadata.SourceIdentifiers {
		if identifier != "" && serializedMetadataString(identifier) {
			result.SourceIdentifiers = append(result.SourceIdentifiers, identifier)
		}
	}
	if !serializedMetadataString(metadata.ProviderIdentifier) {
		result.ProviderIdentifier = ""
	}
	result.ProviderIdentifiers = nil
	for _, identifier := range metadata.ProviderIdentifiers {
		if identifier.Field != "" && identifier.Value != "" && serializedMetadataString(identifier.Field) && serializedMetadataString(identifier.Value) {
			result.ProviderIdentifiers = append(result.ProviderIdentifiers, identifier)
		}
	}
	if !serializedMetadataString(metadata.Applicability.Subject) {
		result.Applicability = WindowApplicability{Kind: ApplicabilityUnknown}
	}
	if !serializedMetadataString(metadata.Pool.ID) {
		result.Pool = WindowPool{Status: PoolStatusUnknown}
	}
	return &result
}

// WindowMetadataProvenanceValid reports whether serialized metadata agrees
// with the provider-specific wire path, window, category, and applicability
// evidence that can substantiate it. Unknown applicability is always safe;
// stronger claims require an exact provider/source rule.
func WindowMetadataProvenanceValid(provider Provider, id WindowID, metadata *WindowMetadata) bool {
	if metadata == nil {
		return true
	}
	if len(metadata.SourceIdentifiers) == 0 {
		if provider == "codex" && metadata.Category == WindowCategoryRestriction && metadata.Applicability.Kind == ApplicabilityFeature && metadata.Applicability.Subject == "code_review" && strings.HasPrefix(string(id), "code_review_") {
			return true
		}
		return metadata.Applicability.Kind == ApplicabilityUnknown
	}
	switch provider {
	case "codex":
		return validCodexMetadata(id, metadata)
	case "grok":
		return validGrokMetadata(id, metadata)
	case "devin":
		return validDevinMetadata(id, metadata)
	default:
		return metadata.Applicability.Kind == ApplicabilityUnknown
	}
}

func validCodexMetadata(id WindowID, metadata *WindowMetadata) bool {
	family := ""
	for _, source := range metadata.SourceIdentifiers {
		current := ""
		switch {
		case source == "credits":
			current = "credits"
		case strings.HasPrefix(source, "additional_rate_limits["):
			current = "additional"
		case strings.HasPrefix(source, "code_review_rate_limit."):
			current = "code_review"
		case strings.HasPrefix(source, "rate_limit.") || strings.HasPrefix(source, "rateLimits.") || strings.HasPrefix(source, "rate_limits."):
			current = "base"
		default:
			if len(metadata.SourceIdentifiers) != 1 {
				return false
			}
			return metadata.Applicability.Kind == ApplicabilityUnknown
		}
		if family == "" {
			family = current
		} else if family != current {
			return false
		}
	}
	switch family {
	case "credits":
		return string(id) == "credits" && metadata.Category == WindowCategoryBalance && metadata.Applicability.Kind == ApplicabilityUnknown
	case "additional":
		return strings.HasPrefix(string(id), "model_") && metadata.Category == WindowCategoryRestriction && metadata.Applicability.Kind == ApplicabilityUnknown
	case "base":
		validID := string(id) == "five_hour" || string(id) == "weekly" || strings.HasPrefix(string(id), "window_")
		return validID && metadata.Category == WindowCategoryRestriction && metadata.Applicability.Kind == ApplicabilityUnknown
	case "code_review":
		if metadata.Category != WindowCategoryRestriction {
			return false
		}
		if metadata.Applicability.Kind == ApplicabilityUnknown {
			return true
		}
		return metadata.Applicability.Kind == ApplicabilityFeature && metadata.Applicability.Subject == "code_review" && strings.HasPrefix(string(id), "code_review_")
	default:
		return false
	}
}

func validGrokMetadata(id WindowID, metadata *WindowMetadata) bool {
	if len(metadata.SourceIdentifiers) != 1 {
		return false
	}
	switch metadata.SourceIdentifiers[0] {
	case "GetGrokCreditsConfigResponse.credits_config.field_1":
		return string(id) == "credits" && metadata.Category == WindowCategoryRestriction && metadata.Applicability.Kind == ApplicabilityUnknown
	case "GetGrokCreditsConfigResponse.credits_config.field_12":
		return string(id) == "prepaid" && metadata.Category == WindowCategoryBalance && metadata.Applicability.Kind == ApplicabilityUnknown
	case "GetGrokCreditsConfigResponse.credits_config.field_7":
		if metadata.Category != WindowCategoryRestriction {
			return false
		}
		if metadata.Applicability.Kind == ApplicabilityUnknown {
			return true
		}
		if metadata.Applicability.Kind != ApplicabilityProduct {
			return false
		}
		products := map[string]string{"1": "api", "2": "grok_build", "3": "grok_plugins", "4": "chat", "5": "imagine", "6": "voice"}
		name, ok := products[metadata.Applicability.Subject]
		return ok && string(id) == "product:"+name
	default:
		return metadata.Applicability.Kind == ApplicabilityUnknown
	}
}

func validDevinMetadata(id WindowID, metadata *WindowMetadata) bool {
	family := ""
	for _, source := range metadata.SourceIdentifiers {
		current := devinSourceFamily(source)
		if current == "" {
			if len(metadata.SourceIdentifiers) != 1 {
				return false
			}
			return metadata.Applicability.Kind == ApplicabilityUnknown
		}
		if family == "" {
			family = current
		} else if family != current {
			return false
		}
	}
	switch family {
	case "daily", "weekly":
		if string(id) != family || metadata.Category != WindowCategoryRestriction {
			return false
		}
		return metadata.Applicability.Kind == ApplicabilityUnknown || metadata.Applicability.Kind == ApplicabilityAccount
	case "acu":
		return string(id) == "acu" && metadata.Category == WindowCategoryAllowance && metadata.Applicability.Kind == ApplicabilityUnknown
	case "prompt_credits", "flow_credits", "flex_credits":
		return string(id) == family && metadata.Category == WindowCategoryBalance && metadata.Applicability.Kind == ApplicabilityUnknown
	default:
		return false
	}
}

func devinSourceFamily(source string) string {
	switch source {
	case "userStatus.planStatus.dailyQuotaRemainingPercent", "userStatus.planStatus.dailyQuotaResetAtUnix":
		return "daily"
	case "userStatus.planStatus.weeklyQuotaRemainingPercent", "userStatus.planStatus.weeklyQuotaResetAtUnix":
		return "weekly"
	case "userStatus.planStatus.acuConsumed", "userStatus.planStatus.acuLimit", "userStatus.planStatus.planStart", "userStatus.planStatus.planEnd":
		return "acu"
	}
	for _, family := range []string{"prompt_credits", "flow_credits", "flex_credits"} {
		name := strings.ToUpper(family[:1]) + family[1:]
		name = strings.ReplaceAll(name, "_credits", "Credits")
		if source == "userStatus.planStatus.used"+name || source == "userStatus.planStatus.available"+name || source == "planInfo.monthly"+name || source == "userStatus.planStatus.planInfo.monthly"+name {
			return family
		}
	}
	return ""
}
