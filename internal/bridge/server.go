package bridge

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/wssz527/kimiwork-plus/internal/appupdate"
	"github.com/wssz527/kimiwork-plus/internal/core"
	"github.com/wssz527/kimiwork-plus/internal/extbridge"
	"github.com/wssz527/kimiwork-plus/internal/hotpatch"
	"github.com/wssz527/kimiwork-plus/internal/launcher"
	"github.com/wssz527/kimiwork-plus/internal/platform"
	"github.com/wssz527/kimiwork-plus/internal/quota"
	"github.com/wssz527/kimiwork-plus/internal/webtools"
)

type Endpoint struct {
	URL     string `json:"url"`
	Key     string `json:"key"`
	PID     int    `json:"pid"`
	Version string `json:"version"`
	BuildID string `json:"buildId"`
}
type KeyStore interface {
	Get(string) (string, error)
	Set(string, string) error
	Delete(string) error
}
type Service struct {
	Store           *core.Store
	Keys            KeyStore
	Migration       *MigrationCoordinator
	Updates         *appupdate.Manager
	Hotpatch        *hotpatch.Manager
	ExtBridge       *extbridge.Manager
	DesktopLauncher *launcher.Manager
	OpenURL         func(string) error
	ExportDir       string
	StateDir        string
	Endpoint        Endpoint
	Gateway         http.Handler
	Extra           func(context.Context, string, core.Document) (any, error)
	NativeState     func() core.Document
	OnConfig        func(core.Document) error
	OnClose         func(context.Context) error
	// OnInjectionHotpatch is set when the native layer is attached. A hotpatch
	// that replaced an injection payload calls it so the managed pages re-inject
	// without waiting for a child restart.
	OnInjectionHotpatch func()
	BackupExportExtra   func() map[string]string
	BackupImportExtra   func(map[string]string) error
	// ScheduleAutoSync is set when the native layer is attached. It is told the
	// document before and after every save that can change the Kimi catalog.
	ScheduleAutoSync   func(path string, prev, next core.Document)
	autoSync           *autoSyncCoordinator
	signIn             providerSignIn
	mutation           sync.Mutex
	mu                 sync.RWMutex
	discoveries        map[string]core.Document
	http               *http.Server
	stop               context.CancelFunc
	stopOnce           sync.Once
	stateHub           stateHub
	events             eventHub
	frontendCache      frontendCache
	serviceCache       serviceStatusCache
	serviceStatusTTL   time.Duration
	launcherCache      desktopLauncherCache
	connectionsMu      sync.Mutex
	newConnections     map[net.Conn]struct{}
	closingConnections bool
	nativeWithDoc      func(core.Document, string) core.Document
}

func (s *Service) SetStop(stop context.CancelFunc) { s.stop = stop }

func (s *Service) stopDaemon() {
	s.stopOnce.Do(func() {
		if s.stop != nil {
			s.stop()
		}
	})
}

func RandomKey() string {
	b := make([]byte, 32)
	if _, e := rand.Read(b); e != nil {
		panic(e)
	}
	return hex.EncodeToString(b)
}
func (s *Service) Start(port string, setup ...func() error) error {
	previous, previousErr := ReadEndpoint(s.StateDir)
	reusePreviousPort := port == "" && previousErr == nil
	if reusePreviousPort {
		port, _ = strings.CutPrefix(previous.URL, "http://127.0.0.1:")
	}
	if port == "" {
		port = "0"
	}
	l, e := net.Listen("tcp4", "127.0.0.1:"+port)
	if e != nil && reusePreviousPort {
		l, e = net.Listen("tcp4", "127.0.0.1:0")
	}
	if e != nil {
		return e
	}
	key := RandomKey()
	if previousErr == nil {
		key = previous.Key
	}
	s.Endpoint = Endpoint{URL: "http://" + l.Addr().String(), Key: key, PID: os.Getpid(), Version: Version, BuildID: BuildID}
	s.http = &http.Server{Handler: s, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 32768, ConnState: s.trackConnections}
	for _, initialize := range setup {
		if e = initialize(); e != nil {
			l.Close()
			return e
		}
	}
	if e = core.AtomicJSON(filepath.Join(s.StateDir, "desktop-endpoint.json"), s.Endpoint); e != nil {
		l.Close()
		return e
	}
	s.resetServiceStatusCache()
	go s.http.Serve(l)
	return nil
}
func (s *Service) trackConnections(conn net.Conn, state http.ConnState) {
	s.connectionsMu.Lock()
	defer s.connectionsMu.Unlock()
	if state != http.StateNew {
		delete(s.newConnections, conn)
		return
	}
	if s.closingConnections {
		_ = conn.Close()
		return
	}
	if s.newConnections == nil {
		s.newConnections = make(map[net.Conn]struct{})
	}
	s.newConnections[conn] = struct{}{}
}

func (s *Service) closeNewConnections() {
	s.connectionsMu.Lock()
	s.closingConnections = true
	pending := s.newConnections
	s.newConnections = nil
	s.connectionsMu.Unlock()
	for conn := range pending {
		_ = conn.Close()
	}
}

func (s *Service) Close(ctx context.Context) error {
	s.events.Close()
	s.closeNewConnections()
	s.closeServiceStatusCache()
	var err error
	if s.http != nil {
		err = s.http.Shutdown(ctx)
	}
	if s.Updates != nil {
		s.Updates.Close()
	}
	if mgr := s.extBridgeManager(); mgr != nil {
		err = errors.Join(err, mgr.Close())
	}
	if s.OnClose != nil {
		err = errors.Join(err, s.OnClose(ctx))
	} else if s.autoSync != nil {
		s.autoSync.stop()
	}
	return errors.Join(err, s.events.wait(ctx))
}
func (s *Service) SetGateway(h http.Handler) {
	s.mu.Lock()
	s.Gateway = h
	s.mu.Unlock()
	if gateway, ok := h.(*Runtime); ok {
		gateway.mu.Lock()
		gateway.invalidate = s.InvalidateState
		gateway.mu.Unlock()
	}
	s.InvalidateState("integration")
}
func reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

var statusByCode = map[string]int{
	"configuration_conflict":                  409,
	"translation_settings_conflict":           409,
	"connection_in_use":                       409,
	"connection_unavailable":                  409,
	"subagent_model_in_use":                   409,
	"subagent_model_unavailable":              409,
	"operation_busy":                          409,
	"account_session_unavailable":             409,
	"account_work_home_unavailable":           409,
	"account_page_sync_pending":               409,
	"quota_source_not_removable":              409,
	"quota_credential_connection_unavailable": 409,
	"account_work_busy":                       409,
	"account_login_pending":                   409,
	"account_login_not_pending":               409,
	"account_login_unchanged":                 409,
	"account_current_in_use":                  409,
	"update_not_available":                    409,
	"update_in_progress":                      409,
	"rollback_unavailable":                    409,
	"direct_duplicate_endpoint":               409,
	"direct_mode_unsupported":                 409,
	"direct_foreign_source":                   409,
	"native_import_direct_mode":               409,
	"native_import_gateway_mode":              409,
	"conversation_kimi_restart_required":      409,
	"conversation_database_busy":              409,
	"operation_wait_cancelled":                http.StatusRequestTimeout,
	"conversation_not_found":                  404,
	"direct_preview_refused":                  503,
	"direct_catalog_too_large":                413,
	"direct_import_failed":                    502,
	"direct_no_eligible_models":               400,
	"direct_missing_api_key":                  400,
	"unauthorized":                            401,
	"origin_refused":                          403,
	"not_found":                               404,
	"account_not_found":                       404,
	"release_url_unavailable":                 404,
	"protocol_conflict":                       400,
	"context_window_exceeds_limit":            400,
	"kimi_k3_model_id_conflict":               400,
	"connection_protocol_required":            400,
	"backup_passphrase_too_short":             400,
	"backup_invalid_format":                   400,
	"backup_wrong_passphrase":                 400,
	"backup_too_large":                        413,
	"conversation_records_missing":            404,
	"workspace_path_missing":                  404,
	"invalid_ext_bridge_port":                 400,
	"invalid_ext_bridge_settings":             400,
	"ext_bridge_port_in_use":                  409,
	"ext_bridge_not_running":                  409,
	"ext_bridge_unavailable":                  503,
	"cert_not_trusted":                        409,
	"cert_install_cancelled":                  409,
	"cert_uninstall_cancelled":                409,
	"cert_install_failed":                     500,
	"cert_uninstall_failed":                   500,
	"sysproxy_busy":                           409,
	"sysproxy_owner_changed":                  409,
	"ext_bridge_rollback_failed":              409,
	"sysproxy_conflict_pac":                   409,
	"sysproxy_no_network_service":             409,
	"sysproxy_apply_cancelled":                409,
	"sysproxy_restore_cancelled":              409,
	"sysproxy_apply_failed":                   500,
	"sysproxy_read_failed":                    500,
	"sysproxy_restore_failed":                 500,
}

func fail(w http.ResponseWriter, e error) {
	code := core.ErrorCode(e)
	status := statusByCode[code]
	if status == 0 {
		status = http.StatusServiceUnavailable
		if strings.HasPrefix(code, "invalid_") {
			status = http.StatusBadRequest
		}
	}
	var quotaError *quota.PanelActionError
	if errors.As(e, &quotaError) {
		status = quotaError.Status
		code = quotaError.Code
	}
	var codeUsageError *quota.CodeUsageError
	if errors.As(e, &codeUsageError) {
		status, code = codeUsageError.Status, codeUsageError.Code
	}
	var magpieError *quota.MagpieError
	if errors.As(e, &magpieError) {
		status, code = magpieError.Status, magpieError.Code
	}
	var webError *webtools.Error
	if errors.As(e, &webError) {
		status = webError.Status
		code = webError.Code
	}
	body := core.Document{"code": code, "message": message(code)}
	var occupied *core.ModelUseError
	if errors.As(e, &occupied) && len(occupied.Models) > 0 {
		body["models"] = occupied.Models
		body["message"] = message(code) + " 涉及模型：" + strings.Join(occupied.Models[:min(len(occupied.Models), 3)], "、") + "。"
	}
	reply(w, status, core.Document{"error": body})
}

var messageByCode = map[string]string{
	"invalid_provider_login":                   "请选用官方服务商地址，选择账号登录或填写 API Key。",
	"provider_login_unreachable":               "暂时连不上服务商，请检查网络后重试。",
	"provider_login_failed":                    "服务商未能完成授权，请重新登录。",
	"provider_login_denied":                    "你已取消授权，可重新登录。",
	"provider_login_expired":                   "授权已过期，请重新登录。",
	"provider_login_required":                  "服务商登录已失效，请重新登录。",
	"provider_login_workspace":                 "无法确认 OpenCode 工作区，请在授权时选择一个工作区后重试，或使用 API Key。",
	"configuration_conflict":                   "配置已在其他窗口修改，请刷新后再保存。",
	"native_preview_unavailable":               "此项原生能力当前不可用，请检查后台服务状态后重试。",
	"invalid_base_url":                         "请输入有效的服务商 API 地址。",
	"connection_unavailable":                   "所选连接已不可用，请刷新列表并重新选择。",
	"subagent_model_in_use":                    "子代理仍在使用这些模型，请先修改子代理设置。",
	"subagent_model_unavailable":               "所选子代理模型已不可用，请刷新列表并重新选择。",
	"account_session_unavailable":              "请先打开并登录 Kimi Work，再保存当前账号。",
	"account_work_home_unavailable":            "找不到 Kimi Work 的配置。请先安装并打开 Kimi Work，登录后再切换账号。",
	"account_page_sync_pending":                "正在等待 Kimi Work 同步账号登录状态，请稍后重试。",
	"operation_wait_cancelled":                 "等待后台同步结束超时，请稍后重试。",
	"invalid_probe_request":                    "请检查测试时填写的地址、模型 ID 和接口类型。",
	"invalid_probe_protocol":                   "请检查测试时填写的地址、模型 ID 和接口类型。",
	"probe_missing_key":                        "请先填写 API Key。",
	"probe_unauthorized":                       "服务商未接受这次请求，请检查 API Key 和模型权限。",
	"probe_model_required":                     "服务商没有返回可用模型列表，请填写一个模型 ID 后重试。",
	"probe_timeout":                            "连接测试超时，请检查网络后重试。",
	"probe_unreachable":                        "无法连接服务商，请检查 API 地址和网络。",
	"probe_inference_failed":                   "服务商未接受测试请求，请检查模型 ID 和接口类型。",
	"connection_in_use":                        "仍有模型使用此连接，请先修改模型。",
	"connection_protocol_required":             "请为该连接选择接口协议（Chat 或 Responses）后再保存。",
	"invalid_connection_protocols":             "一个连接只能选择一种接口协议，且必须是 Chat 或 Responses。",
	"invalid_connection_protocol_in_use":       "这条连接仍有已保存的模型使用 Responses。改用 Chat 接口会中断已有会话，请保留现有协议或先为这些模型更换连接。",
	"operation_busy":                           "上一次操作仍在进行，请稍后重试。",
	"credentials_unavailable":                  "暂时无法在本机安全保存 API Key，请稍后重试。",
	"account_work_busy":                        "Work 仍有任务运行，请等待任务结束后再切换账号。",
	"invalid_conversation_rebind":              "请选择至少一个会话和一个目标模型。",
	"invalid_conversation_target_model":        "目标模型当前不可用，请刷新列表并重新选择。",
	"invalid_conversation_migration_target":    "还无法把旧会话切换到这个模型，请先同步模型，再刷新会话列表。",
	"invalid_conversation_thinking_level":      "目标模型不支持所选思考档位，请重新选择。",
	"conversation_rebind_cancelled":            "已取消切换模型，原会话设置已保留。请刷新后重试。",
	"conversation_kimi_restart_required":       "Kimi 正在运行。请刷新状态，确认重启后再切换会话模型。",
	"conversation_kimi_state_unknown":          "无法确认 Kimi 的运行状态，请刷新后重试。",
	"conversation_profile_unsupported":         "请用默认方式打开 Kimi，再切换会话使用的模型。",
	"conversation_kimi_stop_failed":            "未能确认 Kimi 已安全退出，请手动退出 Kimi 后重试。",
	"conversation_not_found":                   "部分所选会话已不可用，请刷新列表。",
	"conversation_database_busy":               "Kimi 正在使用本机会话记录，请退出 Kimi 后重试。",
	"conversation_database_missing":            "暂时无法读取 Kimi 的本机会话记录，请刷新状态后重试。",
	"conversation_database_unavailable":        "暂时无法读取 Kimi 的本机会话记录，请刷新状态后重试。",
	"conversation_database_schema_unsupported": "暂时无法读取 Kimi 的本机会话记录，请刷新状态后重试。",
	"conversation_node_unavailable":            "暂时无法读取 Kimi 的本机会话记录，请刷新状态后重试。",
	"conversation_bindings_invalid":            "无法读取会话的模型设置，切换已停止。",
	"conversation_preferences_invalid":         "无法读取会话的模型设置，切换已停止。",
	"conversation_bindings_read_only":          "会话设置文件是只读的。请取消文件的只读属性后重试。",
	"conversation_rollback_failed":             "原会话的模型设置还未恢复。请完全退出 Kimi，再打开「会话」页刷新。",
	"account_work_state_unavailable":           "无法确认 Work 是否空闲。请打开官方 Work 并刷新状态后重试。",
	"account_login_pending":                    "请先完成官方登录，或取消并恢复原账号。",
	"account_current_in_use":                   "当前账号或待恢复的账号不能移除，请先完成切换。",
	"account_identity_unverified":              "尚未确认官方页面与 Work 的账号一致，请检查官方登录状态后重试。",
	"account_identity_mismatch":                "尚未确认官方页面与 Work 的账号一致，请检查官方登录状态后重试。",
	"account_credentials_rejected":             "这个账号的登录已过期，请重新登录该账号。",
	"account_switch_restore_failed":            "切换失败且原账号尚未确认恢复，请在账号管理中恢复原账号。",
	"credential_keychain_locked":               "登录钥匙串已锁定，请在 macOS 中解锁后从本窗口重新保存；密钥未写入。",
	"credential_keychain_unavailable":          "当前登录会话无法使用系统钥匙串，请检查应用签名和会话权限；密钥未写入。",
	"credential_session_unavailable":           "当前后台会话不能显示授权窗口，请从应用窗口重新保存。",
	"hotpatch_unavailable":                     "当前服务未启用快速补丁功能。",
	"hotpatch_check_failed":                    "检查快速补丁失败，请检查网络连接后重试。",
	"hotpatch_core_version_incompatible":       "该补丁包需要更新主程序版本后才能使用，请先更新 KimiWork + 主程序。",
	"hotpatch_not_available":                   "请先检查快速补丁，确认有可用补丁包后再应用。",
	"hotpatch_download_failed":                 "下载快速补丁包失败，请重试。",
	"hotpatch_verification_failed":             "补丁包安全校验未通过，已拒绝应用。",
	"hotpatch_invalid_archive":                 "补丁包内容异常，已拒绝应用。",
	"hotpatch_storage_failed":                  "保存或启用补丁包失败，已保留当前内置版本。",
	"hotpatch_rollback_unavailable":            "当前正在使用内置默认版本，无需回退。",
	"credential_authorization_required":        "此条目需要系统授权，请从应用窗口重新保存并响应系统提示。",
	"credential_authorization_cancelled":       "系统授权已取消，密钥未保存；原配置仍保留。",
	"credential_authorization_failed":          "系统未接受授权，密钥未保存；原配置仍保留。",
	"credential_store_corrupt":                 "无法读取保存的 API Key，请从应用窗口重新输入并保存。",
	"credential_master_key_invalid":            "本机密钥保护文件缺失或无效，原文件未被覆盖。请保留应用数据并从备份恢复；不要删除后重建，否则已保存的 API Key 无法恢复。",
	"credential_readback_mismatch":             "无法确认新的 API Key 已保存，已清理这次保存的内容。请重试，若仍失败请重启后台服务。",
	"credentials_readback_failed":              "无法确认新的 API Key 已保存，已清理这次保存的内容。请重试，若仍失败请重启后台服务。",
	"credential_interaction_not_restored":      "系统授权窗口未能恢复正常，请重启后台服务后重试。",
	"credential_store_failed":                  "系统未能保存 API Key，请打开诊断信息查看原因。",
	"invalid_subagent_roles":                   "角色模型分配无效，请确认所选模型均在候选池中且支持工具调用。",
	"updates_unavailable":                      "当前进程未启用自动更新管理。",
	"release_url_unavailable":                  "当前没有可打开的发布页地址，请先检查更新。",
	"invalid_external_url":                     "外部链接地址无效，仅支持 HTTPS 链接。",
	"export_write_failed":                      "无法写入导出文件，请检查下载目录权限后重试。",
	"open_url_failed":                          "无法调起系统默认浏览器，请手动在浏览器中打开链接。",
	"update_not_available":                     "当前没有可安装的新版本，请先点击「检查更新」。",
	"update_in_progress":                       "更新正在进行，请在更新结束后切换频道。",
	"rollback_unavailable":                     "当前没有可回退的上一版本备份。",
	"invalid_update_settings":                  "更新设置参数无效，请确认渠道为稳定版或预览版。",
	"invalid_integration_mode":                 "接入模式无效，请选择网关或直连。",
	"invalid_auto_takeover":                    "自动重新连接开关参数无效。",
	"invalid_kimi_k3_compatibility":            "请在本机网关模式下调整 K3 原会话切换设置。",
	"kimi_k3_model_id_conflict":                "有模型 ID 与 K3 兼容别名冲突，请修改对应模型 ID。",
	"direct_no_eligible_models":                "当前没有可直连导入的模型，请确认连接地址、上下文长度和工具调用支持。",
	"direct_duplicate_endpoint":                "多个连接使用同一地址和协议，直连无法区分，请修改其中一个连接的地址。",
	"direct_missing_api_key":                   "缺少导入所需的服务商密钥，请在连接页重新保存密钥后重试。",
	"direct_mode_unsupported":                  "当前 Kimi Work 版本不支持直连导入，请升级官方 Work 或改用网关模式。",
	"direct_preview_refused":                   "Kimi 未接受本次直连导入，现有配置未被预先断开；请检查连接与模型设置后重试。",
	"direct_catalog_too_large":                 "一次同步的模型太多，请减少一次同步的模型数量或拆分连接后重试。",
	"direct_import_failed":                     "Kimi 没有完成这次直连写入；请重新同步，仍失败时查看诊断信息。",
	"direct_foreign_source":                    "Kimi 里已添加了其他模型来源，现有设置已保留。请先确认要使用哪些模型。",
	"native_import_direct_mode":                "当前是直连模式，网关模型同步不会执行；请先切换到网关模式。",
	"native_import_gateway_mode":               "当前是网关模式，直连导入不会执行；请先切换到直连模式。",
	"upstream_discovery_unavailable":           "暂时无法取得服务商的模型列表，请稍后重试或手动填写模型 ID。",
	"rebind_failed":                            "未能切换会话模型，请刷新会话列表后重试。",
	"events_limit_reached":                     "同时连接的面板过多，请稍后重试。",
	"hotpatch_invalid_model_hints":             "更新包中的模型列表有误，请等新版发布后重试。",
	"hotpatch_invalid_compat_rules":            "更新包中的 Kimi 兼容设置有误，请等新版发布后重试。",
	"invalid_proxy_url":                        "代理地址无效，请使用 http://、https:// 或 socks5:// 开头的有效地址。",
	"invalid_proxy_policy":                     "网络出口策略无效，请选择跟随系统、强制直连或走指定代理。",
	"invalid_proxy_settings":                   "网络代理参数无效，请检查后重试。",
	"proxy_unavailable":                        "指定的代理地址或认证信息不可用，请在增强页重新保存。",
	"invalid_resilience_settings":              "网关防断流设置参数无效，请检查后重试。",
	"invalid_prompt_prediction_settings":       "提示词预测开关参数无效。",
	"invalid_sidebar_menu_settings":            "侧边栏右键增强开关参数无效。",
	"invalid_kernel_tuning":                    "内核调优参数无效，请检查范围后重试。",
	"invalid_conversation_search":              "会话正文搜索参数无效，请输入不超过 200 字的关键词。",
	"invalid_conversation_export":              "导出选项无效，请选择 Markdown 或 HTML 格式。",
	"conversation_records_missing":             "这条会话还没有本地记录文件，暂时无法导出或复制路径。",
	"workspace_path_missing":                   "这条会话没有记录本地工作目录。",
	"backup_passphrase_too_short":              "加密口令至少需要 10 个字符，请避免只重复同一个字符。",
	"backup_too_large":                         "备份文件超过 4 MB 限制，无法处理。",
	"conversation_records_too_large":           "会话记录超过读取上限，无法完整导出。",
	"conversation_records_unsafe":              "记录路径不在该会话目录内，或文件类型不受支持。",
	"invalid_workspace_path":                   "工作目录路径无效，请检查会话的本地目录。",
	"workspace_path_symlink":                   "工作目录指向符号链接，请在文件管理器中确认路径。",
	"workspace_directory_missing":              "工作目录已移动或删除。",
	"workspace_directory_unavailable":          "无法打开工作目录，请检查文件访问权限。",
	"backup_invalid_format":                    "备份文件格式无效或已损坏，请确认选择了有效的 .kwp 文件。",
	"backup_wrong_passphrase":                  "口令不正确或文件已损坏，请核对口令后重试。",
	"invalid_backup_mode":                      "导入模式无效，请选择合并或覆盖。",
	"invalid_ext_bridge_port":                  "浏览器扩展代理端口无效，请填写 1024 到 65535 之间的端口。",
	"invalid_ext_bridge_settings":              "浏览器扩展接入参数无效，请检查后重试。",
	"ext_bridge_port_in_use":                   "浏览器扩展代理端口已被占用，请更换端口后重试。",
	"ext_bridge_not_running":                   "请先开启浏览器扩展接入后再配置系统分流。",
	"ext_bridge_unavailable":                   "浏览器扩展接入服务暂未就绪，请稍后重试。",
	"cert_not_trusted":                         "请先安装并信任本机专用证书，再开启系统自动分流。",
	"cert_install_cancelled":                   "已取消安装证书；尚未信任本机专用证书前浏览器会拦截扩展连接。",
	"cert_uninstall_cancelled":                 "已取消卸载本机专用证书。",
	"cert_install_failed":                      "安装本机专用证书失败，请检查系统权限后重试。",
	"cert_uninstall_failed":                    "卸载本机专用证书失败，请检查系统权限后重试。",
	"sysproxy_busy":                            "另一项系统分流操作正在进行，请完成后重试。",
	"sysproxy_owner_changed":                   "系统分流已由另一款应用接管，请刷新后再点击切回。",
	"ext_bridge_rollback_failed":               "未能完整还原桥接配置，请检查系统分流和监听端口。",
	"sysproxy_conflict_pac":                    "检测到系统当前正在使用其他自动代理脚本，已保留原有设置；你可在下方手动分流中添加 1 行规则。",
	"sysproxy_no_network_service":              "未找到可用的系统网络服务，请改用下方手动分流规则。",
	"sysproxy_apply_cancelled":                 "已取消开启系统自动分流。",
	"sysproxy_restore_cancelled":               "已取消恢复系统分流设置，可稍后在高级设置中手动清理。",
	"sysproxy_apply_failed":                    "自动配置系统分流失败，请改用下方手动分流规则。",
	"sysproxy_read_failed":                     "无法读取系统分流，请检查网络服务后重试。",
	"sysproxy_restore_failed":                  "恢复系统分流设置失败，请检查系统网络设置。",
}

func message(code string) string {
	if text, ok := messageByCode[code]; ok {
		return text
	}
	return "操作未完成，请检查输入或诊断信息。"
}

func (s *Service) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	if r.Host != strings.TrimPrefix(s.Endpoint.URL, "http://") {
		fail(w, errors.New("origin_refused"))
		return
	}
	if strings.HasPrefix(r.URL.Path, "/v1/") {
		s.mu.RLock()
		g := s.Gateway
		s.mu.RUnlock()
		if g == nil {
			fail(w, errors.New("gateway_unavailable"))
		} else {
			g.ServeHTTP(w, r)
		}
		return
	}
	if origin := r.Header.Get("Origin"); origin != "" && origin != s.Endpoint.URL {
		fail(w, errors.New("origin_refused"))
		return
	}
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "none" && site != "same-origin" {
		fail(w, errors.New("origin_refused"))
		return
	}
	if (r.Method == "GET" || r.Method == "HEAD") && (r.URL.Path == "/extbridge.pac" || r.URL.Path == "/kwp-extbridge.pac") {
		w.Header().Set("Content-Type", "application/x-ns-proxy-autoconfig; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		if r.Method != "HEAD" {
			_, _ = io.WriteString(w, s.extBridgePACScript(r.Context()))
		}
		return
	}
	if r.Method == "GET" || r.Method == "HEAD" {
		name := strings.TrimPrefix(r.URL.Path, "/")
		if name == "" {
			name = "index.html"
		}
		if !strings.Contains(name, "/") && (strings.HasSuffix(name, ".html") || strings.HasSuffix(name, ".css") || strings.HasSuffix(name, ".js")) {
			if asset, ok := s.frontendAsset(name); ok {
				w.Header().Set("Content-Type", asset.contentType)
				w.Header().Set("Cache-Control", "no-cache")
				w.Header().Set("ETag", asset.etag)
				w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'; connect-src 'self'; img-src 'self' data:; frame-ancestors 'none'; base-uri 'none'")
				if matchesETag(r.Header.Values("If-None-Match"), asset.etag) {
					w.WriteHeader(http.StatusNotModified)
					return
				}
				if r.Method != "HEAD" {
					_, _ = w.Write(asset.body)
				}
				return
			}
		}
	}
	if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+s.Endpoint.Key)) != 1 {
		fail(w, errors.New("unauthorized"))
		return
	}
	if r.URL.Path == "/api/health" && r.Method == "GET" {
		reply(w, 200, core.Document{"version": Version, "buildId": BuildID, "pid": os.Getpid(), "state": "running", "isolated": true})
		return
	}
	if r.Method == http.MethodGet {
		switch r.URL.Path {
		case "/api/state":
			s.serveState(w, r)
			return
		case "/api/events":
			s.serveEvents(w, r)
			return
		}
	}
	var input core.Document
	if r.Method == "POST" {
		if r.Header.Get("Origin") != s.Endpoint.URL {
			fail(w, errors.New("origin_refused"))
			return
		}
		media, _, e := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if e != nil || media != "application/json" {
			fail(w, errors.New("invalid_content_type"))
			return
		}
		bodyLimit := 32 << 10
		if r.URL.Path == "/api/work/conversations/rebind" {
			bodyLimit = 2 << 20
		} else if r.URL.Path == "/api/backup/import" {
			bodyLimit = 8 << 20
		}
		r.Body = http.MaxBytesReader(w, r.Body, int64(bodyLimit)+1)
		b, e := io.ReadAll(r.Body)
		if r.URL.Path == "/api/backup/import" && len(b) > bodyLimit {
			fail(w, errors.New("backup_too_large"))
			return
		}
		if e != nil || len(b) > bodyLimit || json.Unmarshal(b, &input) != nil || input == nil {
			fail(w, errors.New("invalid_json"))
			return
		}
	} else if r.Method != "GET" {
		fail(w, errors.New("not_found"))
		return
	}
	out, e := s.action(r.Context(), r.Method, r.URL.Path, input)
	if e != nil {
		fail(w, e)
		return
	}
	status := http.StatusOK
	if (r.URL.Path == "/api/actions" || r.URL.Path == "/api/daemon/stop" || r.URL.Path == "/api/service" || r.URL.Path == "/api/updates/download" || r.URL.Path == "/api/updates/rollback") && r.Method == "POST" {
		status = http.StatusAccepted
	}
	reply(w, status, out)
}
func (s *Service) readFrontend(name string) ([]byte, bool) {
	asset, ok := s.frontendAsset(name)
	return asset.body, ok
}

func (s *Service) openExternalHTTPS(rawURL, invalidCode string) (core.Document, error) {
	safeURL, err := platform.ValidateExternalHTTPURL(rawURL)
	if err != nil || !strings.HasPrefix(safeURL, "https://") {
		return nil, errors.New(invalidCode)
	}
	opener := s.OpenURL
	if opener == nil {
		opener = platform.OpenExternalURL
	}
	if err := opener(safeURL); err != nil {
		return nil, errors.New("open_url_failed")
	}
	return core.Document{"ok": true, "url": safeURL}, nil
}

func (s *Service) exportAction(ctx context.Context, path, prefix string, in core.Document, includeReport bool) (core.Document, error) {
	if s.Extra == nil {
		return nil, errors.New("native_preview_unavailable")
	}
	report, err := s.Extra(ctx, path, in)
	if err != nil {
		return nil, err
	}
	savedPath, err := s.writeExportJSON(prefix, report)
	if err != nil {
		return nil, err
	}
	result := core.Document{"ok": true, "path": savedPath}
	if includeReport {
		result["report"] = report
	}
	return result, nil
}

func (s *Service) updatesAction(ctx context.Context, path string, in core.Document) (core.Document, error) {
	if s.Updates == nil {
		return nil, errors.New("updates_unavailable")
	}
	if path != "/api/updates/open-release" {
		defer s.InvalidateState("updates")
	}
	switch path {
	case "/api/updates/check":
		st, err := s.Updates.CheckNow(ctx)
		return core.Document{"ok": err == nil, "updates": st}, nil
	case "/api/updates/download":
		st, err := s.Updates.StartDownloadAndApply()
		if err != nil {
			return nil, err
		}
		return core.Document{"ok": true, "updates": st}, nil
	case "/api/updates/cancel":
		return core.Document{"ok": true, "updates": s.Updates.Cancel()}, nil
	case "/api/updates/rollback":
		st, err := s.Updates.StartRollback()
		if err != nil {
			return nil, err
		}
		return core.Document{"ok": true, "updates": st}, nil
	case "/api/updates/open-release":
		st := s.Updates.State()
		rawURL := ""
		switch avail := st["available"].(type) {
		case *appupdate.AvailableRelease:
			if avail != nil {
				rawURL = avail.ReleaseURL
			}
		case core.Document:
			rawURL = core.String(avail["releaseUrl"])
		case map[string]any:
			rawURL = core.String(avail["releaseUrl"])
		}
		if rawURL == "" {
			rawURL = core.String(st["releaseUrl"])
		}
		return s.openExternalHTTPS(rawURL, "release_url_unavailable")
	case "/api/updates/settings":
		var autoCheck *bool
		if raw, ok := in["autoCheck"]; ok {
			b, valid := raw.(bool)
			if !valid {
				return nil, errors.New("invalid_update_settings")
			}
			autoCheck = &b
		}
		channel := ""
		if raw, ok := in["channel"]; ok {
			c, valid := raw.(string)
			if !valid || (c != "stable" && c != "preview") {
				return nil, errors.New("invalid_update_settings")
			}
			channel = c
		}
		changedChannel := s.Hotpatch != nil && channel != "" && s.Updates.State()["channel"] != channel
		st, err := s.Updates.UpdateSettings(autoCheck, channel)
		if err != nil {
			return nil, err
		}
		if changedChannel {
			s.Hotpatch.OnChannelChanged()
		}
		return core.Document{"ok": true, "updates": st}, nil
	}
	return nil, errors.New("not_found")
}

func (s *Service) action(ctx context.Context, method, path string, in core.Document) (any, error) {
	if method == "GET" {
		switch path {
		case "/api/state":
			return s.State()
		case "/api/diagnostics/export":
			if s.Extra == nil {
				return nil, errors.New("native_preview_unavailable")
			}
			return s.Extra(ctx, path, nil)
		case "/api/providers":
			return core.Providers(), nil
		case "/api/proxy/system":
			info := core.DetectSystemProxy(ctx)
			return core.Document{"available": info.Available, "url": core.MaskProxyURL(info.URL), "source": info.Source}, nil
		case "/api/service":
			return s.lifecycleAction(ctx, core.Document{"action": "status-service"})
		case "/api/updates/hotpatch":
			if s.Hotpatch == nil {
				return nil, errors.New("hotpatch_unavailable")
			}
			return core.Document{"hotpatch": s.Hotpatch.Status()}, nil
		case "/api/updates":
			if s.Updates == nil {
				return core.Document{"currentVersion": Version, "buildId": BuildID, "state": "local"}, nil
			}
			return s.Updates.State(), nil
		}
	}
	if method == "POST" {
		switch path {
		case "/api/connections/login":
			return s.providerLoginAction(ctx, in)
		case "/api/connections/probe":
			return s.probeConnection(ctx, in)
		case "/api/open-url":
			return s.openExternalHTTPS(core.String(in["url"]), "invalid_external_url")
		case "/api/diagnostics/export":
			return s.exportAction(ctx, path, "kimi-work-plus-diagnostics", nil, true)
		case "/api/usage/export":
			return s.exportAction(ctx, path, "kimi-work-plus-usage", in, false)
		case "/api/updates/hotpatch/check", "/api/updates/hotpatch/apply", "/api/updates/hotpatch/rollback":
			return s.hotpatchAction(ctx, path)
		case "/api/updates/check", "/api/updates/download", "/api/updates/cancel", "/api/updates/rollback", "/api/updates/open-release", "/api/updates/settings":
			return s.updatesAction(ctx, path, in)
		case "/api/workspace", "/api/models", "/api/connections", "/api/connections/delete", "/api/subagents", "/api/translation", "/api/budget/save", "/api/integration-mode", "/api/kimi-k3-compatibility", "/api/auto-takeover", "/api/proxy", "/api/resilience", "/api/sidebar-menu", "/api/prompt-prediction":
			return s.configure(path, in)
		case "/api/ext-bridge":
			return s.saveExtBridge(ctx, in)
		case "/api/ext-bridge/takeover":
			return s.extBridgeTakeoverAction(ctx, in)
		case "/api/ext-bridge/cert/install":
			return s.extBridgeCertAction(ctx, true)
		case "/api/ext-bridge/cert/uninstall":
			return s.extBridgeCertAction(ctx, false)
		case "/api/ext-bridge/sysproxy/apply":
			return s.extBridgeSysProxyAction(ctx, true)
		case "/api/ext-bridge/sysproxy/restore":
			return s.extBridgeSysProxyAction(ctx, false)
		case "/api/ext-bridge/test":
			return s.extBridgeTestAction(ctx)
		case "/api/desktop-launcher":
			return s.desktopLauncherAction(in)
		case "/api/desktop-launcher/reveal":
			return s.desktopLauncherRevealAction()
		case "/api/backup/export", "/api/backup/import":
			return s.backupAction(ctx, path, in)
		case "/api/gateway/credentials":
			s.mu.RLock()
			g := s.Gateway
			s.mu.RUnlock()
			tokenProvider, ok := g.(interface{ Token() string })
			if !ok || tokenProvider.Token() == "" {
				return nil, errors.New("gateway_unavailable")
			}
			return core.Document{"ok": true, "baseUrl": s.Endpoint.URL + "/v1", "apiKey": tokenProvider.Token()}, nil
		case "/api/actions", "/api/context", "/api/kernel-tuning", "/api/tools", "/api/web-tools", "/api/quota/code", "/api/quota/magpie", "/api/work/conversations/rebind", "/api/work/conversations/search", "/api/work/conversations/export", "/api/work/conversations/open-workspace", "/api/accounts/quotas/refresh":
			if s.Extra != nil {
				if path == "/api/context" || path == "/api/kernel-tuning" || path == "/api/tools" || path == "/api/web-tools" || path == "/api/quota/code" || path == "/api/quota/magpie" || path == "/api/work/conversations/rebind" {
					defer s.InvalidateState("policies")
				}
				return s.Extra(ctx, path, in)
			}
		case "/api/translation/preview", "/api/translation/from-connection":
			return s.translationAction(ctx, path, in)
		case "/api/discovery":
			result, e := s.discover(ctx, in)
			if e != nil {
				return nil, e
			}
			return core.Document{"discovery": result}, nil
		case "/api/model-search":
			return s.search(in)
		case "/api/service":
			if core.String(in["action"]) == "restart-daemon" {
				if s.stop == nil {
					return nil, errors.New("daemon_restart_unavailable")
				}
				if err := ReplaceDaemon(s.StateDir); err != nil {
					return nil, err
				}
				go s.stopDaemon()
				return core.Document{"operation": core.Document{"action": "restart-daemon", "state": "stopping", "endpoint": s.Endpoint.URL}}, nil
			}
			return s.lifecycleAction(ctx, in)
		case "/api/migration/resume":
			if s.Migration == nil {
				return core.Document{"ok": true, "migration": core.Document{"status": "not_needed"}}, nil
			}
			defer s.InvalidateState("config")
			if _, err := s.Migration.ResumeInteractive(); err != nil {
				return nil, err
			}
			if s.OnConfig != nil {
				if d, _, readErr := s.Store.Read(); readErr == nil {
					_ = s.OnConfig(d)
				}
			}
			state, err := s.State()
			return core.Document{"ok": true, "migration": s.Migration.Status(), "state": state}, err
		case "/api/daemon/stop":
			if s.stop == nil {
				return nil, errors.New("daemon_stop_unavailable")
			}
			go s.stopDaemon()
			return core.Document{"operation": core.Document{"action": "stop-daemon", "state": "stopping"}}, nil
		}
	}
	if method == "GET" && (path == "/api/quota/code" || path == "/api/quota/magpie" || path == "/api/accounts" || path == "/api/accounts/quotas" || path == "/api/work/swarm" || path == "/api/work/conversations") && s.Extra != nil {
		return s.Extra(ctx, path, nil)
	}
	expected := map[string]string{"/api/usage/query": "POST", "/api/usage/export": "GET", "/api/usage/clear": "POST", "/api/quota": "GET", "/api/quota/refresh": "POST", "/api/quota/sources": "POST", "/api/budget": "GET"}
	if want, ok := expected[path]; ok {
		if method != want {
			return nil, errors.New("not_found")
		}
		if s.Extra != nil {
			return s.Extra(ctx, path, in)
		}
	}
	return nil, errors.New("native_preview_unavailable")
}
func (s *Service) configure(path string, in core.Document) (any, error) {
	if path == "/api/translation" {
		return s.saveTranslation(in)
	}
	if path == "/api/proxy" {
		return s.saveProxy(in)
	}
	s.mutation.Lock()
	defer s.mutation.Unlock()
	// Credentials staged by this save are discarded when it fails before the
	// configuration is durable. A failure after the commit leaves them active,
	// because the committed document already refers to them.
	var pending []string
	var previous core.Document
	var removed core.ConnectionRemoval
	d, rev, e := s.Store.Prepare(core.String(in["revision"]), func(d core.Document) error {
		previous = cloneDocument(d)
		switch path {
		case "/api/workspace":
			if _, ok := in["models"].([]any); !ok {
				return errors.New("invalid_models")
			}
			if _, ok := in["connections"].([]any); !ok {
				return errors.New("invalid_connections")
			}
			mergeModels := core.MergeModels
			if raw, exists := in["pruneSubagents"]; exists {
				prune, ok := raw.(bool)
				if !ok {
					return errors.New("invalid_models")
				}
				if prune {
					mergeModels = core.MergeModelsPruningReferences
				}
			}
			if e := mergeModels(d, core.Rows(in["models"])); e != nil {
				return e
			}
			changes, e := core.MergeConnections(d, core.Rows(in["connections"]))
			if e != nil {
				return e
			}
			if e = core.Validate(d); e != nil {
				return e
			}
			var staged []string
			if staged, e = s.stageConnectionSave(previous, d, in, changes); e == nil {
				pending = staged
			}
			return e
		case "/api/models":
			if _, ok := in["models"].([]any); !ok {
				return errors.New("invalid_models")
			}
			return core.MergeModels(d, core.Rows(in["models"]))
		case "/api/connections":
			if _, ok := in["connections"].([]any); !ok {
				return errors.New("invalid_connections")
			}
			changes, e := core.MergeConnections(d, core.Rows(in["connections"]))
			if e != nil {
				return e
			}
			if e = core.Validate(d); e != nil {
				return e
			}
			var staged []string
			if staged, e = s.stageConnectionSave(previous, d, in, changes); e == nil {
				pending = staged
			}
			return e
		case "/api/connections/delete":
			receipt, err := deleteConnection(d, in)
			if err != nil {
				return err
			}
			removed = receipt
			return core.Validate(d)
		case "/api/budget/save":
			if core.String(in["revision"]) == "" {
				return core.ErrConflict
			}
			return core.MergeBudget(d, in["budget"])
		case "/api/subagents":
			policy, err := core.NormalizeSubagents(in, core.Rows(d["models"]))
			if err != nil {
				return err
			}
			d["subagents"] = map[string]any(policy)
		case "/api/integration-mode":
			if core.String(in["revision"]) == "" {
				return core.ErrConflict
			}
			return core.SetIntegrationMode(d, core.String(in["mode"]))
		case "/api/kimi-k3-compatibility":
			if core.String(in["revision"]) == "" {
				return core.ErrConflict
			}
			enabled, ok := in["enabled"].(bool)
			if !ok || core.IntegrationMode(d) != core.IntegrationModeGateway {
				return errors.New("invalid_kimi_k3_compatibility")
			}
			d[core.KimiK3CompatibilityKey] = enabled
		case "/api/auto-takeover":
			if core.String(in["revision"]) == "" {
				return core.ErrConflict
			}
			enabled, ok := in["enabled"].(bool)
			if !ok {
				return errors.New("invalid_auto_takeover")
			}
			d[core.AutoTakeoverKey] = enabled
		case "/api/resilience":
			if core.String(in["revision"]) == "" {
				return core.ErrConflict
			}
			cur := core.ReadResilienceSettings(d)
			if raw, exists := in["enabled"]; exists {
				v, ok := raw.(bool)
				if !ok {
					return errors.New("invalid_resilience_settings")
				}
				cur.Enabled = v
			}
			if raw, exists := in["retryTransient"]; exists {
				v, ok := raw.(bool)
				if !ok {
					return errors.New("invalid_resilience_settings")
				}
				cur.RetryTransient = v
			}
			if raw, exists := in["notifyErrors"]; exists {
				v, ok := raw.(bool)
				if !ok {
					return errors.New("invalid_resilience_settings")
				}
				cur.NotifyErrors = v
			}
			return core.MergeResilienceSettings(d, cur)
		case "/api/prompt-prediction":
			if core.String(in["revision"]) == "" {
				return core.ErrConflict
			}
			enabled, ok := in["enabled"].(bool)
			if !ok {
				return errors.New("invalid_prompt_prediction_settings")
			}
			core.SetPromptPrediction(d, enabled)
		case "/api/sidebar-menu":
			if core.String(in["revision"]) == "" {
				return core.ErrConflict
			}
			enabled, ok := in["enabled"].(bool)
			if !ok {
				return errors.New("invalid_sidebar_menu_settings")
			}
			return core.MergeSidebarMenuSettings(d, core.SidebarMenuSettings{Enabled: enabled})
		}
		return nil
	})
	if e != nil {
		return nil, e
	}
	d, _, e = s.Store.Commit(d, rev)
	if e != nil {
		// The commit may have failed after writing the recovery journal that the
		// next start applies, so only unreferenced keys are removed here.
		s.discardStagedCredentials(pending)
		return nil, e
	}
	defer s.InvalidateState("config")
	if path == "/api/workspace" || path == "/api/connections" {
		s.finishProviderSave(previous, d, in)
	}
	if len(removed.CredentialRefs) > 0 {
		defer s.discardUnreferencedCredentials(removed.CredentialRefs, "")
	}
	if path == "/api/workspace" || path == "/api/models" || path == "/api/connections" || path == "/api/connections/delete" {
		if mgr := s.extBridgeManager(); mgr != nil {
			mgr.BumpModelsConfigRev()
		}
	}
	if s.OnConfig != nil {
		if e = s.OnConfig(d); e != nil {
			return nil, e
		}
	}
	syncRequired := autoSyncPath(path) && catalogSurfaceDigest(previous) != catalogSurfaceDigest(d)
	if s.ScheduleAutoSync != nil {
		// A save that only touches a gateway-side field leaves the Kimi catalog
		// alone; the coordinator compares the two documents itself.
		s.ScheduleAutoSync(path, previous, d)
	}
	state, e := s.stateWithDoc(d, core.Revision(d))
	result := core.Document{"ok": true, "state": state, "syncRequired": syncRequired}
	if removed.ConnectionID != "" {
		result["removed"] = removed
	}
	return result, e
}

// cloneDocument is the document as it was before a save: the merge helpers only
// replace the rows they own, but a caller must never see a mutated history.
func cloneDocument(d core.Document) core.Document {
	if d == nil {
		return nil
	}
	copy := make(core.Document, len(d))
	for k, v := range d {
		copy[k] = cloneDocumentValue(v)
	}
	return copy
}

func cloneDocumentValue(value any) any {
	switch v := value.(type) {
	case core.Document:
		if v == nil {
			return nil
		}
		return map[string]any(cloneDocument(v))
	case map[string]any:
		if v == nil {
			return nil
		}
		return map[string]any(cloneDocument(v))
	case []any:
		if v == nil {
			return nil
		}
		copy := make([]any, len(v))
		for i, row := range v {
			copy[i] = cloneDocumentValue(row)
		}
		return copy
	case []string:
		if v == nil {
			return nil
		}
		out := make([]any, len(v))
		for i, value := range v {
			out[i] = value
		}
		return out
	default:
		return value
	}
}

func (s *Service) writeExportJSON(prefix string, value any) (string, error) {
	data, err := marshalExportJSON(value)
	if err != nil {
		return "", errors.New("export_write_failed")
	}
	base := prefix + "-" + time.Now().Format("20060102-150405")

	primaryDir := strings.TrimSpace(s.ExportDir)
	if primaryDir == "" {
		if home, homeErr := os.UserHomeDir(); homeErr == nil && strings.TrimSpace(home) != "" {
			primaryDir = filepath.Join(home, "Downloads")
		}
	}
	if primaryDir != "" {
		if info, statErr := os.Stat(primaryDir); statErr == nil && info.IsDir() {
			if saved, writeErr := writePrivateExportFile(primaryDir, base, data); writeErr == nil {
				return saved, nil
			}
		}
	}
	if strings.TrimSpace(s.StateDir) != "" {
		fallbackDir := filepath.Join(s.StateDir, "exports")
		if mkErr := os.MkdirAll(fallbackDir, 0o700); mkErr == nil {
			if saved, writeErr := writePrivateExportFile(fallbackDir, base, data); writeErr == nil {
				return saved, nil
			}
		}
	}
	return "", errors.New("export_write_failed")
}

func marshalExportJSON(value any) ([]byte, error) {
	var raw []byte
	switch typed := value.(type) {
	case json.RawMessage:
		raw = typed
	case []byte:
		raw = typed
	}
	if len(raw) > 0 {
		var buf bytes.Buffer
		if err := json.Indent(&buf, raw, "", "  "); err == nil {
			buf.WriteByte('\n')
			return buf.Bytes(), nil
		}
	}
	encoded, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(encoded, '\n'), nil
}

func writePrivateExportFile(dir, base string, data []byte) (string, error) {
	const maxAttempts = 1000
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		name := base + ".json"
		if attempt > 1 {
			name = base + "-" + strconv.Itoa(attempt) + ".json"
		}
		target := filepath.Join(dir, name)
		// O_EXCL is what makes the suffix a guarantee rather than a guess: two
		// exports in the same second each get their own file, and the loser
		// moves on instead of truncating the winner.
		file, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			if errors.Is(err, os.ErrExist) {
				continue
			}
			return "", err
		}
		// The body is written, flushed and closed before the name is reported, so
		// a reader never sees a file this call is still filling. A failure removes
		// the partial file instead of leaving a truncated export behind.
		_, writeErr := file.Write(data)
		if writeErr == nil {
			writeErr = file.Sync()
		}
		if closeErr := file.Close(); writeErr == nil {
			writeErr = closeErr
		}
		if writeErr != nil {
			_ = os.Remove(target)
			return "", writeErr
		}
		return target, nil
	}
	return "", os.ErrExist
}

func (s *Service) hotpatchAction(ctx context.Context, path string) (core.Document, error) {
	if s.Hotpatch == nil {
		return nil, errors.New("hotpatch_unavailable")
	}
	var status hotpatch.Status
	var err error
	switch path {
	case "/api/updates/hotpatch/check":
		status, err = s.Hotpatch.Check(ctx)
	case "/api/updates/hotpatch/apply":
		status, err = applyHotpatch(ctx, s.Hotpatch)
	case "/api/updates/hotpatch/rollback":
		status, err = s.Hotpatch.Rollback()
		if err == nil {
			err = SyncHotpatchOverrides(s.Hotpatch)
		}
	}
	reload := err == nil && path != "/api/updates/hotpatch/check" && status.FrontendChanged
	defer s.invalidateState(&reload, "hotpatch")
	if errors.Is(err, hotpatch.ErrBusy) {
		return nil, errors.New("operation_busy")
	}
	result := core.Document{"ok": err == nil, "hotpatch": status}
	if err != nil && (errors.Is(err, errHotpatchModelHints) || errors.Is(err, errHotpatchCompatRules)) {
		return nil, err
	}
	if path != "/api/updates/hotpatch/check" {
		result["reloadUI"] = status.FrontendChanged
	}
	return result, nil
}

func (s *Service) State() (core.Document, error) {
	d, rev, err := s.configSnapshot(s.configInfo())
	if err != nil {
		return nil, err
	}
	return s.stateWithDoc(cloneDocument(d), rev)
}

func (s *Service) stateWithDoc(d core.Document, rev string) (core.Document, error) {
	s.mu.RLock()
	g := s.Gateway
	s.mu.RUnlock()
	var gatewayState core.Document
	if source, ok := g.(interface {
		StateWithDoc(core.Document, string) core.Document
	}); ok {
		gatewayState = source.StateWithDoc(d, rev)
	} else if source, ok := g.(interface{ State() core.Document }); ok {
		gatewayState = source.State()
	}
	var connections []any
	if _, hasConnections := gatewayState["connections"]; !hasConnections {
		connections = connectionRows(d, s.Keys)
	}
	updatesDoc := core.Document{"currentVersion": Version, "buildId": BuildID, "state": "local"}
	if s.Updates != nil {
		updatesDoc = s.Updates.State()
	}
	state := core.Document{
		"schemaVersion": 1, "revision": rev, "capabilities": core.Document{"modelEditor": core.Document{"upstreamProtocol": true}},
		"configuration": core.Document{"state": "ready", "file": "gateway.json"}, "service": s.serviceStatus(), "updates": updatesDoc,
		"gateway": core.Document{"state": "unavailable", "modelCount": 0, "activeRequests": 0}, "models": d["models"],
		"connections": core.Document{"active": connections, "saved": connections, "restartRequired": false, "apply": core.Document{"state": "applied"}},
		"connection":  core.Document{"active": core.Document{}, "saved": core.Document{}, "environment": core.Document{"apiKeySet": false, "tokenSet": true}},
		"subagents":   core.Document{"configured": core.Document{"mode": "inherit"}, "policy": core.Document{"mode": "inherit"}, "runtime": core.Document{"state": "inherit", "mode": "inherit"}},
		"integration": core.Document{"state": "unchecked", "imported": false, "reason": "native_preview_unavailable", "desktop": core.Document{"state": "unavailable", "reason": "native_preview_unavailable"}, "autoSync": core.Document{"state": autoSyncIdle, "reason": "", "updatedAt": int64(0), "pending": false}},
		"kimiProcess": core.Document{"running": nil, "state": "unknown"}, "context": core.Document{"policy": core.Document{"mode": "inherit"}, "status": "unavailable"},
		"tools": core.Document{"available": false, "reason": "native_preview_unavailable", "servers": []any{}}, "search": core.Document{"status": "unavailable"},
		"metrics": core.Document{"requests": 0, "errors": 0}, "modelSpeeds": core.Document{}, "diagnostics": core.Document{"operationLog": core.Document{"available": false, "retained": 0, "limit": diagnosticsEventLimit, "lastAt": int64(0), "reason": "diagnostics_unconfigured"}}, "setup": core.Document{"revealed": false, "intranet": core.Document{"passed": false}}, "operation": nil,
		"integrationMode":     core.IntegrationMode(d),
		"kimiK3Compatibility": core.KimiK3Compatibility(d),
		"autoTakeover":        core.AutoTakeover(d),
		"proxy":               s.proxyState(d),
		"resilience":          core.ReadResilienceSettings(d),
		"extBridge":           s.extBridgeState(d),
		"desktopLauncher":     s.desktopLauncherState(),
		"recentAlerts":        []any{},
		"kernelTuning": core.Document{
			"policy":           core.Document{"imageMode": "inherit", "subagentMode": "inherit"},
			"status":           "inherit",
			"officialDefaults": officialKernelDefaults(),
		},
	}
	for k, v := range gatewayState {
		state[k] = v
	}
	core.Object(state["gateway"])["url"] = s.Endpoint.URL + "/v1"
	if s.Migration != nil {
		state["migration"] = s.Migration.Status()
	}
	var native core.Document
	if s.nativeWithDoc != nil {
		native = s.nativeWithDoc(d, rev)
	} else if s.NativeState != nil {
		native = s.NativeState()
	}
	for k, v := range native {
		state[k] = v
	}
	if _, exists := state["directMode"]; !exists {
		state["directMode"] = directModeBase(d)
	}
	if _, exists := state["translation"]; !exists {
		settings, err := savedTranslationSettings(d)
		if err != nil {
			return nil, err
		}
		runtimeState, reason := "inactive", "no_managed_child"
		if !settings.Enabled {
			runtimeState, reason = "disabled", "translation_disabled"
		}
		state["translation"] = s.translationState(d, settings, core.Document{"state": runtimeState, "reason": reason})
	}
	if _, exists := state["promptPrediction"]; !exists {
		state["promptPrediction"] = core.Document{"enabled": core.PromptPrediction(d), "available": false, "reason": "后台组件尚未就绪，请稍候"}
	}
	if _, exists := state["sidebarMenu"]; !exists {
		sb := core.ReadSidebarMenuSettings(d)
		sbState, sbReason := "inactive", "no_managed_child"
		if !sb.Enabled {
			sbState, sbReason = "disabled", "sidebar_menu_disabled"
		}
		state["sidebarMenu"] = core.Document{
			"enabled": sb.Enabled,
			"runtime": core.Document{"state": sbState, "reason": sbReason},
		}
	}
	if s.Hotpatch != nil {
		state["hotpatch"] = s.Hotpatch.Status()
	}
	return state, nil
}
