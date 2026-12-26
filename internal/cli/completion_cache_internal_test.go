package cli

import (
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/JITGuard/jitguard-cli/internal/api"
)

func TestCompletionCacheConcurrentWritesKeepEveryEntry(t *testing.T) {
	cache := completionCache{dir: filepath.Join(t.TempDir(), "completion-options")}
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	const workers = 16
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			ctx := completionCacheContext{
				key: completionCacheKey{
					Endpoint: fmt.Sprintf("https://endpoint-%d.example/api/v1/cli", i),
					Caller:   fmt.Sprintf("session-%d", i),
				},
				now: now,
				ttl: time.Minute,
			}
			options := []api.RequestOption{{
				AccountID:          fmt.Sprintf("%012d", i),
				AccountName:        fmt.Sprintf("account-%d", i),
				PermissionSetARN:   fmt.Sprintf("arn:aws:sso:::permissionSet/ssoins-test/ps-%d", i),
				PermissionSetName:  fmt.Sprintf("PermissionSet-%d", i),
				MaxDurationSeconds: 3600,
			}}
			if err := cache.write(ctx, options); err != nil {
				t.Errorf("cache.write(%d) error = %v", i, err)
			}
		}(i)
	}
	wg.Wait()

	for i := 0; i < workers; i++ {
		ctx := completionCacheContext{
			key: completionCacheKey{
				Endpoint: fmt.Sprintf("https://endpoint-%d.example/api/v1/cli", i),
				Caller:   fmt.Sprintf("session-%d", i),
			},
			now: now.Add(30 * time.Second),
			ttl: time.Minute,
		}
		options, fresh := cache.read(ctx)
		if !fresh {
			t.Fatalf("cache.read(%d) missed after concurrent writes", i)
		}
		if len(options) != 1 || options[0].AccountID != fmt.Sprintf("%012d", i) {
			t.Fatalf("cache.read(%d) options = %+v, want account %012d", i, options, i)
		}
	}
}
