package cli

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/douglasjarquin/remainder/internal/cache"
	"github.com/douglasjarquin/remainder/internal/evidence"
	"github.com/spf13/cobra"
)

func runReport(cmd *cobra.Command, adapter Adapter, opts options, now func() time.Time) error {
	if _, ok := adapter.(allAdapter); opts.all && ok {
		return runAllReport(cmd, adapter, opts, now)
	}
	request := evidence.Request{Provider: opts.provider, Profile: opts.profile, Window: opts.window, Scope: opts.scope, Account: opts.account, Freshness: opts.freshness, All: opts.all}
	detail := observeDetailed(cmd, adapter, request, opts.cachePolicy, opts.cacheSet)
	if opts.format == formatJSONV2 {
		if canceled := cmd.Context().Err(); canceled != nil {
			detail.err = canceled
		}
	}
	diagnostics := diagnosticsForDetail(request, detail)
	evaluatedAt := now()
	if detail.err != nil {
		observations, outcome := canceledObservations(detail, opts, evaluatedAt)
		if len(observations) != 0 {
			diagnostics = append(diagnostics, observationFailureDiagnostics(observations[0])...)
		}
		return writeV2Failure(detail.err, cmd.OutOrStdout(), opts, observations, diagnostics, outcome)
	}
	observation := detail.observation
	if observation.Outcome == evidence.OutcomeUnavailable {
		diagnostics = append(diagnostics, diagnosticForError(request, ErrUnavailable, cache.Result{}))
		return writeV2Failure(ErrUnavailable, cmd.OutOrStdout(), opts, nil, diagnostics, evidence.OutcomeUnavailable)
	}
	observation, err := selectReportObservation(observation, opts, evaluatedAt)
	if err != nil {
		diagnostics = append(diagnostics, diagnosticForError(request, err, cache.Result{}))
		return writeV2Failure(err, cmd.OutOrStdout(), opts, nil, diagnostics, evidence.OutcomeUnavailable)
	}
	diagnostics = append(diagnostics, observationFailureDiagnostics(observation)...)
	if opts.format == formatJSONV2 {
		if err := writeResultV2(cmd.OutOrStdout(), []evidence.Observation{observation}, diagnostics, observation.Outcome); err != nil {
			return err
		}
		return partialError(observation)
	}
	switch opts.format {
	case "json":
		output, err := evidence.RenderJSON(observation)
		if err != nil {
			return err
		}
		if _, err := cmd.OutOrStdout().Write(append(output, '\n')); err != nil {
			return fmt.Errorf("write JSON: %w", err)
		}
	case "toon":
		output, err := evidence.RenderTOON(observation)
		if err != nil {
			return err
		}
		if _, err := cmd.OutOrStdout().Write(append(output, '\n')); err != nil {
			return fmt.Errorf("write TOON: %w", err)
		}
	default:
		output, err := evidence.RenderCompact(observation, evaluatedAt)
		if err != nil {
			return err
		}
		if _, err := fmt.Fprintln(cmd.OutOrStdout(), output); err != nil {
			return fmt.Errorf("write compact output: %w", err)
		}
	}
	return partialError(observation)
}

func selectReportObservation(observation evidence.Observation, opts options, evaluatedAt time.Time) (evidence.Observation, error) {
	if opts.freshness == evidence.FreshOnly && observation.Freshness != evidence.FreshFresh {
		return evidence.Observation{}, evidence.ErrStale
	}
	observation = evidence.WithPace(observation, evaluatedAt)
	return observation.ForRequest(evidence.Request{Provider: opts.provider, Profile: opts.profile, Window: opts.window, Scope: opts.scope, Account: opts.account, All: opts.all})
}

func canceledObservations(detail observationDetail, opts options, evaluatedAt time.Time) ([]evidence.Observation, evidence.Outcome) {
	if !errors.Is(detail.err, context.Canceled) {
		return nil, evidence.OutcomeUnavailable
	}
	outcome := detail.observation.Outcome
	if outcome != evidence.OutcomeComplete && outcome != evidence.OutcomePartial {
		return nil, evidence.OutcomeUnavailable
	}
	observation, err := selectReportObservation(detail.observation, opts, evaluatedAt)
	if err != nil {
		return nil, evidence.OutcomeUnavailable
	}
	return []evidence.Observation{observation}, outcome
}

func partialError(observation evidence.Observation) error {
	if observation.Outcome == evidence.OutcomePartial {
		return ErrPartial
	}
	return nil
}
