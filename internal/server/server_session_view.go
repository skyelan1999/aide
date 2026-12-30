package server

import (
	"aide/internal/localmounts"
	"context"
	"io"
	"net/http"
	"os"
	"sync"
	"sync/atomic"
	"time"
)

func makeSessionHistoryView(s *Session, limit int) sessionHistoryView {
	return makeSessionHistoryViewWithOptions(s, limit, false)
}

func makeSessionHistoryViewWithOptions(s *Session, limit int, snapshotMetadataOnly bool) sessionHistoryView {
	view := *s
	runsTotal, messagesTotal := len(view.Runs), len(view.Messages)
	var sessionUsage TokenUsage
	runningRuns := 0
	for _, run := range s.Runs {
		if run == nil {
			continue
		}
		if run.Status == "running" {
			runningRuns++
		}
		sessionUsage.Prompt += run.Usage.Prompt
		sessionUsage.Completion += run.Usage.Completion
		sessionUsage.Total += run.Usage.Total
		sessionUsage.Estimated = sessionUsage.Estimated || run.Usage.Estimated
	}
	if limit > 0 {
		if runsTotal > limit {
			view.Runs = append([]*Task(nil), view.Runs[runsTotal-limit:]...)
		}
		if messagesTotal > limit {
			view.Messages = append([]Message(nil), view.Messages[messagesTotal-limit:]...)
		}
	}
	if snapshotMetadataOnly {
		// The timeline reads timing/status metadata only. Keep full provider
		// payloads in storage and the dedicated request-evidence endpoint instead
		// of repeatedly downloading them with every active-session refresh.
		runs := make([]*Task, len(view.Runs))
		for i, run := range view.Runs {
			if run == nil {
				continue
			}
			trimmed := *run
			trimmed.RequestSnapshots = make([]RequestSnapshot, len(run.RequestSnapshots))
			for j, snapshot := range run.RequestSnapshots {
				snapshot.Messages = nil
				snapshot.Tools = nil
				snapshot.Body = nil
				snapshot.bodyChunks = nil
				snapshot.bodySize = 0
				trimmed.RequestSnapshots[j] = snapshot
			}
			runs[i] = &trimmed
		}
		view.Runs = runs
	}
	return sessionHistoryView{Session: &view, RunsTotal: runsTotal, RunningRuns: runningRuns, MessagesTotal: messagesTotal, HasOlder: runsTotal > len(view.Runs) || messagesTotal > len(view.Messages), SessionUsage: sessionUsage}
}

// assistantSessionKind 小秘系统会话的 Kind 标记。全应用恰好一个，永久置顶、不可归档/删除。
const assistantSessionKind = "assistant"

type App struct {
	localMCP       localMCPSetting
	officePreviews officePreviewCache
	storageScan    storageScanManager
	semanticCorpus semanticCorpusCache
	lan            lanAccess

	incidents                 incidentJournal
	executionEnvironment      *executionEnvironment
	assistantEngine           string // operator-selected startup choice; never a plugin capability
	assistantEngineExplicit   bool   // explicit AIDE_ASSISTANT_ENGINE=builtin must not yield to plugins
	mixSoulCalls              pluginCallQueues
	mu                        sync.Mutex
	approvalGrace             time.Duration // 辅助审批返回推荐方案后的自动执行等待时间
	workspaceConfigMu         sync.RWMutex  // serializes workspace defaults/commits with workspace-bound operations
	historyMu                 sync.Mutex
	filesMu                   sync.Mutex
	transferMu                sync.Mutex
	transferManager           *transferManager
	skillLibraryMu            sync.Mutex
	skillLibraryGate          chan struct{}
	workspace, reference      *os.Root
	workPath, dataPath, token string
	settings                  Settings
	kvCache                   *kvCacheManager
	approvalPolicy            ApprovalPolicy
	approvalGrants            map[string]sessionApprovalGrant
	approvalAudit             *approvalAuditLog
	capabilityChecks          map[string]CapabilityCheck
	capabilityChecking        bool
	sessions                  map[string]*Session
	benchBridges              map[string]terminalBenchBridge // protected by mu, never persisted
	reminders                 []Reminder
	messageMu                 sync.Mutex
	messageMutations          messageMutationGate
	messages                  *messageCenter
	messageError              string
	cancels                   map[string]context.CancelFunc
	commands                  chan struct{}
	commandInputMu            sync.Mutex
	commandInputs             map[string]*io.PipeWriter
	profilesPath              string
	profileState              ProfilesState
	version                   string
	pluginsPath               string
	pageBalances              map[string]*pageBalanceRecord
	pageBalanceClient         *http.Client
	pluginRegistry            pluginRegistry
	nativeEditorAdmission     sync.RWMutex
	nativeEditorOpening       bool
	nativeEditors             map[string]*nativeEditorLease
	pluginWorkbenchTickets    map[string]pluginWorkbenchTicket
	pluginWorkbenchBridges    map[string]*pluginWorkbenchBridge
	workbenchWrites           workbenchWrites
	pluginViewerTickets       map[string]pluginViewerTicket
	pluginWindowTickets       map[string]pluginWindowTicket
	pluginLifecycle           sync.Mutex
	pluginUpgradeMu           sync.Mutex
	pluginUpdateClient        *http.Client
	pluginRoutingCatalog      marketSnapshot
	pluginRoutingRefresh      time.Time
	pluginRoutingRunning      bool
	marketMu                  sync.Mutex
	marketRefresh             chan struct{}
	marketDownloadMu          sync.Mutex
	marketDownloads           map[string]chan struct{}
	marketCacheMu             sync.Mutex
	marketTreeMu              sync.Mutex
	marketTree                marketGitTreeCache
	marketInstallMu           sync.Mutex
	pluginCalls               pluginCallQueues
	voiceSampleMutations      pluginCallQueues  // independent FIFO per voice profile
	personalityRevisions      map[string]uint64 // guarded by mu; invalidates in-flight drafts
	pluginResources           pluginResourceQueue
	pluginSurface             []byte
	daemons                   *DaemonManager // 协议 v1.2：常驻守护插件管理器
	wsConfigPath              string
	wsSecretsPath             string
	workspaceTrust            *workspaceTrustStore
	wsConfig                  WorkspaceConfig
	wsStartupConfig           *WorkspaceConfig
	wsStartupWarning          string
	wsStartupUnavailableRoot  atomic.Pointer[string]
	localRootOpens            localRootOpenState
	wsSecrets                 workspaceSecrets
	vault                     *SecretVault // 统一加密凭证保险库（#38）
	knowledgeVectors          *knowledgeVectorCache
	// 旧明文模型 API Key 暂存：启动时从 settings.json/环境变量检出、内存暂存待 vault 解锁后加密入库；
	// 不落盘（内存中即 settings.APIKey 的待迁移副本），解锁入库后清空。
	pendingLegacyAPIKey       string
	sshBin, sftpBin           string
	managementMu              sync.Mutex
	sshLifecycleMu            sync.Mutex
	sshLifecycles             map[string]*sshSessionLifecycle
	sshGenerations            map[string]sshSessionVersion
	terminalPins              terminalMasterPins
	localMountConfig          localmounts.Config
	localMountRoots           map[string]*os.Root
	localRoot                 *os.Root
	hostLocal                 string
	workspaceDisplay          string
	containerAbs              string // #61：当前工作区在容器内的绝对路径（EvalSymlinks(workspace.Name())），给模型/run_shell 当 CWD
	cacheContainer            string
	curlBin                   string
	pp365Clients              map[string]*pp365Client
	sourceRegistry            sourcesRegistry
	sourceSecrets             sourcesSecrets
	tokenStats                map[string]TokenDay
	tokenStatsMu              sync.Mutex
	networkUsage              *networkUsageMonitor
	mediaHealth               map[string]mediaHealth
	wsRevision                uint64
	compactingSessions        map[string]bool
	contextCompactionProgress map[string]contextCompactionProgress
	contextCompactionCircuits map[compactionCircuitKey]compactionCircuitState
	retiredRoots              []*os.Root
	worktreeMu                sync.Mutex
	wsRoots                   map[string]*os.Root // 工作区身份 → 打开中的根（R02 运行中任务的工具绑定）
	pricing                   PricingState
	tokenCalls                []TokenCallRec
	buildVersion, buildCommit string
	buildRuntimeMode          string
	updateHTTPClient          *http.Client
	updateAPIBase             string
	updatesMu                 sync.Mutex
	eventMu                   sync.RWMutex
	runtimeStopping           atomic.Bool
	eventSubs                 map[string]map[chan streamEvent]struct{} // SSE 订阅：taskID → subscriber set
	coreEvents                *coreEventJournal                        // schema-versioned durable event cursor per run
	globalSubs                map[chan string]struct{}                 // #60 全局 SSE 订阅者（sessions-changed）
	knowledgeUpdates          knowledgeUpdateState                     // bounded live star-map snapshots
	liveBroker                *StreamBroker                            // #35：aide 主会话实时输出 → 小秘拉取
	liveTaskMu                sync.RWMutex
	liveTaskSess              map[string]string    // #35：taskID → sessionID（把 SSE 增量桥到会话维度）
	personaKey                string               // 内存中的性格解密密码（= 账户密码），不持久化
	personaCustom             map[string]string    // 解锁后：personaID -> 解密出的自定义性格明文
	voiceAgent                *VoiceAgent          // 语音小秘 agent（记忆+历史）
	personalityState          personalityStateFile // 性格演化触发计数/回滚历史（#34，持久化 config/personality-state.json）
	assistantResultsWake      chan struct{}
	assistantSIPCalls         map[string]*assistantSIPCall
	bgCtx                     context.Context
	bgCancel                  context.CancelFunc
	bgWg                      sync.WaitGroup // fire-and-forget 后台 goroutine（标题总结等）追踪，Close 时等待
	bgMu                      sync.Mutex     // 串行化后台 goroutine 注册与 Close 的 Wait
	bgClosing                 bool
	closeOnce                 sync.Once
	webAuthn                  *webAuthnManager // Touch ID / WebAuthn 解锁管理器
	colloqCache               *colloquialCache // 口语化朗读稿 LRU 缓存
	// ── 外部 AI 诊断接口（/api/debug）──
	startedAt      time.Time      // 进程启动时间（uptime 来源）
	refPath        string         // 参考/context 目录宿主路径（挂载摘要用）
	routes         *http.ServeMux // 主路由 mux（debug 鉴权后分发复用）
	handlerOnce    sync.Once      // Handler() 的 mux+鉴权包装只构建一次（避免并发请求时重复写 a.routes 触发 data race）
	handler        http.Handler   // Handler() 缓存的顶层 http.Handler
	debugMu        sync.Mutex     // 保护 errorRing / providerHealth / 审计写
	errorRing      []recentError  // 最近错误环形缓冲（容量 debugErrorRingCap）
	providerHealth providerHealth // 最近一次 Provider 连通性探测缓存
	// ── edge-tts 健康探测缓存（#42）──
	edgeMu        sync.Mutex
	edgeHealth    edgeHealthState
	ttsLastEngine string // 最近一次后端合成实际命中的引擎（edge/azure/unavailable）
	// ── 小秘系统会话密码门（#30）：内存解锁态，锁屏后失效，不持久化 ──
	assistantUnlockMu       sync.Mutex
	assistantRealtimeActive map[string]bool
	voip                    voipRuntime
	assistantUnlocked       map[string]bool
	masterPasswordAttempts  masterPasswordAttempts
	// ── 数据完整性（启动校验 + 周期巡检结果）──
	integrityMu          sync.Mutex
	integrityWorkMu      sync.Mutex // serializes disk scans and baseline transitions without blocking health reads
	integrityUpgradeOnce sync.Once
	integrityRep         IntegrityReport
	integrityUpgrade     *integrityUpgrade
	startupSessions      *startupSessionCache          // constructor, then integrityMu until first ready health response
	lazySessions         map[string]*lazySessionRecord // guarded by mu
	lazySessionMode      bool
	sessionHistoryReader func(string, string) (*Session, error) // per-instance test I/O seam
}
