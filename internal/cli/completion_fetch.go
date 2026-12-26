package cli

import (
	"context"
	"io"
	"strings"
	"time"

	"github.com/JITGuard/jitguard-cli/internal/api"
	"github.com/JITGuard/jitguard-cli/internal/credstore"
)

const completionFetchTimeout = 2 * time.Second

// completionClientFactory builds an API client for one endpoint.
type completionClientFactory func(endpoint string) (*api.Client, error)

// completionCredentialsLoader opens the credential store without surfacing warnings.
type completionCredentialsLoader func() (credstore.Store, bool)

// completionOptionsLoader is the thin edge that fetches and caches request options.
type completionOptionsLoader struct {
	newClient completionClientFactory
	openStore completionCredentialsLoader
	now       func() time.Time
	cache     completionCache
	ttl       time.Duration
}

func (l completionOptionsLoader) load(ctx context.Context, endpoint string) []api.RequestOption {
	if strings.TrimSpace(endpoint) == "" || l.newClient == nil || l.openStore == nil || l.now == nil {
		return nil
	}
	client, err := l.newClient(endpoint)
	if err != nil {
		return nil
	}
	store, ok := l.openStore()
	if !ok || store == nil {
		return nil
	}
	baseURL := client.BaseURL()
	credentials, err := store.Load(ctx, baseURL)
	if err != nil || credentials.Endpoint != baseURL || credentials.SessionID == "" || credentials.AccessToken == "" {
		return nil
	}
	now := l.now().UTC()
	cacheContext := completionCacheContext{
		key: completionCacheKey{Endpoint: baseURL, Caller: credentials.SessionID},
		now: now,
		ttl: l.ttl,
	}
	if options, fresh := l.cache.read(cacheContext); fresh {
		return options
	}
	client.SetTokenSource(api.NewSessionSource(store, client))
	fetchCtx, cancel := context.WithTimeout(ctx, completionFetchTimeout)
	defer cancel()
	response, err := client.RequestOptions(fetchCtx)
	if err != nil || response == nil {
		return nil
	}
	_ = l.cache.write(cacheContext, response.Options)
	return response.Options
}

func (a *App) completionOptionsLoader() completionOptionsLoader {
	return completionOptionsLoader{
		newClient: func(endpoint string) (*api.Client, error) {
			return a.deps.NewAPIClient(api.Options{
				Endpoint:   endpoint,
				Version:    a.deps.Version,
				HTTPClient: a.deps.HTTPClient,
				Stderr:     io.Discard,
			})
		},
		openStore: func() (credstore.Store, bool) {
			if a.deps.Store != nil {
				return a.deps.Store, true
			}
			store, err := a.deps.OpenStore(func(string) {})
			if err != nil {
				return nil, false
			}
			return store, true
		},
		now:   a.deps.Now,
		cache: a.completionCache(),
		ttl:   a.completionCacheTTL(),
	}
}
