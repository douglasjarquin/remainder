package grok

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/douglasjarquin/remainder/internal/cache"
	"github.com/douglasjarquin/remainder/internal/evidence"
	"github.com/douglasjarquin/remainder/internal/filestat"
)

var sourceIdentity = evidence.SourceIdentity{Kind: "native_file_http", Name: "grok_auth_json"}

const (
	defaultEndpoint  = "https://grok.com/grok_api_v2.GrokBuildBilling/GetGrokCreditsConfig"
	defaultTimeout   = 15 * time.Second
	maxResponseBytes = 64 << 10
)

type Options struct {
	AuthFile string
	Client   *http.Client
	Endpoint string
	Timeout  time.Duration
	Now      func() time.Time
}

type Adapter struct {
	authFile string
	client   *http.Client
	endpoint string
	timeout  time.Duration
	now      func() time.Time
}

func Default() Adapter {
	return New(Options{})
}

func New(options Options) Adapter {
	client := options.Client
	if client == nil {
		client = &http.Client{}
	}
	clientCopy := *client
	clientCopy.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
	timeout := options.Timeout
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	now := options.Now
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	endpoint := options.Endpoint
	if endpoint == "" {
		endpoint = defaultEndpoint
	}
	return Adapter{authFile: options.AuthFile, client: &clientCopy, endpoint: endpoint, timeout: timeout, now: now}
}

func (a Adapter) CacheBinding(ctx context.Context, request evidence.Request) (cache.Binding, error) {
	if err := validateRequest(request); err != nil {
		return cache.Binding{}, err
	}
	if err := ctx.Err(); err != nil {
		return cache.Binding{}, err
	}
	path, err := resolveAuthFile(a.authFile)
	if err != nil {
		return cache.Binding{}, cache.FetchFailure(err)
	}
	file, info, err := openAuthFile(path)
	if err != nil {
		return cache.Binding{}, cache.FetchFailure(err)
	}
	defer file.Close()
	return fileBinding(path, info), nil
}

func fileBinding(path string, info os.FileInfo) cache.Binding {
	return cache.Binding{
		Provider:              "grok",
		Profile:               "default",
		ResponseBoundary:      "grok_credits_config",
		SourceKind:            sourceIdentity.Kind,
		SourceName:            sourceIdentity.Name,
		CredentialFingerprint: filestat.Fingerprint(path, info, ""),
		RevisionEvidence:      cache.RevisionEvidenceDistinct,
	}
}

func (a Adapter) Observe(ctx context.Context, request evidence.Request) (evidence.Observation, error) {
	observation, _, _, err := a.ObserveWithBinding(ctx, request)
	return observation, err
}

func (a Adapter) ObserveWithBinding(ctx context.Context, request evidence.Request) (evidence.Observation, cache.Binding, bool, error) {
	if err := validateRequest(request); err != nil {
		return evidence.Observation{}, cache.Binding{}, false, err
	}
	if err := ctx.Err(); err != nil {
		return evidence.Observation{}, cache.Binding{}, false, err
	}
	path, err := resolveAuthFile(a.authFile)
	if err != nil {
		return evidence.Observation{}, cache.Binding{}, false, cache.FetchFailure(err)
	}
	credential, err := readCredentials(path, a.now())
	if err != nil {
		return evidence.Observation{}, cache.Binding{}, false, cache.FetchFailure(err)
	}
	if request.Account != "" {
		return evidence.Observation{}, cache.Binding{}, false, fmt.Errorf("%w: Grok quota response cannot verify an account selector", evidence.ErrWrongAccount)
	}
	ctx, cancel := context.WithTimeout(ctx, a.timeout)
	defer cancel()
	observation, err := a.fetch(ctx, credential)
	if err != nil {
		return evidence.Observation{}, cache.Binding{}, false, cache.FetchFailure(err)
	}
	return observation, fileBinding(path, credential.fileInfo), true, nil
}

func validateRequest(request evidence.Request) error {
	if request.Provider != "grok" || request.Profile != "default" || request.All {
		return fmt.Errorf("%w: Grok native source requires --provider grok --profile default", evidence.ErrInvalidSelection)
	}
	return nil
}

func (a Adapter) fetch(ctx context.Context, credential credentials) (evidence.Observation, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, a.endpoint, bytes.NewReader([]byte{0, 0, 0, 0, 0}))
	if err != nil {
		return evidence.Observation{}, errors.New("Grok quota endpoint is invalid")
	}
	request.Header.Set("Authorization", "Bearer "+credential.token)
	request.Header.Set("Accept", "*/*")
	request.Header.Set("Content-Type", "application/grpc-web+proto")
	request.Header.Set("Origin", "https://grok.com")
	request.Header.Set("Referer", "https://grok.com/?_s=usage")
	request.Header.Set("X-Grpc-Web", "1")
	request.Header.Set("X-User-Agent", "connect-es/2.1.1")
	response, err := a.client.Do(request)
	if err != nil {
		return evidence.Observation{}, cache.RequestFailure(ctx, "Grok")
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		return evidence.Observation{}, errAuthorizationRejected()
	case http.StatusTooManyRequests:
		return evidence.Observation{}, &cache.FetchError{Kind: cache.FailureTransient, Detail: cache.FailureDetailRateLimited, RetryAt: cache.ParseRetryAfter(response.Header.Get("Retry-After"), a.now()), Err: errors.New("Grok quota endpoint is rate limited")}
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return evidence.Observation{}, &cache.FetchError{Kind: cache.FailureTransient, Err: fmt.Errorf("Grok quota endpoint returned HTTP %d", response.StatusCode)}
	}
	if err := grpcStatusError(response.Header.Get("Grpc-Status"), response.Header.Get("Grpc-Message")); err != nil {
		return evidence.Observation{}, err
	}
	body, err := readBounded(response)
	if err != nil {
		return evidence.Observation{}, err
	}
	if err := grpcStatusError(response.Trailer.Get("Grpc-Status"), response.Trailer.Get("Grpc-Message")); err != nil {
		return evidence.Observation{}, err
	}
	payload, err := decodeGRPCWeb(body)
	if err != nil {
		if _, ok := errors.AsType[*cache.FetchError](err); ok {
			return evidence.Observation{}, err
		}
		return evidence.Observation{}, &cache.FetchError{Kind: cache.FailureTransient, Err: errors.New("Grok quota response has invalid gRPC framing")}
	}
	observation, err := normalize(payload, a.now())
	if err != nil {
		return evidence.Observation{}, &cache.FetchError{Kind: cache.FailureTransient, Err: errors.New("Grok quota response has invalid protobuf")}
	}
	return observation, nil
}

func readBounded(response *http.Response) ([]byte, error) {
	if raw := response.Header.Get("Content-Length"); raw != "" {
		length, err := strconv.ParseUint(raw, 10, 64)
		if err != nil || length > maxResponseBytes {
			return nil, errors.New("Grok quota response is too large")
		}
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes+1))
	if err != nil {
		return nil, &cache.FetchError{Kind: cache.FailureTransient, Err: errors.New("Grok quota response could not be read")}
	}
	if len(body) > maxResponseBytes {
		return nil, errors.New("Grok quota response is too large")
	}
	return body, nil
}
