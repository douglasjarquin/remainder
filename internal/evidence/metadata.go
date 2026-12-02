package evidence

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
