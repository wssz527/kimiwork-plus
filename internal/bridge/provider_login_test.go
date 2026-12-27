package bridge

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/wssz527/kimiwork-plus/internal/core"
)

type loginTransport func(*http.Request) (*http.Response, error)

func (fn loginTransport) RoundTrip(req *http.Request) (*http.Response, error) { return fn(req) }
func loginReply(status int, body string) (*http.Response, error) {
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
}

func TestProviderLoginImport(t *testing.T) {
	for _, preset := range []string{"opencode-go", "opencode-zen", "opendesign"} {
		t.Run(preset, func(t *testing.T) {
			svc, rt, keys, _ := newV12TestService(t)
			svc.Extra = rt.Action
			var opened string
			svc.OpenURL = func(page string) error { opened = page; return nil }
			design := preset == "opendesign"
			polls, refreshes := 0, 0
			base := loginBase(preset)
			if core.Preset(preset)["baseURL"] != base {
				t.Fatal("preset address mismatch")
			}
			svc.signIn.transport = loginTransport(func(req *http.Request) (*http.Response, error) {
				body := core.Document{}
				if req.Method == "POST" {
					if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
						t.Fatal(err)
					}
				}
				auth := req.Header.Get("Authorization")
				switch req.Method + " " + req.URL.String() {
				case "POST https://amr-api.open-design.ai/api/v1/cli/device-authorizations":
					if body["profile"] != "prod" || body["host"] != "KimiWorkPlus" {
						t.Fatal("device request")
					}
					return loginReply(201, `{"deviceId":"design-id","deviceSecret":"fixture-device","userCode":"ABCD","activationUrl":"https://open-design.ai/cloud/cli/activate?code=ABCD","pollIntervalSeconds":2}`)
				case "POST https://amr-api.open-design.ai/api/v1/cli/device-authorizations/design-id/token":
					if body["deviceSecret"] != "fixture-device" {
						t.Fatal("missing device secret")
					}
					polls++
					if polls == 1 {
						return loginReply(202, `{"status":"pending"}`)
					}
					return loginReply(200, `{"runtimeKey":"fixture-access","controlKey":"fixture-control"}`)
				case "POST https://opencode.ai/console/auth/device/code":
					if body["client_id"] != "opencode-cli" || body["supports_org_scope"] != true {
						t.Fatal("device request")
					}
					return loginReply(200, `{"device_code":"fixture-device","user_code":"ABCD","verification_uri_complete":"auth/device?code=ABCD","expires_in":300,"interval":2}`)
				case "POST https://opencode.ai/console/auth/device/token":
					if body["grant_type"] == "refresh_token" {
						refreshes++
						if body["refresh_token"] != "fixture-refresh" {
							t.Fatal("wrong refresh credential")
						}
						return loginReply(200, `{"access_token":"fixture-new","refresh_token":"fixture-rotated","expires_in":3600}`)
					}
					if body["device_code"] != "fixture-device" {
						t.Fatal("device code")
					}
					polls++
					if polls == 1 {
						return loginReply(400, `{"error":"slow_down"}`)
					}
					return loginReply(200, `{"access_token":"fixture-access","refresh_token":"fixture-refresh","expires_in":120,"org_id":"b"}`)
				case "GET https://opencode.ai/console/api/orgs":
					if auth != "Bearer fixture-access" {
						t.Fatal("workspace authentication")
					}
					return loginReply(200, `[{"id":"a","name":"Alpha"},{"id":"b","name":"Beta"}]`)
				case "GET https://opencode.ai/inference/go/v1/models", "GET https://opencode.ai/inference/v1/models", "GET https://amr-link.open-design.ai/v1/models":
					if auth != "Bearer fixture-access" || !design && req.Header.Get("x-opencode-org-id") != "b" {
						t.Fatal("catalog credentials")
					}
					return loginReply(200, `{"data":[{"id":"example-model"}]}`)
				default:
					t.Fatalf("unexpected upstream %s %s", req.Method, req.URL.Path)
					return nil, nil
				}
			})
			checkPrivate := func(v any) {
				t.Helper()
				b, _ := json.Marshal(v)
				if strings.Contains(string(b), "fixture-") {
					t.Fatal("provider credential exposed")
				}
			}
			post := func(path string, in core.Document, ok bool) core.Document {
				t.Helper()
				status, out := v12Request(t, svc, "POST", path, in)
				checkPrivate(out)
				if (status == 200) != ok {
					t.Fatalf("%s: HTTP %d error=%v", path, status, out["error"])
				}
				return out
			}
			const route = "/api/connections/login"
			start := post(route, core.Document{"action": "start", "presetId": preset}, true)
			if start["code"] != "ABCD" || !strings.HasPrefix(opened, "https://") || !strings.Contains(opened, "ABCD") {
				t.Fatal("activation")
			}
			id := core.String(start["loginId"])
			poll := func() core.Document {
				t.Helper()
				svc.signIn.mu.Lock()
				svc.signIn.current.next = time.Time{}
				svc.signIn.mu.Unlock()
				return post(route, core.Document{"action": "poll", "loginId": id}, true)
			}
			if out := poll(); out["ready"] != nil || !design && out["waitMs"] != float64(7000) {
				t.Fatal("pending or slowdown")
			}
			if poll()["ready"] != true {
				t.Fatal("approval")
			}
			disc := core.Document{"loginId": id, "presetId": preset, "baseURL": "https://other.example/v1"}
			post("/api/discovery", disc, false)
			disc["baseURL"] = base
			if out := post("/api/discovery", disc, true); core.Object(out["discovery"])["modelCount"] != float64(1) {
				t.Fatal("model discovery")
			}
			_, rev, _ := svc.Store.Read()
			row := core.Document{"id": "example", "name": "Example", "providerPresetId": preset, "baseURL": base, "protocols": []any{"chat"}}
			body := core.Document{"revision": rev, "connections": []any{row}, "loginId": id, "loginConnectionId": "example", "models": []any{core.Document{"id": "example/kimi-example-model", "connectionId": "example", "protocol": "chat", "contextWindow": 32000, "tools": true}}}
			row["apiKey"] = "second-credential"
			post("/api/workspace", body, false)
			delete(row, "apiKey")
			row["baseURL"] = "https://other.example/v1"
			post("/api/workspace", body, false)
			row["baseURL"] = base
			post("/api/workspace", body, true)
			post(route, core.Document{"action": "poll", "loginId": id}, false)
			doc, rev, _ := svc.Store.Read()
			checkPrivate(doc)
			conn := findConnection(doc, "example")
			ref := credentialReference(conn)
			visible := core.Object(connectionRows(doc, keys)[0])
			if !providerLogin(conn) || conn["apiKeyRef"] != "" || conn["providerLoginRef"] != ref || visible["providerLoginRef"] != nil || visible["accountLogin"] != true {
				t.Fatal("login not saved")
			}
			if key := svc.translationKey(doc, core.TranslationConfig{APIKeyEnv: core.String(conn["apiKeyEnv"])}); key != "" {
				t.Fatal("account login borrowed as an independent translation key")
			}
			backup, err := svc.snapshotBackup()
			if err != nil {
				t.Fatal(err)
			}
			checkPrivate(backup)
			if raw, _ := json.Marshal(backup); strings.Contains(string(raw), ref) {
				t.Fatal("backup retained a local login reference")
			}
			post(route, core.Document{"action": "start", "presetId": preset, "connectionId": "missing"}, false)
			status, qs := v12Request(t, svc, "GET", "/api/quota", nil)
			checkPrivate(qs)
			if status != 200 || len(core.Rows(qs["sources"])) != 1 || refreshes != 0 {
				t.Fatal("quota registration must be passive")
			}
			client := &http.Client{Transport: svc.signIn.transport}
			if !design {
				if skippedReasons(buildDirectPlan(doc))["example/kimi-example-model"] != "provider_login_gateway" {
					t.Fatal("OpenCode must use gateway")
				}
				req, _ := http.NewRequest("POST", base+"/chat/completions", nil)
				if err := rt.openCodeAuth(conn, client)(req); err != nil || req.Header.Get("Authorization") != "Bearer fixture-new" || req.Header.Get("x-opencode-org-id") != "b" {
					t.Fatal("gateway refresh", err)
				}
				if g, _ := loadGrant(conn, keys); g.Refresh != "fixture-rotated" {
					t.Fatal("refresh rotation")
				}
			}
			key, org, err := rt.providerQuota(conn, client).Access(t.Context())
			if err != nil || design && key != "fixture-control" || !design && (key != "fixture-new" || org != "b" || refreshes != 1) {
				t.Fatal("quota credential separation")
			}
			if rt.credential("connection:example") != "" {
				t.Fatal("account login available to a custom balance source")
			}
			post("/api/connections/delete", core.Document{"revision": rev, "connectionId": "example", "cascade": true}, true)
			if raw, _ := keys.Get(ref); raw != "" || len(rt.quota.ListSources()) != 0 {
				t.Fatal("credential or quota left after removal")
			}
		})
	}
}

func TestOpenCodeWorkspaceSelectionAndTokenBinding(t *testing.T) {
	t.Run("ambiguous workspaces require explicit org", func(t *testing.T) {
		calls := 0
		f := &deviceFlow{preset: "opencode-go", client: &http.Client{Transport: loginTransport(func(req *http.Request) (*http.Response, error) {
			calls++
			if strings.HasSuffix(req.URL.Path, "/api/orgs") {
				return loginReply(200, `[{"id":"a","name":"A"},{"id":"b","name":"B"}]`)
			}
			return loginReply(200, `{"access_token":"access","refresh_token":"refresh","expires_in":3600}`)
		})}}
		if _, _, err := f.exchange(t.Context()); err == nil || calls != 2 {
			t.Fatalf("expected workspace refusal, calls=%d err=%v", calls, err)
		}
	})
	t.Run("single workspace and token org binding", func(t *testing.T) {
		var token openCodeToken
		_ = json.Unmarshal([]byte(`{"access_token":"access","refresh_token":"refresh","expires_in":3600,"org_id":"b"}`), &token)
		grant := providerGrant{}
		if err := token.apply(&grant); err != nil || grant.Org != "b" {
			t.Fatalf("apply org: %+v %v", grant, err)
		}
		other := openCodeToken{Access: "next", Expires: 3600, Org: "a"}
		if err := other.apply(&grant); err == nil {
			t.Fatal("refresh switched org")
		}
		bad := openCodeToken{Access: "next", Expires: 3600, Org: "bad\norg"}
		if err := bad.apply(&grant); err == nil {
			t.Fatal("invalid org accepted")
		}
		rotated := openCodeToken{Access: "next", Expires: 3600}
		if err := rotated.apply(&grant); err != nil || grant.Org != "b" {
			t.Fatalf("rotation lost bound org: %v", err)
		}
	})
}

func TestProviderLoginCancellationAndUntrustedActivation(t *testing.T) {
	svc, _, _, _ := newV12TestService(t)
	opened := 0
	svc.OpenURL = func(string) error { opened++; return nil }
	host := "opencode.ai.example"
	svc.signIn.transport = loginTransport(func(*http.Request) (*http.Response, error) {
		return loginReply(200, `{"device_code":"device-private","user_code":"ABCD","verification_uri_complete":"https://`+host+`/console/auth/device?code=ABCD","expires_in":100}`)
	})
	start := core.Document{"action": "start", "presetId": "opencode-go"}
	if _, err := svc.providerLoginAction(t.Context(), start); err == nil || opened != 0 {
		t.Fatal("accepted untrusted activation")
	}
	host = "opencode.ai"
	flow, err := svc.providerLoginAction(t.Context(), start)
	if err != nil {
		t.Fatal(err)
	}
	action := core.Document{"action": "cancel", "loginId": flow["loginId"]}
	if _, err = svc.providerLoginAction(t.Context(), action); err != nil {
		t.Fatal(err)
	}
	action["action"] = "poll"
	if _, err = svc.providerLoginAction(t.Context(), action); err == nil {
		t.Fatal("cancelled sign-in still active")
	}
}
