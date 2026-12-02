package cache

import (
	"crypto/sha256"
	"encoding/hex"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/douglasjarquin/remainder/internal/evidence"
)

const maxRecordBytes = 4 << 20

var (
	durationMarshalers = json.MarshalFunc(func(duration time.Duration) ([]byte, error) {
		return []byte(strconv.FormatInt(int64(duration), 10)), nil
	})
	durationUnmarshalers = json.UnmarshalFunc(func(data []byte, duration *time.Duration) error {
		value, err := strconv.ParseInt(string(data), 10, 64)
		if err != nil {
			return err
		}
		*duration = time.Duration(value)
		return nil
	})
)

func bindingHash(binding Binding) string {
	value := fmt.Sprintf("%s\x00%s\x00%s\x00%s\x00%s\x00%s", binding.Provider, binding.Profile, binding.ResponseBoundary, binding.SourceKind, binding.SourceName, binding.CredentialFingerprint)
	return fmt.Sprintf("%x", sha256.Sum256([]byte(value)))
}

func ensureDirectory(path string) error {
	if err := os.MkdirAll(path, 0o700); err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("cache path is not a directory")
	}
	return os.Chmod(path, 0o700)
}

func readRecord(path, wantBinding string) loadedRecord {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return loadedRecord{state: recordMissing}
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxRecordBytes || info.Mode().Perm()&0o077 != 0 {
		return loadedRecord{state: recordUnavailable, err: err}
	}
	file, err := os.Open(path)
	if err != nil {
		return loadedRecord{state: recordUnavailable, err: err}
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxRecordBytes+1))
	if err != nil || len(data) > maxRecordBytes {
		return loadedRecord{state: recordCorrupt, err: err}
	}
	var envelope struct {
		SchemaVersion string `json:"schema_version"`
	}
	if err := json.Unmarshal(data, &envelope); err != nil {
		return loadedRecord{state: recordCorrupt, err: err}
	}
	if envelope.SchemaVersion != recordVersion {
		return loadedRecord{state: recordUnknown}
	}
	var value record
	if err := json.Unmarshal(data, &value, json.RejectUnknownMembers(true), json.WithUnmarshalers(durationUnmarshalers)); err != nil {
		return loadedRecord{state: recordCorrupt, err: err}
	}
	generation, generationErr := hex.DecodeString(value.Generation)
	hasObservation := value.Observation != nil
	validGeneration := hasObservation && generationErr == nil && len(generation) == 16 || !hasObservation && value.Generation == ""
	validObservation := !hasObservation || value.Observation.Validate() == nil
	validFailure := value.LastFailure == FailureNone || value.LastFailure == FailureTransient || value.LastFailure == FailurePermanent || value.LastFailure == FailureRevoked || value.LastFailure == FailureAccountMismatch
	validRevocation := !value.Revoked || value.LastFailure != FailureNone
	validAttempt := value.LastFailure == FailureNone && value.LastAttemptAt == nil && value.RetryAt == nil && !value.Revoked || value.LastFailure != FailureNone && value.LastAttemptAt != nil
	validRetry := value.RetryAt == nil || value.LastFailure == FailureTransient
	if value.BindingHash != wantBinding || !validGeneration || !validObservation || !validFailure || !validRevocation || !validAttempt || !validRetry {
		return loadedRecord{state: recordCorrupt}
	}
	windowMetadata, controls := readWindowMetadataSidecar(path, value)
	return loadedRecord{state: recordSupported, record: value, supplementalFailures: readSupplementalSidecar(path, value), windowMetadata: windowMetadata, controls: controls, sourceBindingVerified: readSourceBindingSidecar(path, value)}
}

func sourceBindingSidecarPath(snapshotPath string) string {
	return filepath.Join(filepath.Dir(snapshotPath), "source-binding.json")
}

func readSourceBindingSidecar(snapshotPath string, value record) bool {
	if value.Generation == "" || value.Observation == nil {
		return false
	}
	path := sourceBindingSidecarPath(snapshotPath)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxRecordBytes || info.Mode().Perm()&0o077 != 0 {
		return false
	}
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxRecordBytes+1))
	if err != nil || len(data) > maxRecordBytes {
		return false
	}
	var sidecar sourceBindingSidecar
	if err := json.Unmarshal(data, &sidecar, json.RejectUnknownMembers(true), json.WithUnmarshalers(durationUnmarshalers)); err != nil {
		return false
	}
	observation := value.Observation
	return sidecar.SchemaVersion == recordVersion && sidecar.BindingHash == value.BindingHash && sidecar.Generation == value.Generation && sidecar.Provider == observation.Provider && sidecar.Profile == observation.Profile && sidecar.ObservedAt.Equal(observation.ObservedAt)
}

func writeSourceBindingSidecar(snapshotPath string, value record, verified bool) error {
	path := sourceBindingSidecarPath(snapshotPath)
	if !verified || value.Observation == nil {
		err := os.Remove(path)
		if err == nil || errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	sidecar := sourceBindingSidecar{SchemaVersion: recordVersion, BindingHash: value.BindingHash, Generation: value.Generation, Provider: value.Observation.Provider, Profile: value.Observation.Profile, ObservedAt: value.Observation.ObservedAt}
	data, err := json.Marshal(sidecar, json.Deterministic(true), json.WithMarshalers(durationMarshalers))
	if err != nil {
		return err
	}
	return writeAtomic0600(path, data, "source binding sidecar")
}

func supplementalSidecarPath(snapshotPath string) string {
	return filepath.Join(filepath.Dir(snapshotPath), "supplemental-failures.json")
}

func readSupplementalSidecar(snapshotPath string, value record) []supplementalFailure {
	if value.Generation == "" || value.Observation == nil || len(value.Observation.Failures) == 0 {
		return nil
	}
	path := supplementalSidecarPath(snapshotPath)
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
	var sidecar supplementalSidecar
	if err := json.Unmarshal(data, &sidecar, json.RejectUnknownMembers(true), json.WithUnmarshalers(durationUnmarshalers)); err != nil {
		return nil
	}
	observation := value.Observation
	bound := sidecar.SchemaVersion == recordVersion && sidecar.BindingHash == value.BindingHash && sidecar.Generation == value.Generation && sidecar.Provider == observation.Provider && sidecar.ObservedAt.Equal(observation.ObservedAt) && sidecar.FailureCount == len(observation.Failures)
	if !bound || len(sidecar.Failures) == 0 || !validSupplementalFailures(observation, sidecar.Failures) {
		return nil
	}
	return sidecar.Failures
}

func validSupplementalFailures(observation *evidence.Observation, metadata []supplementalFailure) bool {
	if len(metadata) > len(observation.Failures) {
		return false
	}
	seen := make(map[int]struct{}, len(metadata))
	for _, item := range metadata {
		validKind := item.Kind == FailureTransient || item.Kind == FailurePermanent || item.Kind == FailureRevoked || item.Kind == FailureAccountMismatch
		validDetail := item.Detail == "" || (item.Kind == FailureTransient && item.Detail == FailureDetailRateLimited)
		validRetryAt := item.ProviderRetryAt == nil || !item.ProviderRetryAt.IsZero()
		if item.Scope == "" || item.Index == nil || !validKind || !validDetail || !validRetryAt {
			return false
		}
		index := *item.Index
		if index < 0 || index >= len(observation.Failures) || observation.Failures[index].Scope != item.Scope {
			return false
		}
		if _, duplicate := seen[index]; duplicate {
			return false
		}
		seen[index] = struct{}{}
	}
	return true
}

func writeRecord(path string, value record) error {
	data, err := json.Marshal(value, json.Deterministic(true), json.WithMarshalers(durationMarshalers))
	if err != nil {
		return fmt.Errorf("encode cache record: %w", err)
	}
	return writeAtomic0600(path, data, "cache snapshot")
}

func writeSupplementalSidecar(snapshotPath string, value record) error {
	path := supplementalSidecarPath(snapshotPath)
	metadata := supplementalFailureMetadata(value.Observation.Failures)
	if len(metadata) == 0 {
		err := os.Remove(path)
		if err == nil || errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	sidecar := supplementalSidecar{
		SchemaVersion: recordVersion,
		BindingHash:   value.BindingHash,
		Generation:    value.Generation,
		Provider:      value.Observation.Provider,
		ObservedAt:    value.Observation.ObservedAt,
		FailureCount:  len(value.Observation.Failures),
		Failures:      metadata,
	}
	data, err := json.Marshal(sidecar, json.Deterministic(true), json.WithMarshalers(durationMarshalers))
	if err != nil {
		return err
	}
	return writeAtomic0600(path, data, "supplemental failure sidecar")
}

func writeAtomic0600(path string, data []byte, label string) error {
	directory := filepath.Dir(path)
	temporary, err := os.CreateTemp(directory, ".atomic-")
	if err != nil {
		return fmt.Errorf("create %s: %w", label, err)
	}
	temporaryPath := temporary.Name()
	defer os.Remove(temporaryPath)
	if err := temporary.Chmod(0o600); err != nil {
		temporary.Close()
		return fmt.Errorf("secure %s: %w", label, err)
	}
	if _, err := temporary.Write(data); err != nil {
		temporary.Close()
		return fmt.Errorf("write %s: %w", label, err)
	}
	if err := temporary.Sync(); err != nil {
		temporary.Close()
		return fmt.Errorf("sync %s: %w", label, err)
	}
	if err := temporary.Close(); err != nil {
		return fmt.Errorf("close %s: %w", label, err)
	}
	if err := os.Rename(temporaryPath, path); err != nil {
		return fmt.Errorf("replace %s: %w", label, err)
	}
	directoryFile, err := os.Open(directory)
	if err != nil {
		return fmt.Errorf("open cache directory: %w", err)
	}
	defer directoryFile.Close()
	if err := directoryFile.Sync(); err != nil {
		return fmt.Errorf("sync cache directory: %w", err)
	}
	return nil
}
