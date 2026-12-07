package quota

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func FuzzQuotaParsers(f *testing.F) {
	f.Add([]byte(`{"data":{"remaining":"3.50","limit":10,"used":6.5},"is_available":true,"balance_infos":[{"currency":"USD","total_balance":"1.2"}]}`), "data.remaining")
	f.Add([]byte(`{"data":[{"balance":"¥1.5","provider":"demo"}],"code":0}`), "data.0.balance")
	f.Add([]byte(`{"unexpected":{"value":[1,2,3]},"value":1e999}`), "unexpected.value.00")
	f.Fuzz(func(t *testing.T, raw []byte, path string) {
		if len(raw) > 128*1024 || len(path) > 4096 {
			return
		}
		var doc any
		_ = json.Unmarshal(raw, &doc)
		_, _ = ParseDeepSeekBalance(doc)
		_, _ = ParseMoonshotBalance(doc)
		_, _ = ParseMagpieQuotas(doc)
		_, _ = ParseCodeUsageReply(doc)
		_, _ = parseCustom(Source{Fields: map[string]string{"remaining": path}}, doc)
		for _, endpoint := range []string{"https://relay.example.test/v1/responses", "https://192.168.1.1/usage", "https://[::ffff:a00:1]/usage", "https://[fe80::1]/usage"} {
			if result := CheckEndpoint(endpoint); result.OK {
				t.Errorf("accepted prohibited endpoint %q", endpoint)
			}
		}
	})
}

type invariantTransport func(*http.Request) (*http.Response, error)

func (f invariantTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestRaceQuotaRefreshAndRemove(t *testing.T) {
	const secret = "fake-private-key-for-in-flight-refresh"
	now := int64(1794196800000)
	entered, release := make(chan struct{}), make(chan struct{})
	client := &http.Client{Transport: invariantTransport(func(req *http.Request) (*http.Response, error) {
		close(entered)
		<-release
		if req.Header.Get("Authorization") != "Bearer "+secret {
			t.Error("wrong credential sent")
		}
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"is_available":true,"balance_infos":[{"currency":"USD","total_balance":"2"}],"debug":"` + secret + `"}`))}, nil
	})}
	dir := t.TempDir()
	a := New(Options{StateDir: dir, Credentials: func(string) string { return secret }, HTTPClient: client, Now: func() int64 { return now }})
	add := func() {
		if _, err := a.AddSource(map[string]any{"adapter": "deepseek", "sourceId": "reused"}); err != nil {
			t.Fatal(err)
		}
	}
	add()
	done := make(chan RefreshReport, 1)
	go func() { done <- a.Refresh(context.Background(), nil, true) }()
	<-entered
	removed := a.RemoveSource("reused")
	if _, err := a.AddSource(map[string]any{"adapter": "moonshot-cn", "sourceId": "reused"}); err != nil {
		close(release)
		<-done
		t.Fatal(err)
	}
	close(release)
	report := <-done
	if !removed || len(report.Results) != 1 || a.State().Cards[0].Status != "not_read" {
		t.Fatalf("in-flight reading was installed on a new source: %+v", a.State())
	}
	raw, err := os.ReadFile(filepath.Join(dir, "quota-cache.json"))
	if err != nil || strings.Contains(string(raw), "reused") {
		t.Fatalf("old reading persisted: %s, %v", raw, err)
	}
	for _, value := range []any{report, a.State(), a.PanelState(nil), string(raw)} {
		encoded, err := json.Marshal(value)
		if err != nil || strings.Contains(string(encoded), secret) {
			t.Fatal("credential leaked into output")
		}
	}
}

func TestCodeUsageResolverCanReadState(t *testing.T) {
	var service *CodeUsage
	callback := func() string {
		if service != nil {
			_ = service.State()
		}
		return "fake-work-credential"
	}
	service = NewCodeUsage(CodeUsageOptions{WorkKey: callback})
	done := make(chan error, 1)
	go func() {
		_, err := service.Action(context.Background(), CodeActionDetect, nil)
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("state lock was held during credential detection")
	}
}
