package cli

import (
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/douglasjarquin/remainder/internal/cache"
	"github.com/douglasjarquin/remainder/internal/evidence"
)

const (
	formatJSONV2 = "json-v2"

	diagnosticQuotaCollectionFailure = "quota_collection_failure"
	diagnosticInvalidSelection       = "invalid_selection"
	diagnosticCancellation           = "cancellation"
	diagnosticCacheWarning           = "cache_warning"
	diagnosticUnknown                = "unknown"
)

type resultDiagnostic struct {
	Category        string            `json:"category"`
	Origin          string            `json:"origin"`
	Scope           string            `json:"scope,omitempty"`
	Provider        evidence.Provider `json:"provider,omitempty"`
	Profile         evidence.Profile  `json:"profile,omitempty"`
	FailureKind     string            `json:"failure_kind,omitempty"`
	RetryAt         *string           `json:"retry_at,omitempty"`
	ProviderRetryAt *string           `json:"provider_retry_at,omitempty"`
	Message         string            `json:"message"`
}

type resultSourceBinding struct {
	Status    string `json:"status"`
	Reference string `json:"reference,omitempty"`
}

type resultApplicability struct {
	Kind      evidence.ApplicabilityKind `json:"kind"`
	Subject   string                     `json:"subject,omitempty"`
	Execution string                     `json:"execution"`
}

type resultPool struct {
	Status        evidence.PoolStatus `json:"status"`
	ID            string              `json:"id,omitempty"`
	JointlyLimits []evidence.WindowID `json:"jointly_limits,omitempty"`
}

type resultWindowMetadata struct {
	SourceIdentifiers   []string                      `json:"source_identifiers,omitempty"`
	ProviderIdentifier  string                        `json:"provider_identifier,omitempty"`
	ProviderIdentifiers []evidence.ProviderIdentifier `json:"provider_identifiers,omitempty"`
	Category            evidence.WindowCategory       `json:"category"`
	Applicability       resultApplicability           `json:"applicability"`
	Pool                resultPool                    `json:"pool"`
}

type resultAvailabilityControls struct {
	SourceIdentifiers     []string              `json:"source_identifiers,omitempty"`
	Applicability         resultApplicability   `json:"applicability"`
	CreditsHasCredits     evidence.ControlState `json:"credits_has_credits"`
	CreditsUnlimited      evidence.ControlState `json:"credits_unlimited"`
	SpendControlReached   evidence.ControlState `json:"spend_control_reached"`
	RateLimitAllowed      evidence.ControlState `json:"rate_limit_allowed"`
	RateLimitLimitReached evidence.ControlState `json:"rate_limit_limit_reached"`
	RateLimitReachedType  string                `json:"rate_limit_reached_type,omitempty"`
	ExtraUsageEnabled     evidence.ControlState `json:"extra_usage_enabled"`
	SpendCapStatus        evidence.ControlState `json:"spend_cap_status"`
}

type resultObservationMetadata struct {
	Provider      evidence.Provider                          `json:"provider"`
	Profile       evidence.Profile                           `json:"profile"`
	ObservedAt    string                                     `json:"observed_at"`
	SourceBinding resultSourceBinding                        `json:"source_binding"`
	Windows       map[evidence.WindowID]resultWindowMetadata `json:"windows"`
	Controls      *resultAvailabilityControls                `json:"availability_controls,omitempty"`
}

type resultEnvelopeV2 struct {
	SchemaVersion       string                      `json:"schema_version"`
	Outcome             evidence.Outcome            `json:"outcome"`
	Observations        []jsontext.Value            `json:"observations"`
	ObservationMetadata []resultObservationMetadata `json:"observation_metadata,omitempty"`
	Diagnostics         []resultDiagnostic          `json:"diagnostics"`
}

func resultMetadata(observations []evidence.Observation) []resultObservationMetadata {
	if len(observations) == 0 {
		return nil
	}
	metadata := make([]resultObservationMetadata, 0, len(observations))
	for _, observation := range observations {
		binding := resultSourceBinding{Status: "unknown"}
		if observation.SourceBinding.Reference != "" {
			binding = resultSourceBinding{Status: "established", Reference: observation.SourceBinding.Reference}
		}
		item := resultObservationMetadata{
			Provider:      observation.Provider,
			Profile:       observation.Profile,
			ObservedAt:    observation.ObservedAt.UTC().Format(time.RFC3339Nano),
			SourceBinding: binding,
			Windows:       make(map[evidence.WindowID]resultWindowMetadata, len(observation.Windows)),
		}
		for _, window := range observation.Windows {
			item.Windows[window.ID] = metadataForWindow(observation.Provider, window)
		}
		item.Controls = controlsForResult(observation)
		metadata = append(metadata, item)
	}
	return metadata
}

func metadataForWindow(provider evidence.Provider, window evidence.Window) resultWindowMetadata {
	result := resultWindowMetadata{
		Category:      evidence.WindowCategoryUnknown,
		Applicability: resultApplicability{Kind: evidence.ApplicabilityUnknown, Execution: "unknown"},
		Pool:          resultPool{Status: evidence.PoolStatusUnknown},
	}
	metadata := evidence.SanitizeWindowMetadataForSerialization(window.Metadata)
	if metadata == nil {
		return result
	}
	result.SourceIdentifiers = append(result.SourceIdentifiers, metadata.SourceIdentifiers...)
	result.ProviderIdentifier = metadata.ProviderIdentifier
	result.ProviderIdentifiers = append(result.ProviderIdentifiers, metadata.ProviderIdentifiers...)
	if validWindowCategory(metadata.Category) {
		result.Category = metadata.Category
	}
	if validApplicabilityKind(metadata.Applicability.Kind) {
		result.Applicability = resultApplicability{Kind: metadata.Applicability.Kind, Subject: metadata.Applicability.Subject, Execution: "unknown"}
		if result.Applicability.Kind == evidence.ApplicabilityUnknown || result.Applicability.Kind == evidence.ApplicabilityAccount {
			result.Applicability.Subject = ""
		}
		if result.Applicability.Kind != evidence.ApplicabilityUnknown && result.Applicability.Kind != evidence.ApplicabilityAccount && result.Applicability.Subject == "" {
			result.Applicability = resultApplicability{Kind: evidence.ApplicabilityUnknown, Execution: "unknown"}
		}
	}
	// No provider in the current supported slice supplies established-pool
	// evidence; refuse to render even an in-memory contradictory claim.
	if !evidence.WindowMetadataProvenanceValid(provider, window.ID, metadata) {
		result.SourceIdentifiers = nil
		result.ProviderIdentifier = ""
		result.ProviderIdentifiers = nil
		result.Category = evidence.WindowCategoryUnknown
		result.Applicability = resultApplicability{Kind: evidence.ApplicabilityUnknown, Execution: "unknown"}
		result.Pool = resultPool{Status: evidence.PoolStatusUnknown}
	}
	return result
}

func controlsForResult(observation evidence.Observation) *resultAvailabilityControls {
	if observation.Provider != "codex" {
		return nil
	}
	controls := observation.Controls
	if controls == nil || !controls.Valid() {
		controls = evidence.UnknownAvailabilityControls()
	}
	result := &resultAvailabilityControls{Applicability: resultApplicability{Kind: evidence.ApplicabilityUnknown, Execution: "unknown"}, CreditsHasCredits: controls.CreditsHasCredits, CreditsUnlimited: controls.CreditsUnlimited, SpendControlReached: controls.SpendControlReached, RateLimitAllowed: controls.RateLimitAllowed, RateLimitLimitReached: controls.RateLimitLimitReached, ExtraUsageEnabled: evidence.ControlUnknown, SpendCapStatus: evidence.ControlUnknown}
	if controls.CreditsHasCredits != evidence.ControlUnknown {
		result.SourceIdentifiers = append(result.SourceIdentifiers, "credits.has_credits")
	}
	if controls.CreditsUnlimited != evidence.ControlUnknown {
		result.SourceIdentifiers = append(result.SourceIdentifiers, "credits.unlimited")
	}
	if controls.SpendControlReached != evidence.ControlUnknown {
		result.SourceIdentifiers = append(result.SourceIdentifiers, "spend_control.reached")
	}
	if controls.RateLimitAllowed != evidence.ControlUnknown {
		result.SourceIdentifiers = append(result.SourceIdentifiers, "rate_limit.allowed")
	}
	if controls.RateLimitLimitReached != evidence.ControlUnknown {
		result.SourceIdentifiers = append(result.SourceIdentifiers, "rate_limit.limit_reached")
	}
	if controls.RateLimitReachedTypeSet {
		switch controls.RateLimitReachedType {
		case "rate_limit_reached", "workspace_owner_credits_depleted", "workspace_member_credits_depleted", "workspace_owner_usage_limit_reached", "workspace_member_usage_limit_reached":
			result.RateLimitReachedType = controls.RateLimitReachedType
			result.SourceIdentifiers = append(result.SourceIdentifiers, "rate_limit_reached_type.type")
		}
	}
	return result
}

func validWindowCategory(category evidence.WindowCategory) bool {
	switch category {
	case evidence.WindowCategoryRestriction, evidence.WindowCategoryBalance, evidence.WindowCategoryAllowance, evidence.WindowCategoryUsage, evidence.WindowCategoryUnknown:
		return true
	default:
		return false
	}
}

func validApplicabilityKind(kind evidence.ApplicabilityKind) bool {
	switch kind {
	case evidence.ApplicabilityAccount, evidence.ApplicabilityProduct, evidence.ApplicabilityFeature, evidence.ApplicabilityUnknown:
		return true
	default:
		return false
	}
}

func writeResultV2(writer io.Writer, observations []evidence.Observation, diagnostics []resultDiagnostic, outcome evidence.Outcome) error {
	encoded, err := renderResultV2(observations, diagnostics, outcome)
	if err != nil {
		return err
	}
	if _, err := writer.Write(append(encoded, '\n')); err != nil {
		return errors.New("unable to write output")
	}
	return nil
}

func renderResultV2(observations []evidence.Observation, diagnostics []resultDiagnostic, outcome evidence.Outcome) ([]byte, error) {
	raw := make([]jsontext.Value, 0, len(observations))
	for _, observation := range observations {
		encoded, err := evidence.RenderJSON(observation)
		if err != nil {
			return nil, err
		}
		raw = append(raw, jsontext.Value(encoded))
	}
	if diagnostics == nil {
		diagnostics = []resultDiagnostic{}
	}
	encoded, err := json.Marshal(resultEnvelopeV2{SchemaVersion: "v2", Outcome: outcome, Observations: raw, ObservationMetadata: resultMetadata(observations), Diagnostics: diagnostics}, json.Deterministic(true))
	if err != nil {
		return nil, fmt.Errorf("render JSON v2: %w", err)
	}
	return encoded, nil
}

func writeV2Failure(cmdErr error, writer io.Writer, opts options, observations []evidence.Observation, diagnostics []resultDiagnostic, outcome evidence.Outcome) error {
	if opts.format != formatJSONV2 {
		return cmdErr
	}
	if err := writeResultV2(writer, observations, diagnostics, outcome); err != nil {
		return err
	}
	return redactedV2Error{err: cmdErr, message: diagnosticContext(diagnostics)}
}

type redactedV2Error struct {
	err     error
	message string
}

func (e redactedV2Error) Error() string {
	return e.message
}

func (e redactedV2Error) Unwrap() error {
	return e.err
}

func diagnosticContext(diagnostics []resultDiagnostic) string {
	for _, diagnostic := range diagnostics {
		if diagnostic.Category != diagnosticCacheWarning {
			return diagnostic.Message
		}
	}
	return "unclassified failure"
}

type observationDetail struct {
	observation evidence.Observation
	result      cache.Result
	err         error
}

func diagnosticsForDetail(request evidence.Request, detail observationDetail) []resultDiagnostic {
	diagnostics := []resultDiagnostic{}
	if detail.err != nil {
		diagnostics = append(diagnostics, diagnosticForError(request, detail.err, detail.result))
		if errors.Is(detail.err, context.Canceled) && detail.result.CollectionError != nil && !errors.Is(detail.result.CollectionError, context.Canceled) {
			diagnostics = append(diagnostics, diagnosticForError(request, detail.result.CollectionError, detail.result))
		}
	} else if detail.result.CollectionError != nil {
		diagnostics = append(diagnostics, diagnosticForError(request, detail.result.CollectionError, detail.result))
	}
	if detail.result.Warning != "" {
		diagnostics = append(diagnostics, cacheWarningDiagnostic(request, detail.result.Warning))
	} else if detail.result.CacheError != nil {
		diagnostics = append(diagnostics, cacheWarningDiagnostic(request, cachePersistenceWarning(detail.result)))
	}
	return diagnostics
}

func cachePersistenceWarning(result cache.Result) cache.Warning {
	if result.FailureKind == cache.FailureTransient {
		return cache.WarningBackoffNotPersisted
	}
	return cache.WarningFailureStateNotPersisted
}

func cacheWarningDiagnostic(request evidence.Request, warning cache.Warning) resultDiagnostic {
	message := "cache warning"
	if warning == cache.WarningStorageUnavailable || warning == cache.WarningBackoffNotPersisted || warning == cache.WarningFailureStateNotPersisted {
		message = string(warning)
	}
	provider, profile := diagnosticSelector(request)
	return resultDiagnostic{Category: diagnosticCacheWarning, Origin: "cache", Scope: "storage", Provider: provider, Profile: profile, Message: message}
}

func diagnosticSelector(request evidence.Request) (evidence.Provider, evidence.Profile) {
	var provider evidence.Provider
	switch request.Provider {
	case "codex", "claude", "grok", "cursor", "devin", "antigravity":
		provider = request.Provider
	}
	var profile evidence.Profile
	if request.Profile == "default" {
		profile = request.Profile
	}
	return provider, profile
}

func observationFailureDiagnostics(observation evidence.Observation) []resultDiagnostic {
	diagnostics := make([]resultDiagnostic, 0, len(observation.Failures))
	for _, failure := range observation.Failures {
		diagnostic := resultDiagnostic{Category: diagnosticQuotaCollectionFailure, Origin: "provider", Scope: failure.Scope, Provider: observation.Provider, Profile: observation.Profile, Message: failure.Message}
		if failure.Cause != nil {
			kind, providerRetryAt := cache.Classify(failure.Cause)
			if kind != cache.FailureNone {
				diagnostic.FailureKind = string(kind)
			}
			if !providerRetryAt.IsZero() {
				diagnostic.ProviderRetryAt = formatDiagnosticTime(providerRetryAt)
			}
			if fetch, ok := errors.AsType[*cache.FetchError](failure.Cause); ok && kind == cache.FailureTransient && fetch.Detail == cache.FailureDetailRateLimited {
				diagnostic.FailureKind = fetch.Detail
			}
		}
		diagnostics = append(diagnostics, diagnostic)
	}
	return diagnostics
}

func diagnosticForError(request evidence.Request, err error, result cache.Result) resultDiagnostic {
	provider, profile := diagnosticSelector(request)
	diagnostic := resultDiagnostic{Category: diagnosticUnknown, Origin: "cli", Scope: "collection", Provider: provider, Profile: profile, Message: "unclassified failure"}
	switch {
	case errors.Is(err, context.Canceled):
		diagnostic.Category, diagnostic.Origin, diagnostic.Scope, diagnostic.Message = diagnosticCancellation, "cli", "operation", "operation canceled"
	case errors.Is(err, evidence.ErrWrongAccount):
		diagnostic.Category, diagnostic.Origin, diagnostic.Scope, diagnostic.Message = diagnosticInvalidSelection, "cli", "account", "quota account does not match"
	case errors.Is(err, evidence.ErrInvalidSelection), errors.Is(err, evidence.ErrNoMatch):
		diagnostic.Category, diagnostic.Origin, diagnostic.Scope, diagnostic.Message = diagnosticInvalidSelection, "cli", "selection", "requested quota evidence is unavailable"
	case errors.Is(err, cache.ErrBackoff):
		diagnostic.Category, diagnostic.Origin, diagnostic.Scope, diagnostic.Message = diagnosticQuotaCollectionFailure, "cache", "refresh", "cache refresh is temporarily backed off"
	case errors.Is(err, cache.ErrLockTimeout), errors.Is(err, context.DeadlineExceeded):
		diagnostic.Category, diagnostic.Origin, diagnostic.Scope, diagnostic.Message = diagnosticQuotaCollectionFailure, "provider", "collection", "quota collection timed out"
		if errors.Is(err, cache.ErrLockTimeout) {
			diagnostic.Origin, diagnostic.Scope = "cache", "refresh"
		}
	case errors.Is(err, cache.ErrUnavailable):
		diagnostic.Category, diagnostic.Origin, diagnostic.Scope, diagnostic.Message = diagnosticQuotaCollectionFailure, "cache", "cache", "cached quota evidence is unavailable"
	case errors.Is(err, evidence.ErrStale):
		diagnostic.Category, diagnostic.Origin, diagnostic.Scope, diagnostic.Message = diagnosticInvalidSelection, "cli", "freshness", "quota evidence is stale"
	case errors.Is(err, ErrUnavailable) && request.Provider == "":
		diagnostic.Category, diagnostic.Origin, diagnostic.Scope, diagnostic.Message = diagnosticInvalidSelection, "cli", "selection", ErrUnavailable.Error()
	case errors.Is(err, evidence.ErrProviderUnavailable), errors.Is(err, ErrUnavailable):
		diagnostic.Category, diagnostic.Origin, diagnostic.Scope, diagnostic.Message = diagnosticQuotaCollectionFailure, "provider", "collection", "quota is unavailable"
	}
	if diagnosticCarriesRetry(err, diagnostic) {
		if result.RetryAt != nil {
			diagnostic.RetryAt = formatDiagnosticTime(*result.RetryAt)
		} else if backoff, ok := errors.AsType[*cache.BackoffError](err); ok {
			diagnostic.RetryAt = formatDiagnosticTime(backoff.RetryAt)
		}
		if result.ProviderRetryAt != nil {
			diagnostic.ProviderRetryAt = formatDiagnosticTime(*result.ProviderRetryAt)
		} else if fetch, ok := errors.AsType[*cache.FetchError](err); ok && !fetch.RetryAt.IsZero() {
			diagnostic.ProviderRetryAt = formatDiagnosticTime(fetch.RetryAt)
		}
	}
	if diagnostic.Category == diagnosticQuotaCollectionFailure {
		kind := result.FailureKind
		if kind == cache.FailureNone {
			if fetch, ok := errors.AsType[*cache.FetchError](err); ok {
				kind = fetch.Kind
			}
		}
		if kind != cache.FailureNone {
			diagnostic.FailureKind = string(kind)
		}
		if fetch, ok := errors.AsType[*cache.FetchError](err); ok && kind == cache.FailureTransient && fetch.Detail == cache.FailureDetailRateLimited {
			diagnostic.FailureKind = fetch.Detail
		}
	}
	return diagnostic
}

func diagnosticCarriesRetry(err error, diagnostic resultDiagnostic) bool {
	if diagnostic.Category != diagnosticQuotaCollectionFailure {
		return false
	}
	if errors.Is(err, cache.ErrBackoff) {
		return true
	}
	if diagnostic.Origin != "provider" || diagnostic.Scope != "collection" {
		return false
	}
	return errors.Is(err, evidence.ErrProviderUnavailable) || errors.Is(err, context.DeadlineExceeded)
}

func formatDiagnosticTime(value time.Time) *string {
	formatted := value.UTC().Format(time.RFC3339Nano)
	return &formatted
}
