package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"sync"

	"github.com/wssz527/kimiwork-plus/internal/core"
	"github.com/wssz527/kimiwork-plus/internal/kimi"
	"github.com/wssz527/kimiwork-plus/internal/webtools"
)

type webService = webtools.Service

type webKey struct {
	mu          sync.RWMutex
	keys        KeyStore
	ref         string
	previousRef string
	staged      bool
}

func (k *webKey) Get() (string, error) {
	k.mu.RLock()
	keys := k.keys
	ref := k.ref
	k.mu.RUnlock()
	if keys == nil || ref == "" {
		return "", nil
	}
	return keys.Get(ref)
}

func (k *webKey) currentRef() string {
	k.mu.RLock()
	defer k.mu.RUnlock()
	return k.ref
}

func (k *webKey) Set(value string) error {
	k.mu.RLock()
	keys := k.keys
	k.mu.RUnlock()
	if keys == nil {
		return errors.New("credentials_unavailable")
	}
	ref := "tavily-" + RandomKey()
	if err := stageCredential(keys, ref, value); err != nil {
		_ = keys.Delete(ref)
		return err
	}
	k.mu.Lock()
	k.previousRef = k.ref
	k.staged = true
	k.ref = ref
	k.mu.Unlock()
	return nil
}

func (k *webKey) commit() {
	k.mu.Lock()
	oldRef, keys := k.previousRef, k.keys
	k.previousRef, k.staged = "", false
	k.mu.Unlock()
	if oldRef != "" && keys != nil {
		_ = keys.Delete(oldRef)
	}
}

func (k *webKey) rollback() {
	k.mu.Lock()
	if !k.staged {
		k.mu.Unlock()
		return
	}
	keys := k.keys
	var toDelete string
	if k.previousRef != k.ref {
		toDelete = k.ref
	}
	k.ref = k.previousRef
	k.previousRef, k.staged = "", false
	k.mu.Unlock()
	if toDelete != "" && keys != nil {
		_ = keys.Delete(toDelete)
	}
}

type webCredentialSettings struct {
	path       string
	credential *webKey
}

func (s webCredentialSettings) Read() ([]byte, error) {
	return core.ReadPrivateFile(s.path, 4096)
}
func (s webCredentialSettings) Write(body []byte) error {
	var document webtools.Settings
	if err := json.Unmarshal(body, &document); err != nil {
		return errors.New("invalid_web_settings")
	}
	value := map[string]any{"schemaVersion": document.SchemaVersion, "provider": document.Provider}
	ref := currentWebCredentialRef(s.path)
	if s.credential != nil {
		if current := s.credential.currentRef(); current != "" {
			ref = current
		}
	}
	if ref != "" {
		value["credentialRef"] = ref
	}
	return core.AtomicJSON(s.path, value)
}

func currentWebCredentialRef(path string) string {
	body, err := core.ReadPrivateFile(path, 4096)
	if err != nil {
		return ""
	}
	var value struct {
		Ref string `json:"credentialRef"`
	}
	if json.Unmarshal(body, &value) != nil || len(value.Ref) != len("tavily-")+64 || value.Ref[:7] != "tavily-" {
		return ""
	}
	for _, char := range value.Ref[7:] {
		switch {
		case char >= 'a' && char <= 'f', char >= '0' && char <= '9':
		default:
			return ""
		}
	}
	return value.Ref
}

func (n *Native) webServices(block map[string]any) (kimi.ServicesInput, error) {
	var input kimi.ServicesInput
	if err := decodeStrict(block, &input); err != nil {
		return input, errors.New("invalid_services")
	}
	return input, nil
}

func (n *Native) saveWebServices(block map[string]any) error {
	input, err := n.webServices(block)
	if err != nil {
		return err
	}
	status := n.policies.services.Update(input)
	if status.State == kimi.NativeStateConflict {
		return errors.New(status.Reason)
	}
	return nil
}

func (n *Native) initEnhancements() error {
	n.policies.mu.Lock()
	defer n.policies.mu.Unlock()
	home := n.policies.home
	store, err := kimi.NewMCPFileStore(home)
	if err != nil {
		return err
	}
	n.toolsPath = store.Path()
	n.mcp, err = kimi.NewMCPManager(store)
	if err != nil {
		return err
	}
	settings := filepath.Join(n.service.StateDir, "web-tools-settings.json")
	n.webKeys = &webKey{keys: n.service.Keys, ref: currentWebCredentialRef(settings)}
	n.web = webtools.NewService(webtools.ServiceOptions{Settings: webCredentialSettings{path: settings, credential: n.webKeys}, Credentials: n.webKeys, AuthFile: filepath.Join(n.service.StateDir, "web-tools-local-auth.json")})
	if state := n.web.State(nil); state.Provider == webtools.ProviderTavily && state.KeySet {
		block, err := n.web.SaveProvider(webtools.ProviderTavily, "")
		if err != nil {
			return err
		}
		services, err := n.webServices(block)
		if err != nil {
			return err
		}
		n.policies.services.Update(services)
	}
	return nil
}

func (n *Native) toolsState(ctx context.Context) core.Document {
	n.profileMu.Lock()
	defer n.profileMu.Unlock()
	return n.toolsStateLocked(ctx)
}

func (n *Native) toolsStateLocked(ctx context.Context) core.Document {
	return cloneDocument(n.toolsCache.get(n.toolsPath, "", 0, func() core.Document {
		return n.readToolsState(ctx)
	}))
}

func (n *Native) readToolsState(ctx context.Context) core.Document {
	if n.mcp == nil {
		return core.Document{"available": false, "reason": "native_preview_unavailable", "servers": []any{}}
	}
	result := n.mcp.List(ctx)
	servers := result.Servers
	if servers == nil {
		servers = []kimi.MCPServerView{}
	}
	return core.Document{"available": result.OK, "reason": result.Reason, "servers": servers, "probe": core.Document{"available": false, "reason": "native_mcp_test_requires_kernel_runtime"}}
}

func (n *Native) toolsAction(ctx context.Context, in core.Document) (any, error) {
	n.profileMu.Lock()
	defer n.profileMu.Unlock()
	var result kimi.MCPStatus
	switch in["action"] {
	case "add":
		var input kimi.MCPServer
		if core.Object(in["server"]) == nil || decodeStrict(in["server"], &input) != nil {
			return nil, errors.New("invalid_tool_server")
		}
		result = n.mcp.Add(ctx, input)
	case "update":
		var patch kimi.MCPServer
		if core.Object(in["patch"]) == nil || decodeStrict(in["patch"], &patch) != nil {
			return nil, errors.New("invalid_tool_server")
		}
		result = n.mcp.Update(ctx, core.String(in["name"]), patch)
	case "remove":
		result = n.mcp.Remove(ctx, core.String(in["name"]))
	case "test":
		return nil, errors.New("native_mcp_test_requires_kernel_runtime")
	default:
		return nil, errors.New("invalid_tool_action")
	}
	if !result.OK {
		return nil, errors.New(result.Reason)
	}
	n.toolsCache.invalidate()
	n.invalidateState("policies")
	return core.Document{"tools": n.toolsStateLocked(ctx), "result": result}, nil
}

func (n *Native) exportWebProvider() map[string]string {
	if n.web == nil || n.webKeys == nil || n.web.State(nil).Provider != webtools.ProviderTavily {
		return nil
	}
	key, _ := n.webKeys.Get()
	return map[string]string{backupCredTavilyKey: key}
}

func (n *Native) importWebProviderLocked(extras map[string]string) error {
	if n.web == nil {
		return errors.New("native_preview_unavailable")
	}
	if key := core.String(extras[backupCredTavilyKey]); key != "" {
		_, err := n.saveWebProviderLocked(webtools.ProviderTavily, key)
		return err
	}
	return nil
}

func (n *Native) webAction(in core.Document) (any, error) {
	provider := core.String(in["provider"])
	key := core.String(in["apiKey"])
	if in["action"] == "test" {
		return n.web.Probe(provider, key), nil
	}
	if in["action"] != "save" {
		return nil, errors.New("invalid_services")
	}
	n.service.mutation.Lock()
	defer n.service.mutation.Unlock()
	return n.saveWebProviderLocked(provider, key)
}

func (n *Native) saveWebProviderLocked(provider, key string) (any, error) {
	n.policies.mu.Lock()
	defer n.policies.mu.Unlock()
	committed := false
	defer func() {
		if !committed {
			n.webKeys.rollback()
		}
	}()
	n.policies.cachedSubagents = nil
	previous := n.policies.services.Intent()
	block, err := n.web.SaveProvider(provider, key)
	if err != nil {
		return nil, err
	}
	if block != nil {
		err = n.saveWebServices(block)
	}
	if err == nil {
		err = n.web.Commit(provider)
	}
	if err != nil {
		if block != nil && !reflect.DeepEqual(previous, n.policies.services.Intent()) {
			if previous.Search == nil {
				previous.Search = &kimi.ServiceSettings{}
			}
			if previous.Fetch == nil {
				previous.Fetch = &kimi.ServiceSettings{}
			}
			if status := n.policies.services.Update(previous); status.State == kimi.NativeStateConflict {
				err = errors.Join(err, errors.New(firstCode(status.Reason, "web_services_restore_failed")))
			}
		}
		return nil, err
	}
	n.webKeys.commit()
	committed = true
	n.invalidateState("policies")
	return core.Document{"state": n.web.State(n.policies.servicesView())}, nil
}
