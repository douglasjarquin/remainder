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
	if metadata.Pool.Status != PoolStatusUnknown || metadata.Pool.ID != "" || len(metadata.Pool.JointlyLimits) != 0 {
		return false
	}
	if provider == "codex" && !validCodexProviderIdentifiers(metadata) {
		return false
	}
	if provider == "grok" && !validGrokProviderIdentifier(id, metadata.ProviderIdentifier) {
		return false
	}
	if len(metadata.SourceIdentifiers) == 0 {
		return metadata.Applicability.Kind == ApplicabilityUnknown && metadata.Applicability.Subject == "" && validEmptySourceWindowCategory(provider, id, metadata.Category)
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

func validEmptySourceWindowCategory(provider Provider, id WindowID, category WindowCategory) bool {
	switch provider {
	case "codex":
		if string(id) == "credits" {
			return category == WindowCategoryBalance
		}
		return category == WindowCategoryRestriction
	case "grok":
		switch {
		case string(id) == "prepaid":
			return category == WindowCategoryBalance
		case string(id) == "credits" || strings.HasPrefix(string(id), "product:"):
			return category == WindowCategoryRestriction
		default:
			return category == WindowCategoryUnknown
		}
	case "devin":
		switch string(id) {
		case "daily", "weekly":
			return category == WindowCategoryRestriction
		case "acu":
			return category == WindowCategoryAllowance
		case "prompt_credits", "flow_credits", "flex_credits":
			return category == WindowCategoryBalance
		default:
			return category == WindowCategoryUnknown
		}
	default:
		return category == WindowCategoryUnknown
	}
}

func validCodexProviderIdentifiers(metadata *WindowMetadata) bool {
	seen := make(map[string]bool, len(metadata.ProviderIdentifiers))
	meteredFeature := ""
	limitName := ""
	for _, identifier := range metadata.ProviderIdentifiers {
		switch identifier.Field {
		case "metered_feature":
			meteredFeature = identifier.Value
		case "limit_name":
			limitName = identifier.Value
		default:
			return false
		}
		if seen[identifier.Field] {
			return false
		}
		seen[identifier.Field] = true
	}
	winning := meteredFeature
	if winning == "" {
		winning = limitName
	}
	return metadata.ProviderIdentifier == "" || winning == "" || metadata.ProviderIdentifier == winning
}

func validCodexMetadata(id WindowID, metadata *WindowMetadata) bool {
	if !validCodexProviderIdentifiers(metadata) {
		return false
	}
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
		baseWindow := string(id) != "credits" && !strings.HasPrefix(string(id), "model_") && !strings.HasPrefix(string(id), "code_review_")
		return baseWindow && metadata.Category == WindowCategoryRestriction && metadata.Applicability.Kind == ApplicabilityUnknown
	case "code_review":
		if !strings.HasPrefix(string(id), "code_review_") || metadata.Category != WindowCategoryRestriction {
			return false
		}
		if metadata.Applicability.Kind == ApplicabilityUnknown {
			return true
		}
		return metadata.Applicability.Kind == ApplicabilityFeature && metadata.Applicability.Subject == "code_review"
	default:
		return false
	}
}

func validGrokProviderIdentifier(id WindowID, providerIdentifier string) bool {
	kind, _, product := grokProductKind(id)
	if product {
		return providerIdentifier == "" || providerIdentifier == kind
	}
	return providerIdentifier == ""
}

func validGrokMetadata(id WindowID, metadata *WindowMetadata) bool {
	if len(metadata.SourceIdentifiers) != 1 {
		return false
	}
	switch metadata.SourceIdentifiers[0] {
	case "GetGrokCreditsConfigResponse.credits_config.field_1":
		return string(id) == "credits" && metadata.ProviderIdentifier == "" && metadata.Category == WindowCategoryRestriction && metadata.Applicability.Kind == ApplicabilityUnknown
	case "GetGrokCreditsConfigResponse.credits_config.field_12":
		return string(id) == "prepaid" && metadata.ProviderIdentifier == "" && metadata.Category == WindowCategoryBalance && metadata.Applicability.Kind == ApplicabilityUnknown
	case "GetGrokCreditsConfigResponse.credits_config.field_7":
		kind, unspecified, ok := grokProductKind(id)
		if !ok || metadata.Category != WindowCategoryRestriction {
			return false
		}
		if metadata.ProviderIdentifier != "" && metadata.ProviderIdentifier != kind {
			return false
		}
		switch metadata.Applicability.Kind {
		case ApplicabilityUnknown:
			return true
		case ApplicabilityProduct:
			return !unspecified && metadata.ProviderIdentifier != "" && metadata.ProviderIdentifier == kind && metadata.Applicability.Subject == kind
		default:
			return false
		}
	default:
		return metadata.Applicability.Kind == ApplicabilityUnknown
	}
}

func grokProductKind(id WindowID) (string, bool, bool) {
	if !strings.HasPrefix(string(id), "product:") {
		return "", false, false
	}
	name := strings.TrimPrefix(string(id), "product:")
	products := map[string]string{"api": "1", "grok_build": "2", "grok_plugins": "3", "chat": "4", "imagine": "5", "voice": "6"}
	if kind, ok := products[name]; ok {
		return kind, false, true
	}
	if name == "unspecified" {
		return "0", true, true
	}
	if strings.HasPrefix(name, "unknown_") {
		kind := strings.TrimPrefix(name, "unknown_")
		if kind != "" {
			valid := true
			for _, r := range kind {
				valid = valid && r >= '0' && r <= '9'
			}
			if valid {
				return kind, true, true
			}
		}
	}
	return "", false, false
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
