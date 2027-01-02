package cli

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/douglasjarquin/remainder/internal/antigravity"
	"github.com/douglasjarquin/remainder/internal/cache"
	"github.com/douglasjarquin/remainder/internal/claude"
	"github.com/douglasjarquin/remainder/internal/codex"
	"github.com/douglasjarquin/remainder/internal/cursor"
	"github.com/douglasjarquin/remainder/internal/devin"
	"github.com/douglasjarquin/remainder/internal/evidence"
	"github.com/douglasjarquin/remainder/internal/grok"
	"github.com/spf13/cobra"
)

type runtimeAdapter struct {
	codex      nativeAdapter
	claude     nativeAdapter
	grok       nativeAdapter
	cursor     nativeAdapter
	devin      nativeAdapter
	newStore   func() (*cache.Store, error)
	allTimeout time.Duration
}

func defaultRuntimeAdapter() runtimeAdapter {
	return runtimeAdapter{codex: codex.Default(), claude: claude.Default(), grok: grok.Default(), cursor: cursor.Default(), devin: devin.Default(), newStore: func() (*cache.Store, error) { return cache.NewUserStore(cache.Options{}) }}
}

func authorizeKeychainPrompt(adapter Adapter, allowed bool) Adapter {
	if !allowed {
		return adapter
	}
	runtime, ok := adapter.(runtimeAdapter)
	if !ok {
		return adapter
	}
	if cursorAdapter, ok := runtime.cursor.(cursor.Adapter); ok {
		runtime.cursor = cursorAdapter.WithKeychainPrompt()
	}
	if claudeAdapter, ok := runtime.claude.(claude.Adapter); ok {
		runtime.claude = claudeAdapter.WithKeychainPrompt()
	}
	return runtime
}

func (a runtimeAdapter) Observe(ctx context.Context, request evidence.Request) (evidence.Observation, error) {
	if request.Provider == "" {
		return unavailableAdapter{}.Observe(ctx, request)
	}
	provider, err := a.provider(request)
	if err != nil {
		return evidence.Observation{}, err
	}
	return provider.Observe(ctx, request)
}

func (a runtimeAdapter) ObserveWithCache(ctx context.Context, request evidence.Request, policy cache.Policy) (cache.Result, error) {
	if request.Provider == "" {
		return cache.Result{}, ErrUnavailable
	}
	provider, err := a.provider(request)
	if err != nil {
		return cache.Result{}, err
	}
	binding, err := provider.CacheBinding(ctx, request)
	if err != nil {
		if errors.Is(err, evidence.ErrInvalidSelection) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return cache.Result{}, err
		}
		if policy.Mode == cache.ModeOnly {
			return cache.Result{}, cache.ErrUnavailable
		}
		observation, fetchErr := provider.Observe(ctx, request)
		return cache.Result{Observation: observation}, fetchErr
	}
	store, err := a.newStore()
	if err != nil {
		if policy.Mode == cache.ModeOnly {
			return cache.Result{}, cache.ErrUnavailable
		}
		observation, verified, fetchErr := observeAndVerifyBinding(ctx, provider, request, binding)
		if verified {
			if reference := cache.SourceBindingReference(binding); reference != "" {
				observation.SourceBinding = evidence.SourceBinding{Reference: reference}
			}
		}
		return cache.Result{Observation: observation, Warning: cache.WarningStorageUnavailable, CacheError: err}, fetchErr
	}
	freshBindingVerified := false
	result, err := store.Resolve(ctx, binding, request.Account, policy, func(fetchContext context.Context) cache.FetchResult {
		observation, verified, fetchErr := observeAndVerifyBinding(fetchContext, provider, request, binding)
		readTimeVerified := fetchErr == nil && verified && binding.RevisionEvidence == cache.RevisionEvidenceDistinct
		freshBindingVerified = readTimeVerified
		return cache.FetchResult{Observation: observation, Err: fetchErr, SkipPersist: fetchErr == nil && !verified, SourceBindingVerified: readTimeVerified}
	})
	if reference := cache.SourceBindingReference(binding); result.Observation.Provider != "" && ((result.FromCache && result.SourceBindingVerified) || freshBindingVerified) && reference != "" {
		result.Observation.SourceBinding = evidence.SourceBinding{Reference: reference}
	}
	return result, err
}

func observeAndVerifyBinding(ctx context.Context, provider nativeAdapter, request evidence.Request, binding cache.Binding) (evidence.Observation, bool, error) {
	if observer, ok := provider.(bindingObservingAdapter); ok {
		observation, actual, hasReceipt, err := observer.ObserveWithBinding(ctx, request)
		if err != nil || observation.Provider == "" {
			return observation, false, err
		}
		if binding.RevisionEvidence != cache.RevisionEvidenceDistinct {
			return observation, true, nil
		}
		return observation, hasReceipt && actual == binding, nil
	}
	observation, err := provider.Observe(ctx, request)
	if err != nil || observation.Provider == "" {
		return observation, false, err
	}
	if binding.RevisionEvidence != cache.RevisionEvidenceDistinct {
		return observation, true, nil
	}
	return observation, false, nil
}

type bindingObservingAdapter interface {
	ObserveWithBinding(context.Context, evidence.Request) (evidence.Observation, cache.Binding, bool, error)
}

type nativeAdapter interface {
	Observe(context.Context, evidence.Request) (evidence.Observation, error)
	CacheBinding(context.Context, evidence.Request) (cache.Binding, error)
}

func (a runtimeAdapter) provider(request evidence.Request) (nativeAdapter, error) {
	var provider nativeAdapter
	switch request.Provider {
	case "codex":
		provider = a.codex
	case "claude":
		provider = a.claude
	case "grok":
		provider = a.grok
	case "cursor":
		provider = a.cursor
	case "devin":
		provider = a.devin
	case antigravity.Provider:
		provider = antigravity.Adapter{}
	default:
		return nil, fmt.Errorf("%w: unsupported provider %q (supported: codex, claude, grok, cursor, devin, antigravity)", evidence.ErrInvalidSelection, request.Provider)
	}
	if provider == nil {
		return nil, ErrUnavailable
	}
	return provider, nil
}

type cacheAdapter interface {
	ObserveWithCache(context.Context, evidence.Request, cache.Policy) (cache.Result, error)
}

func observe(cmd *cobra.Command, adapter Adapter, request evidence.Request, policy cache.Policy, policySet bool) (evidence.Observation, error) {
	detail := observeDetailed(cmd, adapter, request, policy, policySet)
	return detail.observation, detail.err
}

func observeDetailed(cmd *cobra.Command, adapter Adapter, request evidence.Request, policy cache.Policy, policySet bool) observationDetail {
	if policy.Mode == cache.ModeOff {
		if _, ok := adapter.(cacheAdapter); !ok && policySet {
			return observationDetail{err: fmt.Errorf("%w: cache policy is unavailable for this adapter", ErrUsage)}
		}
		observation, err := adapter.Observe(cmd.Context(), request)
		return observationDetail{observation: observation, err: err}
	}
	cached, ok := adapter.(cacheAdapter)
	if !ok {
		if policySet {
			return observationDetail{err: fmt.Errorf("%w: cache policy is unavailable for this adapter", ErrUsage)}
		}
		observation, err := adapter.Observe(cmd.Context(), request)
		return observationDetail{observation: observation, err: err}
	}
	result, err := cached.ObserveWithCache(cmd.Context(), request, policy)
	detail := detailAfterCollection(cmd, observationDetail{observation: result.Observation, result: result, err: err})
	if cmd.Context().Err() != nil {
		return detail
	}
	if result.Warning != "" {
		fmt.Fprintf(cmd.ErrOrStderr(), "remainder: warning: %s\n", result.Warning)
	}
	return detail
}

func detailAfterCollection(cmd *cobra.Command, detail observationDetail) observationDetail {
	detail.err = errorAfterCollection(detail.err, cmd.Context().Err())
	return detail
}

func errorAfterCollection(err, canceled error) error {
	if canceled == nil {
		return err
	}
	if errors.Is(canceled, context.DeadlineExceeded) && errors.Is(err, cache.ErrLockTimeout) {
		return err
	}
	return canceled
}

func readCachePolicy(cmd *cobra.Command) (cache.Policy, error) {
	cacheMode, err := cmd.Flags().GetString("cache")
	if err != nil {
		return cache.Policy{}, fmt.Errorf("%w: cache: %v", ErrUsage, err)
	}
	maxAge, err := cmd.Flags().GetDuration("max-age")
	if err != nil {
		return cache.Policy{}, fmt.Errorf("%w: max-age: %v", ErrUsage, err)
	}
	refresh, err := cmd.Flags().GetBool("refresh")
	if err != nil {
		return cache.Policy{}, fmt.Errorf("%w: refresh: %v", ErrUsage, err)
	}
	staleOnError, err := cmd.Flags().GetBool("stale-on-error")
	if err != nil {
		return cache.Policy{}, fmt.Errorf("%w: stale-on-error: %v", ErrUsage, err)
	}
	policy := cache.Policy{Mode: cache.Mode(cacheMode), MaxAge: maxAge, Refresh: refresh, StaleOnError: staleOnError}
	if maxAge < 0 {
		return cache.Policy{}, fmt.Errorf("%w: max-age cannot be negative", ErrUsage)
	}
	if policy.Mode == cache.ModeOff {
		if cmd.Flags().Changed("max-age") || refresh || staleOnError {
			return cache.Policy{}, fmt.Errorf("%w: cache off cannot use max-age, refresh, or stale-on-error", ErrUsage)
		}
		policy.MaxAge = 0
	}
	if policy.Mode == cache.ModeOnly && (refresh || staleOnError) {
		return cache.Policy{}, fmt.Errorf("%w: cache only cannot use refresh or stale-on-error", ErrUsage)
	}
	if err := policy.Validate(); err != nil {
		return cache.Policy{}, fmt.Errorf("%w: unsupported cache policy %q", ErrUsage, cacheMode)
	}
	return policy, nil
}
