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

func readWindowMetadataSidecar(snapshotPath string, value record) []storedWindowMetadata {
	if value.Generation == "" || value.Observation == nil || len(value.Observation.Windows) == 0 {
		return nil
	}
	path := windowMetadataSidecarPath(snapshotPath)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxRecordBytes || info.Mode().Perm()&0o077 != 0 {
		return nil
	}
	file, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxRecordBytes+1))
	if err != nil || len(data) > maxRecordBytes {
		return nil
	}
	var sidecar windowMetadataSidecar
	if err := json.Unmarshal(data, &sidecar, json.RejectUnknownMembers(true), json.WithUnmarshalers(durationUnmarshalers)); err != nil {
		return nil
	}
	observation := value.Observation
	bound := sidecar.SchemaVersion == recordVersion && sidecar.BindingHash == value.BindingHash && sidecar.Generation == value.Generation && sidecar.Provider == observation.Provider && sidecar.ObservedAt.Equal(observation.ObservedAt) && sidecar.WindowCount == len(observation.Windows)
	if !bound || len(sidecar.Windows) != len(observation.Windows) {
		return nil
	}
	ids := make(map[evidence.WindowID]struct{}, len(observation.Windows))
	for _, window := range observation.Windows {
		ids[window.ID] = struct{}{}
	}
	seen := make(map[evidence.WindowID]struct{}, len(sidecar.Windows))
	for _, item := range sidecar.Windows {
		if item.ID == "" || !validStoredWindowMetadata(observation.Provider, item) {
			return nil
		}
		if _, exists := ids[item.ID]; !exists {
			return nil
		}
		if _, duplicate := seen[item.ID]; duplicate {
			return nil
		}
		seen[item.ID] = struct{}{}
		jointlySeen := make(map[evidence.WindowID]struct{}, len(item.Pool.JointlyLimits))
		for _, jointly := range item.Pool.JointlyLimits {
			if _, exists := ids[jointly]; !exists {
				return nil
			}
			if _, duplicate := jointlySeen[jointly]; duplicate {
				return nil
			}
			jointlySeen[jointly] = struct{}{}
		}
	}
	return sidecar.Windows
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
	}
	data, err := json.Marshal(sidecar, json.Deterministic(true), json.WithMarshalers(durationMarshalers))
	if err != nil {
		return err
	}
	return writeAtomic0600(path, data, "window metadata sidecar")
}

func restoreWindowMetadata(observation *evidence.Observation, metadata []storedWindowMetadata) {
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
