package cache

import (
	json "encoding/json/v2"
	"errors"
	"io"
	"os"
	"path/filepath"

	"github.com/douglasjarquin/remainder/internal/evidence"
)

const maxMetadataStringBytes = evidence.MaxSerializedMetadataStringBytes

func windowMetadataSidecarPath(snapshotPath string) string {
	return filepath.Join(filepath.Dir(snapshotPath), "window-metadata.json")
}

func hasWindowMetadata(observation *evidence.Observation) bool {
	if observation == nil {
		return false
	}
	for _, window := range observation.Windows {
		if window.Metadata != nil {
			return true
		}
	}
	return false
}

func windowMetadataForRecord(observation *evidence.Observation) []storedWindowMetadata {
	if observation == nil {
		return nil
	}
	metadata := make([]storedWindowMetadata, 0, len(observation.Windows))
	for _, window := range observation.Windows {
		item := storedWindowMetadata{ID: window.ID, Category: evidence.WindowCategoryUnknown, Applicability: evidence.WindowApplicability{Kind: evidence.ApplicabilityUnknown}, Pool: evidence.WindowPool{Status: evidence.PoolStatusUnknown}}
		if sanitized := evidence.SanitizeWindowMetadataForSerialization(window.Metadata); sanitized != nil {
			item.SourceIdentifiers = append([]string(nil), sanitized.SourceIdentifiers...)
			item.ProviderIdentifier = sanitized.ProviderIdentifier
			item.ProviderIdentifiers = append([]evidence.ProviderIdentifier(nil), sanitized.ProviderIdentifiers...)
			item.Category = sanitized.Category
			item.Applicability = sanitized.Applicability
			item.Pool = sanitized.Pool
			item.Pool.JointlyLimits = append([]evidence.WindowID(nil), sanitized.Pool.JointlyLimits...)
		}
		metadata = append(metadata, item)
	}
	return metadata
}

func validMetadataString(value string) bool {
	return len(value) <= maxMetadataStringBytes
}

func validStoredWindowMetadata(provider evidence.Provider, item storedWindowMetadata) bool {
	switch item.Category {
	case evidence.WindowCategoryRestriction, evidence.WindowCategoryBalance, evidence.WindowCategoryAllowance, evidence.WindowCategoryUsage, evidence.WindowCategoryUnknown:
	default:
		return false
	}
	switch item.Applicability.Kind {
	case evidence.ApplicabilityAccount, evidence.ApplicabilityProduct, evidence.ApplicabilityFeature, evidence.ApplicabilityUnknown:
	default:
		return false
	}
	if item.Applicability.Kind == evidence.ApplicabilityUnknown || item.Applicability.Kind == evidence.ApplicabilityAccount {
		if item.Applicability.Subject != "" {
			return false
		}
	} else if item.Applicability.Subject == "" {
		return false
	}
	if !validMetadataString(item.ProviderIdentifier) || !validMetadataString(item.Applicability.Subject) || !validMetadataString(item.Pool.ID) {
		return false
	}
	if len(item.SourceIdentifiers) > 8 {
		return false
	}
	for _, identifier := range item.SourceIdentifiers {
		if identifier == "" || !validMetadataString(identifier) {
			return false
		}
	}
	if len(item.ProviderIdentifiers) > 8 {
		return false
	}
	for _, identifier := range item.ProviderIdentifiers {
		if identifier.Field == "" || identifier.Value == "" || !validMetadataString(identifier.Field) || !validMetadataString(identifier.Value) {
			return false
		}
	}
	switch item.Pool.Status {
	case evidence.PoolStatusUnknown:
		if item.Pool.ID != "" || len(item.Pool.JointlyLimits) != 0 {
			return false
		}
	case evidence.PoolStatusEstablished:
		// No provider in the current supported slice supplies established-pool
		// evidence, so a sidecar cannot substantiate one.
		return false
	default:
		return false
	}
	metadata := &evidence.WindowMetadata{SourceIdentifiers: item.SourceIdentifiers, ProviderIdentifier: item.ProviderIdentifier, ProviderIdentifiers: item.ProviderIdentifiers, Category: item.Category, Applicability: item.Applicability, Pool: item.Pool}
	return evidence.WindowMetadataProvenanceValid(provider, item.ID, metadata)
}

func readWindowMetadataSidecar(snapshotPath string, value record) ([]storedWindowMetadata, *evidence.AvailabilityControls) {
	if value.Generation == "" || value.Observation == nil || len(value.Observation.Windows) == 0 {
		return nil, nil
	}
	path := windowMetadataSidecarPath(snapshotPath)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxRecordBytes || info.Mode().Perm()&0o077 != 0 {
		return nil, nil
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, nil
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxRecordBytes+1))
	if err != nil || len(data) > maxRecordBytes {
		return nil, nil
	}
	var sidecar windowMetadataSidecar
	if err := json.Unmarshal(data, &sidecar, json.RejectUnknownMembers(true), json.WithUnmarshalers(durationUnmarshalers)); err != nil {
		return nil, nil
	}
	observation := value.Observation
	bound := sidecar.SchemaVersion == recordVersion && sidecar.BindingHash == value.BindingHash && sidecar.Generation == value.Generation && sidecar.Provider == observation.Provider && sidecar.ObservedAt.Equal(observation.ObservedAt) && sidecar.WindowCount == len(observation.Windows)
	if !bound || len(sidecar.Windows) != len(observation.Windows) {
		return nil, nil
	}
	ids := make(map[evidence.WindowID]struct{}, len(observation.Windows))
	for _, window := range observation.Windows {
		ids[window.ID] = struct{}{}
	}
	seen := make(map[evidence.WindowID]struct{}, len(sidecar.Windows))
	for _, item := range sidecar.Windows {
		if item.ID == "" || !validStoredWindowMetadata(observation.Provider, item) {
			return nil, nil
		}
		if _, exists := ids[item.ID]; !exists {
			return nil, nil
		}
		if _, duplicate := seen[item.ID]; duplicate {
			return nil, nil
		}
		seen[item.ID] = struct{}{}
		jointlySeen := make(map[evidence.WindowID]struct{}, len(item.Pool.JointlyLimits))
		for _, jointly := range item.Pool.JointlyLimits {
			if _, exists := ids[jointly]; !exists {
				return nil, nil
			}
			if _, duplicate := jointlySeen[jointly]; duplicate {
				return nil, nil
			}
			jointlySeen[jointly] = struct{}{}
		}
	}
	if !validStoredAvailabilityControls(observation, sidecar.Controls) {
		return nil, nil
	}
	return sidecar.Windows, controlsFromStored(sidecar.Controls)
}

func writeWindowMetadataSidecar(snapshotPath string, value record) error {
	path := windowMetadataSidecarPath(snapshotPath)
	if !hasWindowMetadata(value.Observation) {
		err := os.Remove(path)
		if err == nil || errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	sidecar := windowMetadataSidecar{
		SchemaVersion: recordVersion,
		BindingHash:   value.BindingHash,
		Generation:    value.Generation,
		Provider:      value.Observation.Provider,
		ObservedAt:    value.Observation.ObservedAt,
		WindowCount:   len(value.Observation.Windows),
		Windows:       windowMetadataForRecord(value.Observation),
		Controls:      storedControls(value.Observation.Controls),
	}
	data, err := json.Marshal(sidecar, json.Deterministic(true), json.WithMarshalers(durationMarshalers))
	if err != nil {
		return err
	}
	return writeAtomic0600(path, data, "window metadata sidecar")
}

func storedControls(controls *evidence.AvailabilityControls) *storedAvailabilityControls {
	if controls == nil {
		return nil
	}
	result := &storedAvailabilityControls{CreditsHasCredits: controls.CreditsHasCredits, CreditsUnlimited: controls.CreditsUnlimited, SpendControlReached: controls.SpendControlReached, RateLimitAllowed: controls.RateLimitAllowed, RateLimitLimitReached: controls.RateLimitLimitReached, ExtraUsageEnabled: controls.ExtraUsageEnabled, SpendCapStatus: controls.SpendCapStatus}
	if controls.RateLimitReachedTypeSet {
		result.RateLimitReachedType = controls.RateLimitReachedType
	}
	return result
}

func controlsFromStored(stored *storedAvailabilityControls) *evidence.AvailabilityControls {
	if stored == nil {
		return nil
	}
	controls := &evidence.AvailabilityControls{CreditsHasCredits: stored.CreditsHasCredits, CreditsUnlimited: stored.CreditsUnlimited, SpendControlReached: stored.SpendControlReached, RateLimitAllowed: stored.RateLimitAllowed, RateLimitLimitReached: stored.RateLimitLimitReached, ExtraUsageEnabled: stored.ExtraUsageEnabled, SpendCapStatus: stored.SpendCapStatus, RateLimitReachedType: stored.RateLimitReachedType, RateLimitReachedTypeSet: stored.RateLimitReachedType != ""}
	return controls
}

func validStoredAvailabilityControls(observation *evidence.Observation, stored *storedAvailabilityControls) bool {
	if stored == nil {
		return true
	}
	if observation == nil || observation.Provider != "codex" {
		return false
	}
	controls := controlsFromStored(stored)
	if !controls.Valid() || controls.ExtraUsageEnabled != evidence.ControlUnknown || controls.SpendCapStatus != evidence.ControlUnknown {
		return false
	}
	switch stored.RateLimitReachedType {
	case "", "rate_limit_reached", "workspace_owner_credits_depleted", "workspace_member_credits_depleted", "workspace_owner_usage_limit_reached", "workspace_member_usage_limit_reached":
	default:
		return false
	}
	if stored.RateLimitAllowed == evidence.ControlTrue && stored.RateLimitLimitReached == evidence.ControlTrue {
		return false
	}
	if stored.RateLimitReachedType != "" && (stored.RateLimitLimitReached == evidence.ControlFalse || stored.RateLimitAllowed == evidence.ControlTrue) {
		return false
	}
	unlimitedSnapshot := snapshotHasUnlimitedCredits(observation)
	if stored.CreditsUnlimited == evidence.ControlTrue && !unlimitedSnapshot {
		return false
	}
	if stored.CreditsUnlimited == evidence.ControlFalse && unlimitedSnapshot {
		return false
	}
	return true
}

func snapshotHasUnlimitedCredits(observation *evidence.Observation) bool {
	for _, window := range observation.Windows {
		if window.ID != "credits" {
			continue
		}
		for _, limit := range window.Limits {
			if limit.Field == evidence.FieldRemaining && limit.Value.State == evidence.ValueUnlimited {
				return true
			}
		}
	}
	return false
}

func restoreWindowMetadata(observation *evidence.Observation, metadata []storedWindowMetadata, controls *evidence.AvailabilityControls) {
	if controls != nil {
		copy := *controls
		observation.Controls = &copy
	}
	if len(metadata) == 0 {
		return
	}
	byID := make(map[evidence.WindowID]storedWindowMetadata, len(metadata))
	for _, item := range metadata {
		byID[item.ID] = item
	}
	observation.Windows = append([]evidence.Window(nil), observation.Windows...)
	for index, window := range observation.Windows {
		item, exists := byID[window.ID]
		if !exists {
			continue
		}
		metadata := &evidence.WindowMetadata{
			SourceIdentifiers:   append([]string(nil), item.SourceIdentifiers...),
			ProviderIdentifier:  item.ProviderIdentifier,
			ProviderIdentifiers: append([]evidence.ProviderIdentifier(nil), item.ProviderIdentifiers...),
			Category:            item.Category,
			Applicability:       item.Applicability,
			Pool:                item.Pool,
		}
		metadata.Pool.JointlyLimits = append([]evidence.WindowID(nil), item.Pool.JointlyLimits...)
		observation.Windows[index].Metadata = metadata
	}
}
