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

const (
	prodEndpoint = "https://app.jitguard.com/api/v1/cli"
	devEndpoint  = "https://dev.app.jitguard.com/api/v1/cli"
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

func sampleCredentialsFor(endpoint string) Credentials {
	return Credentials{
		Endpoint:             endpoint,
		SessionID:            "session-1",
		AccessToken:          "jgi_cli_at_example-access",
		RefreshToken:         "jgi_cli_rt_example-refresh",
		TokenType:            "Bearer",
		AccessTokenExpiresAt: time.Date(2026, 12, 1, 10, 15, 0, 0, time.UTC),
	}
}

func sampleCredentials() Credentials {
	return sampleCredentialsFor(prodEndpoint)
}

func TestFileStoreRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "jitguard-cli", "credentials.json")
	store, err := NewFileStore(path)
	if err != nil {
		t.Fatalf("NewFileStore() error = %v", err)
	}
	if err := store.Save(t.Context(), sampleCredentials()); err != nil {
		t.Fatalf("Save() error = %v", err)
	}
	loaded, err := store.Load(t.Context(), prodEndpoint)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if !reflect.DeepEqual(loaded, sampleCredentials()) {
		t.Fatalf("Load() = %+v, want %+v", loaded, sampleCredentials())
	}
}

func TestFileStoreUsesUserOnlyPermissions(t *testing.T) {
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
}

func TestFileStoreOverwriteReplacesCredentials(t *testing.T) {
	path := filepath.Join(t.TempDir(), "jitguard-cli", "credentials.json")
	store, err := NewFileStore(path)
	if err != nil {
		t.Fatalf("NewFileStore() error = %v", err)
	}
	if err := store.Save(t.Context(), sampleCredentials()); err != nil {
		t.Fatalf("first Save() error = %v", err)
	}
	updated := sampleCredentials()
	updated.AccessToken = "jgi_cli_at_rotated"
	if err := store.Save(t.Context(), updated); err != nil {
		t.Fatalf("second Save() error = %v", err)
	}
	loaded, err := store.Load(t.Context(), prodEndpoint)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if !reflect.DeepEqual(loaded, updated) {
		t.Fatalf("Load() = %+v, want %+v", loaded, updated)
	}
}

func TestFileStoreLeavesNoTemporaryFiles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "jitguard-cli", "credentials.json")
	store, err := NewFileStore(path)
	if err != nil {
		t.Fatalf("NewFileStore() error = %v", err)
	}
	if err := store.Save(t.Context(), sampleCredentials()); err != nil {
		t.Fatalf("Save() error = %v", err)
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatalf("ReadDir() error = %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != "credentials.json" {
		t.Fatalf("credentials directory entries = %v, want only credentials.json", entries)
	}
}

func TestFileStoreDeleteRemovesCredentialsAndIsIdempotent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "jitguard-cli", "credentials.json")
	store, err := NewFileStore(path)
	if err != nil {
		t.Fatalf("NewFileStore() error = %v", err)
	}
	if err := store.Save(t.Context(), sampleCredentials()); err != nil {
		t.Fatalf("Save() error = %v", err)
	}
	if err := store.Delete(t.Context(), prodEndpoint); err != nil {
		t.Fatalf("Delete() error = %v", err)
	}
	if _, err := store.Load(t.Context(), prodEndpoint); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Load() after Delete() error = %v, want ErrNotFound", err)
	}
	if err := store.Delete(t.Context(), prodEndpoint); err != nil {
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
	if _, err := store.Load(t.Context(), prodEndpoint); err == nil || errors.Is(err, ErrNotFound) {
		t.Fatalf("Load() error = %v, want a corrupt-credentials error", err)
	}
}

func TestFileStoreIsolatesEndpoints(t *testing.T) {
	path := filepath.Join(t.TempDir(), "jitguard-cli", "credentials.json")
	store, err := NewFileStore(path)
	if err != nil {
		t.Fatalf("NewFileStore() error = %v", err)
	}
	dev := sampleCredentialsFor(devEndpoint)
	dev.SessionID = "session-dev"
	dev.AccessToken = "jgi_cli_at_dev"
	dev.RefreshToken = "jgi_cli_rt_dev"
	prod := sampleCredentialsFor(prodEndpoint)
	prod.SessionID = "session-prod"
	prod.AccessToken = "jgi_cli_at_prod"
	prod.RefreshToken = "jgi_cli_rt_prod"

	if err := store.Save(t.Context(), dev); err != nil {
		t.Fatalf("Save(dev) error = %v", err)
	}
	if err := store.Save(t.Context(), prod); err != nil {
		t.Fatalf("Save(prod) error = %v", err)
	}
	loadedDev, err := store.Load(t.Context(), devEndpoint)
	if err != nil {
		t.Fatalf("Load(dev) error = %v", err)
	}
	if !reflect.DeepEqual(loadedDev, dev) {
		t.Fatalf("Load(dev) = %+v, want %+v", loadedDev, dev)
	}
	loadedProd, err := store.Load(t.Context(), prodEndpoint)
	if err != nil {
		t.Fatalf("Load(prod) error = %v", err)
	}
	if !reflect.DeepEqual(loadedProd, prod) {
		t.Fatalf("Load(prod) = %+v, want %+v", loadedProd, prod)
	}
	if err := store.Delete(t.Context(), devEndpoint); err != nil {
		t.Fatalf("Delete(dev) error = %v", err)
	}
	if _, err := store.Load(t.Context(), devEndpoint); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Load(dev) after Delete error = %v, want ErrNotFound", err)
	}
	loadedProd, err = store.Load(t.Context(), prodEndpoint)
	if err != nil {
		t.Fatalf("Load(prod) after deleting dev error = %v", err)
	}
	if !reflect.DeepEqual(loadedProd, prod) {
		t.Fatalf("Load(prod) after deleting dev = %+v, want %+v", loadedProd, prod)
	}
}

func TestFileStoreTreatsCredentialForAnotherEndpointAsNotFound(t *testing.T) {
	path := filepath.Join(t.TempDir(), "jitguard-cli", "credentials.json")
	store, err := NewFileStore(path)
	if err != nil {
		t.Fatalf("NewFileStore() error = %v", err)
	}
	data, err := json.Marshal(map[string]Credentials{prodEndpoint: sampleCredentialsFor(devEndpoint)})
	if err != nil {
		t.Fatalf("json.Marshal() error = %v", err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	if _, err := store.Load(t.Context(), prodEndpoint); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Load() error = %v, want ErrNotFound for mismatched endpoint", err)
	}
}

func TestKeyringStoreRoundTripUsesKeyringSecret(t *testing.T) {
	ring := newFakeKeyring()
	store := NewKeyringStore(ring, ServiceName)

	if err := store.Save(t.Context(), sampleCredentials()); err != nil {
		t.Fatalf("Save() error = %v", err)
	}
	if len(ring.items) != 1 {
		t.Fatalf("keyring items = %d, want 1", len(ring.items))
	}
	var raw string
	for _, secret := range ring.items {
		raw = secret
	}
	var stored map[string]any
	if err := json.Unmarshal([]byte(raw), &stored); err != nil {
		t.Fatalf("keyring secret is not JSON: %v", err)
	}

	loaded, err := store.Load(t.Context(), prodEndpoint)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if !reflect.DeepEqual(loaded, sampleCredentials()) {
		t.Fatalf("Load() = %+v, want %+v", loaded, sampleCredentials())
	}

	if err := store.Delete(t.Context(), prodEndpoint); err != nil {
		t.Fatalf("Delete() error = %v", err)
	}
	if _, err := store.Load(t.Context(), prodEndpoint); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Load() after Delete() error = %v, want ErrNotFound", err)
	}
	if err := store.Delete(t.Context(), prodEndpoint); err != nil {
		t.Fatalf("Delete() when already absent error = %v, want nil", err)
	}
}

func TestKeyringStoreIsolatesEndpoints(t *testing.T) {
	ring := newFakeKeyring()
	store := NewKeyringStore(ring, ServiceName)
	dev := sampleCredentialsFor(devEndpoint)
	dev.SessionID = "session-dev"
	dev.AccessToken = "jgi_cli_at_dev"
	dev.RefreshToken = "jgi_cli_rt_dev"
	prod := sampleCredentialsFor(prodEndpoint)
	prod.SessionID = "session-prod"
	prod.AccessToken = "jgi_cli_at_prod"
	prod.RefreshToken = "jgi_cli_rt_prod"

	if err := store.Save(t.Context(), dev); err != nil {
		t.Fatalf("Save(dev) error = %v", err)
	}
	if err := store.Save(t.Context(), prod); err != nil {
		t.Fatalf("Save(prod) error = %v", err)
	}
	if len(ring.items) != 2 {
		t.Fatalf("keyring items = %d, want 2 endpoint entries", len(ring.items))
	}
	loadedDev, err := store.Load(t.Context(), devEndpoint)
	if err != nil {
		t.Fatalf("Load(dev) error = %v", err)
	}
	if !reflect.DeepEqual(loadedDev, dev) {
		t.Fatalf("Load(dev) = %+v, want %+v", loadedDev, dev)
	}
	loadedProd, err := store.Load(t.Context(), prodEndpoint)
	if err != nil {
		t.Fatalf("Load(prod) error = %v", err)
	}
	if !reflect.DeepEqual(loadedProd, prod) {
		t.Fatalf("Load(prod) = %+v, want %+v", loadedProd, prod)
	}
	if err := store.Delete(t.Context(), devEndpoint); err != nil {
		t.Fatalf("Delete(dev) error = %v", err)
	}
	if _, err := store.Load(t.Context(), devEndpoint); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Load(dev) after Delete error = %v, want ErrNotFound", err)
	}
	if loaded, err := store.Load(t.Context(), prodEndpoint); err != nil || !reflect.DeepEqual(loaded, prod) {
		t.Fatalf("Load(prod) after deleting dev = %+v, %v; want %+v", loaded, err, prod)
	}
}

func TestKeyringStoreTreatsCredentialForAnotherEndpointAsNotFound(t *testing.T) {
	ring := newFakeKeyring()
	store := &keyringStore{ring: ring, service: ServiceName}
	secret, err := json.Marshal(sampleCredentialsFor(devEndpoint))
	if err != nil {
		t.Fatalf("json.Marshal() error = %v", err)
	}
	coord := store.coordinate(prodEndpoint)
	if err := ring.Set(coord.service, coord.account, string(secret)); err != nil {
		t.Fatalf("ring.Set() error = %v", err)
	}
	if _, err := store.Load(t.Context(), prodEndpoint); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Load() error = %v, want ErrNotFound for mismatched endpoint", err)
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
	loaded, err := store.Load(t.Context(), prodEndpoint)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if !reflect.DeepEqual(loaded, sampleCredentials()) {
		t.Fatalf("Load() = %+v, want %+v", loaded, sampleCredentials())
	}
}

func TestOpenUsesKeyringWithoutResolvingFallbackPath(t *testing.T) {
	ring := newFakeKeyring()
	pathCalls := 0
	store, err := open(func(string) {}, ring, func() (string, error) {
		pathCalls++
		return "", errors.New("user config directory is unavailable")
	})
	if err != nil {
		t.Fatalf("open() error = %v", err)
	}
	if pathCalls != 0 {
		t.Fatalf("fallback path resolved %d times, want 0 when keyring is available", pathCalls)
	}
	if _, ok := store.(*keyringStore); !ok {
		t.Fatalf("open() store = %T, want *keyringStore", store)
	}
	if err := store.Save(t.Context(), sampleCredentials()); err != nil {
		t.Fatalf("Save() error = %v", err)
	}
	if _, err := store.Load(t.Context(), prodEndpoint); err != nil {
		t.Fatalf("Load() error = %v", err)
	}
}

func TestOpenResolvesFallbackPathOnlyWhenKeyringIsUnavailable(t *testing.T) {
	ring := newFakeKeyring()
	ring.getErr = errors.New("secret service is unavailable: no session bus")
	path := filepath.Join(t.TempDir(), "jitguard-cli", "credentials.json")
	pathCalls := 0
	var warnings []string
	store, err := open(func(message string) { warnings = append(warnings, message) }, ring, func() (string, error) {
		pathCalls++
		return path, nil
	})
	if err != nil {
		t.Fatalf("open() error = %v", err)
	}
	if pathCalls != 1 {
		t.Fatalf("fallback path resolved %d times, want 1", pathCalls)
	}
	if len(warnings) != 1 {
		t.Fatalf("warnings = %v, want one fallback warning", warnings)
	}
	if err := store.Save(t.Context(), sampleCredentials()); err != nil {
		t.Fatalf("Save() error = %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("Stat(%s) error = %v", path, err)
	}
}

func TestOpenReportsFallbackPathErrorWhenKeyringIsUnavailable(t *testing.T) {
	ring := newFakeKeyring()
	ring.getErr = errors.New("secret service is unavailable: no session bus")
	var warnings []string
	_, err := open(func(message string) { warnings = append(warnings, message) }, ring, func() (string, error) {
		return "", errors.New("HOME is not defined")
	})
	if err == nil {
		t.Fatal("open() error = nil, want fallback path error")
	}
	if !strings.Contains(err.Error(), "secret service is unavailable") || !strings.Contains(err.Error(), "HOME is not defined") {
		t.Fatalf("open() error = %q, want keychain reason and path error", err)
	}
	if len(warnings) != 0 {
		t.Fatalf("warnings = %v, want none when fallback cannot be prepared", warnings)
	}
}
