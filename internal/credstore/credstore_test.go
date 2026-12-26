package credstore

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/zalando/go-keyring"
)

type fakeKeyring struct {
	items   map[string]string
	getErr  error
	setErr  error
	gets    int
	sets    int
	deletes int
}

func newFakeKeyring() *fakeKeyring {
	return &fakeKeyring{items: map[string]string{}}
}

func (f *fakeKeyring) key(service, user string) string {
	return service + "\x00" + user
}

func (f *fakeKeyring) Get(service, user string) (string, error) {
	f.gets++
	if f.getErr != nil {
		return "", f.getErr
	}
	value, ok := f.items[f.key(service, user)]
	if !ok {
		return "", keyring.ErrNotFound
	}
	return value, nil
}

func (f *fakeKeyring) Set(service, user, secret string) error {
	f.sets++
	if f.setErr != nil {
		return f.setErr
	}
	f.items[f.key(service, user)] = secret
	return nil
}

func (f *fakeKeyring) Delete(service, user string) error {
	f.deletes++
	for key := range f.items {
		if strings.HasPrefix(key, f.key(service, user)) {
			delete(f.items, key)
		}
	}
	return nil
}

func sampleCredentials() Credentials {
	return Credentials{
		SessionID:            "session-1",
		AccessToken:          "jgi_cli_at_example-access",
		RefreshToken:         "jgi_cli_rt_example-refresh",
		TokenType:            "Bearer",
		AccessTokenExpiresAt: time.Date(2026, 12, 1, 10, 15, 0, 0, time.UTC),
	}
}

func TestFileStoreRoundTripWithUserOnlyPermissions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "jitguard-cli", "credentials.json")
	store, err := NewFileStore(path)
	if err != nil {
		t.Fatalf("NewFileStore() error = %v", err)
	}

	if err := store.Save(t.Context(), sampleCredentials()); err != nil {
		t.Fatalf("Save() error = %v", err)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat(%s) error = %v", path, err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("credentials file mode = %o, want 600", got)
	}
	dirInfo, err := os.Stat(filepath.Dir(path))
	if err != nil {
		t.Fatalf("Stat(dir) error = %v", err)
	}
	if got := dirInfo.Mode().Perm(); got != 0o700 {
		t.Fatalf("credentials directory mode = %o, want 700", got)
	}

	loaded, err := store.Load(t.Context())
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if !reflect.DeepEqual(loaded, sampleCredentials()) {
		t.Fatalf("Load() = %+v, want %+v", loaded, sampleCredentials())
	}

	updated := sampleCredentials()
	updated.AccessToken = "jgi_cli_at_rotated"
	if err := store.Save(t.Context(), updated); err != nil {
		t.Fatalf("second Save() error = %v", err)
	}
	loaded, err = store.Load(t.Context())
	if err != nil {
		t.Fatalf("Load() after update error = %v", err)
	}
	if loaded.AccessToken != updated.AccessToken {
		t.Fatalf("Load() access token = %q, want rotated token", loaded.AccessToken)
	}

	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatalf("ReadDir() error = %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != "credentials.json" {
		t.Fatalf("credentials directory entries = %v, want only credentials.json", entries)
	}

	if err := store.Delete(t.Context()); err != nil {
		t.Fatalf("Delete() error = %v", err)
	}
	if _, err := store.Load(t.Context()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Load() after Delete() error = %v, want ErrNotFound", err)
	}
	if err := store.Delete(t.Context()); err != nil {
		t.Fatalf("second Delete() error = %v, want nil", err)
	}
}

func TestFileStoreRejectsCorruptCredentials(t *testing.T) {
	path := filepath.Join(t.TempDir(), "credentials.json")
	store, err := NewFileStore(path)
	if err != nil {
		t.Fatalf("NewFileStore() error = %v", err)
	}
	if err := os.WriteFile(path, []byte("{not-json"), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	if _, err := store.Load(t.Context()); err == nil || errors.Is(err, ErrNotFound) {
		t.Fatalf("Load() error = %v, want a corrupt-credentials error", err)
	}
}

func TestKeyringStoreRoundTripUsesKeyringSecret(t *testing.T) {
	ring := newFakeKeyring()
	store := NewKeyringStore(ring, ServiceName, AccountName)

	if err := store.Save(t.Context(), sampleCredentials()); err != nil {
		t.Fatalf("Save() error = %v", err)
	}
	raw, ok := ring.items[ring.key(ServiceName, AccountName)]
	if !ok {
		t.Fatal("Save() did not write a secret to the keyring")
	}
	var stored map[string]any
	if err := json.Unmarshal([]byte(raw), &stored); err != nil {
		t.Fatalf("keyring secret is not JSON: %v", err)
	}

	loaded, err := store.Load(t.Context())
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if !reflect.DeepEqual(loaded, sampleCredentials()) {
		t.Fatalf("Load() = %+v, want %+v", loaded, sampleCredentials())
	}

	if err := store.Delete(t.Context()); err != nil {
		t.Fatalf("Delete() error = %v", err)
	}
	if _, err := store.Load(t.Context()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Load() after Delete() error = %v, want ErrNotFound", err)
	}
	if err := store.Delete(t.Context()); err != nil {
		t.Fatalf("Delete() when already absent error = %v, want nil", err)
	}
}

func TestOpenWithUsesKeyringWhenAvailable(t *testing.T) {
	ring := newFakeKeyring()
	path := filepath.Join(t.TempDir(), "jitguard-cli", "credentials.json")
	var warnings []string
	store, err := OpenWith(func(message string) { warnings = append(warnings, message) }, ring, path)
	if err != nil {
		t.Fatalf("OpenWith() error = %v", err)
	}
	if len(warnings) != 0 {
		t.Fatalf("OpenWith() warnings = %v, want none", warnings)
	}
	if err := store.Save(t.Context(), sampleCredentials()); err != nil {
		t.Fatalf("Save() error = %v", err)
	}
	if len(ring.items) != 1 {
		t.Fatalf("keyring items = %d, want 1", len(ring.items))
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("credentials file exists when keyring is available: %v", err)
	}
}

func TestOpenWithFallsBackToUserOnlyFileAndWarns(t *testing.T) {
	ring := newFakeKeyring()
	ring.getErr = errors.New("secret service is unavailable: no session bus")
	path := filepath.Join(t.TempDir(), "jitguard-cli", "credentials.json")
	var warnings []string
	store, err := OpenWith(func(message string) { warnings = append(warnings, message) }, ring, path)
	if err != nil {
		t.Fatalf("OpenWith() error = %v", err)
	}
	if len(warnings) != 1 {
		t.Fatalf("OpenWith() warnings = %v, want exactly one fallback warning", warnings)
	}
	if !strings.Contains(warnings[0], "OS keychain") || !strings.Contains(warnings[0], path) || !strings.Contains(warnings[0], "user-only permissions") {
		t.Fatalf("fallback warning = %q, want keychain reason, path and permissions note", warnings[0])
	}
	if err := store.Save(t.Context(), sampleCredentials()); err != nil {
		t.Fatalf("Save() error = %v", err)
	}
	if ring.sets != 0 {
		t.Fatalf("keyring Set() calls = %d, want 0 after fallback", ring.sets)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat(%s) error = %v", path, err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("fallback credentials file mode = %o, want 600", got)
	}
	loaded, err := store.Load(t.Context())
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if !reflect.DeepEqual(loaded, sampleCredentials()) {
		t.Fatalf("Load() = %+v, want %+v", loaded, sampleCredentials())
	}
}
