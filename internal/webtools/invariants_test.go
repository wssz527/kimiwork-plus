package webtools

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func FuzzWebtoolsNormalizeURL(f *testing.F) {
	for _, sample := range []string{"http://LOCALHOST:80/search", "https://example.test/页", "https://user:password@example.test/search", "https://example.test/#", "ftp://example.test/", "http://127.0.0.1/fetch"} {
		f.Add(sample)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		clean, ok := NormalizeServiceURL(raw)
		if ok {
			u, err := url.Parse(clean)
			if err != nil || u.User != nil || strings.Contains(clean, "#") || u.ForceQuery || u.RawQuery != "" || (u.Scheme != "http" && u.Scheme != "https") {
				t.Fatalf("accepted illegal endpoint %q", clean)
			}
			if strings.EqualFold(u.Hostname(), "localhost") && u.Hostname() != "localhost" {
				t.Fatalf("accepted uppercase local host: %q", clean)
			}
			if next, ok := NormalizeServiceURL(clean); !ok || next != clean {
				t.Fatalf("normalization is unstable: %q => %q", clean, next)
			}
		}
	})
}

func TestRaceWebtoolsCommitAndServe(t *testing.T) {
	settings := FileSettings{Path: filepath.Join(t.TempDir(), "web-tools.json")}
	service := NewService(ServiceOptions{Settings: settings})
	var group sync.WaitGroup
	for worker := range 6 {
		group.Go(func() {
			for i := range 12 {
				provider := []string{ProviderOfficial, ProviderNative}[(worker+i)%2]
				if _, err := service.SaveProvider(provider, ""); err != nil {
					t.Error(err)
				}
				if err := service.Commit(provider); err != nil {
					t.Error(err)
				}
				_ = service.State(nil)
				r := httptest.NewRequest(http.MethodPost, "/search", nil)
				w := httptest.NewRecorder()
				service.serveHTTP(w, r)
				if w.Code != http.StatusForbidden {
					t.Errorf("unauthorized call received HTTP %d", w.Code)
				}
			}
		})
	}
	group.Wait()
	encoded, err := settings.Read()
	if err != nil {
		t.Fatal(err)
	}
	var saved Settings
	if err := json.Unmarshal(encoded, &saved); err != nil || saved.Provider != service.Provider() {
		t.Fatalf("disk and memory differ: %s, %q, %v", encoded, service.Provider(), err)
	}
}
