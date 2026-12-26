package cli

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/JITGuard/jitguard-cli/internal/api"
	"github.com/JITGuard/jitguard-cli/internal/credstore"
)

const (
	completionCacheVersion    = 1
	defaultCompletionCacheTTL = 60 * time.Second
)

// completionCacheKey scopes cached request options to one API endpoint and CLI session.
type completionCacheKey struct {
	Endpoint string `json:"endpoint"`
	Caller   string `json:"caller"`
}

// completionCacheContext carries the key, clock and lifetime for one cache operation.
type completionCacheContext struct {
	key completionCacheKey
	now time.Time
	ttl time.Duration
}

type completionCacheEntry struct {
	Version int `json:"version"`
	completionCacheKey
	FetchedAt time.Time           `json:"fetchedAt"`
	Options   []api.RequestOption `json:"options"`
}

// completionCache stores each endpoint/caller entry in its own user-only file.
type completionCache struct {
	dir string
}

func (c completionCache) enabled() bool {
	return strings.TrimSpace(c.dir) != ""
}

func (c completionCache) entryPath(key completionCacheKey) string {
	sum := sha256.Sum256([]byte(key.Endpoint + "\x00" + key.Caller))
	return filepath.Join(c.dir, hex.EncodeToString(sum[:])+".json")
}

func (c completionCache) read(ctx completionCacheContext) ([]api.RequestOption, bool) {
	if !c.enabled() || ctx.ttl <= 0 {
		return nil, false
	}
	data, err := os.ReadFile(c.entryPath(ctx.key))
	if err != nil {
		return nil, false
	}
	var entry completionCacheEntry
	if err := json.Unmarshal(data, &entry); err != nil {
		return nil, false
	}
	if entry.Version != completionCacheVersion ||
		entry.completionCacheKey != ctx.key ||
		entry.FetchedAt.IsZero() {
		return nil, false
	}
	age := ctx.now.Sub(entry.FetchedAt)
	if age < 0 || age >= ctx.ttl {
		return nil, false
	}
	options := append([]api.RequestOption(nil), entry.Options...)
	if options == nil {
		options = []api.RequestOption{}
	}
	return options, true
}

func (c completionCache) write(ctx completionCacheContext, options []api.RequestOption) error {
	if !c.enabled() {
		return nil
	}
	if options == nil {
		options = []api.RequestOption{}
	}
	entry := completionCacheEntry{
		Version:            completionCacheVersion,
		completionCacheKey: ctx.key,
		FetchedAt:          ctx.now.UTC(),
		Options:            options,
	}
	encoded, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	if err := credstore.EnsurePrivateDir(c.dir); err != nil {
		return err
	}
	return credstore.WritePrivateFile(c.entryPath(ctx.key), encoded)
}

func (a *App) completionCache() completionCache {
	if dir := strings.TrimSpace(a.deps.CompletionCacheDir); dir != "" {
		return completionCache{dir: dir}
	}
	base, err := os.UserCacheDir()
	if err != nil {
		return completionCache{}
	}
	return completionCache{dir: filepath.Join(base, "jitguard-cli", "completion-options")}
}

func (a *App) completionCacheTTL() time.Duration {
	if a.deps.CompletionCacheTTL > 0 {
		return a.deps.CompletionCacheTTL
	}
	return defaultCompletionCacheTTL
}
