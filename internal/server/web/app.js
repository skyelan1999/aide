"use strict";
const subGroupState = {}; // 主会话 id -> { collapsed, expandAll }：已归档子会话折叠组状态，跨 loadSessions 重渲染保留
let assistantEntrySession = null; // #62：小秘单例会话引用（独立侧栏槽位）
function renderAssistantEntry(s) {
    assistantEntrySession = s;
    const entry = $('assistant-entry');
    if (!entry)
        return;
    entry.dataset.sessionId = s.id;
    entry.dataset.sessionTitle = voiceAssistantDisplayName();
    entry.querySelector('.assistant-entry-name').textContent = voiceAssistantDisplayName();
    entry.setAttribute('aria-label', voiceAssistantDisplayName());
    entry.title = voiceAssistantDisplayName();
    entry.classList.toggle('active', (state.pendingSessionId || state.session?.id) === s.id);
    entry.classList.toggle('loading', state.pendingSessionId === s.id);
    const compaction = sessionCompactionVisualState(s.id);
    entry.classList.toggle('compacting', compaction === 'compacting');
    entry.classList.toggle('compaction-stalled', compaction === 'stalled');
    const running = s.status === 'running' || !!window.aideAssistantLive?.snapshot().enabled;
    entry.querySelector('.assistant-entry-dot').classList.toggle('live', running);
    entry.onclick = action(() => openAssistantGate(s.id, s.title));
}
function sessionStatusPresentation(s, isSub = false) {
    if (!s?.status)
        return null;
    const status = s.status === 'resumed' ? 'running' : s.status;
    if (status === 'completed') {
        if (!s.checked)
            return { key: 'completed-unread', label: '新结果', icon: '✓' };
        if (isSub && s.autoArchived)
            return { key: 'completed', label: '已完成', icon: '✓' };
        return null;
    }
    const meta = {
        running: { key: 'running', label: '运行中', icon: '' },
        queued: { key: 'queued', label: '排队中', icon: '◷' },
        awaiting_clarification: { key: 'awaiting-clarification', label: '待回答', icon: '?' },
        awaiting_approval: { key: 'awaiting-approval', label: '待审批', icon: '!' },
        paused: { key: 'paused', label: '已暂停', icon: 'Ⅱ' },
        failed: { key: 'failed', label: '失败', icon: '×' },
        interrupted: { key: 'interrupted', label: '已中断', icon: '!' },
        cancelled: { key: 'cancelled', label: '已停止', icon: '■' },
    };
    return meta[status] || null;
}
let sessionListRequest = 0, sessionListPaintKey = '';
async function loadSessions() {
    const scope = recoveryScope(), token = state.token, sequence = ++sessionListRequest;
    const selectedId = state.session?.id, previousTitle = state.session?.title;
    const [sessions, archived] = await Promise.all([api('/sessions'), api('/sessions?archived=1')]);
    if (scope !== recoveryScope() || token !== state.token || sequence !== sessionListRequest)
        return;
    renderSessionList({ scope, token, sessions, archived });
    const selected = state.session;
    // A background title update can arrive after the last run poll has stopped.
    if (selected && selected.id === selectedId && selected.title === previousTitle &&
        selected.kind !== 'assistant' && (!state.pendingSessionId || state.pendingSessionId === selectedId)) {
        const summary = sessions.find((s) => s.id === selectedId) || archived.find((s) => s.id === selectedId);
        if (summary?.title && summary.title !== selected.title) {
            selected.title = summary.title;
            $('session-title').textContent = summary.title;
        }
    }
    return sessions;
}
function renderSessionList(snapshot) {
    if (!snapshot || snapshot.scope !== recoveryScope() || snapshot.token !== state.token)
        return;
    const { sessions, archived } = snapshot;
    for (const session of sessions)
        if (session.kind === 'assistant')
            renderAssistantEntry(session);
    const paintKey = () => JSON.stringify([snapshot.scope, snapshot.token, document.documentElement.lang, state.pendingSessionId || state.session?.id, sessions, archived, subGroupState]);
    if (paintKey() === sessionListPaintKey)
        return;
    const list = document.createDocumentFragment();
    // 层级：无 parentId 为主会话；有 parentId 为子会话。active 列表里的子会话=运行中（未归档），archived 列表里的=完成后自动归档。
    const childrenOf = {}, doneChildrenOf = {}, mains = [];
    sessions.forEach((s) => {
        if (s.kind === 'assistant')
            return; // 小秘走独立槽位，不进普通列表
        if (s.parentId)
            (childrenOf[s.parentId] = childrenOf[s.parentId] || []).push(s);
        else
            mains.push(s);
    });
    archived.forEach((s) => { if (s.parentId)
        (doneChildrenOf[s.parentId] = doneChildrenOf[s.parentId] || []).push(s); });
    if (!sessions.length)
        list.append(el('p', 'sessions-empty', t("还没有会话。\n从一个想法开始吧。")));
    // 单个会话条目（主/子共用）：主会话原样；子会话加 sub-session 缩进类与 ↳ 前缀
    const buildItem = (s, isSub) => {
        const isActive = (state.pendingSessionId || state.session?.id) === s.id;
        const status = sessionStatusPresentation(s, isSub);
        // 未读与执行状态分离：新结果可以独立提醒，选中态不再抹掉执行状态。
        const highlight = status?.key === 'completed-unread';
        const item = el('div', 'session-item' + (isActive ? ' active' : '') + (s.pinned ? ' pinned' : '') + (highlight ? ' status-completed' : '') + (isSub ? ' sub-session' : ''));
        const title = s.title?.trim() || t('未命名会话');
        const numberPrefix = s.number > 0 ? '#' + s.number + ' ' : '';
        item.dataset.sessionId = s.id;
        item.dataset.sessionTitle = title;
        item.dataset.status = s.status || 'idle';
        item.classList.toggle('loading', state.pendingSessionId === s.id);
        item.title = title + (status ? ' · ' + t(status.label) : '');
        if (highlight)
            item.append(el('span', 'session-dot dot-done', ''));
        const summary = el('div', 'session-summary');
        const label = el('button', 'session-label' + (isSub ? ' sub-session-label' : ''));
        label.type = 'button';
        label.id = 'session-select-' + s.id;
        label.setAttribute('aria-label', numberPrefix + title);
        const heading = el('span', 'session-heading');
        if (s.pinned) {
            const pin = el('span', 'session-pin-icon');
            pin.setAttribute('aria-hidden', 'true');
            pin.innerHTML = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M8 3h8l-1 5 3 3v2H6v-2l3-3-1-5Z"/><path d="m12 13-1 8"/></svg>';
            heading.append(pin);
        }
        if (numberPrefix)
            heading.append(el('span', 'session-number', numberPrefix));
        heading.append(el('span', 'session-title', title));
        label.append(heading);
        const preview = String(s.preview || '').trim();
        if (preview)
            item.title += '\n' + preview;
        label.onclick = action(() => selectSession(s.id));
        item.onclick = (event) => {
            if (!event.target.closest('button'))
                label.click();
        };
        const details = el('div', 'session-details');
        summary.append(label, details);
        item.append(summary);
        if (status) {
            const badge = el('button', 'session-status-badge status-' + status.key);
            badge.type = 'button';
            badge.id = 'session-status-' + s.id;
            badge.dataset.status = status.key;
            badge.title = item.title;
            badge.setAttribute('aria-label', item.title);
            const icon = el('span', 'session-status-icon', status.icon);
            icon.setAttribute('aria-hidden', 'true');
            badge.append(icon, el('span', 'session-status-text', t(status.label)));
            badge.onclick = action(async () => {
                await selectSession(s.id);
                if (['awaiting_clarification', 'awaiting_approval'].includes(s.status)) {
                    $('run-controls')?.scrollIntoView({ block: 'nearest' });
                    $('run-action-content')?.querySelector('button,summary,input')?.focus({ preventScroll: true });
                }
            });
            details.append(badge);
        }
        const activity = el('span', 'session-activity-badge');
        activity.hidden = true;
        activity.setAttribute('role', 'status');
        details.append(activity);
        if (preview)
            details.append(el('span', 'session-preview', preview));
        const more = el('button', 'session-more', '⋯');
        more.id = 'session-menu-button-' + s.id;
        more.setAttribute('aria-label', t("会话操作"));
        more.onclick = (e) => {
            e.stopPropagation();
            document.querySelectorAll('.session-menu').forEach((m) => leaveUISurface(m, null, true));
            const menu = el('div', 'session-menu');
            const closeMenu = () => { leaveUISurface(menu, null, true); };
            const renameBtn = el('button', 'menu-item', t('重命名'));
            renameBtn.onclick = action(async () => {
                closeMenu();
                more.focus({ preventScroll: true });
                const input = window.prompt(t('请输入新的会话名称'), title);
                if (input === null)
                    return;
                const name = input.trim();
                if (!name || Array.from(name).length > 120 || /[\r\n]/.test(name)) {
                    throw Error(t('会话名称需要 1 至 120 个字符，且只能占一行'));
                }
                if (name === title)
                    return;
                await api(`/sessions/${s.id}`, { method: 'PATCH', body: JSON.stringify({ title: name }) });
                await loadSessions();
            });
            const pinBtn = el('button', 'menu-item', s.pinned ? t("取消置顶") : t("置顶"));
            pinBtn.onclick = action(async () => { await api(`/sessions/${s.id}`, { method: 'PATCH', body: JSON.stringify({ pinned: !s.pinned }) }); closeMenu(); await loadSessions(); });
            const archBtn = el('button', 'menu-item', s.archived ? t("取消归档") : t("归档"));
            archBtn.onclick = action(async () => {
                const willArchive = !s.archived;
                await api(`/sessions/${s.id}`, { method: 'PATCH', body: JSON.stringify({ archived: willArchive }) });
                closeMenu();
                // 归档当前正在查看的会话后，自动回到新会话输入界面（与删除当前会话行为一致）；取消归档不打断当前视图
                if (willArchive && state.session?.id === s.id) {
                    await newSession();
                    return;
                }
                await loadSessions();
            });
            const delBtn = el('button', 'menu-item danger', t("删除"));
            delBtn.onclick = action(async () => {
                if (!confirm(t("确定删除这个会话？此操作不可撤销。")))
                    return;
                await api(`/sessions/${s.id}`, { method: 'DELETE' });
                closeMenu();
                if (state.session?.id === s.id) {
                    clearTimeout(state.poll);
                    closeStream();
                    composerOutputRate?.reset();
                    state.session = null;
                    state.sessionJSON = '';
                    renderSession();
                }
                await loadSessions();
            });
            menu.append(renameBtn, pinBtn, archBtn, delBtn);
            // 挂到 body 用 fixed 定位：测量尺寸后贴 ⋯ 按钮，空间不足则向上翻，不受侧栏滚动裁切
            document.body.append(menu);
            const btnRect = more.getBoundingClientRect();
            const mw = menu.offsetWidth, mh = menu.offsetHeight;
            menu.style.left = Math.min(Math.max(8, btnRect.right - mw), window.innerWidth - mw - 8) + 'px';
            menu.style.top = (btnRect.bottom + mh + 8 <= window.innerHeight ? btnRect.bottom + 4 : Math.max(8, btnRect.top - mh - 4)) + 'px';
            setTimeout(() => { const close = () => { closeMenu(); document.removeEventListener('click', close); }; document.addEventListener('click', close); }, 0);
        };
        item.append(more);
        return item;
    };
    const renderedMains = new Set(mains.map((m) => m.id));
    mains.forEach((m) => {
        list.append(buildItem(m, false));
        // 运行中子会话（未归档）：直接缩进列出，运行灯复用 dot-running
        (childrenOf[m.id] || []).forEach((c) => list.append(buildItem(c, true)));
        // 完成后自动归档的子会话：折叠组，默认展开最近 3 个
        const done = doneChildrenOf[m.id] || [];
        if (done.length) {
            const st = subGroupState[m.id] = subGroupState[m.id] || { collapsed: false, expandAll: false };
            const toggle = el('button', 'sub-group-toggle');
            toggle.type = 'button';
            toggle.id = 'session-group-toggle-' + m.id;
            toggle.setAttribute('aria-expanded', String(!st.collapsed));
            toggle.onclick = () => { st.collapsed = !st.collapsed; renderSessionList(snapshot); };
            const caret = el('span', 'sub-group-caret', st.collapsed ? '▸' : '▾');
            caret.setAttribute('aria-hidden', 'true');
            toggle.append(caret);
            toggle.append(el('span', 'sub-group-title', t("子会话 ({0})", done.length)));
            list.append(toggle);
            if (!st.collapsed) {
                const shown = st.expandAll ? done : done.slice(0, 3);
                shown.forEach((c) => list.append(buildItem(c, true)));
                if (done.length > 3) {
                    const more = el('button', 'sub-group-toggle sub-group-more');
                    more.type = 'button';
                    more.id = 'session-group-more-' + m.id;
                    more.setAttribute('aria-expanded', String(st.expandAll));
                    more.onclick = (e) => { e.stopPropagation(); st.expandAll = !st.expandAll; renderSessionList(snapshot); };
                    more.append(el('span', '', st.expandAll ? t("收起") : t("展开全部 (+{0})", done.length - 3)));
                    list.append(more);
                }
            }
        }
    });
    // 父会话已归档而子会话仍在活动列表中的孤儿子会话：顶层兜底渲染，避免丢失
    Object.keys(childrenOf).forEach((pid) => {
        if (!renderedMains.has(pid))
            childrenOf[pid].forEach((c) => list.append(buildItem(c, true)));
    });
    const sessionsNode = $('sessions');
    const focusedId = sessionsNode.contains(document.activeElement) ? document.activeElement?.id : '';
    sessionsNode.replaceChildren(list);
    if (focusedId)
        document.getElementById(focusedId)?.focus({ preventScroll: true });
    renderSessionCompactionIndicators();
    sessionListPaintKey = paintKey();
}
// 全局 SSE（#60）：后端在会话创建/归档/置顶/状态变更时广播 sessions-changed，前端自动刷新侧栏。
// - 300ms 节流合并；subGroupState 跨重渲染保留（折叠/展开不丢）；
// - 侧栏刷新不抢输入焦点；当前成果总览独立按会话事件读取。
// - 单轮成果保持自己的快照／轮询归属，重连时只唤醒仍打开的总览。
let sessionsEv = null, sessionsEvTimer = 0;
function scheduleSessionsRefresh() {
    if (sessionsEvTimer)
        return; // 300ms 内多次事件合并为一次
    sessionsEvTimer = setTimeout(() => {
        sessionsEvTimer = 0;
        action(loadSessions)().catch(() => { });
    }, 300);
}
let assistantResultRefreshBusy = false;
async function refreshAssistantResults() {
    if (assistantResultRefreshBusy || state.session?.kind !== 'assistant' || lockScreen.locked)
        return;
    assistantResultRefreshBusy = true;
    const id = state.session.id, seq = sessionSeq.value;
    try {
        const loaded = await getSessionWindow(id);
        if (state.session?.id !== id || sessionSeq.value !== seq)
            return;
        const revision = sessionRevision(loaded);
        if (revision !== state.sessionJSON) {
            state.session = loaded;
            state.sessionJSON = revision;
            renderSession();
        }
    }
    catch (_) { }
    finally {
        assistantResultRefreshBusy = false;
    }
}
function setupGlobalEvents() {
    if (sessionsEv || typeof EventSource !== 'function')
        return;
    try {
        sessionsEv = new EventSource('/api/events?access_token=' + encodeURIComponent(state.token));
        sessionsEv.addEventListener('sessions-changed', (event) => {
            scheduleSessionsRefresh();
            window.AideManagement?.refresh();
            try {
                const changed = JSON.parse(event.data);
                if (typeof changed.sessionId === 'string') {
                    window.AideTaskOutcome?.refreshSession(changed.sessionId);
                    if (state.session?.kind === 'assistant' && changed.sessionId === state.session.id)
                        void refreshAssistantResults();
                }
            }
            catch { }
        });
        sessionsEv.addEventListener('output-rate', (event) => {
            let d;
            try {
                d = JSON.parse(event.data);
            }
            catch {
                return;
            }
            if (!d.sessionId || d.sessionId !== state.session?.id)
                return;
            composerOutputRate?.record(String(d.runId || '') + ':' + String(d.streamId || ''), d.outputTokens);
        });
        sessionsEv.addEventListener('runtime-stopping', () => {
            window.AideRuntimeLifecycle?.shutdown(() => {
                state.token = '';
                state.session = null;
                state.file = null;
                for (const dispose of [
                    () => localStorage.removeItem('aide-token'),
                    () => sessionsEv?.close(), () => state.stream?.close(), () => state.commandAbort?.abort(),
                    () => window.aideAssistantCall?.end(), () => window.aideAssistantLive?.stop(),
                    () => voiceHardStop(),
                ]) {
                    try {
                        dispose();
                    }
                    catch (_) { }
                }
            });
        });
        sessionsEv.addEventListener('approval-policy-changed', async () => {
            try {
                await refreshApprovalPolicy();
                if (state.session)
                    await selectSession(state.session.id);
            }
            catch (_) { }
        });
        sessionsEv.addEventListener('open', () => { scheduleSessionsRefresh(); refreshApprovalPolicy().catch(() => { }); window.AideTaskOutcome?.refreshSession(); });
        sessionsEv.onerror = () => { };
    }
    catch (_) {
        sessionsEv = null;
    }
}
/* ── 小秘系统会话密码门（#30）：点击小秘会话先验证账户密码，通过后才进入；锁屏后需重新验证 ── */
function openAssistantGate(id, title) {
    return action(async () => {
        // 后端的内存锁才是授权依据。localStorage 只作体验缓存：服务重启/锁屏后
        // 它可能过期，不能因此跳过身份验证框。
        try {
            const r = await api('/sessions/' + id + '/unlock-assistant', { method: 'POST', body: JSON.stringify({ password: '' }) });
            if (r && (r.noPassword || r.unlocked)) {
                localStorage.setItem('assistantUnlocked_' + id, '1');
                return selectSession(id);
            }
        }
        catch (_) { }
        // 需要密码：弹身份验证框
        const res = await requestMasterAuth({ reason: t('进入小秘会话需要验证身份'), assistantSessionId: id });
        if (res === null)
            return; // 取消
        localStorage.setItem('assistantUnlocked_' + id, '1');
        return selectSession(id);
    })();
}
// 锁屏时清空小秘会话内存解锁态
function clearAssistantGate() { Object.keys(localStorage).filter((k) => k.indexOf('assistantUnlocked_') === 0).forEach((k) => localStorage.removeItem(k)); }
const sessionSeq = { value: 0 }; // R07：递增请求序号，旧响应不得覆盖新选择
const SESSION_HISTORY_PAGE = 12;
let sessionHistoryLoading = false;
async function loadEarlierSessionHistory() {
    const id = state.session?.id;
    if (!id || !state.session?.hasOlder || sessionHistoryLoading)
        return;
    sessionHistoryLoading = true;
    state.historyLimit = Math.min(2000, state.historyLimit + SESSION_HISTORY_PAGE);
    state.historyScroll = true;
    const button = $('timeline').querySelector('.load-older-history');
    if (button) {
        button.disabled = true;
        button.setAttribute('aria-busy', 'true');
        button.textContent = t('正在加载更早的会话历史…');
    }
    try {
        await selectSession(id);
    }
    finally {
        sessionHistoryLoading = false;
        if (state.session?.id === id) {
            state.historyScroll = false;
            const currentButton = $('timeline').querySelector('.load-older-history');
            if (currentButton) {
                currentButton.disabled = false;
                currentButton.removeAttribute('aria-busy');
                currentButton.textContent = t('加载更早的会话历史');
            }
        }
    }
}
function loadEarlierHistoryNearTop() {
    // Assistant voice history may refresh while the trackpad is still moving.
    // Keep loading older messages an explicit action there.
    if (state.session?.kind === 'assistant')
        return;
    const conversation = $('conversation');
    if (conversation?.scrollTop <= 120)
        void action(loadEarlierSessionHistory)().catch(() => { });
}
function sessionRevision(s) {
    const runs = s.runs || [], messages = s.messages || [];
    const lastRun = runs[runs.length - 1];
    // Approval/review details can change while a run remains in the same waiting
    // state. Keep those small control fields in the polling snapshot so a stale
    // card is not kept merely because the last answer text did not move.
    const runStates = runs.map((run) => [
        JSON.stringify(run?.modelRoutes || []), sessionTextRevision(JSON.stringify(run?.environments || null)), run?.parallelism, JSON.stringify([run?.parallel?.phase, run?.parallel?.reason, run?.parallel?.parts?.map((part) => [part.title, part.status])]), run?.id, run?.mode, run?.model, run?.status, run?.applied, run?.error,
        run?.pauseRequested, run?.stopRequested, run?.canResume, run?.approvalState, run?.autoReview,
        sessionTextRevision(JSON.stringify(sessionPluginPlanView(run))),
        sessionTextRevision(JSON.stringify(run?.steps?.map((s) => s.outputSegments) || [])),
        sessionTextRevision(JSON.stringify(run?.approvalReviews || [])),
        run?.fileAudit?.snapshot, run?.fileAudit?.revision,
        sessionTextRevision(JSON.stringify(run?.pw || null)),
        sessionTextRevision(typeof run?.pendingQuestion === 'string' ? run.pendingQuestion : JSON.stringify(run?.pendingQuestion || null)),
    ].join(':')).join(';');
    return [s.id, s.title, s.mcpDraftWorkspace, sessionTextRevision(s.pendingPrompt), JSON.stringify(s.modelSelection || null), s.modelSelectionRevision, s.updated, s.compactedAt, s.compactedMessages, s.runsTotal ?? runs.length, s.runningRuns, s.messagesTotal ?? messages.length, state.historyLimit,
        runs.length, messages.length, JSON.stringify(runs.map((run) => [run.id, run.steers || []])), runStates, lastRun?.id, lastRun?.status, lastRun?.pauseRequested, lastRun?.canResume,
        lastRun?.steps?.map((step) => step.name + ':' + step.status + ':' + sessionTextRevision(step.content) + ':' + sessionTextRevision(step.reasoning) + ':' + sessionTextRevision(JSON.stringify(step.outputSegments || []))).join(',')].join('|');
}
function sessionTextRevision(value) {
    const text = typeof value === 'string' ? value : '';
    let a = 0x811c9dc5, b = 0x9e3779b9;
    for (let i = 0; i < text.length; i++) {
        const code = text.charCodeAt(i);
        a = Math.imul(a ^ code, 0x01000193);
        b = Math.imul(b ^ code, 0x85ebca6b);
    }
    return `${text.length}:${a >>> 0}:${b >>> 0}`;
}
function sessionPluginPlanView(run) {
    return (Array.isArray(run?.pluginPlans) ? run.pluginPlans : []).filter((p) => p && typeof p === 'object').map((p) => [
        p.id, p.state, p.requested, p.limit, p.reason,
        (Array.isArray(p.nodes) ? p.nodes : []).filter((n) => n && typeof n === 'object').map((n) => [
            n.id, n.title, n.tool, n.dependsOn, n.state, n.error, n.mergeState, n.effectChecks,
            typeof n.result === 'string' ? [n.result.slice(0, 4096), n.result.length] : null,
        ]),
    ]);
}
function getSessionWindow(id) { return api('/sessions/' + id + '?limit=' + state.historyLimit); }
// Polling can update one active run while the conversation contains many
// completed Markdown answers. Fingerprint only fields rendered by a run card,
// then keep an unchanged card (and its parsed Markdown/details state) intact.
function sessionRunRenderSignature(run, view = {}) {
    const rendered = [
        sessionPluginPlanView(run),
        run.modelRoutes || [], run.environments || null, run.parallelism, [run?.parallel?.phase, run?.parallel?.reason, run?.parallel?.parts?.map((part) => [part.title, part.status])],
        run.pw, run.mode, run.model, run.prompt, run.status, run.created, run.error, run.applied,
        run.strategy, run.profile, run.autoReview, run.assistantManaged, run.approvalState, run.approvalReviews, run.fileAudit,
        run.pendingQuestion, run.canResume, run.pauseRequested, run.stopRequested, run.attachments, run.steers,
        run.steps?.map((step) => [step.name, step.status, step.content, step.reasoning, step.outputSegments]),
        run.files?.map((file) => [file.source, file.targetPath, file.binding, file.path, file.before, file.content, file.applied]),
        run.commands, run.toolUses, view.language, view.ignoredProposal, view.markdownReady,
    ];
    return sessionValueFingerprint(rendered);
}
function sessionValueFingerprint(value) {
    let a = 0x811c9dc5, b = 0x9e3779b9;
    let length = 0;
    const push = (code) => {
        a = Math.imul(a ^ code, 0x01000193);
        b = Math.imul(b ^ code, 0x85ebca6b);
        length++;
    };
    const text = (source) => {
        const value = String(source);
        push(0x1f);
        push(value.length);
        for (let i = 0; i < value.length; i++)
            push(value.charCodeAt(i));
    };
    const ancestors = new WeakSet();
    const visit = (item) => {
        if (item === null) {
            push(0x00);
            return;
        }
        if (item === undefined) {
            push(0x01);
            return;
        }
        if (typeof item === 'string') {
            push(0x02);
            text(item);
            return;
        }
        if (typeof item === 'number') {
            push(0x03);
            text(Number.isFinite(item) ? item : String(item));
            return;
        }
        if (typeof item === 'boolean') {
            push(item ? 0x05 : 0x04);
            return;
        }
        if (typeof item !== 'object') {
            push(0x06);
            text(typeof item);
            return;
        }
        if (ancestors.has(item)) {
            push(0x07);
            return;
        }
        ancestors.add(item);
        if (Array.isArray(item)) {
            push(0x08);
            text(item.length);
            for (const entry of item)
                visit(entry);
        }
        else {
            push(0x09);
            const keys = Object.keys(item).sort();
            text(keys.length);
            for (const key of keys) {
                text(key);
                visit(item[key]);
            }
        }
        ancestors.delete(item);
        push(0x0a);
    };
    visit(value);
    return `${length}:${a >>> 0}:${b >>> 0}`;
}
function appendCachedSessionRun(run, signature, previous, timeline) {
    const cached = previous.get(run.id);
    if (!cached || cached.signature !== signature)
        return false;
    timeline.append(cached.node);
    return true;
}
function paintSessionSelection(id, loading) {
    const items = [...document.querySelectorAll('.session-item[data-session-id]'), $('assistant-entry')].filter(Boolean);
    for (const item of items) {
        const selected = item.dataset.sessionId === id;
        item.classList.toggle('active', selected);
        item.classList.toggle('loading', loading && selected);
    }
    $('conversation').classList.toggle('session-switching', loading);
    $('conversation').setAttribute('aria-busy', String(loading));
    if (loading) {
        const selected = items.find((item) => item.dataset.sessionId === id);
        if (selected?.dataset.sessionTitle)
            $('session-title').textContent = selected.dataset.sessionTitle;
    }
}
// Drafts are recovered per workspace; selecting a target never sends them.
const sessionDrafts = new Map();
async function selectSession(id) {
    if (id !== state.session?.id)
        window.aideAssistantCall?.end();
    window.AideTaskOutcome?.close();
    const seq = ++sessionSeq.value;
    const sameSession = state.session?.id === id;
    if (!sameSession && typeof closeStrategyMenu === 'function')
        closeStrategyMenu();
    if (!sameSession) {
        state.historyLimit = SESSION_HISTORY_PAGE;
        state.historyScroll = false;
    }
    if (typeof cancelContextPreview === 'function')
        cancelContextPreview();
    state.pendingSessionId = id;
    window.AideBackground?.syncStarlink?.();
    if (!sameSession && typeof resetContextMeter === 'function')
        resetContextMeter();
    paintSessionSelection(id, true); // 首帧反馈不等待 GET 或「已读」磁盘写入
    if (!sameSession)
        window.aideAssistantLive?.setMicrophone(false);
    // 离开小秘会话时收起聆听面板并硬停止识别，避免麦克风继续监听或把后续语音送到新会话。
    if (!sameSession && typeof voiceHardStop === 'function' && !$('voice-panel').classList.contains('hidden'))
        voiceHardStop();
    clearTimeout(state.poll);
    closeStream();
    if (!sameSession)
        composerOutputRate?.reset();
    if (!sameSession || !window.aideAssistantLive?.snapshot().enabled)
        ttsCancel();
    if (!sameSession) {
        // live 文本按 run 归属：切换会话才失效；同会话刷新（排队/插话等）保留流式状态，
        // 避免打断正在流式渲染的回答（closeStream 后 schedulePoll 会重连，live 丢失会造成文本回退）
        state.live = {};
        state.liveStable = {};
        state.liveRound = {};
        state.liveTool = {};
        state.liveReasoning = {};
        state.runPhase = {};
        state.streamRetryAt = 0;
    }
    try {
        // Start the server request before IndexedDB recovery. A slow first draft
        // read must not postpone the network request for the selected session.
        const loadedPromise = getSessionWindow(id);
        const savedDraftPromise = window.AideContinuity
            ? AideContinuity.readTab(recoveryScope(), 'chat', id).catch(() => null)
            : Promise.resolve(null);
        const [loaded, savedDraft] = await Promise.all([loadedPromise, savedDraftPromise]);
        if (seq !== sessionSeq.value)
            return; // 已有更新的选择，丢弃本次过期响应
        const json = sessionRevision(loaded);
        const changed = json !== state.sessionJSON;
        let draft;
        if (!sameSession) {
            persistChatDraft();
            sessionDrafts.set(chatDraftKey(state.session?.id || ''), { text: composerPromptValue(), attachments: state.attachments.map((a) => ({ ...a })), start: $('prompt').selectionStart, end: $('prompt').selectionEnd, scroll: $('prompt').scrollTop });
            draft = sessionDrafts.get(chatDraftKey(id)) || savedDraft;
        }
        // Attachment rendering immediately caches the composer: its owner must
        // already be the destination, or its draft overwrites the departing one.
        state.session = loaded;
        state.sessionJSON = json;
        if (!sameSession) {
            restoreComposerPrompt(draft ? draft.text : loaded.pendingPrompt || '');
            state.attachments = draft?.attachments?.map((a) => ({ ...a })) || [];
            renderAttachments();
            restoreChatSelection(draft);
        }
        if (!sameSession)
            refreshChatDraftChoices();
        scheduleChatRecovery();
        if (loaded.pendingPrompt && !composerPromptValue().trim()) {
            restoreComposerPrompt(loaded.pendingPrompt);
            renderAttachments();
        }
        if (changed || !sameSession)
            renderSession(); // 数据未变时跳过重渲染，点击更轻快
        if (!sameSession)
            window.aideExperience?.revealContent($('timeline'));
        if (loaded.kind === 'assistant')
            window.aideAssistantLiveSync?.();
        refreshCompactInfo();
        schedulePoll();
        if (loaded.kind !== 'assistant' || !sameSession)
            $('prompt').focus({ preventScroll: true }); // 刷新助理历史时不抢输入焦点
        if (typeof scheduleContextPreview === 'function')
            scheduleContextPreview();
        // Already-read sessions need no disk write. The global sessions-changed
        // event refreshes the list when appropriate; avoid another unconditional
        // list fetch and full sidebar rebuild after every navigation.
        if (!loaded.checked) {
            api(`/sessions/${id}`, { method: 'PATCH', body: JSON.stringify({ check: true }) })
                .then(() => {
                for (const item of document.querySelectorAll('.session-item[data-session-id]')) {
                    if (item.dataset.sessionId !== id)
                        continue;
                    item.classList.remove('status-completed');
                    item.querySelector('.session-dot.dot-done')?.remove();
                }
            }).catch(() => { });
        }
    }
    finally {
        if (seq === sessionSeq.value) {
            state.pendingSessionId = '';
            window.AideBackground?.syncStarlink?.();
            paintSessionSelection(state.session?.id || '', false);
            if (state.session?.id !== id) {
                $('session-title').textContent = state.session?.title || t('开始新的探索');
                if (state.session?.id)
                    schedulePoll(); // GET 失败时恢复原会话轮询
                estimateContext();
                scheduleContextPreview();
            }
        }
    }
}
const composerOutputRate = window.AideOutputRate?.create({
    element: $('output-rate'),
    translate: (key, ...args) => t(key, ...args),
});
window.addEventListener('aide:language', () => composerOutputRate?.render());
function closeStream() {
    if (state.stream) {
        try {
            state.stream.close();
        }
        catch (e) { }
        state.stream = null;
    }
}
// Only server state may announce a terminal result; an SSE connection ending
// also happens on failure, pause and reconnect, so it is not a success signal.
const avatarRunCues = new Map();
function avatarRunCue(runId, cue) {
    if (!cue || !runId)
        return;
    const signature = JSON.stringify(cue);
    if (avatarRunCues.get(runId) === signature)
        return;
    avatarRunCues.set(runId, signature);
    if (avatarRunCues.size > 100)
        avatarRunCues.delete(avatarRunCues.keys().next().value);
    window.aideAvatarCue?.(cue);
}
function reconcileAvatarRun(runId) {
    const run = state.session?.runs?.find((item) => item.id === runId);
    if (!run)
        return;
    avatarRunCue(run.id, run.avatarCue);
    avatarRunFeedback(run.id, run.status);
}
const avatarRunStatuses = new Map();
function avatarRunFeedback(runId, status) {
    if (!['completed', 'failed', 'cancelled', 'interrupted', 'paused', 'awaiting_approval', 'awaiting_clarification'].includes(status))
        return;
    if (avatarRunStatuses.get(runId) === status)
        return;
    avatarRunStatuses.set(runId, status);
    if (avatarRunStatuses.size > 100)
        avatarRunStatuses.delete(avatarRunStatuses.keys().next().value);
    window.aideAvatarFeedback?.(status, { runId });
}
function openStream(run) {
    closeStream();
    const ownerId = state.session.id;
    const ownerSequence = typeof sessionSeq === 'object' ? sessionSeq.value : null;
    const ownerScope = typeof recoveryScope === 'function' ? recoveryScope() : null;
    const ownerEpoch = typeof chatRecoveryEpoch === 'undefined' ? null : chatRecoveryEpoch;
    const ownsSnapshot = () => state.session?.id === ownerId &&
        (ownerSequence === null || sessionSeq.value === ownerSequence) &&
        (ownerScope === null || recoveryScope() === ownerScope) &&
        (ownerEpoch === null || chatRecoveryEpoch === ownerEpoch) && !(typeof lockScreen !== 'undefined' && lockScreen.locked);
    const es = new EventSource('/api/sessions/' + state.session.id + '/runs/' + run.id + '/events?access_token=' + encodeURIComponent(state.token));
    es._runId = run.id;
    state.stream = es;
    state.streamRetryAt = 0;
    ensureRunPhase(run.id);
    es.addEventListener('avatar', (e) => {
        let d;
        try {
            d = JSON.parse(e.data);
        }
        catch (_) {
            return;
        }
        if (state.stream === es && d.avatarCue)
            avatarRunCue(run.id, d.avatarCue);
    });
    es.addEventListener('status', (e) => {
        let d;
        try {
            d = JSON.parse(e.data);
        }
        catch (_) {
            return;
        }
        if (state.stream !== es)
            return;
        if (state.runPhase[run.id])
            state.runPhase[run.id].status = d.status;
        avatarRunFeedback(run.id, d.status);
        refreshSessionSoon();
    });
    es.addEventListener('step', (e) => {
        if (state.stream !== es)
            return;
        let d;
        try {
            d = JSON.parse(e.data);
        }
        catch (_) {
            return;
        }
        const ph = state.runPhase[run.id];
        if (ph && d.status === 'running')
            ph.step = d.step || '';
        touchRunActivity(run.id);
        refreshSessionSoon();
    });
    es.addEventListener('segment', (e) => {
        if (state.stream !== es)
            return;
        let d;
        try {
            d = JSON.parse(e.data);
        }
        catch (_) {
            return;
        }
        const target = state.session?.runs?.find((r) => r.id === run.id);
        const step = target?.steps?.find((s) => s.name === d.step);
        if (!step) {
            refreshSessionSoon();
            return;
        }
        if (!window.AideStagedOutput.append(step, d.segment))
            return;
        if (state.liveRound[run.id] === d.round) {
            delete state.live[run.id];
            delete state.liveStable[run.id];
        }
        touchRunActivity(run.id);
        renderSession();
        refreshSessionSoon();
    });
    es.addEventListener('tool', (e) => {
        if (state.stream !== es)
            return;
        let d;
        try {
            d = JSON.parse(e.data);
        }
        catch (err) {
            return;
        }
        state.liveTool[run.id] = d;
        if (!d.ok)
            window.aideAvatarFeedback?.('error', { runId: run.id });
        const ph = state.runPhase[run.id];
        if (ph) {
            const row = [...ph.tools].reverse().find((x) => x.callId === d.callId) || (!d.callId ? ph.tools[ph.tools.length - 1] : null);
            if (row) {
                row.endedAt = Date.now();
                row.ok = !!d.ok;
                row.status = d.ok ? 'done' : 'err';
            }
            ph.phase = 'reasoning';
            ph.toolName = '';
            touchRunActivity(run.id);
            renderRunStatus(run.id);
        }
        refreshSessionSoon();
    });
    es.addEventListener('intent', (e) => {
        if (state.stream !== es)
            return;
        let d;
        try {
            d = JSON.parse(e.data);
        }
        catch (err) {
            return;
        }
        const ph = state.runPhase[run.id];
        if (ph) {
            if (d.callId && ph.tools.some((tool) => tool.callId === d.callId && tool.round === (d.round ?? 0) && tool.step === (ph.step || ''))) {
                refreshSessionSoon();
                return;
            }
            ph.tools.push({ callId: d.callId || ('c' + Date.now() + Math.random()), round: d.round ?? 0, step: ph.step || '', tool: d.tool, args: d.args || '', startedAt: Date.now(), status: 'running' });
            ph.phase = 'tool';
            ph.toolName = d.tool;
            touchRunActivity(run.id);
            renderRunStatus(run.id);
        }
        refreshSessionSoon();
    });
    es.addEventListener('reasoning', (e) => {
        if (state.stream !== es)
            return;
        let d;
        try {
            d = JSON.parse(e.data);
        }
        catch (err) {
            return;
        }
        const previous = state.liveReasoning[run.id] || '';
        const addition = d.reasoning || '';
        const combined = previous + addition;
        const maxReasoningChars = 131072;
        state.liveReasoning[run.id] = combined.length > maxReasoningChars
            ? combined.slice(0, 2048) + '\n…（思考记录过长，显示首尾部分）…\n' + combined.slice(-(maxReasoningChars - 2100))
            : combined;
        const ph = state.runPhase[run.id];
        if (ph) {
            ph.phase = 'reasoning';
            touchRunActivity(run.id);
            scheduleThinkingRender(run.id);
        }
    });
    es.addEventListener('heartbeat', (e) => {
        if (state.stream !== es)
            return;
        let d;
        try {
            d = JSON.parse(e.data);
        }
        catch (_) {
            return;
        }
        const ph = state.runPhase[run.id];
        if (!ph)
            return;
        ph.lastHeartbeat = Date.now();
        const row = [...ph.tools].reverse().find((x) => x.callId === d.callId) || (!d.callId ? ph.tools[ph.tools.length - 1] : null);
        if (row)
            row.lastHeartbeat = ph.lastHeartbeat;
        touchRunActivity(run.id);
        renderRunStatus(run.id);
    }); // 长命令心跳：可见地更新连接状态与计时，而非只重置看门狗
    es.addEventListener('note', (e) => {
        if (state.stream !== es)
            return;
        let d;
        try {
            d = JSON.parse(e.data);
        }
        catch (err) {
            return;
        }
        const ph = state.runPhase[run.id];
        if (ph) {
            ph.note = d.text || '';
            touchRunActivity(run.id);
            renderRunStatus(run.id);
        }
    }); // 空响应自动续接提示
    es.addEventListener('parallel', () => { if (state.stream === es)
        refreshSessionSoon(); });
    es.addEventListener('compaction', (e) => {
        if (state.stream !== es)
            return;
        let d;
        try {
            d = JSON.parse(e.data);
        }
        catch (_) {
            return;
        }
        if (d.environmentId) {
            if (!showEnvironmentCompaction(d))
                refreshSessionSoon();
        }
        else
            showContextCompaction(d);
        if (isTerminalContextCompaction(d.phase))
            refreshSessionSoon();
    });
    es.addEventListener('clarification', () => { if (state.stream !== es)
        return; const ph = ensureRunPhase(run.id); const waitingRun = state.session?.runs?.find((r) => r.id === run.id); if (waitingRun)
        waitingRun.status = 'awaiting_clarification'; ph.status = 'awaiting_clarification'; ph.stalled = false; renderRunStatus(run.id); avatarRunFeedback(run.id, 'awaiting_clarification'); refreshSessionSoon(); });
    es.addEventListener('clarification-resolved', () => {
        if (state.stream !== es)
            return;
        const waitingRun = state.session?.runs?.find((r) => r.id === run.id);
        if (waitingRun) {
            waitingRun.pendingQuestion = null;
            if (waitingRun.status === 'awaiting_clarification')
                waitingRun.status = 'running';
        }
        const ph = ensureRunPhase(run.id);
        if (ph.status === 'awaiting_clarification')
            ph.status = 'running';
        renderSession();
        refreshSessionSoon();
    });
    es.addEventListener('output-rate', (e) => {
        if (state.stream !== es)
            return;
        let d;
        try {
            d = JSON.parse(e.data);
        }
        catch (err) {
            return;
        }
        composerOutputRate?.record(run.id + ':' + String(d.streamId || ''), d.outputTokens);
    });
    es.addEventListener('delta', (e) => {
        if (state.stream !== es)
            return;
        let d;
        try {
            d = JSON.parse(e.data);
        }
        catch (err) {
            return;
        }
        const ph = state.runPhase[run.id];
        if (ph) {
            ph.phase = 'generating';
            touchRunActivity(run.id);
        }
        const target = state.session?.runs?.find((r) => r.id === run.id);
        if (target?.mode !== 'chat')
            return; // workflow 步骤不渲染 live 文本
        // 同一步骤内每轮 toolLoop 会重开一次模型请求：轮次变化时重置，避免拼接上一轮的叙述
        if (typeof d.round === 'number' && state.liveRound[run.id] !== d.round) {
            state.live[run.id] = '';
            state.liveRound[run.id] = d.round;
            delete state.liveStable[run.id];
        }
        state.live[run.id] = (state.live[run.id] || '') + (d.text || '');
        scheduleLiveRender(run.id); // 按动画帧批量渲染，避免逐 token 全量 markdown 解析
    });
    es.addEventListener('done', (e) => {
        if (state.stream !== es)
            return;
        let terminal = {};
        try {
            terminal = JSON.parse(e.data || '{}');
        }
        catch (_) { }
        avatarRunFeedback(run.id, terminal.status);
        if (state.runPhase[run.id])
            state.runPhase[run.id].done = terminal.status !== 'awaiting_clarification';
        closeStream();
        state.streamRetryAt = 0;
        if (typeof setSendMode === 'function')
            setSendMode(state.busy);
        schedulePoll(); // Reconcile even when the immediate GET fails.
        action(async () => {
            const id = state.session?.id;
            if (!id || (typeof lockScreen !== 'undefined' && lockScreen.locked))
                return;
            const s = await getSessionWindow(id);
            if (!ownsSnapshot())
                return;
            const terminalRun = s.runs?.find((item) => item.id === run.id);
            if (terminalRun?.status === 'awaiting_clarification' && state.runPhase[run.id])
                state.runPhase[run.id].done = false;
            if (terminalRun && !['running', 'awaiting_clarification'].includes(terminalRun.status)) {
                delete state.live[run.id];
                delete state.liveStable[run.id];
                delete state.liveRound[run.id];
                delete state.liveTool[run.id];
                delete state.liveReasoning[run.id];
                delete state.runPhase[run.id];
            }
            if (adoptSessionIfChanged(s))
                renderSession();
            reconcileAvatarRun(run.id);
            // 小秘语音发起的 run 完成且开启语音回复 → 朗读最后一条 assistant 回复
            if (voice.awaitingReply) {
                voice.awaitingReply = false;
                const rev = [...(s.messages || [])].reverse();
                let last = rev.find((m) => m.role === 'assistant' && m.content && m.content.trim().length >= 30);
                if (!last)
                    last = rev.find((m) => m.role === 'assistant' && m.content && m.content.trim());
                if (last)
                    voiceLog('reply', last.content.trim());
                if (state.config && state.config.voiceReplyEnabled) {
                    // 选最终完整结论：排除工具过渡/过短消息（<30 字多为工具确认）；找不到再退回最后一条非空 assistant
                    if (last)
                        speakReply(last.content);
                }
            }
            // 正在查看的会话完成 → 视为已检查，直接清除高亮；后台完成的会话保持蓝点+加粗待点击
            if (s.runs.some((r) => r.status === 'completed')) {
                try {
                    await api(`/sessions/${id}`, { method: 'PATCH', body: JSON.stringify({ check: true }) });
                }
                catch (err) { }
            }
            await loadSessions(); // 任务完成：AI 已更新标题，同步侧栏会话列表
            loadFiles(true).catch(() => { }); // AI 可能写入了新文件，自动刷新右侧项目文件
            schedulePoll();
            scheduleTitleSync(id); // 主题总结是后台异步调用：稍后补一次同步标题
            maybeAutoNarrate(run.id); // 无障碍/讲解模式：输出完成后由小秘自动讲解（aide 本身不发声）
        })();
    });
    // 流断开：保留已积累的 live 文本。服务重启或一次网络失败不能让
    // 轮询链就此消失，否则后端已进入终态时页面会永久停在“运行中”。
    es.onerror = () => {
        if (state.stream !== es)
            return;
        closeStream();
        state.streamRetryAt = Date.now() + 5000;
        refreshSessionSoon(); // 立即向持久化会话状态对账，避免只等下一轮 SSE。
        schedulePoll(); // 确保意外断流后的轮询兜底仍在运行。
    };
}
// Reasoning events may arrive between answer frames. Keep text accumulation
// incremental, but query and update the DOM at most once per animation frame.
const thinkingRenderScheduled = new Set();
function scheduleThinkingRender(runId) {
    if (thinkingRenderScheduled.has(runId))
        return;
    thinkingRenderScheduled.add(runId);
    requestAnimationFrame(() => {
        thinkingRenderScheduled.delete(runId);
        const ph = state.runPhase[runId];
        if (!ph)
            return;
        const box = document.querySelector('#timeline .run[data-run="' + runId + '"]');
        const details = box?.querySelector('.rsp-thinking');
        if (details?.open)
            renderRunStatus(runId);
        else if (details)
            updateThinkingSummary(details, state.liveReasoning[runId], !ph.done);
        else
            renderRunStatus(runId);
    });
}
// 流式渲染节流：delta 先累积，按动画帧批量渲染（每帧最多一次解析）。
// 自适应兜底：活动块异常大（如超长未闭合代码块）时隔帧渲染，给主线程喘息，
// 防止低端机长代码块掉帧；正常大小活动块每帧渲染保持顺滑。
const liveRenderScheduled = new Set();
const liveActiveBytes = {};
const liveSkipFrame = {};
function scheduleLiveRender(runId) {
    if (liveRenderScheduled.has(runId))
        return;
    liveRenderScheduled.add(runId);
    const tick = () => requestAnimationFrame(() => {
        liveRenderScheduled.delete(runId);
        if ((liveActiveBytes[runId] || 0) > 16384 && !liveSkipFrame[runId]) {
            liveSkipFrame[runId] = true; // 本帧跳过，下一帧强制渲染
            liveRenderScheduled.add(runId);
            tick();
            return;
        }
        liveSkipFrame[runId] = false;
        renderLiveAnswer(runId);
    });
    tick();
}
// lineCharOffset 返回前 k 行（含各自换行符）的字符总长度，即第 k 行的起始偏移。
function lineCharOffset(lines, k) {
    let n = 0;
    for (let i = 0; i < k; i++)
        n += lines[i].length + 1; // +1：'\n'
    return n;
}
// 已稳定块只解析一次；活动块逐帧渲染。边界扫描本身也只处理新增字符，
// 避免超长回答每一帧都遍历累计全文。
function newLiveBoundaryState() {
    return { scanned: 0, lineStart: 0, linePrefix: '', lineWhitespace: true, fenceOpen: false, fenceStart: 0, boundary: 0 };
}
// Scan only newly arrived UTF-16 code units. Re-splitting the complete stream on
// every animation frame made total work quadratic for very long model answers.
function advanceLiveBoundary(src, scan) {
    if (src.length < scan.scanned)
        Object.assign(scan, newLiveBoundaryState());
    for (let i = scan.scanned; i < src.length; i++) {
        const ch = src[i];
        if (ch === '\n') {
            if (/^ {0,3}(```|~~~)/.test(scan.linePrefix)) {
                if (!scan.fenceOpen) {
                    scan.fenceOpen = true;
                    scan.fenceStart = scan.lineStart;
                }
                else
                    scan.fenceOpen = false;
            }
            if (scan.lineWhitespace && !scan.fenceOpen)
                scan.boundary = scan.lineStart;
            scan.lineStart = i + 1;
            scan.linePrefix = '';
            scan.lineWhitespace = true;
        }
        else {
            if (scan.linePrefix.length < 8)
                scan.linePrefix += ch;
            if (ch !== '\r' && !/\s/.test(ch))
                scan.lineWhitespace = false;
        }
    }
    scan.scanned = src.length;
    // Treat an unterminated final fence line as a pending boundary without
    // mutating scanner state; the next appended characters may complete it.
    if (src.length > scan.lineStart && /^ {0,3}(```|~~~)/.test(scan.linePrefix))
        return scan.lineStart;
    return scan.fenceOpen ? scan.fenceStart : scan.boundary;
}
// A large open Markdown block is plain text while the model is streaming.
// Keep its start offset and append only newly arrived UTF-16 code units; slicing
// the complete active tail on every frame caused quadratic string copying.
function updatePlainLiveTail(activeEl, full, start) {
    const total = full.length - start;
    const rendered = Number(activeEl.dataset.len || 0);
    const textNode = activeEl.firstChild;
    if (activeEl.dataset.mode !== 'plain' || Number(activeEl.dataset.start) !== start ||
        total < rendered || !textNode || textNode.nodeType !== Node.TEXT_NODE) {
        activeEl.replaceChildren(document.createTextNode(full.slice(start)));
        activeEl.dataset.mode = 'plain';
        activeEl.dataset.start = String(start);
        activeEl.dataset.len = String(total);
    }
    else if (total > rendered) {
        textNode.appendData(full.slice(start + rendered, full.length));
        activeEl.dataset.len = String(total);
    }
}
function renderLiveAnswer(runId) {
    const box = document.querySelector('#timeline .run[data-run="' + runId + '"]');
    const ans = box?.querySelector('.chat-answer');
    if (!ans)
        return;
    // 运行中的 chat 步骤以 live 文本为准（step.content 可能还是“工具调用中”或尚未提交）
    const run = state.session?.runs?.find((r) => r.id === runId);
    if (run?.status && !['running', 'awaiting_clarification'].includes(run.status))
        return;
    if (state.runPhase?.[runId]?.done)
        return;
    const step = run?.steps?.[run.steps.length - 1];
    const live = state.live[runId] || '';
    const full = window.AideStagedOutput.pending(step, live || (step?.content || ''));
    ans.hidden = !full && window.AideStagedOutput.segments(step).length > 0;
    if (!full) {
        ans.innerHTML = '';
        return;
    }
    let cache = state.liveStable[runId];
    if (!cache)
        cache = state.liveStable[runId] = { length: 0, element: null, scan: newLiveBoundaryState() };
    const split = advanceLiveBoundary(full, cache.scan);
    const activeLength = full.length - split;
    liveActiveBytes[runId] = activeLength;
    // 双分区：stable 只在新块闭合时重建，active 每帧重建（但只含活动小块）
    let stableEl = ans.querySelector('.live-stable');
    let activeEl = ans.querySelector('.live-active');
    if (!stableEl || !activeEl) {
        ans.replaceChildren();
        stableEl = cache?.element || document.createElement('div');
        stableEl.className = 'live-stable';
        activeEl = document.createElement('div');
        activeEl.className = 'live-active';
        ans.append(stableEl, activeEl);
    }
    if (!cache.element) {
        stableEl.replaceChildren();
        cache.element = stableEl;
    }
    else if (stableEl !== cache.element && stableEl?.parentNode === ans) {
        stableEl.replaceWith(cache.element);
        stableEl = cache.element;
    }
    cache.element = stableEl;
    if (split < cache.length) {
        stableEl.replaceChildren();
        cache.length = 0;
    }
    if (cache.length < split) {
        // Closed Markdown blocks are append-only. Parse only newly closed blocks,
        // rather than reparsing the entire answer on each session refresh.
        stableEl.insertAdjacentHTML('beforeend', renderMarkdown(full.slice(cache.length, split), true));
        cache.length = split;
    }
    // live 渲染跳过代码高亮（每帧高亮代价高），完成态由 renderSession 全量补全
    if (activeLength > 16384) {
        // Very long, still-open paragraphs/code fences are expensive to reparse on
        // every token. Keep streaming them as text; the completed answer receives
        // its normal Markdown render once the model finishes.
        updatePlainLiveTail(activeEl, full, split);
        let cursor = activeEl.querySelector('.stream-cursor');
        if (!cursor) {
            cursor = el('span', 'stream-cursor', '▍');
            cursor.setAttribute('aria-hidden', 'true');
            activeEl.append(cursor);
        }
    }
    else {
        delete activeEl.dataset.mode;
        delete activeEl.dataset.len;
        delete activeEl.dataset.start;
        activeEl.innerHTML = (activeLength ? renderMarkdown(full.slice(split), true) : '') +
            '<span class="stream-cursor" aria-hidden="true">▍</span>';
    }
    const c = $('conversation');
    if (state.autoScroll)
        c.scrollTo({ top: c.scrollHeight, behavior: 'instant' });
    updateJumpBtn();
}
function updateJumpBtn() {
    const c = $('conversation');
    const dist = c.scrollHeight - c.scrollTop - c.clientHeight;
    const nearBottom = dist < 80;
    const btn = $('jump-bottom');
    if (state.jumpAnimating) {
        // 平滑回底动画期间：按钮立即隐藏、保持自动跟随；动画到底后由 scroll 事件自然收尾
        state.autoScroll = true;
        if (btn)
            btn.classList.add('hidden');
        if (nearBottom)
            state.jumpAnimating = false;
        return;
    }
    state.autoScroll = nearBottom;
    // 按钮仅在离开底部约一个自然页后才出现
    if (btn)
        btn.classList.toggle('hidden', dist < c.clientHeight * 0.8);
}
$('conversation')?.addEventListener('scroll', () => { updateJumpBtn(); loadEarlierHistoryNearTop(); }, { passive: true });
$('conversation')?.addEventListener('wheel', () => { state.jumpAnimating = false; }, { passive: true });
$('conversation')?.addEventListener('touchstart', () => { state.jumpAnimating = false; }, { passive: true });
$('jump-bottom')?.addEventListener('click', () => {
    const c = $('conversation');
    state.autoScroll = true;
    const behavior = window.aideUI?.scrollBehavior?.() ?? 'instant';
    state.jumpAnimating = behavior === 'smooth';
    c.scrollTo({ top: c.scrollHeight, behavior });
    if (!state.jumpAnimating) {
        updateJumpBtn();
        return;
    }
    setTimeout(() => { state.jumpAnimating = false; }, 1200); // 兜底：动画未触发滚动事件时复位
});
// 会话快照未变化时跳过整页重渲染（流式期间 step.content/usage 未变，轮询只做轻量校验）
function adoptSessionIfChanged(s) {
    window.AideStagedOutput?.merge(state.session, s);
    for (const run of s.runs || []) {
        if (['running', 'awaiting_clarification'].includes(run.status))
            continue;
        for (const field of ['live', 'liveStable', 'liveRound', 'liveTool', 'liveReasoning', 'runPhase']) {
            if (state[field])
                delete state[field][run.id];
        }
    }
    const next = sessionRevision(s);
    if (next === state.sessionJSON)
        return false;
    state.sessionJSON = next;
    state.session = s;
    return true;
}
function renderLiveTool(runId) {
    const t = state.liveTool[runId];
    const box = document.querySelector('#timeline .run[data-run="' + runId + '"]');
    if (!box || !t)
        return;
    let row = box.querySelector('.live-tool');
    if (!row) {
        const ans = box.querySelector('.chat-answer');
        row = el('div', 'live-tool');
        if (ans)
            ans.insertAdjacentElement('afterend', row);
        else
            box.append(row);
    }
    row.textContent = '⚒ ' + t.tool + (t.preview ? ' · ' + String(t.preview).slice(0, 80) : '');
}
// ── 统一运行状态面板：阶段指示 / 秒表 / 工具逐项 / 思考折叠 / 卡死看门狗 ──
const STALL_MS = 90000; // 完全无事件超时阈值（可在此调整；工具执行期间有 heartbeat 不算超时）
function ensureRunPhase(runId) {
    if (!state.runPhase[runId]) {
        state.runPhase[runId] = { startedAt: Date.now(), phase: 'waiting', toolName: '', tools: [], lastActivity: Date.now(), stalled: false, done: false };
    }
    return state.runPhase[runId];
}
function touchRunActivity(runId) {
    const ph = state.runPhase[runId];
    if (!ph)
        return;
    ph.lastActivity = Date.now();
    ph.stalled = false;
}
function phaseLabel(ph) {
    if (ph.phase === 'reasoning')
        return t('模型思考中');
    if (ph.phase === 'tool')
        return ph.lastHeartbeat ? t('正在调用 {0}（连接正常）', ph.toolName || t('工具')) : t('正在调用 {0}', ph.toolName || t('工具'));
    if (ph.phase === 'generating')
        return t('正在生成回答');
    return t('等待模型响应');
}
function formatElapsed(startedAt) {
    const sec = Math.max(0, Math.floor((Date.now() - startedAt) / 1000));
    const m = Math.floor(sec / 60);
    return m > 0 ? m + ':' + String(sec % 60).padStart(2, '0') : sec + 's';
}
// 思考框是否已贴近底部（流式自动跟随 / 手动上翻不吸回的阈值判断）
function thinkAtBottom(body) {
    return body.scrollHeight - body.scrollTop - body.clientHeight < 24;
}
function renderToolRow(tool) {
    const row = el('div', 'rsp-tool' + (tool.status === 'running' ? ' running' : tool.status === 'err' ? ' err' : ''));
    const icon = tool.status === 'running' ? '◌' : tool.status === 'err' ? '✗' : '✓';
    row.append(el('span', 'rsp-tool-icon', icon));
    row.append(el('span', 'rsp-tool-name', tool.tool));
    if (tool.args)
        row.append(el('span', 'rsp-tool-args', tool.args));
    row.append(el('span', 'rsp-tool-dur', tool.endedAt ? Math.round((tool.endedAt - tool.startedAt) / 1000) + 's' : Math.max(0, Math.round((Date.now() - tool.startedAt) / 1000)) + 's'));
    return row;
}
const stopRequests = new Set();
async function stopRunById(runId) {
    const sessionId = state.session?.id, scope = recoveryScope(), sequence = sessionSeq.value;
    const visible = () => !lockScreen.locked && !state.pendingSessionId && state.session?.id === sessionId && recoveryScope() === scope && sessionSeq.value === sequence;
    const run = state.session?.runs?.find((item) => item.id === runId), key = JSON.stringify([scope, sessionId, runId]);
    if (!sessionId || !visible() || !run || !['running', 'awaiting_clarification'].includes(run.status) || stopRequests.has(key))
        return;
    stopRequests.add(key);
    setSendMode(state.busy);
    const stopMotion = window.aideExperience?.beginStop($('stop-active-run'), $('task-form'));
    try {
        await api('/sessions/' + encodeURIComponent(sessionId) + '/runs/' + encodeURIComponent(runId) + '/cancel', { method: 'POST', body: '{}' });
        if (visible()) {
            run.stopRequested = true;
            toast(t('已请求停止'));
            refreshSessionSoon();
            schedulePoll();
            stopMotion?.land();
        }
        else
            stopMotion?.cancel();
    }
    catch (e) {
        stopMotion?.cancel();
        if (visible())
            toast(e.message || String(e));
    }
    finally {
        stopRequests.delete(key);
        if (visible())
            setSendMode(state.busy);
    }
}
// ── 全局提醒中心：手动提醒 CRUD、优先级列表、到期弹窗；小秘提醒由服务端持久写入小秘会话 ──
(() => {
    const actions = document.querySelector('.top-actions');
    if (!actions || document.getElementById('reminder-center'))
        return;
    const button = document.createElement('button');
    button.id = 'reminder-center-button';
    button.type = 'button';
    button.className = 'quiet top-action';
    button.setAttribute('aria-controls', 'reminder-center');
    button.setAttribute('aria-label', t('消息'));
    button.dataset.i18nAriaLabel = '消息';
    button.setAttribute('aria-pressed', 'false');
    const icon = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
    icon.setAttribute('class', 'ui-icon reminder-center-icon');
    icon.setAttribute('viewBox', '0 0 24 24');
    icon.setAttribute('fill', 'none');
    icon.setAttribute('stroke', 'currentColor');
    icon.setAttribute('stroke-width', '1.75');
    icon.setAttribute('stroke-linecap', 'round');
    icon.setAttribute('stroke-linejoin', 'round');
    icon.setAttribute('aria-hidden', 'true');
    icon.innerHTML = '<path d="M6 17.5H5A2 2 0 0 1 3 15.5V6a2 2 0 0 1 2-2h14a2 2 0 0 1 2 2v9.5a2 2 0 0 1-2 2h-7.5L6 21Z"/><path d="M7.5 9.5h9"/>';
    const messageLabel = document.createElement('span');
    messageLabel.dataset.i18n = '消息';
    messageLabel.textContent = t('消息');
    button.append(icon, messageLabel);
    const badge = document.createElement('span');
    badge.className = 'reminder-count hidden';
    button.append(badge);
    document.querySelector('.panel-switch').insertBefore(button, $('plugins-toggle'));
    document.body.insertAdjacentHTML('beforeend', `
    <aside id="reminder-center" class="reminder-center-panel" aria-labelledby="reminder-center-title">
      <header class="reminder-center-head"><h2 id="reminder-center-title" data-i18n="消息">消息</h2><div class="reminder-panel-actions"><button type="button" id="reminder-create-toggle" aria-label="新建提醒" title="新建提醒" data-i18n-aria-label="新建提醒" data-i18n-title="新建提醒">＋</button><button type="button" class="icon-button" id="reminder-center-close" aria-label="关闭消息面板" data-i18n-aria-label="关闭消息面板"><svg class="ui-icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" aria-hidden="true"><path d="m6 6 12 12M18 6 6 18"/></svg></button></div></header>
      <div class="reminder-center-body">
        <form class="reminder-create" id="reminder-form"><h3 id="reminder-form-title" data-i18n="新建提醒">新建提醒</h3>
          <label><span data-i18n="标题">标题</span><input id="reminder-title" maxlength="200" required></label>
          <label><span data-i18n="说明">说明</span><textarea id="reminder-description" maxlength="4000"></textarea></label>
          <label><span data-i18n="到点操作">到点操作</span><select id="reminder-action"><option value="notify" data-i18n="仅提醒">仅提醒</option><option value="execute" data-i18n="执行任务">执行任务</option></select></label>
          <label><span id="reminder-due-label" data-i18n="提醒时间（可选）">提醒时间（可选）</span><input id="reminder-due" type="datetime-local"></label>
          <fieldset id="reminder-execution" hidden><legend data-i18n="定时执行">定时执行</legend>
            <label><span data-i18n="执行目标">执行目标</span><select id="reminder-target"><option value="xiaomi" data-i18n="小秘">小秘</option><option value="session" data-i18n="指定会话编号">指定会话编号</option></select></label>
            <label id="reminder-session-field" hidden><span data-i18n="会话编号">会话编号</span><input id="reminder-session-number" type="number" min="1" step="1" inputmode="numeric" placeholder="12"></label>
            <label><span data-i18n="执行指令">执行指令</span><textarea id="reminder-prompt" maxlength="5000" rows="3"></textarea></label>
            <p class="reminder-schedule-help" data-i18n="单次执行，使用浏览器本地时间；工作台服务需在线，并停留在创建时的工作区。目标忙碌时等待，审批与解锁仍需手动处理。">单次执行，使用浏览器本地时间；工作台服务需在线，并停留在创建时的工作区。目标忙碌时等待，审批与解锁仍需手动处理。</p>
          </fieldset>
          <label><span data-i18n="优先级">优先级</span><select id="reminder-priority"><option value="urgent" data-i18n="紧急">紧急</option><option value="high" data-i18n="高">高</option><option value="normal" selected data-i18n="普通">普通</option><option value="low" data-i18n="低">低</option></select></label>
          <label><span data-i18n="存储区域">存储区域</span><select id="reminder-area"><option value="workspace" data-i18n="当前工作区">当前工作区</option><option value="global" data-i18n="全局">全局</option></select></label>
          <label><span data-i18n="提醒方式">提醒方式</span><select id="reminder-notify"><option value="both" data-i18n="弹窗 + 小秘">弹窗 + 小秘</option><option value="popup" data-i18n="仅弹窗">仅弹窗</option><option value="xiaomi" data-i18n="仅小秘">仅小秘</option><option value="none" data-i18n="不主动通知">不主动通知</option></select></label>
          <div class="reminder-form-actions"><button class="quiet hidden" type="button" id="reminder-edit-cancel" data-i18n="取消编辑">取消编辑</button><button class="primary" type="submit" id="reminder-save" data-i18n="保存提醒">保存提醒</button></div>
        </form>
        <section class="reminder-list"><div class="reminder-section-head"><h3 data-i18n="提醒事项">提醒事项</h3><div class="reminder-view-actions"><button type="button" class="quiet reminder-calendar-toggle" id="reminder-calendar-toggle" aria-pressed="false" aria-controls="reminder-items"><svg class="ui-icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><rect x="4" y="6" width="16" height="14" rx="2"/><path d="M8 4v4m8-4v4M4 11h16M8 15h2m4 0h2"/></svg><span data-i18n="日历视图">日历视图</span></button><button type="button" class="quiet" id="reminder-refresh"><svg class="ui-icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M20 7v5h-5M4 17v-5h5"/><path d="M6.1 7a7 7 0 0 1 11.6-1L20 9M4 15l2.3 3A7 7 0 0 0 17.9 17"/></svg><span data-i18n="刷新">刷新</span></button></div></div>
          <input id="reminder-search" class="reminder-search" type="search" placeholder="搜索提醒…" aria-label="搜索提醒" data-i18n-placeholder="搜索提醒…" data-i18n-aria-label="搜索提醒">
          <div class="reminder-filters"><button type="button" class="reminder-filter active" data-reminder-area="all" data-i18n="全部区域">全部区域</button><button type="button" class="reminder-filter" data-reminder-area="global" data-i18n="全局">全局</button><button type="button" class="reminder-filter" data-reminder-area="workspace" data-i18n="工作区">工作区</button><button type="button" class="reminder-filter" data-reminder-status="completed" data-i18n="已完成">已完成</button></div>
          <div id="reminder-items" class="reminder-items" aria-live="polite"></div>
        </section>
      </div>
    </aside>
    <dialog id="reminder-alert" class="reminder-alert-dialog" aria-labelledby="reminder-alert-title"><div class="dialog-heading"><h2 id="reminder-alert-title" data-i18n="到期提醒">到期提醒</h2><button type="button" class="icon-button" id="reminder-alert-close" aria-label="关闭对话框" data-i18n-aria-label="关闭对话框">×</button></div><p data-i18n="这些提醒已经到期：">这些提醒已经到期：</p><div id="reminder-alert-items" class="reminder-alert-list"></div><div class="editor-footer"><span></span><div><button type="button" class="quiet" id="reminder-alert-open" data-i18n="打开提醒中心">打开提醒中心</button><button type="button" class="primary" id="reminder-alert-done" data-i18n="知道了">知道了</button></div></div></dialog>
  `);
    window.aideI18n?.applyStatic();
    let filterArea = 'all', filterStatus = 'pending', editingID = '', searchTimer = 0, popupBusy = false;
    const center = $('reminder-center'), list = $('reminder-items'), form = $('reminder-form');
    $('plugin-panel').after(center);
    const openCenter = async (force) => {
        if (document.body.classList.contains('reminders-mode') && !force) {
            closeSidePanels();
            return;
        }
        changeSidePanelState(() => {
            document.body.classList.remove('plugins-mode', 'files-hidden');
            document.body.classList.add('reminders-mode');
            $('file-panel').classList.remove('mobile-open');
            state.panel = 'reminders';
            syncPanelButtons();
        });
        await loadList();
        messageUI?.open();
    };
    function syncExecutionForm() {
        const enabled = $('reminder-action').value === 'execute', session = $('reminder-target').value === 'session';
        form.classList.toggle('reminder-scheduled', enabled);
        $('reminder-due-label').dataset.i18n = enabled ? '执行时间' : '提醒时间（可选）';
        $('reminder-due-label').textContent = t(enabled ? '执行时间' : '提醒时间（可选）');
        $('reminder-execution').hidden = !enabled;
        $('reminder-execution').disabled = !enabled;
        $('reminder-session-field').hidden = !session;
        $('reminder-session-number').required = enabled && session;
        $('reminder-session-number').disabled = !enabled || !session;
        $('reminder-prompt').required = enabled;
        $('reminder-due').required = enabled;
    }
    $('reminder-action').onchange = syncExecutionForm;
    $('reminder-target').onchange = syncExecutionForm;
    syncExecutionForm();
    const resetForm = () => { editingID = ''; form.reset(); syncExecutionForm(); $('reminder-priority').value = 'normal'; $('reminder-area').value = 'workspace'; $('reminder-notify').value = 'both'; $('reminder-form-title').textContent = t('新建提醒'); $('reminder-save').textContent = t('保存提醒'); $('reminder-edit-cancel').classList.add('hidden'); };
    const setReminderCreateIcon = (open) => {
        const svg = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
        for (const [key, value] of Object.entries({ class: 'ui-icon', viewBox: '0 0 24 24', fill: 'none', stroke: 'currentColor', 'stroke-width': '1.7', 'stroke-linecap': 'round', 'aria-hidden': 'true' }))
            svg.setAttribute(key, value);
        const path = document.createElementNS('http://www.w3.org/2000/svg', 'path');
        path.setAttribute('d', open ? 'm6 6 12 12M18 6 6 18' : 'M12 5v14M5 12h14');
        svg.append(path);
        $('reminder-create-toggle').replaceChildren(svg);
    };
    setReminderCreateIcon(false);
    const showCreateForm = (focus) => { window.aideExperience?.reopen(form); form.classList.add('open'); setReminderCreateIcon(true); $('reminder-create-toggle').setAttribute('aria-expanded', 'true'); if (focus)
        $('reminder-title').focus(); };
    const hideCreateForm = () => { leaveUISurface(form, () => form.classList.remove('open')); setReminderCreateIcon(false); $('reminder-create-toggle').setAttribute('aria-expanded', 'false'); };
    const fmt = (value) => { if (!value)
        return ''; const d = new Date(value); return Number.isNaN(d.valueOf()) ? value : d.toLocaleString(); };
    const tag = (text, cls = '') => { const node = el('span', 'reminder-tag ' + cls, text); return node; };
    let calendarMode = false, calendarDate = new Date(), listRequest = 0;
    const calendarToggle = $('reminder-calendar-toggle');
    calendarToggle.onclick = () => {
        calendarMode = !calendarMode;
        if (calendarMode)
            calendarDate = new Date();
        calendarToggle.setAttribute('aria-pressed', String(calendarMode));
        void loadList();
    };
    function renderReminderCalendar(items, focusKey) {
        const month = calendarDate.getMonth(), year = calendarDate.getFullYear();
        const locale = document.documentElement.lang || 'zh-CN';
        const dateKey = (d) => [d.getFullYear(), d.getMonth(), d.getDate()].join('/');
        const grouped = new Map();
        for (const item of items) {
            if (!item.dueAt)
                continue;
            const date = new Date(item.dueAt);
            if (Number.isNaN(+date))
                continue;
            const key = dateKey(date);
            if (!grouped.has(key))
                grouped.set(key, []);
            grouped.get(key).push({ item, date });
        }
        const grid = el('div', 'reminder-calendar-grid'), detail = el('section', 'reminder-calendar-detail');
        detail.setAttribute('aria-live', 'polite');
        const toolbar = el('div', 'reminder-calendar-toolbar');
        const monthName = new Intl.DateTimeFormat(locale, { year: 'numeric', month: 'long' });
        const fullDate = new Intl.DateTimeFormat(locale, { dateStyle: 'full' });
        const time = new Intl.DateTimeFormat(locale, { hour: 'numeric', minute: '2-digit' });
        const selected = dateKey(calendarDate), today = dateKey(new Date());
        const nav = (id, text, label, callback) => {
            const b = el('button', 'quiet', text);
            b.id = id;
            b.type = 'button';
            b.title = t(label);
            b.setAttribute('aria-label', t(label));
            b.onclick = () => { callback(); renderReminderCalendar(items, id); };
            return b;
        };
        toolbar.append(nav('reminder-calendar-prev', '‹', '上一月', () => { calendarDate = new Date(year, month - 1, 1); }), el('strong', '', monthName.format(calendarDate)), nav('reminder-calendar-next', '›', '下一月', () => { calendarDate = new Date(year, month + 1, 1); }), nav('reminder-calendar-today', t('回到今天'), '回到今天', () => { calendarDate = new Date(); }));
        const weekName = new Intl.DateTimeFormat(locale, { weekday: 'short' });
        for (let i = 0; i < 7; i++)
            grid.append(el('span', 'reminder-calendar-weekday', weekName.format(new Date(2024, 0, 1 + i))));
        const offset = (new Date(year, month, 1).getDay() + 6) % 7;
        for (let i = 0; i < offset; i++)
            grid.append(el('span', 'reminder-calendar-spacer'));
        for (let day = 1, count = new Date(year, month + 1, 0).getDate(); day <= count; day++) {
            const date = new Date(year, month, day), key = dateKey(date), total = grouped.get(key)?.length || 0;
            const b = el('button', 'quiet reminder-calendar-day', String(day));
            b.id = 'reminder-calendar-day-' + day;
            b.type = 'button';
            b.setAttribute('aria-pressed', String(key === selected));
            if (key === today)
                b.setAttribute('aria-current', 'date');
            b.setAttribute('aria-label', fullDate.format(date) + (total ? ' · ' + t('{0} 条提醒', total) : ''));
            if (total)
                b.append(el('span', 'reminder-calendar-count', String(total)));
            b.onclick = () => { calendarDate = date; renderReminderCalendar(items, b.id); };
            grid.append(b);
        }
        detail.append(el('h4', '', fullDate.format(calendarDate)));
        const appointments = (grouped.get(selected) || []).sort((a, b) => +a.date - +b.date);
        if (!appointments.length)
            detail.append(el('p', 'reminder-empty', t('当天没有匹配的提醒')));
        for (const { item, date } of appointments) {
            const card = el('article', 'reminder-calendar-event');
            card.append(el('time', '', time.format(date)), el('strong', '', item.title));
            card.firstElementChild.dateTime = item.dueAt;
            if (item.status === 'completed')
                card.append(el('span', 'reminder-tag', t('已完成')));
            if (item.description)
                card.append(el('p', 'reminder-description', item.description));
            detail.append(card);
        }
        list.replaceChildren(toolbar, grid, detail, el('small', 'reminder-calendar-help', t('仅预览有时间的提醒，未安排时间的待办请在列表查看。')));
        if (focusKey)
            list.querySelector('#' + focusKey)?.focus({ preventScroll: true });
    }
    async function loadList() {
        const request = ++listRequest;
        const restoreFocus = calendarMode && list.contains(document.activeElement)
            ? document.activeElement?.id : undefined;
        list.replaceChildren(el('div', 'reminder-empty', t('加载中…')));
        const params = new URLSearchParams();
        if (filterArea !== 'all')
            params.set('area', filterArea);
        if (filterStatus !== 'all')
            params.set('status', filterStatus);
        const q = $('reminder-search').value.trim();
        if (q)
            params.set('q', q);
        try {
            const result = await api('/reminders?' + params.toString());
            if (request !== listRequest)
                return;
            if (calendarMode) {
                renderReminderCalendar(result.items || [], restoreFocus);
                return;
            }
            list.replaceChildren();
            if (!result.items?.length) {
                const emptyMessage = q
                    ? t('没有匹配的提醒')
                    : filterStatus === 'completed'
                        ? t('暂无已完成提醒')
                        : filterArea === 'global'
                            ? t('暂无全局待处理提醒')
                            : filterArea === 'workspace'
                                ? t('当前工作区暂无待处理提醒')
                                : t('暂无待处理提醒');
                list.append(el('div', 'reminder-empty', emptyMessage));
                return;
            }
            for (const item of result.items) {
                const card = el('article', 'reminder-item' + (item.status === 'completed' ? ' reminder-completed' : ''));
                const head = el('div', 'reminder-row-head');
                head.append(el('strong', 'reminder-title', item.title));
                const ops = el('div', 'reminder-row-actions');
                const inFlight = ['dispatching', 'submitted'].includes(item.execution?.state);
                if (item.status === 'pending' && !inFlight) {
                    const complete = el('button', 'quiet', t(item.execution?.state === 'pending' ? '取消定时任务' : '完成'));
                    complete.type = 'button';
                    complete.onclick = action(async () => { await api('/reminders/' + encodeURIComponent(item.id) + '/complete', { method: 'POST', body: '{}' }); await loadList(); refreshBadge(); });
                    ops.append(complete);
                    const edit = el('button', 'quiet', t('编辑'));
                    edit.type = 'button';
                    edit.onclick = () => { const due = item.dueAt ? new Date(item.dueAt) : null; editingID = item.id; $('reminder-title').value = item.title; $('reminder-description').value = item.description || ''; $('reminder-due').value = due && !Number.isNaN(due.valueOf()) ? new Date(due.valueOf() - due.getTimezoneOffset() * 60000).toISOString().slice(0, 16) : ''; $('reminder-priority').value = item.priority; $('reminder-area').value = item.area; $('reminder-notify').value = item.notify; $('reminder-action').value = item.execution ? 'execute' : 'notify'; $('reminder-target').value = item.execution?.target || 'xiaomi'; $('reminder-session-number').value = item.execution?.target === 'session' ? item.execution.sessionNumber : ''; $('reminder-prompt').value = item.execution?.prompt || ''; syncExecutionForm(); $('reminder-form-title').textContent = t('编辑提醒'); $('reminder-save').textContent = t('保存修改'); $('reminder-edit-cancel').classList.remove('hidden'); showCreateForm(true); };
                    ops.append(edit);
                }
                const remove = el('button', 'quiet', t('删除'));
                remove.type = 'button';
                remove.onclick = action(async () => { if (!window.confirm(t('确定删除此提醒吗？')))
                    return; await api('/reminders/' + encodeURIComponent(item.id), { method: 'DELETE' }); await loadList(); refreshBadge(); });
                remove.disabled = inFlight;
                ops.append(remove);
                head.append(ops);
                card.append(head);
                if (item.description)
                    card.append(el('p', 'reminder-description', item.description));
                const tags = el('div', 'reminder-tags');
                tags.append(tag(t('优先级：{0}', t(item.priority)), 'reminder-priority-' + item.priority));
                tags.append(tag(item.area === 'global' ? t('全局') : t('工作区')));
                if (item.area === 'workspace' && item.workspaceName)
                    tags.append(tag(item.workspaceName));
                if (item.dueAt)
                    tags.append(tag(t('到期：{0}', fmt(item.dueAt))));
                tags.append(tag(t(item.source === 'aide' ? '来源：aide' : item.source === 'xiaomi' ? '来源：小秘' : '来源：手动')));
                if (item.status === 'completed')
                    tags.append(tag(t('已完成')));
                if (item.execution) {
                    const e = item.execution, labels = { pending: '等待执行', dispatching: '正在提交', submitted: '执行中', succeeded: '执行成功', failed: '执行失败', interrupted: '执行中断', cancelled: '已取消' };
                    tags.append(tag(t('定时执行')), tag(e.target === 'xiaomi' ? t('小秘') : t('会话 #{0}', e.sessionNumber)), tag(t(labels[e.state] || '执行中断')));
                    card.append(el('p', 'reminder-description', e.prompt));
                    if (e.error)
                        card.append(el('p', 'reminder-schedule-error', e.error));
                    if (e.startedAt)
                        tags.append(tag(t('开始：{0}', fmt(e.startedAt))));
                    if (e.runId)
                        tags.append(tag(t('任务：{0}', e.runId)));
                }
                card.append(tags);
                list.append(card);
            }
        }
        catch (e) {
            if (request === listRequest)
                list.replaceChildren(el('div', 'reminder-empty', t('加载失败：{0}', e.message || '')));
        }
    }
    async function refreshBadge() {
        try {
            if (center.messageUI) {
                await center.messageUI.refresh();
                return;
            }
            const result = await api('/reminders?status=pending');
            const count = result.items?.length || 0;
            badge.textContent = count > 99 ? '99+' : String(count);
            badge.classList.toggle('hidden', count === 0);
        }
        catch (_) { }
    }
    async function checkDuePopups() {
        if (popupBusy || $('reminder-alert').open || document.visibilityState === 'hidden' || !center.messageUI?.allowReminderPopup())
            return;
        popupBusy = true;
        try {
            const due = await api('/reminders/due');
            if (!due.length || document.visibilityState === 'hidden' || !center.messageUI?.allowReminderPopup()) {
                popupBusy = false;
                return;
            }
            const host = $('reminder-alert-items');
            host.replaceChildren();
            for (const item of due) {
                const row = el('div', 'reminder-alert-item');
                row.append(el('strong', '', item.title));
                row.append(el('small', '', t('{0} 优先级 · {1}', t(item.priority), fmt(item.dueAt))));
                host.append(row);
            }
            $('reminder-alert').showModal();
            try {
                window.aideAvatarFeedback?.('notification');
            }
            catch (_) { }
            for (const item of due) {
                try {
                    await api('/reminders/' + encodeURIComponent(item.id) + '/popup-seen', { method: 'POST', body: '{}' });
                }
                catch (_) { }
            }
        }
        catch (_) {
            popupBusy = false;
        }
    }
    button.onclick = () => openCenter(false);
    $('reminder-center-close').onclick = () => { closeSidePanels(); button.focus(); };
    $('reminder-create-toggle').onclick = () => { if (form.classList.contains('open')) {
        resetForm();
        hideCreateForm();
    }
    else {
        resetForm();
        showCreateForm(true);
    } };
    $('reminder-refresh').onclick = action(async () => { await loadList(); refreshBadge(); });
    $('reminder-search').oninput = () => { clearTimeout(searchTimer); searchTimer = setTimeout(loadList, 180); };
    const syncReminderFilters = () => center.querySelectorAll('.reminder-filter').forEach((b) => {
        const selected = filterStatus === 'completed' ? b.dataset.reminderStatus === 'completed' : b.dataset.reminderArea === filterArea;
        b.classList.toggle('active', selected);
        b.setAttribute('aria-pressed', String(selected));
    });
    center.querySelectorAll('[data-reminder-area]').forEach((b) => b.onclick = () => { filterArea = b.dataset.reminderArea; filterStatus = 'pending'; syncReminderFilters(); loadList(); });
    center.querySelector('[data-reminder-status="completed"]').onclick = () => { filterStatus = filterStatus === 'completed' ? 'pending' : 'completed'; filterArea = 'all'; syncReminderFilters(); loadList(); };
    syncReminderFilters();
    $('reminder-edit-cancel').onclick = () => { resetForm(); hideCreateForm(); };
    form.onsubmit = action(async (event) => {
        event.preventDefault();
        const due = $('reminder-due').value;
        const body = { title: $('reminder-title').value, description: $('reminder-description').value, dueAt: due ? new Date(due).toISOString() : '', priority: $('reminder-priority').value, area: $('reminder-area').value, notify: $('reminder-notify').value };
        body.execution = $('reminder-action').value === 'execute' ? { target: $('reminder-target').value, sessionNumber: $('reminder-target').value === 'session' ? Number($('reminder-session-number').value) : 0, prompt: $('reminder-prompt').value } : null;
        try {
            await api(editingID ? '/reminders/' + encodeURIComponent(editingID) : '/reminders', { method: editingID ? 'PUT' : 'POST', body: JSON.stringify(body) });
            toast(t(editingID ? '提醒已更新' : '提醒已创建'));
            resetForm();
            hideCreateForm();
            await loadList();
            refreshBadge();
        }
        catch (e) {
            toast(e.message);
        }
    });
    const closeAlert = () => { $('reminder-alert').close(); popupBusy = false; };
    $('reminder-alert-close').onclick = closeAlert;
    $('reminder-alert-done').onclick = closeAlert;
    $('reminder-alert-open').onclick = () => { closeAlert(); messageUI?.selectTab('reminders'); openCenter(true); };
    $('reminder-alert').addEventListener('close', () => { popupBusy = false; });
    refreshBadge();
    checkDuePopups();
    setInterval(() => { refreshBadge(); checkDuePopups(); if (document.body.classList.contains('reminders-mode') && !$('lock-screen')?.matches(':not([hidden])') && window.LockCluster?.snapshot()?.locked !== true && !form.classList.contains('open'))
        void loadList(); }, 30000);
    window.addEventListener('focus', checkDuePopups);
    window.addEventListener('aide:notification-policy', checkDuePopups);
    const messageUI = window.AideMessageCenter?.mount({ center, api, t, toast, token: () => state.token,
        openSettings: async (section) => { settingsPanel.active = section; await openSettingsSheet(); },
        raw: (path, options = {}) => fetch('/api' + path, { ...options, headers: { Authorization: 'Bearer ' + state.token, ...options.headers } }),
        isLocked: () => !$('lock-screen')?.hidden || window.LockCluster?.snapshot()?.locked === true });
    center.messageUI = messageUI;
})();
function currentPauseRun() {
    if (state.pendingSessionId || state.session?.kind === 'assistant')
        return null;
    return [...(state.session?.runs || [])].reverse().find((run) => run.status === 'running') || null;
}
function syncPauseControl() {
    const button = $('pause-current-run');
    if (!button)
        return;
    const run = currentPauseRun();
    const pending = !!run && (run.pauseRequested || state.pauseRequests?.has(recoveryScope() + ':' + state.session.id + ':' + run.id));
    button.hidden = !run;
    button.classList.toggle('hidden', !run);
    button.disabled = !run || pending || !!run.stopRequested || !run.canResume;
    const label = pending ? t('正在暂停任务…') : run && !run.canResume ? t('正在准备任务检查点…') : t('暂停当前任务');
    button.title = label;
    button.setAttribute('aria-label', label);
    button.setAttribute('aria-busy', String(!!pending));
}
function pauseRunById(runId, sessionId = state.session?.id) {
    const session = state.session, scope = recoveryScope();
    if (!sessionId || session?.id !== sessionId || state.pendingSessionId)
        return Promise.resolve();
    const run = session.runs?.find((item) => item.id === runId);
    if (!run || run.status !== 'running' || run.pauseRequested || run.stopRequested || !run.canResume)
        return Promise.resolve();
    const key = scope + ':' + sessionId + ':' + runId;
    state.pauseRequests ||= new Set();
    if (state.pauseRequests.has(key))
        return Promise.resolve();
    state.pauseRequests.add(key);
    syncPauseControl();
    const stillVisible = () => recoveryScope() === scope && state.session?.id === sessionId && !state.pendingSessionId;
    return api(`/sessions/${encodeURIComponent(sessionId)}/runs/${encodeURIComponent(runId)}/pause`, { method: 'POST', body: '{}' })
        .then(() => {
        if (!stillVisible())
            return;
        const current = state.session.runs?.find((item) => item.id === runId);
        if (current?.status === 'running')
            current.pauseRequested = true;
        toast(t('正在暂停任务…'));
        schedulePoll();
    })
        .catch((error) => { if (stillVisible())
        toast(error.message); })
        .finally(() => { state.pauseRequests.delete(key); if (stillVisible())
        syncPauseControl(); });
}
const resumeRequests = new Set();
async function resumeRunById(runId) {
    const sessionId = state.session?.id, scope = recoveryScope(), sequence = sessionSeq.value;
    const active = () => !lockScreen.locked && state.session?.id === sessionId && recoveryScope() === scope && sessionSeq.value === sequence;
    const key = JSON.stringify([sessionId, runId]);
    if (!sessionId || !active() || resumeRequests.has(key))
        return;
    resumeRequests.add(key);
    const base = '/sessions/' + encodeURIComponent(sessionId) + '/runs/' + encodeURIComponent(runId);
    try {
        const review = await api(base + '/recovery');
        if (!active())
            return;
        const submit = (recovery) => { if (!active())
            throw Error(t('目标会话已变化，请重新打开')); return api(base + '/resume', { method: 'POST', body: JSON.stringify({ avatarFeedback: !!window.aideAvatarEnabled?.(), ...(recovery ? { recovery } : {}) }) }); };
        const saved = async (run) => { if (active()) {
            try {
                await selectSession(sessionId);
                if (!lockScreen.locked && state.session?.id === sessionId)
                    reconcileAvatarRun(run.id);
            }
            catch (e) {
                if (!lockScreen.locked && state.session?.id === sessionId)
                    toast(t('任务已启动，刷新会话失败：{0}', e.message));
            }
        } };
        if (review.required)
            await saved(await submit({ snapshot: review.snapshot, decision: 'continue_without_replay' }));
        else
            await saved(await submit());
    }
    catch (e) {
        if (active())
            toast(e.message);
    }
    finally {
        resumeRequests.delete(key);
    }
}
function retryRunById(runId) {
    const sessionId = state.session.id;
    api(`/sessions/${sessionId}/runs/${runId}/retry`, { method: 'POST', body: JSON.stringify({ avatarFeedback: !!window.aideAvatarEnabled?.() }) })
        .then(async (run) => { if (state.session?.id === sessionId) {
        await selectSession(sessionId);
        reconcileAvatarRun(run.id);
    } })
        .catch((e) => toast(e.message));
}
function runWaitingForUser(runId) {
    const run = state.session?.runs?.find((r) => r.id === runId);
    return (run?.status || state.runPhase[runId]?.status) === 'awaiting_clarification';
}
function renderRunStatusInto(box, runId) {
    const ph = state.runPhase[runId];
    if (!box || !ph)
        return;
    let panel = box.querySelector('.run-status-panel');
    if (!panel) {
        panel = el('div', 'run-status-panel');
        const meta = box.querySelector('.run-meta');
        if (meta)
            meta.insertAdjacentElement('afterend', panel);
        else
            box.prepend(panel);
    }
    // 头部：spinner + 阶段 + 计时。子节点只创建一次并永久复用，高频流式事件仅更新文本；
    // 否则每次 replaceChildren 都会销毁重建 .rsp-spinner，使 CSS 旋转动画从 0° 重启 → 转圈抖动/卡顿
    let head = panel.querySelector('.rsp-head');
    if (!head) {
        head = el('div', 'rsp-head');
        head.append(el('span', 'rsp-spinner'), el('span', 'rsp-phase'), el('span', 'rsp-elapsed'));
        panel.append(head);
    }
    const pwRun = state.session?.runs?.find((r) => r.id === runId && r.pw);
    const awaitingUser = runWaitingForUser(runId) || pwRun?.pw.nodes[pwRun.pw.current]?.status === 'waiting';
    if (awaitingUser)
        ph.stalled = false;
    head.querySelector('.rsp-phase').textContent = awaitingUser ? t('等待你的回答或审批（执行计时暂停）') : pwRun ? 'PW 节点执行中' : phaseLabel(ph);
    head.querySelector('.rsp-elapsed').hidden = awaitingUser;
    head.querySelector('.rsp-elapsed').textContent = awaitingUser ? '' : formatElapsed(ph.startedAt);
    let noteEl = panel.querySelector('.run-note');
    if (ph.note) {
        if (!noteEl) {
            noteEl = el('div', 'run-note');
            panel.append(noteEl);
        }
        noteEl.textContent = ph.note;
    }
    else if (noteEl) {
        noteEl.remove();
    }
    // 卡死横幅
    let banner = panel.querySelector('.rsp-banner');
    if (ph.stalled) {
        if (!banner) {
            banner = el('div', 'rsp-banner');
            panel.append(banner);
        }
        banner.replaceChildren();
        banner.append(el('div', 'rsp-banner-msg', t('长时间无响应，可能已卡住')));
        const actions = el('div', 'rsp-banner-actions');
        const stop = el('button', 'quiet', t('停止'));
        stop.onclick = () => stopRunById(runId);
        const wait = el('button', 'quiet', t('继续等待'));
        wait.onclick = () => { ph.stalled = false; ph.lastActivity = Date.now(); renderRunStatus(runId); };
        const retry = el('button', 'quiet', t('重试'));
        retry.onclick = () => retryRunById(runId);
        actions.append(stop, wait, retry);
        banner.append(actions);
    }
    else if (banner) {
        banner.remove();
    }
    // 思考内容默认折叠；折叠时只维护一行预览，展开后才装载正文。
    const reasoning = runReasoningText(runId);
    let det = panel.querySelector('.rsp-thinking');
    if (reasoning) {
        if (!det) {
            det = el('details', 'rsp-thinking');
            det.open = state.thinkingOpen.has(runId);
            const sum = el('summary', 'rsp-think-summary');
            const body = el('div', 'rsp-think-body');
            const follow = el('button', 'rsp-follow', t('↓ 最新'));
            follow.type = 'button';
            follow.onclick = () => { body.scrollTop = body.scrollHeight; };
            const wrap = el('div', 'rsp-think-scroll');
            wrap.append(body, follow);
            det.append(sum, wrap);
            panel.append(det);
            follow.classList.add('hidden');
            body.addEventListener('scroll', () => follow.classList.toggle('hidden', thinkAtBottom(body)));
            bindThinkingDisclosure(det, () => {
                if (!det.open) {
                    state.thinkingOpen.delete(runId);
                    body.replaceChildren();
                    body.dataset.len = '0';
                    return;
                }
                state.thinkingOpen.add(runId);
                body.textContent = runReasoningText(runId);
                body.dataset.len = String(body.textContent.length);
                body.scrollTop = body.scrollHeight;
                follow.classList.toggle('hidden', thinkAtBottom(body) || !!state.runPhase[runId]?.done);
            });
        }
        updateThinkingSummary(det, reasoning, !ph.done);
        const body = det.querySelector('.rsp-think-body');
        const follow = det.querySelector('.rsp-follow');
        // 展开时批量更新；收起时不在隐藏 DOM 中积累 token 文本节点。
        const renderedText = det.open ? body.textContent : '';
        if (det.open && reasoning !== renderedText) {
            const atBottom = thinkAtBottom(body);
            if (reasoning.startsWith(renderedText))
                body.append(document.createTextNode(reasoning.slice(renderedText.length)));
            else
                body.textContent = reasoning; // Retention may replace the middle, not just append.
            body.dataset.len = String(reasoning.length);
            if (atBottom)
                body.scrollTop = body.scrollHeight; // 未上翻时跟随最新；手动上翻则保持位置不吸回
        }
        follow.classList.toggle('hidden', thinkAtBottom(body) || ph.done);
    }
    else if (det) {
        det.remove();
    }
    // 工具逐项列表
    let list = panel.querySelector('.rsp-tools');
    const pendingTools = ph.tools.filter((tool) => tool.status === 'running');
    if (pendingTools.length) {
        if (!list) {
            list = el('div', 'rsp-tools');
            panel.append(list);
        }
        list.replaceChildren();
        pendingTools.forEach((tool) => list.append(renderToolRow(tool)));
    }
    else if (list) {
        list.remove();
    }
}
function updateThinkingSummary(details, reasoning, running) {
    const summary = details?.querySelector('summary');
    if (!summary)
        return;
    // Read only a bounded tail. Keep the clickable children stable while tokens
    // arrive: replacing a pointer-down target before pointer-up can lose clicks.
    const tail = String(reasoning || '').trimEnd().slice(-512);
    const latestLine = tail.slice(Math.max(tail.lastIndexOf('\n'), tail.lastIndexOf('\r')) + 1).replace(/\s+/g, ' ').trim();
    const preview = latestLine.length > 110 ? '…' + latestLine.slice(-109) : latestLine;
    let label = summary.querySelector('.rsp-think-label');
    let excerpt = summary.querySelector('.rsp-think-preview');
    if (!label) {
        label = el('span', 'rsp-think-label');
        summary.append(label);
    }
    if (!excerpt) {
        excerpt = el('span', 'rsp-think-preview');
        summary.append(excerpt);
    }
    const labelText = t(running ? '思考中' : '思考过程');
    if (label.textContent !== labelText)
        label.textContent = labelText;
    if (excerpt.textContent !== preview)
        excerpt.textContent = preview;
    // Keep collapsed reasoning limited to the visible one-line preview. A title
    // tooltip would expose a large hidden excerpt without the user expanding it.
    summary.removeAttribute('title');
}
function bindThinkingDisclosure(details, sync) {
    // Native toggle is asynchronous. Persist user intent in the click turn so a
    // poll replacing the card cannot restore the previous state in between.
    details.querySelector('summary').addEventListener('click', (event) => {
        event.preventDefault();
        details.open = !details.open;
        sync();
    });
    details.addEventListener('toggle', () => {
        if (details.isConnected)
            sync(); // A detached predecessor no longer owns state.
    });
}
function runReasoningText(runId) {
    const live = state.liveReasoning[runId] || '', run = state.session?.runs?.find((item) => item.id === runId);
    const saved = run?.mode === 'chat' ? (run.steps?.[run.steps.length - 1]?.reasoning || '') : '';
    return saved.length > live.length ? saved : live;
}
function renderStepThinking(box, run, step, index) {
    // The active status panel owns this step's thinking, including poll-only
    // recovery. Older steps and terminal runs keep their persisted evidence.
    if (!step.reasoning || (['running', 'awaiting_clarification'].includes(run.status) && state.runPhase[run.id] && index === run.steps.length - 1))
        return;
    const rd = el('details', 'rsp-thinking rsp-thinking-done'), thinkingKey = run.id + ':' + index;
    const latestStep = index === run.steps.length - 1;
    rd.open = (latestStep && state.thinkingOpen.has(run.id)) || state.thinkingOpen.has(thinkingKey);
    const summary = el('summary', 'rsp-think-summary'), body = el('div', 'rsp-think-body');
    if (rd.open)
        body.textContent = step.reasoning;
    rd.append(summary, body);
    updateThinkingSummary(rd, step.reasoning, false);
    bindThinkingDisclosure(rd, () => {
        if (rd.open) {
            if (latestStep)
                state.thinkingOpen.add(run.id);
            state.thinkingOpen.add(thinkingKey);
            body.textContent = step.reasoning;
        }
        else {
            if (latestStep)
                state.thinkingOpen.delete(run.id);
            state.thinkingOpen.delete(thinkingKey);
            body.replaceChildren();
        }
    });
    box.append(rd);
}
function renderRunStatus(runId) {
    const box = document.querySelector('#timeline .run[data-run="' + runId + '"]');
    renderRunStatusInto(box, runId);
    if (typeof syncTaskActionHub === 'function')
        syncTaskActionHub(composerControlRun());
}
// 1s 心跳：刷新计时数字 + 看门狗超时检测
setInterval(() => {
    const now = Date.now();
    for (const runId in state.runPhase) {
        const ph = state.runPhase[runId];
        if (!ph || ph.done)
            continue;
        if (runWaitingForUser(runId)) {
            if (ph.stalled) {
                ph.stalled = false;
                renderRunStatus(runId);
            }
            continue;
        }
        const box = document.querySelector('#timeline .run[data-run="' + runId + '"]');
        if (!box)
            continue;
        const el2 = box.querySelector('.rsp-elapsed');
        if (el2)
            el2.textContent = formatElapsed(ph.startedAt);
        const runningTool = box.querySelector('.rsp-tool.running .rsp-tool-dur');
        const activeTool = ph.tools.find((tool) => tool.status === 'running');
        if (runningTool && activeTool)
            runningTool.textContent = Math.max(0, Math.round((now - activeTool.startedAt) / 1000)) + 's';
        if (!ph.stalled && now - ph.lastActivity > STALL_MS) {
            ph.stalled = true;
            renderRunStatus(runId);
        }
    }
}, 1000);
let titleSyncTimers = [];
function scheduleTitleSync(id) {
    const epoch = typeof chatRecoveryEpoch === 'undefined' ? null : chatRecoveryEpoch;
    const current = () => !(typeof lockScreen !== 'undefined' && lockScreen.locked) && (epoch === null || epoch === chatRecoveryEpoch);
    titleSyncTimers.forEach(clearTimeout);
    titleSyncTimers = [];
    // 主题总结是后台异步调用，可能在任务完成之后才落库：分两轮补同步（无变化时不会重渲染）
    for (const delay of [2000, 5000, 9000]) {
        titleSyncTimers.push(setTimeout(action(async () => {
            if (state.session?.id !== id || !current())
                return;
            const s2 = await getSessionWindow(id);
            if (state.session?.id !== id || !current())
                return;
            if (adoptSessionIfChanged(s2))
                renderSession();
            await loadSessions();
        }), delay));
    }
}
let refreshSoonTimer = 0;
function refreshSessionSoon() {
    clearTimeout(refreshSoonTimer);
    if (typeof lockScreen !== 'undefined' && lockScreen.locked)
        return;
    const epoch = typeof chatRecoveryEpoch === 'undefined' ? null : chatRecoveryEpoch;
    const current = () => !(typeof lockScreen !== 'undefined' && lockScreen.locked) && (epoch === null || epoch === chatRecoveryEpoch);
    refreshSoonTimer = setTimeout(action(async () => {
        const id = state.session?.id;
        if (!id || !current())
            return;
        const s = await getSessionWindow(id);
        if (state.session?.id !== id || !current())
            return;
        if (adoptSessionIfChanged(s))
            renderSession();
    }), 250);
}
function schedulePoll() {
    clearTimeout(state.poll);
    if (typeof lockScreen !== 'undefined' && lockScreen.locked)
        return;
    const epoch = typeof chatRecoveryEpoch === 'undefined' ? null : chatRecoveryEpoch;
    const current = () => !(typeof lockScreen !== 'undefined' && lockScreen.locked) && (epoch === null || epoch === chatRecoveryEpoch);
    // File review continues after model generation. Keep reconciling until the
    // reviewer applies the proposal or hands it back for manual confirmation.
    // Keep a stream attached while a run waits for user clarification/command
    // approval. Assisted review may resolve that wait without a user click; if
    // the page refreshed or its SSE disconnected, reconnect so the browser sees
    // clarification-resolved and the following tool/result events.
    const pending = (r) => r.status === 'running' || r.status === 'awaiting_clarification' || (r.status === 'awaiting_approval' && ['reviewing', 'approved'].includes(r.approvalState));
    const running = state.session?.runs?.find(pending);
    if (running) {
        if (['running', 'awaiting_clarification'].includes(running.status) && !state.runPhase[running.id]?.done && (!state.stream || state.stream._runId !== running.id) && (!state.streamRetryAt || Date.now() >= state.streamRetryAt))
            openStream(running);
        state.poll = setTimeout(async () => {
            const id = state.session?.id;
            if (!id || !current())
                return;
            try {
                const s = await getSessionWindow(id);
                if (state.session?.id !== id || !current())
                    return;
                const hadRunning = !!state.session?.runs?.find(pending);
                if (adoptSessionIfChanged(s))
                    renderSession();
                if (hadRunning && !s.runs.some(pending)) {
                    delete state.runPhase[running.id];
                    reconcileAvatarRun(running.id);
                    if (s.runs.some((r) => r.status === 'completed')) {
                        try {
                            await api(`/sessions/${id}`, { method: 'PATCH', body: JSON.stringify({ check: true }) });
                        }
                        catch (err) { }
                    }
                    await loadSessions(); // 轮询兜底路径：完成时同步列表
                    loadFiles(true).catch(() => { }); // 自动刷新右侧项目文件
                    scheduleTitleSync(id);
                    maybeAutoNarrate(running.id); // 轮询兜底：输出完成自动讲解
                }
            }
            catch (e) {
                // 轮询兜底：后端暂不可达时静默退避，避免每 1.5s 弹错误 toast 刷屏
            }
            finally {
                // 重排必须在 finally 中，避免一次请求短暂失败后永远不再同步运行状态
                if (state.session?.id === id && current())
                    schedulePoll();
            }
        }, 1500);
    }
    else {
        closeStream();
    }
}
let sessionDerivationKind = '';
function syncSessionDerivationControls(root) {
    const scope = root || document;
    const session = state.session;
    const assistant = session?.kind === 'assistant';
    const active = !!(session?.runs || []).some((run) => ['running', 'awaiting_approval', 'awaiting_clarification', 'paused'].includes(run.status));
    const unavailable = !session || assistant || active || !!sessionDerivationKind;
    scope.querySelectorAll('.msg-btn-branch-session').forEach((branch) => {
        const label = active ? t('当前任务结束后才能创建新会话') : t('从当前会话创建新会话');
        branch.disabled = unavailable;
        branch.classList.toggle('hidden', !session || assistant);
        branch.title = label;
        branch.setAttribute('aria-label', label);
    });
    scope.querySelectorAll('.msg-btn-create-subagent').forEach((child) => {
        const label = active ? t('当前任务结束后才能创建子 Agent') : t('从当前会话创建子 Agent');
        child.classList.toggle('hidden', !session || assistant || !!session.parentId);
        child.disabled = unavailable;
        child.title = label;
        child.setAttribute('aria-label', label);
    });
}
async function deriveCurrentSession(kind) {
    const source = state.session;
    if (!source || source.kind === 'assistant' || sessionDerivationKind)
        return;
    if (kind === 'subagent' && source.parentId) {
        toast(t('子 Agent 不能再次创建子 Agent'));
        syncSessionDerivationControls();
        return;
    }
    if ((source.runs || []).some((run) => ['running', 'awaiting_approval', 'awaiting_clarification', 'paused'].includes(run.status))) {
        toast(t('请等待当前任务结束后再派生会话'));
        return;
    }
    sessionDerivationKind = kind;
    syncSessionDerivationControls();
    try {
        persistChatDraft();
        const derived = await api('/sessions/' + encodeURIComponent(source.id) + '/derive', { method: 'POST', body: JSON.stringify({ kind }) });
        await loadSessions();
        await selectSession(derived.id);
        toast(kind === 'subagent' ? t('已创建子 Agent，并保留当前会话上下文') : t('已创建新会话，并保留当前会话上下文'));
        $('prompt').focus();
    }
    finally {
        sessionDerivationKind = '';
        syncSessionDerivationControls();
    }
}
async function newSession() {
    persistChatDraft();
    $('prompt').value = '';
    ++sessionSeq.value;
    state.pendingSessionId = '';
    state.historyLimit = SESSION_HISTORY_PAGE;
    state.historyScroll = false;
    cancelContextPreview();
    paintSessionSelection('', false);
    clearTimeout(state.poll);
    closeStream();
    composerOutputRate?.reset();
    state.live = {};
    state.liveStable = {};
    state.liveRound = {};
    state.liveTool = {};
    state.liveReasoning = {};
    state.runPhase = {};
    state.streamRetryAt = 0;
    state.sessionJSON = '';
    state.session = null;
    state.attachments = [];
    state.promptQuotes = [];
    renderAttachments();
    renderSession();
    $('prompt').focus();
    if (typeof hideContextPreview === 'function')
        hideContextPreview();
    persistWorkspaceScene();
    refreshChatDraftChoices();
    loadSessions().catch(() => { });
}
const labels = { plan: '01 · 规划', propose: '02 · 生成方案', review: '03 · 审查', agent: '自主执行', chat: 'aide', file_application_receipt: '系统应用回执' };
function toolSummaryBrief(use) {
    try {
        const args = JSON.parse(use.args || '{}');
        const brief = Object.values(args)[0];
        if (typeof brief === 'string')
            return ' · ' + brief.slice(0, 60);
    }
    catch (error) { /* 非 JSON 参数直接忽略 */ }
    return '';
}
// Reply actions share one icon style; labels remain available to keyboard and screen-reader users.
function setMessageActionIcon(button, kind, label) {
    const paths = {
        copy: '<rect x="8" y="8" width="12" height="12" rx="2"/><path d="M16 8V4H4v12h4"/>',
        read: '<path d="m11 5-6 4H2v6h3l6 4V5Z"/><path d="M15 8a6 6 0 0 1 0 8m3-11a10 10 0 0 1 0 14"/>',
        stop: '<rect x="5" y="5" width="14" height="14" rx="2"/>',
        retry: '<path d="M20 7v5h-5M4 17v-5h5"/><path d="M6.1 7a7 7 0 0 1 11.6-1L20 12M4 12l2.3 6A7 7 0 0 0 18 17"/>',
        continue: '<path d="M4 12h16m-6-6 6 6-6 6"/>',
        good: '<path d="M7 10v11H3V10h4Zm0 0 5-8c2 0 3 2 2 4l-1 4h6a2 2 0 0 1 2 2l-2 7a2 2 0 0 1-2 2H7"/>',
        bad: '<path d="M7 14V3H3v11h4Zm0 0 5 8c2 0 3-2 2-4l-1-4h6a2 2 0 0 0 2-2l-2-7a2 2 0 0 0-2-2H7"/>',
        branch: '<path d="M8 7V4h12v12h-4"/><rect x="4" y="7" width="13" height="13" rx="2"/><path d="M10.5 10.5v6m-3-3h6"/>',
        subagent: '<circle cx="8" cy="6" r="3"/><circle cx="17" cy="17" r="3"/><path d="M8 9v3a5 5 0 0 0 5 5h1"/>'
    };
    button.title = label;
    button.setAttribute('aria-label', label);
    button.innerHTML = '<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true" focusable="false">' + paths[kind] + '</svg>';
}
function toolIconSVG(tool) {
    const p = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round">';
    if (tool === 'run_shell')
        return p + '<path d="M4 17l6-5-6-5"/><path d="M12 19h8"/></svg>';
    if (tool === 'read_file')
        return p + '<path d="M14 3H7a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2V8Z"/><path d="M9 12h6M9 16h4"/></svg>';
    if (tool === 'list_files')
        return p + '<path d="M3 7a2 2 0 0 1 2-2h5l2 3h7a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2Z"/></svg>';
    if (tool === 'write_file' || tool === 'edit_file')
        return p + '<path d="M12 20h9"/><path d="M16.5 3.5a2.1 2.1 0 0 1 3 3L7 19l-4 1 1-4Z"/></svg>';
    if (tool === 'web_search')
        return p + '<circle cx="11" cy="11" r="7"/><path d="m20 20-3.2-3.2"/></svg>';
    return p + '<circle cx="12" cy="12" r="3.2"/><path d="M12 2.5v3M12 18.5v3M2.5 12h3M18.5 12h3M5.6 5.6l2.1 2.1M16.3 16.3l2.1 2.1M18.4 5.6l-2.1 2.1M7.7 16.3l-2.1 2.1"/></svg>';
}
function toolDisplayName(tool) {
    const map = { read_file: '读取文件', list_files: '列出文件', run_shell: '执行命令', write_file: '写入文件', edit_file: '编辑文件', web_search: '在线搜索', search_text: '搜索资料' };
    return map[tool] || tool;
}
function prettyPath(p) {
    if (p === '.' || p === './')
        return t('当前目录');
    if (p === '..' || p === '../')
        return t('上一级目录');
    return p;
}
function toolArgText(use) {
    try {
        const a = JSON.parse(use.args || '{}');
        if (use.tool === 'run_shell')
            return a.command || '';
        // 搜索类：query 才是主体，path 仅为搜索范围（path 为当前目录时省略）
        if (use.tool === 'search_text' || use.tool === 'web_search') {
            let q = a.query || '';
            if (use.tool === 'search_text' && a.path && a.path !== '.' && a.path !== './')
                q += '  ·  ' + prettyPath(a.path);
            return q;
        }
        if (a.path)
            return (a.source ? '[' + a.source + '] ' : '') + prettyPath(a.path);
        if (a.url)
            return a.url;
        const v = Object.values(a).find((x) => typeof x === 'string');
        return v || '';
    }
    catch (e) {
        return '';
    }
}
function buildToolUses(run) {
    const group = el('details', 'tool-group');
    group.dataset.key = run.id + ':tools';
    const uses = run.toolUses || [];
    const firstText = toolArgText(uses[0]) || toolDisplayName(uses[0].tool);
    const head = el('summary', 'tg-head');
    head.insertAdjacentHTML('beforeend', '<svg class="tg-caret" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.4" stroke-linecap="round" stroke-linejoin="round"><path d="M9 6l6 6-6 6"/></svg>');
    head.insertAdjacentHTML('beforeend', '<span class="tg-ico">' + toolIconSVG('run_shell') + '</span>');
    head.append(el('span', 'tg-title', t('工具调用')));
    head.append(el('span', 'tg-count', String(uses.length)));
    const firstEl = el('span', 'tg-first', firstText);
    firstEl.title = firstText;
    head.append(firstEl);
    const body = el('div', 'tg-body');
    uses.forEach((use) => {
        const item = el('details', 'tl');
        const h = el('summary', 'tl-head');
        h.insertAdjacentHTML('beforeend', '<span class="tl-ico">' + toolIconSVG(use.tool) + '</span>');
        h.append(el('span', 'tl-name', toolDisplayName(use.tool)));
        const argsEl = el('code', 'tl-args', toolArgText(use));
        argsEl.title = argsEl.textContent;
        h.append(argsEl);
        h.insertAdjacentHTML('beforeend', '<svg class="tl-caret" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.4" stroke-linecap="round" stroke-linejoin="round"><path d="M9 6l6 6-6 6"/></svg>');
        const b = el('div', 'tl-body');
        const isCommand = use.tool === 'run_shell';
        b.append(el('div', 'tl-label', isCommand ? t('命令') : t('参数')));
        const headText = isCommand ? toolArgText(use) : (use.args || '');
        b.append(el('pre', 'tl-pre tl-cmd', headText || t('（无）')));
        b.append(el('div', 'tl-label', t('结果')));
        b.append(el('pre', 'tl-pre tl-result', use.result || t('（无结果）')));
        item.append(h, b);
        body.append(item);
    });
    group.append(head, body);
    return group;
}
const statuses = { running: '运行中', paused: '已暂停', resumed: '已续跑', completed: '已完成', failed: '失败', cancelled: '已停止', interrupted: '已中断', awaiting_approval: '等待应用', awaiting_clarification: '等待澄清' };
// Session overrides never mutate the global approval policy. Elevated modes
// require a server-issued, one-time grant bound to this exact session and mode.
function currentSessionApprovalMode() { return state.session?.approvalMode || ''; }
function composerAutoReview() {
    const mode = currentSessionApprovalMode();
    if (mode === 'assisted_auto')
        return true;
    if (mode === 'full_auto')
        return false;
    return !!state.approvalPolicy?.enabled;
}
function composerApprovalLabel() {
    const mode = currentSessionApprovalMode();
    if (mode === 'assisted_auto')
        return t('辅助通过 · 本会话');
    if (mode === 'full_auto')
        return t('全部通过 · 本会话');
    return t(composerAutoReview() ? '辅助审批' : '手动审批');
}
function confirmSessionApprovalRisk(mode) {
    return new Promise((resolve) => {
        const dialog = el('dialog', 'master-auth');
        const box = el('div', 'master-auth-box');
        box.append(el('div', 'master-auth-title', t('高风险审批模式警示')));
        const full = mode === 'full_auto';
        box.append(el('p', 'muted', full
            ? t('当前会话的所有命令、文件、浏览器和电脑操作审批都会自动通过，不再经过辅助审核或人工确认。高风险命令和外部副作用可能立即发生；仅沙箱、路径、目标和版本校验仍然有效。')
            : t('当前会话的审批将由辅助审核自动处理：明确通过后立即执行，拒绝、超时或证据不足时自动拒绝，不再转人工确认。')));
        box.append(el('p', 'muted', t('此模式只对当前会话生效，不改变其他会话或全局审批策略。启用后仍需密码或指纹授权。')));
        const actions = el('div', 'editor-footer');
        const cancel = el('button', 'quiet', t('取消'));
        cancel.type = 'button';
        const accept = el('button', 'primary', t('我熟知并已确认风险'));
        accept.type = 'button';
        actions.append(cancel, accept);
        box.append(actions);
        dialog.append(box);
        let settled = false;
        const done = (value) => { if (settled)
            return; settled = true; dialog.close(); dialog.remove(); resolve(value); };
        cancel.onclick = () => done(false);
        accept.onclick = () => done(true);
        dialog.addEventListener('cancel', () => done(false));
        dialog.addEventListener('click', (event) => { if (event.target === dialog)
            done(false); });
        document.body.append(dialog);
        dialog.showModal();
        accept.focus();
    });
}
async function setSessionApprovalMode(mode) {
    const sessionID = state.session?.id;
    if (!sessionID || state.approvalModeBusy || currentSessionApprovalMode() === mode)
        return;
    let grant = '';
    if (mode === 'assisted_auto' || mode === 'full_auto') {
        if (!await confirmSessionApprovalRisk(mode))
            return;
        const auth = await requestMasterAuth({
            reason: t('授权在当前会话启用{0}', mode === 'full_auto' ? t('全部通过审批') : t('辅助通过审批')),
            authBody: { approvalSessionId: sessionID, approvalMode: mode },
        });
        if (state.session?.id !== sessionID) {
            toast(t('会话已切换，未更改审批模式'));
            return;
        }
        if (!auth?.approvalGrant) {
            toast(t('未获得有效审批授权'));
            return;
        }
        grant = auth.approvalGrant;
    }
    state.approvalModeBusy = true;
    syncComposerApproval();
    try {
        await api('/sessions/' + encodeURIComponent(sessionID) + '/approval-mode', { method: 'PUT', body: JSON.stringify({ mode, grant, riskConfirmation: grant ? '我熟知并已确认风险' : '' }) });
        if (state.session?.id !== sessionID)
            return;
        await selectSession(sessionID);
        schedulePoll();
        toast(t(mode ? '审批模式仅对当前会话生效' : '当前会话已恢复全局审批策略'));
    }
    finally {
        state.approvalModeBusy = false;
        syncComposerApproval();
    }
}
function syncComposerApproval() { refreshStrategyUI(); }
async function refreshApprovalPolicy() {
    const policy = await api('/approval-policy');
    if (state.approvalPolicy && policy.revision < state.approvalPolicy.revision)
        return;
    state.approvalPolicy = policy;
    syncComposerApproval();
}
async function setComposerAutoReview(next) {
    if (state.approvalModeBusy || next === composerAutoReview())
        return;
    state.approvalModeBusy = true;
    syncComposerApproval();
    try {
        state.approvalPolicy = await api('/approval-policy', { method: 'PUT', body: JSON.stringify({ enabled: next }) });
        if (state.session?.approvalMode) {
            await api('/sessions/' + encodeURIComponent(state.session.id) + '/approval-mode', { method: 'PUT', body: JSON.stringify({ mode: '', grant: '', riskConfirmation: '' }) });
        }
        if (state.session) {
            await selectSession(state.session.id);
            schedulePoll();
        }
        toast(t('审批模式已全局生效'));
    }
    catch (e) {
        await refreshApprovalPolicy().catch(() => { });
        toast(e.message);
    }
    finally {
        state.approvalModeBusy = false;
        syncComposerApproval();
    }
}
function shellApprovalExecutionIntentForUI(run, question) {
    if (question.executionIntent)
        return question.executionIntent;
    return {
        action: '运行待审批的 shell 命令',
        workingDirectory: run.agentRoot?.containerAbs || '',
        targetScopeWarning: '命令实际涉及的对象需以完整命令及其参数为准；此摘要未静态解析目标。',
        impact: '命令可能修改文件、访问网络或改变外部状态；实际影响与可逆性无法仅由摘要确认。',
    };
}
function renderApprovalPurpose(container, purpose, showMissing = false) {
    const goal = typeof purpose?.goal === 'string' ? purpose.goal.trim() : '';
    const reason = typeof purpose?.reason === 'string' ? purpose.reason.trim() : '';
    if (!goal || !reason) {
        if (showMissing)
            container.append(el('p', 'muted approval-purpose-missing', t('模型未提供这一步的目的说明')));
        return;
    }
    const panel = el('section', 'approval-intent approval-purpose');
    panel.append(el('strong', '', t('模型说明的操作目的')), el('p', '', t('要完成的结果：{0}', goal)), el('p', '', t('与当前任务的关系：{0}', reason)));
    container.append(panel);
}
function renderFileApprovalPurpose(container, path, purpose, showMissing = false) {
    const item = el('div', 'approval-file-purpose');
    item.append(el('code', '', path));
    renderApprovalPurpose(item, purpose, showMissing);
    container.append(item);
}
function renderApprovalIntent(container, intent) {
    if (!intent)
        return;
    const panel = el('section', 'approval-intent');
    panel.append(el('strong', '', t('批准后的实际操作')));
    if (intent.action)
        panel.append(el('p', '', t('操作：{0}', t(intent.action))));
    if (intent.workingDirectory)
        panel.append(el('p', '', t('工作目录：{0}', intent.workingDirectory)));
    for (const target of intent.targets || [])
        panel.append(el('p', '', t('目标：{0} · {1}', t(target.action), target.path)));
    if (intent.targetScopeWarning)
        panel.append(el('p', 'muted', t(intent.targetScopeWarning)));
    if (intent.impact)
        panel.append(el('p', 'muted', t(intent.impact)));
    container.append(panel);
}
function fileApprovalExecutionIntent(files) {
    const pending = (files || []).filter((file) => !file.applied);
    if (!pending.length)
        return null;
    return {
        action: '应用文件提案',
        targets: pending.map((file) => ({
            action: !file.baseHash && !file.before ? '创建新文件' : '写入/修改文件',
            path: proposalFileLabel(file),
        })),
        impact: '批准后将把提案内容写入下列未应用目标；能否撤销取决于目标状态与备份，摘要不保证可逆。',
    };
}
function renderApprovalReviews(run, box) {
    if (!run.approvalReviews?.length)
        return;
    const details = el('details', 'approval-reviews');
    details.append(el('summary', '', t('审批记录 · {0}', run.approvalReviews.length)));
    details.append(el('p', 'muted', t('每条记录仅对应当时的具体操作；自动通过不等于操作成功。')));
    const labels = { reviewing: '审核中', approved: '已自动放行', manual: '需手动确认', aborted: '未自动放行', confirmed: '人工已确认', declined: '人工未批准' };
    run.approvalReviews.forEach((r) => {
        const item = el('div', 'approval-review');
        item.append(el('strong', '', t(labels[r.status] || '需手动确认')), el('p', '', r.reason), el('small', 'muted', r.at ? new Date(r.at).toLocaleString() : ''), el('pre', '', r.command));
        const sources = { assistant: '助理代审', model: '模型独立审核', human: '人工确认', remembered: '授权规则匹配' };
        item.append(el('small', 'muted', t(sources[r.source] || '历史来源未记录')));
        if (r.workspace)
            item.append(el('p', 'muted', r.workspace + ' · ' + (r.root?.displayHost || r.root?.containerAbs || '—')));
        if (r.ruleId)
            item.append(el('code', 'outcome-digest', r.ruleId), el('p', 'muted', r.expiresAt ? new Date(r.expiresAt).toLocaleString() : t('永久')));
        renderApprovalPurpose(item, r.approvalPurpose);
        for (const file of r.filePurposes || [])
            renderFileApprovalPurpose(item, file.path, file.purpose);
        details.append(item);
    });
    box.append(details);
}
// 澄清卡片：在会话流中渲染单个交互问题（选项/输入/确认条），点击即作为应答
const clarificationSubmissions = new Set();
function approvalValidityPicker(button, permanentLabel, timedLabel = '记住并允许') {
    const label = el('label', 'approval-validity', t('记住期限'));
    const select = el('select');
    select.setAttribute('aria-label', t('记住期限'));
    for (const [value, name] of [['', '永久'], ['3600', '1小时'], ['86400', '1天'], ['2592000', '30天']]) {
        const option = el('option', '', t(name));
        option.value = value;
        select.append(option);
    }
    select.onchange = () => { button.textContent = t(select.value ? timedLabel : permanentLabel); };
    label.append(select);
    return { node: label, expiresAt: () => select.value ? new Date(Date.now() + Number(select.value) * 1000).toISOString() : '' };
}
function renderClarification(run, box, inTaskHub = false) {
    if (!run.pendingQuestion || run.status !== "awaiting_clarification")
        return;
    const sessionId = state.session?.id;
    if (!sessionId)
        return;
    if (!inTaskHub && $('run-action-content') && composerControlRun()?.id === run.id) {
        const link = el('button', 'quiet task-action-link', t('待你处理 · 前往任务操作区'));
        link.onclick = () => { $('run-controls').scrollIntoView({ block: 'nearest' }); $('run-action-content').querySelector('button,summary,input')?.focus(); };
        box.append(link);
        return;
    }
    const questionScope = typeof recoveryScope === 'function' ? recoveryScope() : '';
    const pendingSnapshot = JSON.stringify(run.pendingQuestion);
    let q;
    try {
        q = typeof run.pendingQuestion === 'string' ? JSON.parse(run.pendingQuestion) : run.pendingQuestion;
    }
    catch (e) {
        return;
    }
    const assistedAction = ['shell', 'browser-site', 'browser-action', 'computer-app', 'computer-action'].includes(q.approvalKind);
    if (assistedAction && run.autoReview && ['reviewing', 'approved'].includes(run.approvalState)) {
        const status = el('div', 'approval-review');
        status.setAttribute('role', 'status');
        status.append(el('p', '', t(run.approvalState === 'approved' ? '已自动放行' : '辅助审批中，无需操作')));
        renderApprovalPurpose(status, q.approvalPurpose, true);
        if (q.approvalKind === 'shell')
            renderApprovalIntent(status, shellApprovalExecutionIntentForUI(run, q));
        status.append(el('pre', 'approval-command', q.approvalKind === 'shell' ? q.command : q.question));
        box.append(status);
        return;
    }
    const card = el('div', q.approvalKind === 'shell' ? 'clarify-card shell-approval-card' : 'clarify-card');
    if (q.progressTotal)
        card.append(el('div', 'clarify-progress', t('澄清 {0}/{1}', q.progressCurrent || 1, q.progressTotal)));
    if (q.approvalKind === 'shell') {
        card.append(el('div', 'clarify-question', t('执行命令前确认')));
        renderApprovalPurpose(card, q.approvalPurpose, true);
        renderApprovalIntent(card, shellApprovalExecutionIntentForUI(run, q));
        const command = el('details', 'task-command-detail');
        command.append(el('summary', '', t('查看完整命令 · {0} 行', String(q.command || '').split('\n').length)), el('pre', 'approval-command', q.command));
        card.append(el('div', 'task-command-preview', String(q.command || '').split('\n').find((line) => line.trim())?.slice(0, 240) || ''), command);
    }
    else if (q.approvalKind === 'browser-site') {
        card.append(el('div', 'clarify-question', t('允许读取新网站？')));
        renderApprovalPurpose(card, q.approvalPurpose, true);
        card.append(el('p', 'approval-help', t('请求域名：{0}', q.host || '')));
        card.append(el('pre', 'approval-command', q.url || ''));
    }
    else {
        if (q.approvalKind)
            renderApprovalPurpose(card, q.approvalPurpose, true);
        card.append(el('div', 'clarify-question', q.question));
    }
    const key = `${sessionId}/${run.id}/${q.questionId || q.approvalRound || JSON.stringify(q)}`;
    const disable = (value) => card.querySelectorAll('button,input,select').forEach((x) => x.disabled = value);
    // The approval decision is already persisted by the answer endpoint. Let the
    // stream/poll reconcile the full session snapshot in the background instead
    // of making the user wait through recovery reads and a complete rerender.
    const refresh = () => { if (state.session?.id === sessionId)
        refreshSessionSoon(); schedulePoll(); };
    const answer = async (text, remember = false, expiresAt = '') => {
        const current = state.session?.runs?.find((item) => item.id === run.id);
        if (state.pendingSessionId || (typeof lockScreen !== 'undefined' && lockScreen.locked) || (typeof recoveryScope === 'function' && recoveryScope() !== questionScope) || state.session?.id !== sessionId || current?.status !== 'awaiting_clarification' || JSON.stringify(current.pendingQuestion) !== pendingSnapshot) {
            toast(t('问题状态已变化，正在同步会话'));
            refresh();
            return;
        }
        if (clarificationSubmissions.has(key))
            return;
        clarificationSubmissions.add(key);
        disable(true);
        let accepted = false;
        const feedback = el('div', 'approval-submit-status', t('正在提交审批决定…'));
        feedback.setAttribute('role', 'status');
        card.append(feedback);
        try {
            await api(`/sessions/${sessionId}/runs/${run.id}/answer`, { method: 'POST', body: JSON.stringify({ answer: text, round: q.approvalRound || '', questionId: q.questionId || '', remember, expiresAt }) });
            accepted = true;
            card.remove();
            if (['computer-app', 'browser-site'].includes(q.approvalKind) && text === '记住并允许')
                void refreshConfig().catch(() => { });
            if (text === '拒绝')
                toast(t('已拒绝执行当前命令'));
            refresh();
        }
        catch (e) {
            if (e.status === 409) {
                card.remove();
                toast(t('问题状态已变化，正在同步会话'));
                refresh();
            }
            else {
                toast(e.message);
                if (!accepted) {
                    clarificationSubmissions.delete(key);
                    feedback.remove();
                    disable(false);
                }
            }
        }
    };
    if (q.type === 'confirm') {
        const row = el('div', 'clarify-actions');
        const ok = el('button', 'primary', t(['shell', 'computer-app', 'browser-site'].includes(q.approvalKind) ? '仅本次允许' : '确认，继续'));
        ok.onclick = () => answer('确认');
        row.append(ok);
        if (q.approvalKind === 'computer-app' || q.approvalKind === 'browser-site') {
            const remember = el('button', 'quiet approval-remember', t('记住并允许'));
            remember.onclick = () => answer('记住并允许');
            const deny = el('button', 'approval-deny', t('拒绝执行'));
            deny.onclick = () => answer('拒绝');
            row.append(remember, deny);
            card.append(row, el('p', 'approval-help', t(q.approvalKind === 'browser-site' ? '仅本次允许只授权上方网址的本次读取；记住后将精确域名加入浏览器插件允许列表，可在插件设置中移除。跳转到其他域名仍受限制。' : '仅本次允许只授权当前操作；记住后可在电脑控制设置中移除该应用。辅助审批会核对常规操作，敏感或不明确的操作仍需你确认。')));
        }
        else if (q.approvalKind === 'shell') {
            const deny = el('button', 'approval-deny', t('拒绝执行'));
            deny.title = t('拒绝这条命令；命令不会运行');
            deny.onclick = () => answer('拒绝');
            row.append(deny);
            card.append(row);
            const more = el('details', 'approval-more');
            more.append(el('summary', '', t('更多审批选项')));
            const secondary = el('div', 'approval-more-actions');
            const adj = el('button', 'quiet approval-adjust', t('要求调整命令'));
            adj.onclick = () => answer('需要调整');
            const always = el('button', 'quiet approval-remember', t('记住并允许'));
            always.title = t('记住此工作空间中的完整命令，不扩大沙箱权限');
            const validity = approvalValidityPicker(always, '记住并允许');
            always.onclick = () => answer('确认', true, validity.expiresAt());
            secondary.append(validity.node, always, adj);
            more.append(secondary);
            card.append(more);
            card.append(el('p', 'approval-help', t('拒绝会停止当前命令；允许只适用于上方显示的这条完整命令。')));
        }
        else {
            const adj = el('button', 'quiet', t('需要调整'));
            adj.onclick = () => answer('需要调整');
            row.append(adj);
            card.append(row);
        }
    }
    else if (q.type === 'input') {
        const row = el('div', 'clarify-actions');
        const input = el('input', 'clarify-input');
        input.placeholder = t('输入你的回答…');
        const send = el('button', 'primary', t('发送'));
        send.onclick = () => answer(input.value.trim() || t('(空)'));
        input.onkeydown = (e) => { if (e.key === 'Enter')
            answer(input.value.trim() || t('(空)')); };
        row.append(input, send);
        card.append(row);
    }
    else {
        (q.options || []).forEach((o) => { const b = el('button', 'clarify-option', o); b.onclick = () => answer(o); card.append(b); });
        const other = el('button', 'clarify-option clarify-other', t('其他 / 我自己说'));
        other.onclick = () => { $('prompt').focus(); toast(t('直接在输入框回答后发送即可')); };
        card.append(other);
    }
    disable(clarificationSubmissions.has(key));
    box.append(card);
}
function sessionQuoteLabel(kind, action = false) {
    if (kind === 'map-document')
        return t('星图文档片段');
    if (kind === 'map-session')
        return t('星图会话片段');
    if (kind === 'map-symbol')
        return t('星图代码引用');
    if (kind === 'map-file')
        return t('星图文件引用');
    const output = kind === 'stage' || kind === 'step';
    return t(action ? (output ? '引用阶段输出（仅作为上下文）' : '引用用户输入（仅作为上下文）')
        : (output ? '引用阶段输出' : '引用用户输入'));
}
function sessionQuoteIcon() {
    const ns = 'http://www.w3.org/2000/svg';
    const svg = document.createElementNS(ns, 'svg');
    svg.setAttribute('viewBox', '0 0 24 24');
    svg.setAttribute('aria-hidden', 'true');
    svg.classList.add('session-quote-icon');
    const shape = document.createElementNS(ns, 'path');
    shape.setAttribute('d', 'M10 6H4v9h6v-5H7c0-2 1-3 3-4Zm10 0h-6v9h6v-5h-3c0-2 1-3 3-4Z');
    svg.append(shape);
    return svg;
}
function composerPromptValue(text = String($('prompt')?.value || ''), refs = state.promptQuotes) {
    const api = window.AideSessionQuotes;
    if (!api || !refs.length)
        return text;
    const blocks = refs.map(q => api.insert(q.token, sessionQuoteLabel(q.kind, true), q.text)).filter(Boolean);
    return [text.trimEnd(), ...blocks].filter(Boolean).join('\n\n');
}
function restoreComposerPrompt(value) {
    const api = window.AideSessionQuotes;
    state.promptQuotes = [];
    if (!api || !value.includes('[aide-quote:')) {
        $('prompt').value = value;
        return;
    }
    const parts = api.parts(value);
    if (!parts.some(part => part.type === 'quote')) {
        $('prompt').value = value;
        return;
    }
    state.promptQuotes = parts.filter((part) => part.type === 'quote');
    $('prompt').value = parts.filter(part => part.type === 'text').map(part => part.text).join('\n').trimEnd();
}
function sessionQuoteSource(node, sessionId, runId, kind, id, content) {
    const quotes = window.AideSessionQuotes;
    if (!quotes || typeof content !== 'string' || !content.trim())
        return;
    const token = quotes.key(sessionId, runId, kind, id);
    if (!token)
        return;
    node.dataset.quoteSource = token;
    const scope = recoveryScope();
    const label = sessionQuoteLabel(kind, true);
    const button = el('button', 'quiet session-quote-action');
    const actionLabel = t('在会话中引用');
    button.append(sessionQuoteIcon(), el('span', 'session-quote-action-label', actionLabel));
    button.type = 'button';
    button.title = actionLabel;
    button.setAttribute('aria-label', actionLabel);
    button.onclick = () => {
        if (lockScreen.locked || state.pendingSessionId || state.session?.id !== sessionId || recoveryScope() !== scope || !button.isConnected)
            return;
        const prompt = $('prompt');
        if (!prompt || prompt.disabled || prompt.readOnly)
            return;
        if (state.promptQuotes.some((quote) => quote.token === token)) {
            prompt.focus();
            return;
        }
        const excerpt = quotes.parts(quotes.insert(token, label, content)).find((part) => part.type === 'quote');
        if (!excerpt)
            return;
        const next = [...state.promptQuotes, excerpt];
        if (composerByteLength(composerPromptValue(prompt.value, next)) > PROMPT_MAX_BYTES) {
            toast(t('引用未添加：任务描述超过长度限制'));
            return;
        }
        state.promptQuotes = next;
        renderAttachments();
        prompt.focus();
        updateSendEnabled();
    };
    return button;
}
function quoteAttachmentContent(quote) {
    const tile = el('span', 'quote-tile-content');
    const copy = el('span', 'quote-tile-copy');
    const normalized = Array.from(quote.text.replace(/\s+/g, ' ').trim());
    const preview = normalized.slice(0, 72).join('') + (normalized.length > 72 ? '…' : '');
    copy.append(el('strong', 'quote-tile-label', sessionQuoteLabel(quote.kind)), el('span', 'quote-tile-preview', preview));
    tile.append(sessionQuoteIcon(), copy);
    return tile;
}
function quoteAttachmentDetails(quote, sessionId) {
    const detail = el('details', 'quote-tile-details');
    const summary = el('summary', 'quote-tile-summary');
    const arrow = el('span', 'quote-tile-chevron', '›');
    arrow.setAttribute('aria-hidden', 'true');
    summary.append(quoteAttachmentContent(quote), arrow);
    detail.append(summary);
    detail.addEventListener('toggle', () => {
        detail.querySelector('.quote-tile-body')?.remove();
        if (!detail.open)
            return;
        const body = el('div', 'quote-tile-body');
        body.append(el('div', 'session-quote-excerpt', quote.text));
        if (window.AideSessionQuotes?.belongs(quote.token, sessionId)) {
            const jump = el('button', 'quiet', t('返回原文'));
            jump.type = 'button';
            jump.onclick = () => void revealSessionQuote(quote.token, sessionId);
            body.append(jump);
        }
        detail.append(body);
    });
    return detail;
}
async function revealSessionQuote(token, sessionId) {
    const quotes = window.AideSessionQuotes;
    const scope = recoveryScope();
    if (lockScreen.locked || state.pendingSessionId || state.session?.id !== sessionId || !quotes?.belongs(token, sessionId))
        return;
    const find = () => Array.from($('timeline').querySelectorAll('[data-quote-source]')).find(node => node.dataset.quoteSource === token);
    let source = find();
    if (!source && state.session?.hasOlder && state.historyLimit < 2000 && !sessionHistoryLoading) {
        sessionHistoryLoading = true;
        state.historyLimit = 2000;
        state.historyScroll = true;
        try {
            await selectSession(sessionId);
        }
        catch (error) {
            if (!lockScreen.locked && state.session?.id === sessionId)
                toast(error.message);
            return;
        }
        finally {
            sessionHistoryLoading = false;
        }
        if (lockScreen.locked || state.pendingSessionId || state.session?.id !== sessionId || recoveryScope() !== scope)
            return;
        source = find();
    }
    if (!source) {
        toast(t('原文未找到，引用摘录仍可阅读'));
        return;
    }
    for (let ancestor = source.parentElement; ancestor && ancestor !== $('timeline'); ancestor = ancestor.parentElement) {
        if (ancestor instanceof HTMLDetailsElement)
            ancestor.open = true;
    }
    source.setAttribute('tabindex', '-1');
    source.focus({ preventScroll: true });
    source.scrollIntoView({ block: 'center', behavior: 'auto' });
}
function fileAttachmentTile(a) {
    const source = a.source ? state.sources.find((item) => item.id === a.source)?.name || a.source : '';
    const label = source ? t('引用源 · {0} · {1}', source, a.path)
        : (a.root === 'context' || a.root === 'source' ? t('参考 · {0}', a.path) : a.path);
    const image = !a.directory && /\.(?:png|jpe?g|gif|webp|bmp|avif|svg|tiff?)$/i.test(a.path);
    const kind = a.directory ? '目录' : image ? '图片' : (a.root === 'context' || a.root === 'source' || source ? '引用文件' : '文件');
    const name = a.path.split(/[\\/]/).filter(Boolean).at(-1) || a.path;
    const ns = 'http://www.w3.org/2000/svg';
    const icon = document.createElementNS(ns, 'svg');
    icon.setAttribute('viewBox', '0 0 24 24');
    icon.setAttribute('aria-hidden', 'true');
    icon.classList.add('session-file-attachment-icon');
    const path = document.createElementNS(ns, 'path');
    path.setAttribute('d', a.directory ? 'M3 7h7l2 2h9v10H3z'
        : image ? 'M4 5h16v14H4zM4 16l5-5 4 4 3-3 4 4M15 8h.01'
            : 'M6 3h8l4 4v14H6zM14 3v5h4M9 12h6m-6 4h6');
    icon.append(path);
    const tile = el('span', 'quote-tile-summary session-file-attachment');
    const content = el('span', 'quote-tile-content'), copy = el('span', 'quote-tile-copy');
    copy.append(el('strong', 'quote-tile-label', name), el('span', 'quote-tile-preview', source ? t(kind) + ' · ' + source : t(kind)));
    content.append(icon, copy);
    tile.append(content);
    tile.title = label;
    return { tile, label };
}
function renderSessionQuoteInput(node, text, sessionId, files = []) {
    const quotes = window.AideSessionQuotes;
    const parts = quotes && text?.includes('[aide-quote:') ? quotes.parts(text) : [{ type: 'text', text: text || '' }];
    const refs = parts.filter((part) => part.type === 'quote');
    if (!refs.length && !files.length) {
        node.textContent = text || '';
        return;
    }
    const attachments = el('div', 'session-quote-attachments');
    attachments.setAttribute('role', 'group');
    attachments.setAttribute('aria-label', t('会话附件'));
    attachments.append(el('div', 'session-quote-attachments-label', t('会话附件 · {0}', refs.length + files.length)));
    for (const ref of refs) {
        const card = el('div', 'session-quote-card');
        card.append(quoteAttachmentDetails(ref, sessionId));
        attachments.append(card);
    }
    for (const file of files) {
        const card = el('div', 'session-quote-card');
        card.append(fileAttachmentTile(file).tile);
        attachments.append(card);
    }
    node.append(attachments);
    for (const part of parts) {
        if (part.type === 'text' && part.text.trim())
            node.append(el('div', 'session-quote-user-copy', part.text));
    }
}
// Accepted interjections render as the same user bubble as the original prompt;
// chat mode places them by timestamp (see AideSessionTimeline), other modes keep
// them right after the prompt. Queued items stay in the queue UI.
function timelineClock(value) { return window.AideSessionTimeline?.clock?.(value) || ''; }
function timelineBubble(entry, el, t, run) {
    const bubble = el('div', 'user-message steer-message');
    const sid = state.session?.id;
    renderSessionQuoteInput(bubble, entry.content, sid);
    const at = run?.steers?.[entry.index]?.at || '';
    const ref = window.AideSessionQuotes?.fingerprint(String(at) + '\n' + entry.content);
    const quote = ref ? sessionQuoteSource(bubble, sid, run?.id, 'steer', ref, entry.content) : undefined;
    if (quote)
        bubble.append(quote);
    bubble.dataset.steerIndex = String(entry.index);
    if (entry.assistantManaged)
        bubble.prepend(el('span', 'run-origin-label', t('助理代发')));
    const clock = timelineClock(entry.at);
    if (clock)
        bubble.append(el('span', 'entry-clock', clock));
    return bubble;
}
function timelineAnswer(entry, index, { el, t, renderMarkdown }, run) {
    const group = el('div', 'stage-outputs');
    const section = el('section', 'stage-output');
    section.dataset.segment = entry.id || '';
    const label = el('div', 'stage-label', t('阶段输出 {0}', index));
    const clock = timelineClock(entry.at);
    if (clock)
        label.append(el('span', 'stage-time', clock));
    const quote = sessionQuoteSource(section, state.session?.id, run.id, 'stage', entry.id, entry.content);
    if (quote)
        label.append(quote);
    const body = el('div', 'stage-answer md-body');
    body.innerHTML = renderMarkdown(entry.content);
    section.append(label, body);
    group.append(section);
    return group;
}
function renderSteerMessages(run, box) {
    for (const [index, steer] of (run.steers || []).entries()) {
        if (steer.queued)
            continue;
        box.append(timelineBubble({ index, content: steer.content, at: steer.at, assistantManaged: steer.assistantManaged }, el, t, run));
    }
}
function proposalFileLabel(file) {
    if (!file.source)
        return file.path;
    return (file.source === 'system-docs' ? t('自动系统文档') : t('引用') + ' ' + file.source) + ' / ' + file.path + ' · ' + file.targetPath;
}
// 文件修改展开后的逐行差异：每行左侧给 + / - / 空格标记和旧新行号，
// 新增与删除分别用主题的成功/危险色，上下文保持中性。
function buildFileDiff(file, { el }) {
    const result = window.AideFileDiff && window.AideFileDiff.compute(file.before || '', file.content || '');
    if (!result)
        return { node: el('pre', 'file-diff-fallback', file.content || ''), stats: null };
    const node = el('div', 'file-diff');
    const stats = el('span', 'diff-stats');
    stats.append(el('span', 'diff-stat diff-stat-add', '+' + result.adds), el('span', 'diff-stat diff-stat-del', '−' + result.dels));
    const body = el('div', 'file-diff-body');
    for (const row of result.rows) {
        const line = el('div', 'diff-line diff-' + row.kind);
        line.append(el('span', 'diff-sign', row.kind === 'add' ? '+' : row.kind === 'del' ? '-' : ' '), el('span', 'diff-no', row.oldNo == null ? '' : String(row.oldNo)), el('span', 'diff-no', row.newNo == null ? '' : String(row.newNo)), el('span', 'diff-text', row.text));
        body.append(line);
    }
    node.append(body);
    if (result.truncated > 0)
        node.append(el('div', 'file-diff-note', '… ' + result.truncated));
    return { node, stats };
}
function buildGroupedFileAudit(run, sessionId, openDetails) {
    const section = el('section', 'grouped-file-audit');
    const audit = run.fileAudit;
    const endpoint = `/sessions/${encodeURIComponent(sessionId)}/runs/${encodeURIComponent(run.id)}`;
    const isCurrent = () => state.session?.id === sessionId && section.isConnected;
    const label = (id) => ({
        code: t('代码'), test: t('测试'), docs: t('文档'), config: t('配置与构建'), asset: t('界面与资源'), other: t('其他'),
    }[id] || id);
    const status = el('p', 'muted');
    status.setAttribute('role', 'status');
    let busy = false;
    const update = async (suffix, body, button, applied = false) => {
        if (busy || !isCurrent())
            return;
        busy = true;
        button.disabled = true;
        status.textContent = '';
        try {
            await api(endpoint + suffix, { method: 'POST', body: JSON.stringify(body) });
            if (state.session?.id !== sessionId)
                return;
            await selectSession(sessionId);
            if (applied && state.session?.id === sessionId) {
                toast(t('文件修改已写入各自的目标目录'));
                await loadFiles();
            }
        }
        catch (e) {
            status.textContent = e.message || t('操作失败');
        }
        finally {
            busy = false;
            button.disabled = false;
        }
    };
    if (!audit) {
        const start = el('button', 'quiet', t('开启分块审计'));
        start.type = 'button';
        start.onclick = () => update('/file-audit', { action: 'start' }, start);
        section.append(start, status);
        return section;
    }
    section.append(el('h5', '', t('分块审计')), el('p', 'muted', t('按文件类型查看 Aide 提交的提案差异。每块都批准后，才可按现有权限一次应用整个提案；不会执行 Git 提交或推送。')));
    const pending = run.status === 'awaiting_approval';
    const labels = { approve: t('已批准'), rework: t('退回重改') };
    for (const group of audit.groups || []) {
        const block = el('details', 'grouped-audit-block');
        const key = run.id + ':file-audit:' + group.id;
        block.dataset.key = key;
        block.open = openDetails.has(key);
        const decision = labels[group.decision] || t('待审计');
        block.append(el('summary', '', t('{0} · {1} 个文件 · {2}', label(group.id), group.indexes.length, decision)));
        for (const index of group.indexes) {
            const file = run.files[index];
            if (!file)
                continue;
            const preview = el('details', 'grouped-audit-file');
            preview.dataset.key = key + ':' + index;
            preview.open = openDetails.has(preview.dataset.key);
            const heading = el('summary', '', proposalFileLabel(file));
            preview.append(heading);
            let loaded = false;
            const fill = () => {
                if (!preview.open || loaded)
                    return;
                loaded = true;
                const diff = buildFileDiff(file, { el });
                if (diff.stats)
                    heading.append(diff.stats);
                preview.append(diff.node);
                const exact = el('details', 'grouped-audit-exact');
                exact.append(el('summary', '', t('查看原文与提案全文')));
                exact.addEventListener('toggle', () => {
                    if (!exact.open || exact.childElementCount !== 1)
                        return;
                    exact.append(el('strong', '', t('原文')), el('pre', '', file.before || ''), el('strong', '', t('提案')), el('pre', '', file.content || ''));
                });
                preview.append(exact);
            };
            preview.addEventListener('toggle', fill);
            fill();
            block.append(preview);
        }
        if (group.incomplete?.length)
            block.append(el('p', 'approval-risk', t('此块的旧版本预览不完整。请让 Aide 生成可完整审查的提案后再批准。')));
        if (pending) {
            const note = el('textarea', 'group-audit-note');
            note.value = group.note || '';
            note.rows = 2;
            note.placeholder = t('填写审计意见；退回时必填');
            note.setAttribute('aria-label', t('审计意见'));
            const controls = el('div', 'session-msg-actions grouped-audit-actions');
            const action = (caption, verdict) => {
                const b = el('button', 'quiet', caption);
                b.type = 'button';
                b.onclick = () => update('/file-audit', { action: 'decide', snapshot: audit.snapshot, revision: audit.revision,
                    group: group.id, decision: verdict, note: note.value }, b);
                return b;
            };
            const approve = action(t('批准此块'), 'approve');
            if (group.incomplete?.length)
                approve.disabled = true;
            controls.append(action(t('保存意见'), group.decision || ''), approve, action(t('退回此块重改'), 'rework'));
            if (group.decision)
                controls.append(action(t('改为待审计'), ''));
            block.append(note, controls);
        }
        else if (group.note)
            block.append(el('p', 'group-audit-note', group.note));
        section.append(block);
    }
    if (pending) {
        const footer = el('div', 'grouped-audit-actions');
        const ready = audit.groups.length > 0 && audit.groups.every((group) => group.decision === 'approve' && !group.incomplete?.length);
        const apply = el('button', 'primary', t('仅应用本次已审计的提案'));
        apply.type = 'button';
        apply.disabled = !ready;
        apply.onclick = () => update('/apply', { auditSnapshot: audit.snapshot, auditRevision: audit.revision }, apply, true);
        const refresh = el('button', 'quiet', t('核对当前审计快照'));
        refresh.type = 'button';
        refresh.onclick = () => update('/file-audit', { action: 'start' }, refresh);
        footer.append(apply, refresh);
        const rejected = audit.groups.filter((group) => group.decision === 'rework');
        if (rejected.length) {
            const draft = el('button', 'quiet', t('把退回意见填入输入框'));
            draft.type = 'button';
            draft.onclick = () => {
                if (!isCurrent())
                    return;
                const prompt = $('prompt');
                if (prompt.value.trim()) {
                    toast(t('输入框已有草稿，请先处理现有草稿'));
                    return;
                }
                const lines = [t('按审计意见重改提案 {0}。先核对当前候选与文件版本，不要应用、提交或推送。', run.id)];
                for (const group of rejected) {
                    lines.push('', label(group.id) + '：', ...group.indexes.map((index) => run.files[index]).filter(Boolean).map((file) => '- ' + proposalFileLabel(file)), group.note);
                }
                prompt.value = lines.join('\n');
                prompt.dispatchEvent(new Event('input', { bubbles: true }));
                prompt.focus();
            };
            footer.append(draft);
        }
        section.append(footer);
    }
    section.append(status);
    return section;
}
function renderTaskPrompt(run) {
    const bubble = el('div', 'user-message');
    const sid = state.session?.id;
    renderSessionQuoteInput(bubble, run.prompt, sid, run.attachments || []);
    const ref = window.AideSessionQuotes?.fingerprint(run.prompt || '');
    const quote = ref ? sessionQuoteSource(bubble, sid, run.id, 'prompt', ref, run.prompt) : undefined;
    if (quote)
        bubble.append(quote);
    if (run.assistantManaged)
        bubble.prepend(el('span', 'run-origin-label', t('助理代发')));
    const clock = timelineClock(run.created);
    if (clock)
        bubble.append(el('span', 'entry-clock', clock));
    return bubble;
}
function assistantMessageRenderSignature(msg, view = {}) {
    return sessionValueFingerprint([msg.type, msg.role, msg.content, msg.text, msg.reply, msg.createdAt,
        msg.dispatched ? [msg.dispatched.number, msg.dispatched.title, msg.dispatched.sessionId] : null,
        view.language, view.markdownReady]);
}
function renderAssistantMessage(msg) {
    const type = msg.type || '';
    const row = el('div', 'assistant-msg am-' + (type || 'chat'));
    const iconMap = { 'voice-in': '🎤', 'text-in': '⌨️', 'voice-note': '💬', 'voice-ask': '📋', 'reminder': '⏰' };
    const icon = iconMap[type] || '💬';
    row.append(el('span', 'am-icon', icon));
    const body = el('div', 'am-body');
    const content = msg.content || msg.text || '';
    const appendReply = (text) => {
        const reply = el('div', 'am-reply md-body');
        reply.innerHTML = renderMarkdown(text);
        body.append(reply);
    };
    if (content) {
        if (msg.role === 'assistant')
            appendReply(content);
        else {
            const input = el('div', 'am-text');
            const sid = state.session?.id;
            renderSessionQuoteInput(input, content, sid);
            const ref = window.AideSessionQuotes?.fingerprint(String(msg.createdAt || '') + '\n' + type + '\n' + content);
            const quote = ref && (msg.role === 'user' || type === 'text-in' || type === 'voice-in')
                ? sessionQuoteSource(input, sid, 'assistant', 'assistant-input', ref, content) : undefined;
            body.append(input);
            if (quote)
                body.append(quote);
        }
    }
    if (msg.reply)
        appendReply(msg.reply);
    if (msg.dispatched) {
        const card = el('button', 'am-dispatched');
        card.textContent = t('已创建会话 #{0}：{1}', msg.dispatched.number || '?', msg.dispatched.title || '');
        card.onclick = action(() => selectSession(msg.dispatched.sessionId));
        body.append(card);
    }
    row.append(body);
    return row;
}
// The opt-in background consumes this snapshot on existing UI renders, without
// making requests or scanning conversation messages, tool arguments or results.
window.aideStarlinkBackgroundSnapshot = () => {
    const session = state.session, workspace = state.token ? state.config?.knowledgeWorkspaceId || '' : '';
    const current = session && (!state.pendingSessionId || state.pendingSessionId === session.id);
    const run = current ? session.runs?.at(-1) : undefined;
    const scoped = run?.workspaceId === state.config?.workspaceId && !!run;
    return { workspace, scope: scoped ? JSON.stringify([session.id, run.id]) : '', uses: scoped ? run.toolUses ?? [] : [] };
};
function assistantTimelinePatch(host, next) {
    const keep = new Set(next);
    for (const row of Array.from(host.children))
        if (!keep.has(row))
            row.remove();
    let cursor = host.firstElementChild;
    for (const row of next) {
        if (row === cursor)
            cursor = cursor.nextElementSibling;
        else
            host.insertBefore(row, cursor);
    }
}
function assistantScrollAnchor(host, scroller) {
    const top = scroller.getBoundingClientRect().top;
    let left = 0, right = host.children.length;
    while (left < right) {
        const middle = (left + right) >>> 1;
        if (host.children[middle].getBoundingClientRect().bottom <= top)
            left = middle + 1;
        else
            right = middle;
    }
    const node = host.children[left];
    const message = node?.classList.contains('load-older-history') ? node.nextElementSibling : node;
    return message ? { node: message, offset: message.getBoundingClientRect().top - top } : null;
}
function renderSession() {
    window.AideBackground?.syncStarlink?.();
    const isAssistantSess = state.session?.kind === 'assistant';
    document.body.classList.toggle('assistant-mode', !!isAssistantSess);
    const pluginPlanFocus = document.activeElement?.dataset?.pluginPlanFocus;
    const pluginPlanSessionId = state.session?.id;
    const selectionKey = JSON.stringify([state.session?.id, state.session?.modelSelection, state.session?.modelSelectionRevision]);
    if (selectionKey !== state.composerSelectionKey) {
        state.composerSelectionKey = selectionKey;
        if (typeof refreshStrategyUI === 'function')
            refreshStrategyUI();
    }
    const conversation = $('conversation');
    const host = $('timeline');
    const previousScroll = conversation.scrollTop;
    const previousHeight = conversation.scrollHeight;
    const preserveHistoryScroll = state.historyScroll;
    state.historyScroll = false;
    const nearBottom = conversation.scrollHeight - previousScroll - conversation.clientHeight < (isAssistantSess ? 24 : 100);
    const sameAssistant = isAssistantSess && host.dataset.assistantSession === state.session.id;
    const anchor = sameAssistant && (!nearBottom || preserveHistoryScroll) ? assistantScrollAnchor(host, conversation) : null;
    const nextAssistantRows = [];
    const target = isAssistantSess ? { append: (node) => { nextAssistantRows.push(node); } } : host;
    const previousRuns = new Map([...host.querySelectorAll('article.run[data-run]')]
        .map((box) => [box.dataset.run, { node: box, signature: box.dataset.renderSignature }]));
    const previousAssistantMessages = new Map([...host.querySelectorAll('.assistant-msg[data-message-key]')]
        .filter((node) => sameAssistant)
        .map((node) => [node.dataset.messageKey, { node, signature: node.dataset.renderSignature }]));
    const openDetails = new Set([...host.querySelectorAll('details[open][data-key]')].map((d) => d.dataset.key));
    window.aideAssistantLiveUI?.();
    syncAssistantModeControls(!!isAssistantSess);
    syncSessionDerivationControls();
    syncComposerApproval();
    $('prompt').placeholder = isAssistantSess ? t('对{0}说点什么…', voiceAssistantDisplayName()) : '';
    $('session-title').textContent = state.session?.title || t("开始新的探索");
    // #62：小秘会话始终隐藏通用 welcome（及其 4 个快捷入口），改渲染小蜜专属时间线/空状态
    $('welcome').classList.toggle('hidden', isAssistantSess || !!state.session?.mcpDraftWorkspace || !!state.session?.runs?.length);
    if (!isAssistantSess) {
        host.replaceChildren();
        delete host.dataset.assistantSession;
    }
    state.busy = false;
    if (state.session?.mcpDraftWorkspace) {
        const box = el('div', 'session-quote-attachments');
        box.setAttribute('role', 'status');
        box.append(el('strong', '', t('MCP 任务草稿 · 未启动')), el('p', '', state.session.pendingPrompt ? t('请先核对输入框中的任务内容，编辑后手动发送。发送仍遵循当前审批策略。') : t('草稿不可用。请解锁并切回原工作区。')));
        target.append(box);
    }
    if (state.session?.hasOlder) {
        const older = (sameAssistant ? host.querySelector('.load-older-history') : null) || el('button', 'quiet load-older-history', t('加载更早的会话历史'));
        older.type = 'button';
        older.onclick = action(loadEarlierSessionHistory);
        target.append(older);
    }
    // #62：小蜜空状态——历史为空时显示专属引导，绝不显示通用欢迎页
    if (isAssistantSess && !(state.session?.runs || []).length && !(state.session?.messages || []).length) {
        const es = el('div', 'assistant-empty');
        const readyIcon = el('div', 'assistant-empty-icon assistant-ready-icon');
        const mic = $('voice-btn')?.querySelector?.('svg')?.cloneNode(true);
        if (mic)
            readyIcon.append(mic);
        es.append(readyIcon);
        es.append(el('p', 'assistant-empty-title', state.session?.title || t('小秘')));
        es.append(el('p', 'assistant-empty-sub', t('我会自动统筹交办的工作、跟进进展；空闲时也可以和我聊聊。')));
        target.append(es);
        assistantTimelinePatch(host, nextAssistantRows);
        host.dataset.assistantSession = state.session.id;
        return;
    }
    // #62扩展：小蜜会话渲染 messages 时间线（voice-in/text-in/voice-note/voice-ask）
    if (isAssistantSess && (state.session?.messages || []).length) {
        const occurrences = new Map();
        const messages = state.session.messages;
        const view = { language: window.aideI18n?.language() || '', markdownReady: markdownRendererReady() };
        const rows = messages.map((msg, index) => ({ msg, index, signature: assistantMessageRenderSignature(msg, view) }));
        // Count duplicates from the end so prepending an older page retains row identity.
        const keys = new Map();
        for (let i = rows.length - 1; i >= 0; i--) {
            const signature = rows[i].signature, count = occurrences.get(signature) || 0;
            occurrences.set(signature, count + 1);
            keys.set(i, signature + ':' + count);
        }
        for (const { msg, index, signature } of rows) {
            const key = keys.get(index);
            const cached = previousAssistantMessages.get(key);
            const row = cached?.signature === signature ? cached.node : renderAssistantMessage(msg);
            row.dataset.messageIndex = String(index);
            row.dataset.messageKey = key;
            row.dataset.assistantSession = state.session.id;
            row.dataset.renderSignature = signature;
            target.append(row);
        }
    }
    for (const run of state.session?.runs || []) {
        if (run.pw) {
            run.steps = run.steps || [];
            run.files = run.files || [];
            run.commands = run.commands || [];
        }
        if (run.status === 'resumed')
            continue;
        if (['running', 'awaiting_clarification'].includes(run.status))
            state.busy = true;
        const renderSignature = sessionRunRenderSignature(run, {
            language: window.aideI18n?.language() || '',
            ignoredProposal: ignoredProposals.has(run.id),
            markdownReady: typeof window.marked?.parse === 'function',
        });
        if (appendCachedSessionRun(run, renderSignature, previousRuns, target))
            continue;
        const box = el('article', 'run');
        box.dataset.run = run.id;
        box.append(renderTaskPrompt(run));
        // 非对话模式没有分段时间戳：插话紧随初始 prompt，仍排在回答之前。
        if (run.mode !== 'chat')
            renderSteerMessages(run, box);
        box.dataset.renderSignature = renderSignature;
        const meta = el('div', 'run-meta');
        meta.append(el('span', '', run.mode === 'pw' ? '◈ PW WORKFLOW' : run.mode === 'workflow' ? t(run.steps?.some((step) => step.name === 'agent') ? "◈ AIDE WORKFLOW · 自主执行" : "◈ AIDE WORKFLOW · 规划 → 方案 → 审查") : '◌ AIDE ASSISTANT'), el('span', 'run-model', run.model || ''), el('span', 'run-status', t(statuses[run.status] || run.status)));
        if (run.strategy)
            meta.append(el('span', 'run-strategy', run.strategy === 'auto' ? t("策略: 自动 → {0}", profileName(run.profile)) : t("策略: 手动 · {0}", profileName(run.profile))));
        if ((run.status === 'paused' || run.status === 'interrupted') && run.canResume && run !== state.session.runs.at(-1)) {
            const resume = el('button', 'quiet', t('恢复任务'));
            resume.type = 'button';
            resume.onclick = () => resumeRunById(run.id);
            meta.append(resume);
        }
        else if (run.status === 'running' && run.pauseRequested) {
            meta.append(el('span', 'run-status', t('正在暂停任务…')));
        }
        box.append(meta);
        renderApprovalReviews(run, box);
        if (['running', 'awaiting_clarification'].includes(run.status) && state.runPhase[run.id])
            renderRunStatusInto(box, run.id);
        renderClarification(run, box);
        const parallelPanel = window.AideParallelChat?.render(run, { el, t, open: openDetails, initial: !previousRuns.get(run.id)?.node.querySelector('.parallel-progress') });
        if (parallelPanel)
            box.append(parallelPanel);
        const routesPanel = window.AideParallelChat?.renderRoutes(run, { el, t, open: openDetails });
        if (routesPanel)
            box.append(routesPanel);
        if (run.pw)
            box.append(renderPWRun(run));
        const previousPlanKeys = new Set([...(previousRuns.get(run.id)?.node.querySelectorAll('.plugin-plan') || [])].map((node) => node.dataset.key));
        const pluginPlans = window.AidePluginPlans?.render(run, { el, t, open: openDetails, seen: previousPlanKeys, onEvidence: () => openRunOutcome(run.id, pluginPlanSessionId), onCheck: (plan, node) => {
                const sequence = sessionSeq.value, scope = recoveryScope();
                const active = () => !lockScreen.locked && state.session?.id === pluginPlanSessionId && sessionSeq.value === sequence && recoveryScope() === scope;
                const base = '/sessions/' + encodeURIComponent(pluginPlanSessionId) + '/runs/' + encodeURIComponent(run.id) + '/plugin-plans/' + encodeURIComponent(plan.id) + '/nodes/' + encodeURIComponent(node.id) + '/checks';
                window.AidePluginPlans.openCheck({ el, t, plan, node, active, submit: (body) => {
                        if (!active())
                            throw Error(t('目标会话已变化，请重新打开'));
                        return api(base, { method: 'POST', body: JSON.stringify(body) });
                    }, saved: () => { if (active())
                        refreshSessionSoon(); } });
            } });
        if (pluginPlans)
            box.append(pluginPlans);
        const steps = run.steps || [];
        if (!run.pw && !steps.length && run.status === 'running')
            box.append(el('p', 'muted', t("正在准备模型请求…")));
        steps.forEach((step, index) => {
            if (run.mode === 'chat') {
                renderStepThinking(box, run, step, index);
                // 按真实时间排列：初始 prompt → 插话 → 分段回答。插话因此落在它
                // 实际发生的时刻，而不是整轮回答之后。
                const timeline = window.AideSessionTimeline?.entries(run) || [];
                let answerIndex = 0;
                for (const entry of timeline) {
                    if (entry.kind === 'answer') {
                        answerIndex += 1;
                        box.append(timelineAnswer(entry, answerIndex, { el, t, renderMarkdown }, run));
                    }
                    else if (entry.kind === 'steer') {
                        box.append(timelineBubble(entry, el, t, run));
                    }
                }
                const hasSegments = answerIndex > 0;
                const ans = el('div', 'chat-answer md-body');
                const running = ['running', 'awaiting_clarification'].includes(run.status);
                const liveText = state.live[run.id] || '';
                // 运行中优先显示实时增量（step.content 尚未提交，可能还是“工具调用中”），
                // 结束后只用持久化内容，避免 live 与 content 重复拼接
                const tail = window.AideStagedOutput.pending(step, running && liveText ? liveText : (step.content || ''));
                const text = window.AideStagedOutput.text(step, running && liveText ? liveText : (step.content || ''));
                ans.hidden = !tail && hasSegments && !run.error;
                if (running && liveText && tail) {
                    // Rebuilding the timeline must not force a full Markdown parse of a
                    // growing answer. The RAF renderer restores cached stable blocks.
                    ans.append(el('div', 'live-stable'), el('div', 'live-active'));
                }
                else if (tail) {
                    ans.innerHTML = renderMarkdown(tail) + (run.status === 'running' ? '<span class="stream-cursor" aria-hidden="true">▍</span>' : '');
                }
                else if (run.status === 'awaiting_clarification') {
                    ans.hidden = true;
                }
                else if (running) {
                    // DSH/Codex 风格：首 token 前显示呼吸的思考点
                    ans.textContent = t("正在思考");
                    for (let _di = 1; _di <= 3; _di++) {
                        const _dot = el('span', 'thinking-dot', '.');
                        _dot.setAttribute('aria-hidden', 'true');
                        ans.append(_dot);
                    }
                }
                else if (['cancelled', 'paused', 'interrupted'].includes(run.status)) {
                    ans.hidden = true; // Intentional interruptions are described once below the answer.
                }
                else if (run.error) {
                    // 真·失败：显示具体原因（上游错误/超时/取消），不再是光秃秃的“未返回回答”
                    ans.classList.add('chat-answer-error');
                    ans.textContent = '⚠ ' + run.error;
                }
                else {
                    ans.classList.add('chat-answer-empty');
                    ans.textContent = run.toolUses?.length ? t("未返回回答（已完成 {0} 次工具调用）", run.toolUses.length) : t("未返回回答（模型未生成正文）");
                }
                box.append(ans);
                // 消息操作按钮：结束后（无论有无正文/是否失败）都给「重试 / 继续」，
                // 让用户在“做了一堆工具却没结论”时能直接续接；复制/好/坏仅在有正文时可用
                if (!running) {
                    const actions = el('div', 'msg-actions');
                    const ref = window.AideSessionQuotes?.fingerprint('chat-tail\n' + tail);
                    const quote = ref ? sessionQuoteSource(ans, state.session?.id, run.id, 'step', ref, tail) : undefined;
                    if (quote)
                        actions.append(quote);
                    const mk = (kind, label, fn) => {
                        const b = el('button', 'msg-btn msg-btn-icon');
                        setMessageActionIcon(b, kind, label);
                        b.type = 'button';
                        b.onclick = fn;
                        return b;
                    };
                    if (text) {
                        actions.append(mk('copy', t("复制"), async (event) => {
                            try {
                                await window.AideMarkdownCode.copyText(text, event.currentTarget);
                                toast(t("已复制"));
                            }
                            catch (_) {
                                toast(t("复制失败"));
                            }
                        }));
                        const rb = mk('read', t("朗读"), () => toggleMechanicalRead(rb, text));
                        rb.classList.add('msg-btn-mech');
                        actions.append(rb);
                    }
                    actions.append(mk('retry', t("重试"), () => retryRunById(run.id)));
                    if (!(run.canResume && ['paused', 'interrupted'].includes(run.status)))
                        actions.append(mk('continue', t("继续"), () => { $('prompt').value = t("继续"); $('task-form').requestSubmit(); }));
                    const branch = mk('branch', t('从当前会话创建新会话'), action(() => deriveCurrentSession('session')));
                    branch.classList.add('msg-btn-branch-session');
                    actions.append(branch);
                    if (!state.session?.parentId) {
                        const child = mk('subagent', t('从当前会话创建子 Agent'), action(() => deriveCurrentSession('subagent')));
                        child.classList.add('msg-btn-create-subagent');
                        actions.append(child);
                    }
                    syncSessionDerivationControls(actions);
                    if (text) {
                        actions.append(mk('good', t("好"), () => {
                            api('/feedback', { method: 'POST', body: JSON.stringify({ runId: run.id, prompt: run.prompt, answer: text, rating: 'good' }) })
                                .then(() => toast(t("已记录到记忆")))
                                .catch(() => toast(t("记录失败")));
                        }));
                        actions.append(mk('bad', t("有问题"), () => {
                            api('/feedback', { method: 'POST', body: JSON.stringify({ runId: run.id, prompt: run.prompt, answer: text, rating: 'bad' }) })
                                .then(() => toast(t("已记录到记忆")))
                                .catch(() => toast(t("记录失败")));
                        }));
                    }
                    box.append(actions);
                }
                return;
            }
            const details = el('details', 'step');
            details.dataset.key = run.id + ':' + step.name;
            details.open = openDetails.has(details.dataset.key) || (index === steps.length - 1 && step.name !== 'propose');
            const summary = el('summary', '', t(labels[step.name]));
            summary.append(el('span', '', t(statuses[step.status])));
            details.append(summary);
            const parts = window.AideStagedOutput?.segments(step) || [];
            if (parts.length)
                parts.forEach((part, idx) => details.append(timelineAnswer(part, idx + 1, { el, t, renderMarkdown }, run)));
            const tail = window.AideStagedOutput?.pending(step, step.content) || '';
            if (tail || !parts.length) {
                const body = el(step.name === 'propose' ? 'pre' : 'div', step.name === 'propose' ? 'step-content' : 'step-content md-body');
                const display = tail || t('正在调用模型…');
                if (step.name === 'propose')
                    body.textContent = display;
                else
                    body.innerHTML = renderMarkdown(display);
                details.append(body);
                const ref = window.AideSessionQuotes?.fingerprint(String(index) + '\n' + step.name + '\n' + tail);
                const quote = ref && !['running', 'pending'].includes(step.status) ? sessionQuoteSource(body, state.session?.id, run.id, 'step', ref, tail) : undefined;
                if (quote)
                    details.append(quote);
            }
            box.append(details);
        });
        if (run.files?.length) {
            const proposal = el('div', 'proposal');
            proposal.append(el('h4', '', t("文件修改 · {0} 个文件", run.files.length)));
            if (run.status === 'awaiting_approval') {
                for (const file of run.files) {
                    if (!file.applied)
                        renderFileApprovalPurpose(proposal, proposalFileLabel(file), file.approvalPurpose, true);
                }
                renderApprovalIntent(proposal, fileApprovalExecutionIntent(run.files));
            }
            if (run.fileAudit || run.status === 'awaiting_approval')
                proposal.append(buildGroupedFileAudit(run, state.session.id, openDetails));
            if (!run.fileAudit)
                for (const file of run.files) {
                    const details = el('details');
                    details.dataset.key = run.id + ':' + (file.source || '') + ':' + file.path;
                    details.open = openDetails.has(details.dataset.key);
                    details.append(el('summary', '', (file.applied ? '✓ ' : '+ ') + proposalFileLabel(file)));
                    const diff = buildFileDiff(file, { el });
                    details.append(diff.node);
                    if (diff.stats)
                        details.querySelector('summary').append(diff.stats);
                    proposal.append(details);
                }
            if (run.status === 'awaiting_approval' && !run.fileAudit) {
                const applyFiles = async (remember = false, expiresAt = '', button = null) => {
                    if (button && button.disabled)
                        return;
                    if (button)
                        button.disabled = true;
                    try {
                        await api(`/sessions/${state.session.id}/runs/${run.id}/apply`, { method: 'POST', body: JSON.stringify({ remember, expiresAt }) });
                        toast(t("文件修改已写入各自的目标目录"));
                        await selectSession(state.session.id);
                        await loadFiles();
                    }
                    catch (e) {
                        toast(e.message || t("应用失败，请稍后重试"));
                    }
                    finally {
                        if (button)
                            button.disabled = false;
                    }
                };
                const recommended = run.approvalState === 'recommended' && !ignoredProposals.has(run.id);
                const review = [...(run.approvalReviews || [])].reverse().find((r) => r.recommendation === 'approve') || {};
                if (recommended) {
                    const banner = el('div', 'approval-recommend');
                    banner.append(el('h4', '', t("推荐方案：应用这些文件修改")));
                    const meta = el('p', 'approval-recommend-meta');
                    meta.append(el('span', 'approval-risk', t("风险：{0}", review.risk || t("低"))));
                    const countdown = el('span', 'approval-countdown');
                    meta.append(countdown);
                    banner.append(meta);
                    if (review.reason)
                        banner.append(el('p', 'approval-reason', review.reason));
                    const deadline = Date.parse(String(run.approvalDeadline || '').replace(/\.(\d{3})\d+/, '.$1'));
                    const tick = () => {
                        if (!countdown.isConnected)
                            return;
                        const left = Number.isNaN(deadline) ? 0 : Math.max(0, Math.ceil((deadline - Date.now()) / 1000));
                        countdown.textContent = left > 0 ? t("剩余 {0} 秒自动执行", left) : t("正在按推荐方案执行…");
                        if (left > 0)
                            setTimeout(tick, 1000);
                    };
                    tick();
                    const run_now = el('button', 'primary', t("立即按推荐执行"));
                    run_now.onclick = () => applyFiles(false, '', run_now);
                    const decline = el('button', 'quiet', t("不使用推荐方案"));
                    decline.onclick = async () => {
                        decline.disabled = true;
                        try {
                            await api(`/sessions/${state.session.id}/runs/${run.id}/decline`, { method: 'POST', body: '{}' });
                            toast(t("已转为手动确认"));
                            await selectSession(state.session.id);
                        }
                        catch (e) {
                            toast(e.message || t("操作失败"));
                            decline.disabled = false;
                        }
                    };
                    banner.append(run_now, decline);
                    proposal.append(banner, el('p', 'muted', t("等待窗口内没有操作，将自动按推荐方案执行；你随时可以接管或取消。")));
                }
                else if (run.autoReview && ['reviewing', 'approved'].includes(run.approvalState)) {
                    const status = el('p', 'muted', t(run.approvalState === 'approved' ? '已自动放行' : '辅助审批中，无需操作'));
                    status.setAttribute('role', 'status');
                    proposal.append(status);
                }
                else if (ignoredProposals.has(run.id)) {
                    proposal.append(el('p', 'muted', t("已忽略此提案，未写入磁盘。")));
                }
                else {
                    const apply = el('button', 'primary', t("应用这些文件修改"));
                    apply.textContent = t('仅本次应用');
                    apply.onclick = () => applyFiles(false, '', apply);
                    const always = el('button', 'quiet', t('永远记住并应用'));
                    always.title = t('记住相同路径、原版本和完整新内容');
                    const validity = approvalValidityPicker(always, '永远记住并应用', '记住并应用');
                    always.onclick = () => applyFiles(true, validity.expiresAt(), always);
                    const ignore = el('button', 'quiet', t("忽略此提案"));
                    ignore.onclick = () => { ignoredProposals.add(run.id); renderSession(); };
                    proposal.append(el('p', 'muted', t("请展开检查文件内容。应用后写入各文件标明的目标目录；验证命令需要单独运行。")), apply, validity.node, always, ignore);
                }
            }
            else if (run.applied)
                proposal.append(el('p', 'muted', t("✓ 已应用文件修改。命令验证结果以命令面板为准。")));
            box.append(proposal);
        }
        if (run.commands?.length) {
            box.append(el('p', 'muted', t("建议验证命令（尚未运行）")));
            run.commands.forEach((command) => { const row = el('div', 'suggested-command'); const button = el('button', 'quiet', t("填入命令面板")); button.onclick = () => { $('terminal-body').classList.remove('hidden'); $('terminal-state').textContent = t("收起 −"); $('command').value = command; $('command').focus(); }; row.append(el('code', '', command), button); box.append(row); });
        }
        if (run.toolUses?.length) {
            box.append(buildToolUses(run));
        }
        if (['cancelled', 'paused', 'interrupted'].includes(run.status)) {
            const message = run.status === 'paused' ? t('已暂停，检查点和已输出内容已保留。') : run.status === 'cancelled' ? t('本轮已停止，已输出内容已保留。可发送新消息继续。') : t('运行已中断，已输出内容已保留。');
            box.append(el('p', 'run-interruption', message));
        }
        if (run.error && run.status !== 'cancelled')
            box.append(el('p', 'task-error', run.error));
        target.append(box);
    }
    if (isAssistantSess) {
        assistantTimelinePatch(host, nextAssistantRows);
        host.dataset.assistantSession = state.session.id;
    }
    for (const run of state.session?.runs || []) {
        if (run.pw) {
            run.steps = run.steps || [];
            run.files = run.files || [];
            run.commands = run.commands || [];
        }
        if (run.status === 'running' && state.live[run.id])
            scheduleLiveRender(run.id);
    }
    // Keep one stop action visible; a draft restores the send action without ending the run.
    setSendMode(state.busy);
    const c = $('conversation');
    const expandedHistoryDelta = Math.max(0, c.scrollHeight - previousHeight);
    if (isAssistantSess) {
        renderQueueBar();
        const anchorShift = anchor && anchor.node.parentElement === host
            ? anchor.node.getBoundingClientRect().top - c.getBoundingClientRect().top - anchor.offset : 0;
        const top = !sameAssistant || (nearBottom && !preserveHistoryScroll) ? c.scrollHeight - c.clientHeight
            : anchor?.node.parentElement === host ? c.scrollTop + anchorShift
                : preserveHistoryScroll ? previousScroll + expandedHistoryDelta : previousScroll;
        if (Math.abs(Math.max(0, top) - c.scrollTop) > 1)
            c.scrollTo({ top, behavior: 'instant' });
    }
    else {
        c.scrollTo({ top: preserveHistoryScroll ? previousScroll + expandedHistoryDelta : (nearBottom ? c.scrollHeight : previousScroll), behavior: 'instant' });
        renderQueueBar();
    }
    estimateContext();
    updateJumpBtn();
    window.AidePluginPlans?.restoreFocus($('timeline'), pluginPlanFocus);
}
function renderQueueBar() {
    const bar = $('queue-bar');
    if (!bar)
        return;
    bar.replaceChildren();
    const running = state.session?.runs?.find((r) => r.status === 'running');
    const queued = (running?.steers || []).filter((st) => st.queued);
    if (!running || !queued.length) {
        bar.classList.add('hidden');
        return;
    }
    bar.classList.remove('hidden');
    // Codex 风格（pending_input_preview）：分区标题 + ↳ 条目 + 底部提示行，全部弱化样式
    bar.append(el('div', 'queue-head', '• ' + t("排队消息 · 当前回答结束后按顺序处理")));
    let qi = 0;
    for (const st of running.steers) {
        if (!st.queued)
            continue;
        const idx = qi++;
        const item = el('div', 'queue-item');
        item.dataset.steerAt = st.at;
        const arrow = el('span', 'q-arrow', '↳');
        const content = el('span', 'q-content', st.content);
        if (st.assistantManaged)
            content.prepend(el('span', 'run-origin-label', t('助理代发')));
        const editBtn = el('button', 'q-btn', t('修改'));
        const delBtn = el('button', 'q-btn', t('删除'));
        const steerBtn = el('button', 'q-btn primary', t('插话'));
        editBtn.onclick = () => {
            const input = el('input', 'q-edit');
            input.value = st.content;
            content.replaceWith(input);
            input.focus();
            let committed = false;
            const commit = action(async () => {
                if (committed)
                    return;
                committed = true;
                const v = input.value.trim();
                if (!v) {
                    await selectSession(state.session.id);
                    return;
                }
                await api(`/sessions/${state.session.id}/runs/${running.id}/queue/${idx}`, { method: 'POST', body: JSON.stringify({ action: 'edit', content: v }) });
                await selectSession(state.session.id);
            });
            input.onkeydown = (e) => {
                if (e.key === 'Escape') {
                    committed = true;
                    selectSession(state.session.id);
                    return;
                }
                if (e.key !== 'Enter' || e.isComposing)
                    return;
                e.preventDefault();
                commit();
            };
            input.onblur = () => commit();
        };
        delBtn.onclick = action(async () => {
            await api(`/sessions/${state.session.id}/runs/${running.id}/queue/${idx}`, { method: 'POST', body: JSON.stringify({ action: 'delete' }) });
            await selectSession(state.session.id);
        });
        steerBtn.onclick = action(async () => {
            await api(`/sessions/${state.session.id}/runs/${running.id}/queue/${idx}`, { method: 'POST', body: JSON.stringify({ action: 'steer' }) });
            await selectSession(state.session.id);
        });
        item.append(arrow, content, editBtn, delBtn, steerBtn);
        bar.append(item);
    }
    bar.append(el('div', 'queue-hint', t("提示：点「插话」提升到下一轮立即处理；修改 / 删除即时生效")));
}
function renderAttachments() {
    scheduleChatRecovery();
    $('attachment-chips').replaceChildren();
    for (const quote of state.promptQuotes) {
        const chip = el('div', 'composer-quote-chip');
        const remove = el('button', 'quiet quote-chip-remove', '×');
        remove.type = 'button';
        const preview = Array.from(quote.text.replace(/\s+/g, ' ')).slice(0, 36).join('');
        remove.setAttribute('aria-label', t('移除引用：{0}', preview));
        remove.onclick = () => {
            if (lockScreen.locked || state.pendingSessionId)
                return;
            state.promptQuotes = state.promptQuotes.filter((item) => item !== quote);
            renderAttachments();
            updateSendEnabled();
            $('prompt').focus();
        };
        chip.append(quoteAttachmentDetails(quote, state.session?.id || ''), remove);
        $('attachment-chips').append(chip);
    }
    if (typeof scheduleContextPreview === 'function')
        scheduleContextPreview();
    state.attachments.forEach((a, index) => {
        const { tile, label } = fileAttachmentTile(a);
        const chip = el('div', 'composer-quote-chip composer-file-chip');
        const b = el('button', 'quiet quote-chip-remove', '×');
        b.type = 'button';
        b.setAttribute('aria-label', t('移除附件 {0}', label));
        b.onclick = () => {
            if (lockScreen.locked || state.pendingSessionId)
                return;
            state.attachments.splice(index, 1);
            renderAttachments();
            updateSendEnabled();
            $('prompt').focus();
        };
        chip.append(tile, b);
        $('attachment-chips').append(chip);
    });
}
function fileListRequestKey() {
    return JSON.stringify([recoveryScope(), fileLocationKey(), state.dir, state.fileSearch, state.fileSearchScope, state.fileSearchMatch]);
}
function filePathPrefix() {
    return '/' + (state.root === 'context' && state.source ? 'sources/' + (state.sources.find((x) => x.id === state.source)?.name || state.source) : state.root);
}
function updateFilePathLabel(force = false) {
    const input = $('file-path');
    const path = filePathPrefix() + (state.dir === '.' ? '' : '/' + state.dir);
    if (force || input.title !== path || document.activeElement !== input)
        input.value = path;
    input.title = path;
}
function resolveFilePath(value) {
    const path = value.trim();
    if (!path)
        return state.dir;
    const prefix = filePathPrefix();
    let relative = path;
    if (path === prefix || path === '/')
        return '.';
    if (path.startsWith(prefix + '/'))
        relative = path.slice(prefix.length + 1);
    else if (path.startsWith('/'))
        throw new Error(t('请输入当前文件来源内的路径'));
    else
        relative = (state.dir === '.' ? '' : state.dir + '/') + path;
    const parts = [];
    for (const part of relative.split('/')) {
        if (!part || part === '.')
            continue;
        if (part === '..') {
            if (!parts.length)
                throw new Error(t('请输入当前文件来源内的路径'));
            parts.pop();
        }
        else
            parts.push(part);
    }
    return parts.join('/') || '.';
}
let filePathNavigationSequence = 0;
async function navigateFilePath(value) {
    const sequence = ++filePathNavigationSequence;
    const dir = resolveFilePath(value);
    await loadFiles(false, { dir, isCurrent: () => sequence === filePathNavigationSequence });
}
function renderFileListFailure(error) {
    state.fileListError = true;
    state.fileEntries = [];
    state.fileSelection.clear();
    state.fileSelectionAnchor = -1;
    updateFilePathLabel();
    $('new-file').disabled = true;
    const notice = el('div', 'empty');
    notice.setAttribute('role', 'status');
    notice.append(el('p', '', t('文件列表暂不可用：{0}', error.message || t('请求失败'))));
    const retry = el('button', '', t('重试加载文件'));
    retry.onclick = action(() => loadFiles());
    notice.append(retry);
    $('files').replaceChildren(notice);
}
async function loadInitialFilePanel() {
    const key = fileListRequestKey();
    try {
        await loadFiles();
    }
    catch (error) {
        if (error.status === 401)
            throw error;
        if (key !== fileListRequestKey() || state.dir === '.')
            return;
        state.dir = '.';
        try {
            await loadFiles();
        }
        catch (retryError) {
            if (retryError.status === 401)
                throw retryError;
        }
    }
}
async function loadFiles(auto, navigation) {
    const requestKey = fileListRequestKey();
    const isCurrent = () => requestKey === fileListRequestKey() && (!navigation || navigation.isCurrent());
    if (auto) {
        const _r = document.querySelector('#files input.file-rename');
        if (_r && document.activeElement === _r)
            return;
    } // 自动刷新且正在重命名 → 跳过，不打断
    try {
        const query = state.root === 'context' && state.source ? '/files?source=' + encodeURIComponent(state.source) + '&path=' : '/files?root=' + state.root + '&path=';
        const search = state.fileSearch.trim();
        const searchParams = search ? '&search=' + encodeURIComponent(search) + '&scope=' + encodeURIComponent(state.fileSearchScope) + '&match=' + encodeURIComponent(state.fileSearchMatch) : '';
        // 直接 fetch 以便读取搜索截断响应头（api() 只返回 body）。
        const filesResp = await fetch('/api' + query + encodeURIComponent(navigation ? navigation.dir : state.dir) + searchParams, { headers: { 'Authorization': 'Bearer ' + state.token } });
        const files = await filesResp.json();
        if (!isCurrent())
            return;
        if (!filesResp.ok) {
            const error = new Error(t(files && files.error) || t('请求失败'));
            error.status = filesResp.status;
            throw error;
        }
        if (navigation)
            state.dir = navigation.dir;
        state.fileSearchTruncated = filesResp.headers.get('X-Search-Truncated') === '1';
        state.fileSearchDirLimit = filesResp.headers.get('X-Search-Dir-Limit') || '200';
        state.fileSearchResultLimit = filesResp.headers.get('X-Search-Result-Limit') || '500';
        const selectionLocation = fileLocationKey() + ':' + state.dir;
        if (state.fileSelectionLocation !== selectionLocation) {
            state.fileSelection.clear();
            state.fileSelectionAnchor = -1;
            state.fileSelectionLocation = selectionLocation;
        }
        const visible = new Set(files.map((f) => f.path));
        for (const p of state.fileSelection)
            if (!visible.has(p))
                state.fileSelection.delete(p);
        state.fileDirs[fileLocationKey()] = state.dir;
        updateFilePathLabel();
        const writable = currentFileTarget().writable;
        $('new-file').disabled = !writable;
        const unchanged = !state.fileListError && state.fileEntries.length === files.length &&
            state.fileEntries.every((entry, index) => JSON.stringify(entry) === JSON.stringify(files[index]));
        state.fileEntries = files;
        state.fileListError = false;
        if (unchanged)
            syncFileSelection();
        else
            renderFileEntries();
        rememberFileLocation();
        scheduleChatRecovery();
    }
    catch (error) {
        if (!isCurrent())
            return;
        if (error.status === 401) {
            if (!$('login-dialog').open)
                $('login-dialog').showModal();
        }
        else if (!navigation)
            renderFileListFailure(error);
        throw error;
    }
}
function fileLocationKey() { return state.root === 'context' ? 'context:' + (state.source || '') : 'workspace'; }
function rememberFileLocation() { state.fileDirs[fileLocationKey()] = state.dir; }
function restoreFileLocation() { state.dir = state.fileDirs[fileLocationKey()] || '.'; }
function currentFileTarget() {
    if (state.root !== 'context')
        return { writable: true, source: '' };
    const src = state.sources.find((x) => x.id === state.source);
    return { writable: !!src?.rw, source: state.source || '' };
}
const fileNavigationGesture = { current: null, suppressClickUntil: 0 };
function clearFileNavigationHighlights() {
    document.querySelectorAll('.file-nav-source,.file-nav-target').forEach((node) => node.classList.remove('file-nav-source', 'file-nav-target'));
    document.body.classList.remove('file-nav-dragging');
}
function resetFileNavigationGesture() {
    if (fileNavigationGesture.current)
        clearTimeout(fileNavigationGesture.current.timer);
    fileNavigationGesture.current = null;
    clearFileNavigationHighlights();
}
function fileNavigationDropTarget(x, y) {
    const node = document.elementFromPoint(x, y);
    const row = node?.closest('#files .file-item[data-file-dir="true"]');
    if (row)
        return { type: 'folder', path: row.dataset.filePath, element: row };
    const parent = node?.closest('#parent-dir');
    if (parent && state.dir !== '.')
        return { type: 'parent', path: state.dir.includes('/') ? state.dir.slice(0, state.dir.lastIndexOf('/')) : '.', element: parent };
    return null;
}
document.addEventListener('pointermove', (event) => {
    const gesture = fileNavigationGesture.current;
    if (!gesture || event.pointerId !== gesture.pointerId)
        return;
    const dx = event.clientX - gesture.x, dy = event.clientY - gesture.y;
    if (!gesture.active) {
        if (Math.hypot(dx, dy) > 8)
            resetFileNavigationGesture();
        return;
    }
    if (Math.hypot(dx, dy) > 8)
        gesture.moved = true;
    clearFileNavigationHighlights();
    if (gesture.moved) {
        gesture.row.classList.add('file-nav-source');
        gesture.target = fileNavigationDropTarget(event.clientX, event.clientY);
        if (gesture.target)
            gesture.target.element.classList.add('file-nav-target');
        document.body.classList.add('file-nav-dragging');
    }
});
document.addEventListener('pointerup', (event) => {
    const gesture = fileNavigationGesture.current;
    if (!gesture || event.pointerId !== gesture.pointerId)
        return;
    clearTimeout(gesture.timer);
    if (!gesture.active || !gesture.moved) {
        resetFileNavigationGesture();
        return;
    }
    event.preventDefault();
    fileNavigationGesture.suppressClickUntil = Date.now() + 500;
    const target = gesture.target;
    resetFileNavigationGesture();
    if (!target)
        return;
    state.dir = target.path;
    loadFiles().catch((error) => toast(error.message || String(error)));
});
document.addEventListener('pointercancel', resetFileNavigationGesture);
window.addEventListener('blur', resetFileNavigationGesture);
function bindFileNavigationGesture(row) {
    row.draggable = false;
    row.onpointerdown = (event) => {
        if (event.pointerType !== 'mouse' || event.button !== 0 || event.ctrlKey || event.metaKey || event.shiftKey)
            return;
        resetFileNavigationGesture();
        const gesture = { pointerId: event.pointerId, x: event.clientX, y: event.clientY, row, active: false, moved: false, target: null, timer: 0 };
        gesture.timer = setTimeout(() => {
            if (fileNavigationGesture.current !== gesture)
                return;
            gesture.active = true;
            row.classList.add('file-nav-source');
            document.body.classList.add('file-nav-dragging');
            toast(t('拖到文件夹或上级目录后松开即可进入'));
        }, 420);
        fileNavigationGesture.current = gesture;
    };
}
function fileIconKind(file) {
    if (file.dir)
        return 'folder';
    const ext = AideFileTypes.extension(file.name);
    if (/^(js|jsx|ts|tsx|mjs|cjs|py|go|rs|java|kt|c|h|cpp|hpp|cs|php|rb|swift|sh|bash|vue|svelte)$/.test(ext))
        return 'code';
    if (/^(png|jpe?g|gif|svg|webp|bmp|ico|tif?f|heic)$/.test(ext))
        return 'image';
    if (/^(xls|xlsx|xlsm|csv|tsv|ods)$/.test(ext))
        return 'sheet';
    if (/^(doc|docx|odt|rtf|txt|md|markdown|log)$/.test(ext))
        return 'document';
    if (ext === 'pdf')
        return 'pdf';
    if (/^(zip|7z|rar|tar|gz|bz2|xz)$/.test(ext))
        return 'archive';
    if (/^(mp4|m4v|mov|avi|mkv|webm|mpeg|mpg)$/.test(ext))
        return 'video';
    if (/^(mp3|wav|flac|aac|ogg|m4a|wma)$/.test(ext))
        return 'audio';
    if (/^(json|jsonc|yaml|yml|toml|ini|conf|config|xml|env)$/.test(ext) || /^\.[^.]|^\.(gitignore|dockerignore|editorconfig)$/.test(file.name.toLowerCase()))
        return 'config';
    if (/^(db|sqlite|sqlite3|sql)$/.test(ext))
        return 'database';
    return 'file';
}
function fileIconMarkup(kind) {
    const glyphs = {
        folder: '<path d="M3 7.5h7l2 2h9v8.8a1.7 1.7 0 0 1-1.7 1.7H4.7A1.7 1.7 0 0 1 3 18.3z"/><path d="M3 9.5h18"/>',
        code: '<path d="m9 11-2.5 2.5L9 16m6-5 2.5 2.5L15 16m-3.3-6.5-1.4 8"/>',
        image: '<rect x="6.5" y="9" width="12" height="9" rx="1.5"/><circle cx="10.5" cy="12" r="1.2"/><path d="m8 16 3-2.5 2 1.5 2-2 2.5 3"/>',
        sheet: '<rect x="7" y="8.5" width="11" height="9" rx="1"/><path d="M7 11.5h11M7 14.5h11M10.7 8.5v9m3.7-9v9"/>',
        document: '<path d="M8 7.5h8l3 3v8a1.5 1.5 0 0 1-1.5 1.5h-8A1.5 1.5 0 0 1 8 18.5z"/><path d="M16 7.5v3h3m-8 3h5m-5 3h5"/>',
        pdf: '<path d="M8 7.5h8l3 3v8a1.5 1.5 0 0 1-1.5 1.5h-8A1.5 1.5 0 0 1 8 18.5z"/><path d="M16 7.5v3h3"/><path d="M10 15h6"/>',
        archive: '<path d="M5 8h14v3H5zM6.5 11v7.5h11V11M10 14h4m-2-6V5"/>',
        video: '<rect x="6.5" y="8.5" width="11" height="10" rx="2"/><path d="m11 11.5 4 2-4 2z"/>',
        audio: '<path d="M8 14v-3a4 4 0 0 1 8 0v3M8 13H6.5A1.5 1.5 0 0 0 5 14.5v2A1.5 1.5 0 0 0 6.5 18H8zm8 0h1.5a1.5 1.5 0 0 1 1.5 1.5v2a1.5 1.5 0 0 1-1.5 1.5H16z"/>',
        config: '<path d="m10 9-3 4 3 4m4-8 3 4-3 4"/>',
        database: '<ellipse cx="12" cy="8" rx="6" ry="2.5"/><path d="M6 8v8c0 1.4 2.7 2.5 6 2.5s6-1.1 6-2.5V8M6 12c0 1.4 2.7 2.5 6 2.5s6-1.1 6-2.5"/>',
        file: '<path d="M8 7.5h8l3 3v8a1.5 1.5 0 0 1-1.5 1.5h-8A1.5 1.5 0 0 1 8 18.5z"/><path d="M16 7.5v3h3"/>'
    };
    return '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">' + (glyphs[kind] || glyphs.file) + '</svg>';
}
// Keep the original name node intact so inline rename only edits the name.
function fileEntryName(file, nameSpan) {
    const metadata = file.unix;
    if (!metadata || typeof metadata.owner !== 'string' || !metadata.owner || typeof metadata.group !== 'string' || !metadata.group || !/^[dlpscb-][r-][w-][xsS-][r-][w-][xsS-][r-][w-][xtT-][+@.]?$/.test(metadata.permissions || ''))
        return nameSpan;
    const label = el('span', 'file-label');
    const meta = el('small', 'file-unix-meta', metadata.owner + ':' + metadata.group + '  ' + metadata.permissions);
    meta.title = t('所有者：{0} · 所属组：{1} · 权限：{2}', metadata.owner, metadata.group, metadata.permissions);
    meta.setAttribute('aria-label', meta.title);
    label.append(nameSpan, meta);
    return label;
}
function renderFileEntries() {
    const files = state.fileEntries;
    $('files').replaceChildren();
    if (!files.length)
        $('files').append(el('p', 'muted', state.fileSearch.trim() ? t("未找到匹配文件") : t("目录为空")));
    files.forEach((file, index) => {
        const b = el('button', 'file-item');
        b.dataset.filePath = file.path;
        b.dataset.fileDir = String(!!file.dir);
        bindFileNavigationGesture(b);
        b.classList.toggle('selected', state.fileSelection.has(file.path));
        b.setAttribute('aria-pressed', String(state.fileSelection.has(file.path)));
        const nameSpan = el('span', 'file-name', file.name);
        const iconKind = fileIconKind(file);
        const icon = el('span', 'file-icon file-icon-' + iconKind);
        icon.setAttribute('aria-hidden', 'true');
        icon.innerHTML = fileIconMarkup(iconKind);
        b.append(icon, fileEntryName(file, nameSpan));
        if (file.dir)
            b.append(el('small', '', '›'));
        b.title = file.path;
        b._last = 0;
        // 单击打开（文件→当前标签查看，文件夹→进入）；快速双击文件→新标签打开；右键→菜单（重命名）
        b._clickTimer = 0;
        b.onclick = (ev) => {
            if (Date.now() < fileNavigationGesture.suppressClickUntil) {
                ev.preventDefault();
                ev.stopPropagation();
                return;
            }
            if (ev.ctrlKey || ev.metaKey || ev.shiftKey) {
                clearFileOpenTimers();
                b._last = 0;
                if (ev.shiftKey) {
                    const anchor = state.fileSelectionAnchor < 0 ? index : state.fileSelectionAnchor;
                    if (!ev.ctrlKey && !ev.metaKey)
                        state.fileSelection.clear();
                    for (let i = Math.min(anchor, index); i <= Math.max(anchor, index); i++)
                        state.fileSelection.add(files[i].path);
                }
                else {
                    if (state.fileSelection.has(file.path))
                        state.fileSelection.delete(file.path);
                    else
                        state.fileSelection.add(file.path);
                    state.fileSelectionAnchor = index;
                }
                syncFileSelection();
                return;
            }
            const now = Date.now(), prev = b._last || 0;
            b._last = now;
            clearFileOpenTimers();
            if (prev && now - prev <= FILE_DBLCLICK_MS) {
                b._last = 0;
                selectFileRow(b, file.path, index);
                if (file.dir) {
                    state.dir = file.path;
                    loadFiles().catch((e) => toast(e.message));
                }
                else
                    openFileInNewTab(file);
                return;
            }
            selectFileRow(b, file.path, index);
            b._clickTimer = setTimeout(() => {
                if (file.dir) {
                    state.dir = file.path;
                    loadFiles().catch((e) => toast(e.message));
                }
                else
                    openFile(file.path).catch((e) => toast(e.message || String(e)));
            }, FILE_CLICK_OPEN_MS);
        };
        b.oncontextmenu = (ev) => {
            ev.preventDefault();
            clearFileOpenTimers();
            b._last = 0;
            if (!state.fileSelection.has(file.path))
                selectFileRow(b, file.path, index);
            openFileContextMenu(ev, b, nameSpan, file);
        };
        $('files').append(b);
    });
    if (state.fileSearchTruncated) {
        $('files').append(el('p', 'file-search-truncated', t("结果过多，已按上限截断：最多搜索 {0} 个文件夹、显示前 {1} 项，请缩小范围或改用精确匹配", state.fileSearchDirLimit, state.fileSearchResultLimit)));
    }
}
/* 文件名内联重命名：点击名称进入编辑，失焦/回车保存，Esc 取消 */
function beginInlineRename(rowBtn, nameSpan, file, target = { root: state.root, source: currentFileTarget().source }) {
    if (rowBtn.querySelector('input.file-rename'))
        return;
    const original = file.name;
    const input = el('input', 'file-rename');
    input.value = original;
    nameSpan.replaceWith(input);
    input.focus();
    const dot = file.dir ? -1 : original.lastIndexOf('.');
    if (!file.dir && dot > 0)
        input.setSelectionRange(0, dot);
    else
        input.select();
    let settled = false;
    const restore = () => input.replaceWith(nameSpan);
    const commit = action(async () => {
        if (settled)
            return;
        settled = true;
        const nn = input.value.trim();
        if (nn === '' || nn === original) {
            restore();
            return;
        }
        if (nn.includes('/') || nn.includes('\\')) {
            toast(t('文件名不能包含 / 或 \\'));
            restore();
            return;
        }
        try {
            await api('/file/rename', { method: 'POST', body: JSON.stringify({ ...target, path: file.path, newName: nn }) });
            await loadFiles();
        }
        catch (e) {
            restore();
            toast(e.message || String(e));
        }
    });
    input.onblur = commit;
    input.onkeydown = (ev) => {
        if (ev.key === 'Enter') {
            ev.preventDefault();
            input.blur();
        }
        else if (ev.key === 'Escape') {
            settled = true;
            restore();
        }
    };
}
// Wait through the full double-click window before starting an in-place preview.
const FILE_DBLCLICK_MS = 450, FILE_RENAME_MS = 1600, FILE_CLICK_OPEN_MS = FILE_DBLCLICK_MS + 1;
function clearFileOpenTimers() {
    document.querySelectorAll('#files .file-item').forEach((row) => clearTimeout(row._clickTimer));
}
function syncFileSelection() {
    document.querySelectorAll('#files .file-item').forEach((row, i) => {
        const selected = state.fileSelection.has(state.fileEntries[i]?.path);
        row.classList.toggle('selected', selected);
        row.setAttribute('aria-pressed', String(selected));
    });
}
function selectFileRow(b, filePath, index) {
    state.fileSelection.clear();
    state.fileSelection.add(filePath);
    state.fileSelectionAnchor = index;
    syncFileSelection();
}
function openFileInNewTab(file) {
    const source = state.root === 'context' ? state.source : '';
    const spec = { root: source ? 'source' : state.root, source, path: file.path };
    window.open(location.pathname + '#file=' + encodeURIComponent(JSON.stringify(spec)), '_blank', 'noopener');
}
let fileCtxMenuEl = null;
let fileCtxSubmenuEl = null;
function closeFileContextMenu() {
    if (!fileCtxMenuEl)
        return;
    const menu = fileCtxMenuEl;
    fileCtxMenuEl = null;
    fileCtxSubmenuEl?.remove();
    fileCtxSubmenuEl = null;
    document.removeEventListener('click', closeFileContextMenu);
    document.removeEventListener('keydown', onFileCtxKey);
    leaveUISurface(menu, null, true);
}
function onFileCtxKey(ev) { if (ev.key === 'Escape')
    closeFileContextMenu(); }
function addKnowledgeViewerIdentity(query, spec) {
    if (spec?.readOnly !== true || !spec.origin || !spec.knowledgeWorkspace)
        return false;
    query.set('knowledgeOrigin', spec.origin);
    query.set('knowledgeWorkspace', spec.knowledgeWorkspace);
    return true;
}
// Keep ordinary previews stable, but make replaced bytes a new browser image.
function invalidateMarkdownResources(spec, revision) {
    const value = String(revision || crypto.randomUUID());
    if (spec)
        spec.resourceRevision = value;
    return value;
}
function fileRawUrl(filePath, root, source, viewerSpec) {
    const token = state.token || (state.config && state.config.accessToken) || '';
    const qp = new URLSearchParams();
    qp.set('path', filePath);
    if (source)
        qp.set('source', source);
    else
        qp.set('root', root || 'workspace');
    addKnowledgeViewerIdentity(qp, viewerSpec);
    if (viewerSpec?.resourceRevision)
        qp.set('resourceRevision', viewerSpec.resourceRevision);
    if (token)
        qp.set('access_token', token);
    return '/api/file/raw?' + qp.toString();
}
function streamingFileSource(id) { return !id || id === 'workspace' || ['local', 'skill', 'sftp', 'workspace-sftp'].includes(state.sources.find((s) => s.id === id)?.type); }
function downloadFileEntry(file, archive, target = { root: state.root, source: currentFileTarget().source }) {
    if (!streamingFileSource(target.source)) {
        const qp = new URLSearchParams({ path: file.path, source: target.source, access_token: state.token });
        if (archive)
            qp.set('archive', '1');
        const link = document.createElement('a');
        link.href = '/api/file/download?' + qp;
        link.download = file.name + (archive ? '.zip' : '');
        link.click();
        return;
    }
    return window.AideTransfers.download(file, archive, target);
}
function openFileTransferPicker(operation, selectedPaths, target = { root: state.root, source: currentFileTarget().source }) {
    const transferWorkspaceId = state.config?.workspaceId || '';
    const candidates = [{ id: 'workspace', name: t('工作目录') }, ...state.sources.filter((s) => s.enabled && s.rw && ['local', 'skill', 'sftp', 'workspace-sftp'].includes(s.type)).map((s) => ({ id: s.id, name: s.name }))];
    const dlg = el('dialog', 'file-transfer-dialog');
    const heading = el('h2', '', operation === 'copy' ? t('复制到') : t('移动到'));
    const summary = el('p', '', t('已选择 {0} 项', selectedPaths.length));
    const location = el('select', 'file-transfer-source');
    candidates.forEach((s) => { const opt = el('option', '', s.name); opt.value = s.id; location.append(opt); });
    location.value = state.root === 'context' && candidates.some((s) => s.id === state.source) ? state.source : 'workspace';
    const breadcrumb = el('div', 'file-transfer-breadcrumb');
    const dirs = el('div', 'file-transfer-dirs');
    const err = el('p', 'file-transfer-error');
    const footer = el('div', 'file-transfer-footer');
    const cancel = el('button', 'quiet', t('取消'));
    const submit = el('button', 'primary', operation === 'copy' ? t('复制到此处') : t('移动到此处'));
    let dir = '.';
    const render = async () => {
        breadcrumb.textContent = '/' + location.selectedOptions[0].textContent + (dir === '.' ? '' : '/' + dir);
        dirs.replaceChildren();
        err.textContent = '';
        submit.disabled = true;
        try {
            const query = location.value === 'workspace' ? '/files?root=workspace&path=' : '/files?source=' + encodeURIComponent(location.value) + '&path=';
            const entries = await api(query + encodeURIComponent(dir));
            if (dir !== '.') {
                const up = el('button', 'file-transfer-dir', '↑  ' + t('上一级'));
                up.onclick = () => { dir = dir.includes('/') ? dir.slice(0, dir.lastIndexOf('/')) : '.'; render(); };
                dirs.append(up);
            }
            entries.filter((e) => e.dir).forEach((e) => {
                const b = el('button', 'file-transfer-dir', '▱  ' + e.name + '  ›');
                b.onclick = () => { dir = e.path; render(); };
                dirs.append(b);
            });
            if (!dirs.childElementCount)
                dirs.append(el('p', 'muted', t('没有子文件夹')));
            submit.disabled = false;
        }
        catch (e) {
            err.textContent = e.message || String(e);
        }
    };
    location.onchange = () => { dir = '.'; render(); };
    cancel.onclick = () => dlg.close();
    submit.onclick = action(async () => {
        submit.disabled = true;
        err.textContent = '';
        try {
            const source = target.source || 'workspace';
            if (transferWorkspaceId !== (state.config?.workspaceId || ''))
                throw Error(t('工作区已切换'));
            const payload = { workspaceId: transferWorkspaceId, operation, source, paths: selectedPaths, destination: location.value, destinationPath: dir };
            if (streamingFileSource(source))
                await window.AideTransfers.create(payload);
            else
                await api('/file/transfer', { method: 'POST', body: JSON.stringify(payload) });
            dlg.close();
            state.fileSelection.clear();
            state.fileSelectionAnchor = -1;
            await loadFiles();
            if (streamingFileSource(source)) {
                window.AideTransfers.open();
                toast(t('传输任务已创建'));
            }
            else
                toast(t(operation === 'copy' ? '已复制' : '已移动'));
        }
        catch (e) {
            err.textContent = e.message || String(e);
            submit.disabled = false;
        }
    });
    footer.append(cancel, submit);
    dlg.append(heading, summary, location, breadcrumb, dirs, err, footer);
    document.body.append(dlg);
    dlg.onclose = () => dlg.remove();
    dlg.showModal();
    render();
}
let compareLeftSelection = null;
function fileContextMenuPlugin(id, plugins = state.plugins) {
    return plugins.find((p) => p.id === id && p.enabled === true && !p.error && p.workbench?.protocol === 1 && p.settings?.fileContextMenu === true);
}
async function compareContextMenuSnapshot(scope, current = () => true) {
    const epoch = chatRecoveryEpoch, token = state.token;
    const valid = () => !lockScreen.locked && !!token && token === state.token && epoch === chatRecoveryEpoch && scope === recoveryScope() && current();
    if (!valid())
        return null;
    const data = await api('/plugins');
    if (!valid())
        return null;
    const plugins = Array.isArray(data.plugins) ? data.plugins : [];
    return { plugins, plugin: fileContextMenuPlugin('compare', plugins) };
}
function compareContextMenuUnavailable() {
    compareLeftSelection = null;
    toast(t('请启用 Compare 插件，并在插件设置中勾选“将 Compare 添加到右键菜单”。'));
}
async function openCompareSelection(selection, scope) {
    const snapshot = await compareContextMenuSnapshot(scope);
    if (!snapshot)
        return;
    if (!snapshot.plugin) {
        compareContextMenuUnavailable();
        return;
    }
    state.plugins = snapshot.plugins;
    if (selection.right && selection.left.directory !== selection.right.directory) {
        toast(t('请选择两个文件，或两个文件夹。'));
        return;
    }
    await window.AidePluginWorkbench.open(snapshot.plugin, { ...pluginWorkbenchServices(), selection });
}
async function addCompareContextMenuItems(menu, before, file, target, selectedPaths) {
    const scope = recoveryScope(), snapshot = await compareContextMenuSnapshot(scope, () => fileCtxMenuEl === menu);
    if (!snapshot)
        return;
    if (!snapshot.plugin) {
        compareLeftSelection = null;
        return;
    }
    const source = target.source ? 'source:' + target.source : target.root;
    const side = (f) => ({ source, path: f.path, directory: !!f.dir });
    const compare = el('button', 'file-ctx-item', t('用 Compare 比较…'));
    compare.onclick = action(async (e) => { e.stopPropagation(); closeFileContextMenu(); const picked = state.fileEntries.filter((f) => selectedPaths.includes(f.path)); await openCompareSelection({ left: side(file), ...(picked.length === 2 ? { left: side(picked[0]), right: side(picked[1]) } : {}) }, scope); });
    const setLeft = el('button', 'file-ctx-item', t('设为 Compare 左侧'));
    setLeft.onclick = action(async (e) => { e.stopPropagation(); closeFileContextMenu(); const latest = await compareContextMenuSnapshot(scope); if (!latest)
        return; if (!latest.plugin) {
        compareContextMenuUnavailable();
        return;
    } compareLeftSelection = { scope, value: side(file) }; toast(t('已设为 Compare 左侧：') + file.path); });
    menu.insertBefore(compare, before);
    menu.insertBefore(setLeft, before);
    if (compareLeftSelection?.scope === scope) {
        const useRight = el('button', 'file-ctx-item', t('与 Compare 左侧比较'));
        const left = compareLeftSelection.value;
        useRight.onclick = action(async (e) => { e.stopPropagation(); closeFileContextMenu(); await openCompareSelection({ left, right: side(file) }, scope); });
        menu.insertBefore(useRight, before);
    }
    menu.style.top = Math.max(8, Math.min(parseFloat(menu.style.top) || 8, innerHeight - Math.min(menu.offsetHeight, innerHeight - 16) - 8)) + 'px';
}
function openFileContextMenu(ev, rowBtn, nameSpan, file) {
    closeFileContextMenu();
    const selectedPaths = state.fileEntries.filter((f) => state.fileSelection.has(f.path)).map((f) => f.path);
    const multiple = selectedPaths.length > 1;
    const target = { root: state.root, source: currentFileTarget().source };
    const writable = currentFileTarget().writable;
    const m = el('div', 'file-ctx-menu');
    const attach = el('button', 'file-ctx-item', t('附加到任务'));
    attach.onclick = (e) => { e.stopPropagation(); closeFileContextMenu(); attachFileEntry(file, target); };
    const copyTo = el('button', 'file-ctx-item', t('复制到…') + (multiple ? ' (' + selectedPaths.length + ')' : ''));
    const moveTo = el('button', 'file-ctx-item', t('移动到…') + (multiple ? ' (' + selectedPaths.length + ')' : ''));
    const download = el('button', 'file-ctx-item', t('下载'));
    const makeCompressButton = (format, label) => {
        const button = el('button', 'file-ctx-item', t(label));
        button.onclick = async (e) => {
            e.stopPropagation();
            closeFileContextMenu();
            try {
                const out = await api('/file/archive', { method: 'POST', body: JSON.stringify({ ...target, path: file.path, format }) });
                toast(t('已压缩到：') + out.path);
                await loadFiles();
            }
            catch (err) {
                toast(err.message || String(err));
            }
        };
        return button;
    };
    const zipButton = makeCompressButton('zip', '压缩成 ZIP');
    const compressMore = el('div', 'file-ctx-submenu-wrap');
    const compressMoreButton = el('button', 'file-ctx-item file-ctx-submenu-trigger', t('压缩为…'));
    compressMoreButton.type = 'button';
    compressMoreButton.setAttribute('aria-haspopup', 'menu');
    compressMoreButton.setAttribute('aria-expanded', 'false');
    compressMoreButton.append(el('span', 'file-ctx-submenu-chevron', '›'));
    const compressSubmenu = el('div', 'file-ctx-submenu');
    compressSubmenu.setAttribute('role', 'menu');
    compressSubmenu.hidden = true;
    const compressOtherButtons = [
        ['tar', 'TAR'], ['tar.gz', 'TAR.GZ'], ['tar.bz2', 'TAR.BZ2'], ['tar.xz', 'TAR.XZ'],
    ].map(([format, label]) => {
        const button = makeCompressButton(format, label);
        button.setAttribute('role', 'menuitem');
        compressSubmenu.append(button);
        return button;
    });
    compressMoreButton.onclick = (e) => {
        e.stopPropagation();
        const open = compressSubmenu.hidden;
        compressSubmenu.hidden = !open;
        compressMoreButton.setAttribute('aria-expanded', String(open));
        if (open) {
            document.body.append(compressSubmenu);
            fileCtxSubmenuEl = compressSubmenu;
            const triggerRect = compressMoreButton.getBoundingClientRect();
            const menuRect = compressSubmenu.getBoundingClientRect();
            const placeRight = triggerRect.right + 7 + menuRect.width <= innerWidth - 8;
            compressSubmenu.style.left = Math.max(8, placeRight ? triggerRect.right + 7 : triggerRect.left - menuRect.width - 7) + 'px';
            compressSubmenu.style.top = Math.max(8, Math.min(triggerRect.top - 5, innerHeight - menuRect.height - 8)) + 'px';
            compressOtherButtons[0]?.focus();
        }
        else {
            compressSubmenu.remove();
            fileCtxSubmenuEl = null;
        }
    };
    compressMore.append(compressMoreButton);
    const extract = el('button', 'file-ctx-item', t('解压到新文件夹'));
    const ren = el('button', 'file-ctx-item', t('重命名'));
    const props = el('button', 'file-ctx-item', t('属性'));
    const del = el('button', 'file-ctx-item danger-item', t('删除'));
    if (!currentFileTarget().writable) {
        moveTo.disabled = true;
        moveTo.title = t('只读引用不能移动');
    }
    if (multiple)
        [download, zipButton, compressMoreButton, ...compressOtherButtons, extract, ren, props, del].forEach((x) => { x.disabled = true; x.title = t('此操作仅支持单个文件'); });
    if (!writable)
        [zipButton, compressMoreButton, ...compressOtherButtons, ren, del, extract].forEach((x) => { x.classList.add('disabled'); x.disabled = true; x.title = t('引用为只读'); });
    if (!isSupportedArchivePath(file.path) || file.dir) {
        extract.classList.add('disabled');
        extract.disabled = true;
        extract.title = t('不支持此归档格式');
    }
    download.onclick = (e) => { e.stopPropagation(); closeFileContextMenu(); downloadFileEntry(file, !!file.dir, target); };
    copyTo.onclick = (e) => { e.stopPropagation(); closeFileContextMenu(); openFileTransferPicker('copy', selectedPaths, target); };
    moveTo.onclick = (e) => { e.stopPropagation(); closeFileContextMenu(); openFileTransferPicker('move', selectedPaths, target); };
    extract.onclick = async (e) => { e.stopPropagation(); closeFileContextMenu(); try {
        const out = await api('/file/extract', { method: 'POST', body: JSON.stringify({ ...target, path: file.path }) });
        toast(t('已解压到：') + out.path);
        loadFiles();
    }
    catch (err) {
        toast(err.message || String(err));
    } };
    ren.onclick = (e) => { e.stopPropagation(); closeFileContextMenu(); selectFileRow(rowBtn, file.path, state.fileEntries.indexOf(file)); beginInlineRename(rowBtn, nameSpan, file, target); };
    props.onclick = action(async (e) => { e.stopPropagation(); closeFileContextMenu(); await showFileProperties(file, target); });
    del.onclick = action(async (e) => { e.stopPropagation(); closeFileContextMenu(); await deleteFileEntry(file, target); });
    m.append(attach);
    m.append(copyTo, moveTo, download, zipButton, compressMore, extract, ren, props, del);
    document.body.append(m);
    fileCtxMenuEl = m;
    // Keep native actions immediate; plugin entries appear only after a fresh opt-in check.
    if (['workspace', 'context'].includes(target.root))
        void addCompareContextMenuItems(m, copyTo, file, target, selectedPaths).catch(() => { });
    m.style.left = Math.max(8, Math.min(ev.clientX, innerWidth - 198)) + 'px';
    m.style.top = Math.max(8, Math.min(ev.clientY, innerHeight - Math.min(m.offsetHeight, innerHeight - 16) - 8)) + 'px';
    setTimeout(() => { document.addEventListener('click', closeFileContextMenu); document.addEventListener('keydown', onFileCtxKey); }, 0);
}
let fileOpenRequest = 0;
async function openProjectFileWorkbench(path, root, source, current) {
    const data = await api('/plugins');
    if (!current())
        return true;
    state.plugins = data.plugins || [];
    const matches = state.plugins.filter((p) => p.enabled && !p.error && p.workbench?.protocol === 1 && p.workbench.fileExtensions?.includes('.pp'));
    if (matches.length !== 1) {
        if (matches.length > 1)
            toast(t('多个插件关联了此文件类型，请从插件面板选择工作台。'));
        return false;
    }
    const selectedSource = source ? 'source:' + source : root;
    await window.AidePluginWorkbench.open(matches[0], { ...pluginWorkbenchServices(), selection: { left: { source: selectedSource, path, directory: false } } });
    return true;
}
async function openFile(path, options = {}) {
    if (!options.native && globalThis.AidePluginWorkbench?.prepareFileOpen?.() === false)
        return;
    const request = ++fileOpenRequest, root = state.root, source = root === 'context' ? state.source : '', scope = recoveryScope(), epoch = chatRecoveryEpoch, token = state.token, previous = state.file, loginOpen = $('login-dialog').open;
    const current = () => request === fileOpenRequest && scope === recoveryScope() && epoch === chatRecoveryEpoch && token === state.token && !lockScreen.locked && loginOpen === $('login-dialog').open && root === state.root && source === (state.root === 'context' ? state.source : '') && state.file === previous;
    if (!current())
        return;
    if (!options.native && globalThis.AidePluginFilePreview) {
        const handled = await globalThis.AidePluginFilePreview.open({ path, root, source }, { ...pluginWorkbenchServices(), current, native: () => openFile(path, { native: true }) });
        if (handled) {
            if (current())
                await persistWorkspaceScene({ openFile: { root, source, path } });
            return;
        }
        if (!current())
            return;
    }
    if (!options.native && /\.pp$/i.test(path)) {
        if (await openProjectFileWorkbench(path, root, source, current))
            return;
        if (!current())
            return;
    }
    // 图片 / STL / PDF 走独立 raw 端点的可视化查看器，不经过只支持文本、会拒绝二进制的 /api/file
    if (isImagePath(path) || isStlPath(path) || isStepPath(path) || isPdfPath(path) || isCadDrawingPath(path) || isDocxPath(path) || isPresentationPath(path) || isXlsxPath(path) || isSqlitePath(path) || isZipPath(path)) {
        state.file = { path, root, source, content: '', editable: false, fresh: false, wsId: state.workspaceId || '' };
        showEditor();
        await persistWorkspaceScene({ openFile: { root: state.file.root, source: state.file.source || '', path: state.file.path } });
        return;
    }
    const query = root === 'context' && source ? '/file?source=' + encodeURIComponent(source) + '&path=' : '/file?root=' + root + '&path=';
    let data;
    try {
        data = await api(query + encodeURIComponent(path));
    }
    catch (e) {
        if (!current())
            return;
        throw e;
    }
    if (!current())
        return;
    state.file = { ...data, path, root, source, wsId: data.workspaceId || data.wsId || '', fresh: false };
    showEditor();
    await persistWorkspaceScene({ openFile: { root: state.file.root, source: state.file.source || '', path: state.file.path } });
}
function sourceIsRW() {
    if (state.file.root !== 'context' || !state.file.source)
        return false;
    return state.sources.find((x) => x.id === state.file.source)?.rw === true;
}
function effectiveFileTypePath(path) { return AideFileTypes.effectiveTypePath(path); }
function isBackupPath(path) { return /\.bak$/i.test(path || ''); }
function isMarkdownPath(path) { return /\.(md|markdown)$/i.test(effectiveFileTypePath(path)); }
function isImagePath(path) { return /\.(png|jpe?g|gif|webp|svg|bmp|ico)$/i.test(effectiveFileTypePath(path)); }
function isStlPath(path) { return /\.stl$/i.test(effectiveFileTypePath(path)); }
function isStepPath(path) { return /\.(step|stp)$/i.test(effectiveFileTypePath(path)); }
function isUrdfPath(path) { return /\.urdf$/i.test(effectiveFileTypePath(path)); }
function isPdfPath(path) { return /\.pdf$/i.test(effectiveFileTypePath(path)); }
function isZipPath(path) { return /\.zip$/i.test(effectiveFileTypePath(path)); }
function isSupportedArchivePath(path) { return /\.(zip|tar|tgz|tbz|tbz2|txz|gz|bz2|xz)$/i.test(effectiveFileTypePath(path)) || /\.tar\.(gz|bz2|xz)$/i.test(effectiveFileTypePath(path)); }
function isDelimitedPath(path) { return /\.(csv|tsv)$/i.test(effectiveFileTypePath(path)); }
function isXlsxPath(path) { return /\.(xlsx?|ods)$/i.test(effectiveFileTypePath(path)); }
function isSqlitePath(path) { return /\.(db|sqlite|sqlite3)$/i.test(effectiveFileTypePath(path)); }
const splitScrollLock = { editor: false, fileView: false };
const splitScrollExpected = new WeakMap();
const splitScrollLast = { editor: 'editor', fileView: 'file-view-editor' };
function markdownSourceAnchors(source, host) {
    if (!window.marked?.lexer || !host)
        return [];
    source = String(source || '');
    const root = host.querySelector('.md-reader-content') || host;
    const blocks = [...root.children];
    let lineCursor = 0, blockIndex = 0;
    const anchors = [];
    for (const token of window.marked.lexer(source, { gfm: true })) {
        const raw = typeof token.raw === 'string' ? token.raw : '';
        const lineCount = (raw.match(/\n/g) || []).length;
        const startLine = lineCursor;
        const endLine = Math.max(startLine + 1, startLine + lineCount);
        // Marked emits one top-level token per rendered block; skip tokens that
        // intentionally have no rendered block (blank lines/definitions).
        if (raw.trim() && blockIndex < blocks.length) {
            const node = blocks[blockIndex++];
            node.dataset.sourceLine = String(startLine + 1);
            anchors.push({ startLine, endLine, node });
        }
        lineCursor += lineCount;
    }
    return anchors;
}
function syncSplitScroll(source, target, key) {
    if (!splitScrollLock[key] || !source || !target)
        return;
    const expected = splitScrollExpected.get(source);
    if (expected != null && Math.abs(source.scrollTop - expected) < 2) {
        splitScrollExpected.delete(source);
        return;
    }
    splitScrollExpected.delete(source);
    let next;
    const editor = $(key === 'editor' ? 'editor' : 'file-view-editor');
    const preview = $(key === 'editor' ? 'editor-preview' : 'file-view-preview');
    const anchors = preview?._markdownSourceAnchors || [];
    if (source === editor && anchors.length) {
        const style = getComputedStyle(editor);
        const lineHeight = parseFloat(style.lineHeight) || parseFloat(style.fontSize) * 1.5;
        const sourceLine = Math.max(0, editor.scrollTop / lineHeight);
        let anchor = anchors[0];
        for (const candidate of anchors) {
            if (candidate.startLine > sourceLine)
                break;
            anchor = candidate;
        }
        const sourceSpan = Math.max(1, anchor.endLine - anchor.startLine);
        const progress = Math.max(0, Math.min(1, (sourceLine - anchor.startLine) / sourceSpan));
        const hostRect = preview.getBoundingClientRect(), nodeRect = anchor.node.getBoundingClientRect();
        const pad = parseFloat(getComputedStyle(preview).paddingTop) || 0;
        const nodeTop = preview.scrollTop + nodeRect.top - hostRect.top - preview.clientTop;
        next = Math.max(0, nodeTop + progress * nodeRect.height - pad);
    }
    else if (source === preview && anchors.length) {
        const pad = parseFloat(getComputedStyle(preview).paddingTop) || 0;
        const viewportTop = preview.scrollTop + pad;
        const hostRect = preview.getBoundingClientRect();
        const visible = anchors.find((anchor) => {
            const rect = anchor.node.getBoundingClientRect();
            const nodeTop = preview.scrollTop + rect.top - hostRect.top - preview.clientTop;
            return nodeTop + rect.height >= viewportTop;
        }) || anchors[anchors.length - 1];
        const rect = visible.node.getBoundingClientRect();
        const nodeTop = preview.scrollTop + rect.top - hostRect.top - preview.clientTop;
        const progress = rect.height > 0 ? Math.max(0, Math.min(1, (viewportTop - nodeTop) / rect.height)) : 0;
        const sourceLine = visible.startLine + progress * Math.max(1, visible.endLine - visible.startLine);
        const style = getComputedStyle(editor);
        const lineHeight = parseFloat(style.lineHeight) || parseFloat(style.fontSize) * 1.5;
        next = Math.max(0, sourceLine * lineHeight);
    }
    else {
        const sourceRange = Math.max(0, source.scrollHeight - source.clientHeight);
        const targetRange = Math.max(0, target.scrollHeight - target.clientHeight);
        if (!sourceRange || !targetRange)
            return;
        next = Math.round(source.scrollTop / sourceRange * targetRange);
    }
    if (Math.abs(target.scrollTop - next) < 2)
        return;
    splitScrollExpected.set(target, next);
    target.scrollTop = next;
    // Browsers clamp scrollTop to the current range. Record the actual value so
    // the corresponding scroll event is recognized as synchronization feedback.
    splitScrollExpected.set(target, target.scrollTop);
}
function setSplitScrollLock(key, enabled) {
    splitScrollLock[key] = !!enabled;
    const button = $(key === 'editor' ? 'editor-scroll-lock' : 'file-view-scroll-lock');
    if (!button)
        return;
    button.classList.toggle('locked', splitScrollLock[key]);
    button.setAttribute('aria-pressed', String(splitScrollLock[key]));
    const label = splitScrollLock[key] ? t('解锁滚动') : t('锁定滚动');
    const labelNode = button.querySelector('i18n-text');
    if (labelNode)
        labelNode.textContent = label;
    button.title = label;
    button.setAttribute('aria-label', label);
    if (splitScrollLock[key]) {
        const editor = $(key === 'editor' ? 'editor' : 'file-view-editor');
        const preview = $(key === 'editor' ? 'editor-preview' : 'file-view-preview');
        const source = $(splitScrollLast[key]);
        syncSplitScroll(source, source === editor ? preview : editor, key);
    }
}
function bindSplitScrollLock(key, editorId, previewId, buttonId) {
    const editor = $(editorId), preview = $(previewId), button = $(buttonId);
    if (!editor || !preview || !button || button.dataset.scrollLockBound)
        return;
    button.dataset.scrollLockBound = 'true';
    editor.addEventListener('scroll', () => { if (!splitScrollExpected.has(editor))
        splitScrollLast[key] = editorId; syncSplitScroll(editor, preview, key); }, { passive: true });
    preview.addEventListener('scroll', () => { if (!splitScrollExpected.has(preview))
        splitScrollLast[key] = previewId; syncSplitScroll(preview, editor, key); }, { passive: true });
    button.addEventListener('click', () => setSplitScrollLock(key, !splitScrollLock[key]));
}
bindSplitScrollLock('editor', 'editor', 'editor-preview', 'editor-scroll-lock');
bindSplitScrollLock('fileView', 'file-view-editor', 'file-view-preview', 'file-view-scroll-lock');
function setEditorMode(mode, allowLargePreview = false) {
    window.AideMarkdownOutline?.dispose($('editor-preview'));
    window.AideMarkdownReader?.dispose($('editor-preview'));
    const preview = mode === 'preview';
    const split = !preview && isMarkdownPath(state.file?.path) && window.aideUI?.get('fileMarkdownEditing') !== 'text';
    $('editor-dialog').classList.toggle('md-split', split);
    $('editor-scroll-lock').classList.toggle('hidden', !split);
    if (!split && splitScrollLock.editor)
        setSplitScrollLock('editor', false);
    else if (split)
        setSplitScrollLock('editor', splitScrollLock.editor);
    $('editor-dialog').dataset.editMode = mode;
    $('editor').classList.toggle('hidden', preview);
    if ($('editor').parentNode.classList.contains('code-wrapper'))
        $('editor').parentNode.classList.toggle('hidden', preview);
    $('editor-preview').classList.toggle('hidden', !preview && !split);
    $('editor-mode-edit').classList.toggle('active', !preview);
    $('editor-mode-preview').classList.toggle('active', preview);
    if (isUrdfPath(state.file?.path || ''))
        teardownViewer($('editor-preview'));
    if (preview || split) {
        if (isUrdfPath(state.file?.path || ''))
            setupUrdfPreview($('editor-preview'), state.file.path, state.file.root, state.file.source || '', state.file, $('editor').value);
        else if (isDelimitedPath(state.file?.path || ''))
            setupDelimitedPreview($('editor-preview'), $('editor'), state.file.path);
        else
            setupMarkdownPreview($('editor-preview'), $('editor').value, state.file?.path || '', state.file, allowLargePreview);
        $('editor-preview').scrollTop = 0;
        if (split && splitScrollLock.editor)
            syncSplitScroll($('editor'), $('editor-preview'), 'editor');
    }
    if (!preview)
        editorAutoSave?.restoreView();
}
function showEditor() {
    window.AideMarkdownMedia?.dispose($("editor"));
    $('editor-title').textContent = state.file.path;
    $('editor').value = state.file.content;
    rememberMarkdownReviewVersion(state.file, state.file.content, state.file.hash);
    const readOnly = isBackupPath(state.file.path) || (state.file.root === 'context' && !sourceIsRW());
    const md = isMarkdownPath(state.file.path);
    $('editor-export-pdf').classList.toggle('hidden', !md);
    $('editor-dialog').classList.remove('md-split');
    const isDrawio = /\.drawio$/i.test(effectiveFileTypePath(state.file.path));
    const isImg = isImagePath(state.file.path);
    const isStl = isStlPath(state.file.path);
    const isStep = isStepPath(state.file.path);
    const isUrdf = isUrdfPath(state.file.path);
    const isPresentation = isPresentationPath(state.file.path);
    const isPdf = isPdfPath(state.file.path) || isPresentation;
    const isDxf = isCadDrawingPath(state.file.path);
    const isDocx = isDocxPath(state.file.path);
    const isXlsx = isXlsxPath(state.file.path);
    const isSqlite = isSqlitePath(state.file.path);
    const isZip = isZipPath(state.file.path);
    $('editor-preview').classList.toggle('editor-preview-immersive', isUrdf || isImg || isStl || isStep || isPdf || isDxf || isDocx || isXlsx || isSqlite || isDrawio);
    $('editor').readOnly = readOnly;
    // #64: code syntax highlighting
    teardownCodeHighlight($('editor'));
    teardownViewer($('editor-preview')); // 切文件前回收上一个可视化查看器（WebGL/PDF/Observer）
    var _cl = codeLang(state.file.path);
    setupCodeHighlight($('editor'), _cl);
    const visualPreview = isUrdf || isZip || isStl || isStep || isPdf || isDxf || isDocx || isXlsx || isSqlite || isImg || isDrawio;
    if ($('editor').parentNode.classList.contains('code-wrapper'))
        $('editor').parentNode.classList.toggle('hidden', visualPreview);
    // 图片 / STL / PDF 为只读可视化查看器，无文本可保存，禁用保存（避免空内容覆盖原文件）；drawio 可保存
    // 可视化查看器（图片/STL/PDF/DXF）无文本可保存 → 隐藏保存按钮；只读来源的文本文件 → 禁用
    $("save-file").classList.toggle("hidden", isImg || isStl || isStep || isPdf || isDxf || isDocx || isXlsx || isSqlite || isZip);
    $("save-file").disabled = readOnly;
    $('attach-file').disabled = state.file.fresh;
    $("editor-ro-badge").classList.toggle("hidden", !(readOnly || isImg || isStl || isStep || isPdf || isDxf || isDocx || isSqlite || isZip));
    $("editor-ro-badge").title = isBackupPath(state.file.path) ? t("备份文件 · 只读") : ((readOnly && state.file.root === "context") ? (sourceIsRW() ? t("引用 · 读写来源") : t("引用 · 只读")) : (isDocx ? t("DOCX 正文预览 · 批注可写入文档") : (isImg || isStl || isStep || isPdf || isDxf || isSqlite || isZip ? t("只读 · 可视化查看器") : t("工作目录 · 保存后同步到主机"))));
    $('editor-mode-switch').classList.toggle('hidden', !md && !isUrdf && !isDelimitedPath(state.file.path));
    if (isZip) {
        $('editor').classList.add('hidden');
        $('editor-preview').classList.remove('hidden');
        setupZipPreview($('editor-preview'), state.file.path, state.file.root, state.file.source || '');
    }
    else if (isUrdf) {
        setEditorMode('preview');
    }
    else if (isStl) {
        $('editor').classList.add('hidden');
        $('editor-preview').classList.remove('hidden');
        setupStlPreview($('editor-preview'), state.file.path, state.file.root, state.file.source || '');
    }
    else if (isStep) {
        $('editor').classList.add('hidden');
        $('editor-preview').classList.remove('hidden');
        setupStepPreview($('editor-preview'), state.file.path, state.file.root, state.file.source || '');
    }
    else if (isPdf) {
        $('editor').classList.add('hidden');
        $('editor-preview').classList.remove('hidden');
        (isPresentation ? setupOfficePreview : setupPdfPreview)($('editor-preview'), state.file.path, state.file.root, state.file.source || '');
    }
    else if (isDxf) {
        $('editor').classList.add('hidden');
        $('editor-preview').classList.remove('hidden');
        setupDxfPreview($('editor-preview'), state.file.path, state.file.root, state.file.source || '');
    }
    else if (isDocx) {
        $('editor').classList.add('hidden');
        $('editor-preview').classList.remove('hidden');
        setupDocxPreview($('editor-preview'), state.file.path, state.file.root, state.file.source || '');
    }
    else if (isXlsx) {
        $('editor').classList.add('hidden');
        $('editor-preview').classList.remove('hidden');
        setupXlsxPreview($('editor-preview'), state.file.path, state.file.root, state.file.source || '');
    }
    else if (isSqlite) {
        $('editor').classList.add('hidden');
        $('editor-preview').classList.remove('hidden');
        setupSqliteViewer($('editor-preview'), state.file.path, state.file.root);
    }
    else if (isImg) {
        $('editor').classList.add('hidden');
        $('editor-preview').classList.remove('hidden');
        setupImagePreview($('editor-preview'), state.file.path, state.file.root, state.file.source || '');
    }
    else if (isDrawio) {
        $('editor').classList.add('hidden');
        $('editor-preview').classList.remove('hidden');
        setupDrawioFrame($('editor-preview'), state.file.content, (xml) => {
            $('editor').value = xml;
            $('save-file').click();
            toast(t('draw.io 已保存'));
        }, '_editorDrawioHandler');
    }
    else {
        setEditorMode((md && fileRenderEnabled('fileMarkdownPreview')) || (isDelimitedPath(state.file.path) && fileRenderEnabled('fileCsvPreview')) ? 'preview' : 'edit');
    }
    setupMarkdownMedia($('editor'), { ...state.file }, () => ({ ...state.file }), () => setEditorMode('edit'));
    editorAutoSave.activate();
    editorHistory.refresh();
    $('editor-dialog').showModal();
}
$('editor-mode-edit').onclick = () => setEditorMode('edit');
$('editor-mode-preview').onclick = () => setEditorMode('preview', true);
$('open-new-tab').onclick = () => {
    const spec = { root: state.file.source ? 'source' : state.file.root, source: state.file.source || '', path: state.file.path };
    window.open(location.pathname + '#file=' + encodeURIComponent(JSON.stringify(spec)), '_blank', 'noopener');
};
$('new-session').onclick = action(newSession);
$('refresh-sessions').onclick = action(loadSessions);
$('refresh-files').onclick = action(loadFiles);
document.querySelectorAll('.mode-switch button').forEach((b) => b.onclick = () => setMode(b.dataset.mode));
document.querySelectorAll('.starter').forEach((b) => b.onclick = () => {
    $('prompt').value = b.dataset.prompt;
    setMode(b.dataset.mode || 'chat');
    if (b.dataset.phase) {
        // 问题解决等阶段入口：自动切到工作流并选中对应阶段按钮
        state.workflowPhase = b.dataset.phase;
        document.querySelectorAll('#workflow-phases .phase-btn').forEach((x) => x.classList.toggle('selected', x.dataset.phase === b.dataset.phase));
        updatePhaseHint();
    }
    $('prompt').focus();
});
document.querySelectorAll('[data-close]').forEach((b) => b.onclick = () => $(b.dataset.close).close());
$('editor-dialog').addEventListener('close', () => { ++fileOpenRequest; persistWorkspaceScene({ openFile: null }); });
window.addEventListener('pagehide', () => persistWorkspaceScene());
function applyReferenceTerminology() {
    const setText = (selector, key) => document.querySelectorAll(selector).forEach((node) => { node.dataset.i18n = key; node.textContent = t(key); });
    setText('[data-root="context"] i18n-text', '引用');
    setText('#source-dialog h2 i18n-text', '添加引用');
    const add = $('source-add');
    add.setAttribute('aria-label', t('新增引用'));
    add.title = t('新增引用');
    const label = add.querySelector('span');
    if (label)
        label.textContent = t('引用');
}
applyReferenceTerminology();
// 点击 dialog 遮罩关闭弹窗（事件委托，覆盖所有静态及动态 dialog）
document.addEventListener('click', (e) => { if (e.target.tagName === 'DIALOG' && e.target.open)
    e.target.close(); });
document.querySelectorAll('[data-root]').forEach((b) => b.onclick = action(async () => { rememberFileLocation(); state.root = b.dataset.root; if (state.root === 'context' && !state.source)
    state.source = defaultContextSourceID(); restoreFileLocation(); document.querySelectorAll('[data-root]').forEach((x) => x.classList.toggle('active', x === b)); renderSourceChips(); await loadFiles(); window.aideExperience?.revealContent($('files')); }, { feedback: false }));
function syncPanelButtons() {
    const plugins = document.body.classList.contains('plugins-mode');
    const reminders = document.body.classList.contains('reminders-mode');
    const files = !plugins && !reminders && (innerWidth <= 950 ? $('file-panel').classList.contains('mobile-open') : !document.body.classList.contains('files-hidden'));
    for (const [id, selected] of [['files-toggle', files], ['plugins-toggle', plugins], ['reminder-center-button', reminders]]) {
        $(id).classList.toggle('active', selected);
        $(id).setAttribute('aria-pressed', String(selected));
    }
}
function closeSidePanels() {
    changeSidePanelState(() => {
        document.body.classList.remove('plugins-mode', 'reminders-mode');
        document.body.classList.add('files-hidden');
        $('file-panel').classList.remove('mobile-open');
        syncPanelButtons();
    });
}
$('files-toggle').onclick = () => {
    changeSidePanelState(() => {
        const fromPlugins = document.body.classList.contains('plugins-mode');
        const fromReminders = document.body.classList.contains('reminders-mode');
        document.body.classList.remove('plugins-mode', 'reminders-mode');
        state.panel = 'files';
        if (innerWidth <= 950) {
            document.body.classList.remove('files-hidden');
            $('file-panel').classList.toggle('mobile-open', fromPlugins || fromReminders || !$('file-panel').classList.contains('mobile-open'));
        }
        else if (fromPlugins || fromReminders)
            document.body.classList.remove('files-hidden');
        else
            document.body.classList.toggle('files-hidden');
        syncPanelButtons();
    });
};
$('file-panel-close').onclick = () => { closeSidePanels(); $('files-toggle').focus(); };
$('plugin-panel-close').onclick = () => { closeSidePanels(); $('plugins-toggle').focus(); };
window.addEventListener('resize', syncPanelButtons);
async function navigateParentDirectory() {
    state.dir = state.dir.includes('/') ? state.dir.slice(0, state.dir.lastIndexOf('/')) : '.';
    await loadFiles();
}
$('file-path').addEventListener('keydown', (event) => {
    if (event.isComposing || event.keyCode === 229)
        return;
    if (event.key === 'Escape') {
        ++filePathNavigationSequence;
        updateFilePathLabel(true);
        event.preventDefault();
    }
    else if (event.key === 'Enter') {
        event.preventDefault();
        navigateFilePath(event.currentTarget.value).catch((error) => toast(error.message || String(error)));
    }
});
$('file-path').addEventListener('blur', () => updateFilePathLabel(true));
$('parent-dir').onclick = action(async (event) => {
    if (Date.now() < fileNavigationGesture.suppressClickUntil) {
        event?.preventDefault();
        event?.stopPropagation();
        return;
    }
    await navigateParentDirectory();
});
$('file-search').addEventListener('input', () => { state.fileSearch = $('file-search').value; clearTimeout(state.fileSearchTimer); state.fileSearchTimer = setTimeout(() => loadFiles().catch((error) => toast(error.message || String(error))), 180); });
$('file-search-scope').addEventListener('click', () => { state.fileSearchScope = state.fileSearchScope === 'folder' ? 'recursive' : 'folder'; $('file-search-scope').setAttribute('aria-pressed', String(state.fileSearchScope === 'recursive')); loadFiles().catch((error) => toast(error.message || String(error))); });
$('file-search-match').addEventListener('click', () => { state.fileSearchMatch = state.fileSearchMatch === 'fuzzy' ? 'exact' : 'fuzzy'; $('file-search-match').setAttribute('aria-pressed', String(state.fileSearchMatch === 'exact')); loadFiles().catch((error) => toast(error.message || String(error))); });
// ── 批量 / 文件夹拖拽上传 ───────────────────────────────────────────────────
// 与后端 internal/server/file_upload_batch.go 对齐的限额（仅前端分块用）。
const BATCH_MAX_FILES = 1000;
const BATCH_MAX_BYTES = 256 * 1024 * 1024;
// collectEntry 递归遍历 FileSystemEntry（文件夹拖拽），输出 {file, relativePath}。
// prefix 累积到当前目录为止的相对路径（含顶层拖拽项自身的名字）。目录 reader 分多批
// 返回条目，必须循环 readEntries 直到空批次。挂到 window 便于 Playwright 用合成 entry 单测。
async function collectEntry(entry, prefix, out) {
    if (entry.isFile) {
        const file = await new Promise((resolve, reject) => entry.file(resolve, reject));
        out.push({ file, relativePath: prefix ? prefix + '/' + file.name : file.name });
        return;
    }
    if (!entry.isDirectory)
        return;
    const reader = entry.createReader();
    for (;;) {
        const batch = await new Promise((resolve, reject) => reader.readEntries(resolve, reject));
        if (!batch.length)
            break;
        for (const child of batch) {
            const childPrefix = prefix ? prefix + '/' + entry.name : entry.name;
            await collectEntry(child, childPrefix, out);
        }
    }
}
// collectDroppedItems 优先用 DataTransferItem.webkitGetAsEntry() 递归文件夹；
// 该 API 不可用时回退到扁平 FileList，保证单文件拖拽仍可用。
async function collectDroppedItems(dataTransfer) {
    if (dataTransfer && dataTransfer.items) {
        const entries = [];
        for (const it of dataTransfer.items) {
            const entry = it.webkitGetAsEntry && it.webkitGetAsEntry();
            if (entry)
                entries.push(entry);
        }
        if (entries.length) {
            const out = [];
            for (const entry of entries)
                await collectEntry(entry, '', out);
            return out;
        }
    }
    return Array.from((dataTransfer && dataTransfer.files) || []).map((f) => ({ file: f, relativePath: f.name }));
}
// showUploadProgress 上传进度/结果覆盖层。纯外部 CSS 类切换（CSP style-src 'self'
// 禁止内联样式），完成后自动隐藏；失败清单通过 up-detail 展示，绝不静默。
function formatTransferBytes(value) {
    if (!Number.isFinite(value) || value <= 0)
        return '0 B';
    const units = ['B', 'KB', 'MB', 'GB'];
    const index = Math.min(Math.floor(Math.log(value) / Math.log(1024)), units.length - 1);
    const amount = value / Math.pow(1024, index);
    return amount.toFixed(index === 0 ? 0 : 1) + ' ' + units[index];
}
function showUploadProgress(total) {
    let host = $('upload-progress');
    if (!host) {
        host = el('div', 'upload-progress');
        host.id = 'upload-progress';
        host.innerHTML = '<div class="up-text"></div><progress class="up-bar" max="1" value="0" aria-label="上传进度"></progress><div class="up-detail"></div>';
        document.body.appendChild(host);
    }
    host.classList.remove('hidden', 'up-fail', 'up-done');
    const text = host.querySelector('.up-text');
    const detail = host.querySelector('.up-detail');
    const progress = host.querySelector('.up-bar');
    progress.setAttribute('aria-label', t('上传进度'));
    detail.textContent = ''; // 清掉上一次上传遗留的失败明细
    const api = {
        update(processed, current, loaded, requestTotal, speed, status, batch) {
            const hasTransferSize = Number.isFinite(requestTotal) && requestTotal > 0;
            progress.max = 1;
            progress.value = hasTransferSize ? Math.max(0, Math.min(1, loaded / requestTotal)) : 0;
            text.textContent = status + ' · 已处理 ' + processed + '/' + total + ' 个文件' + (batch ? ' · 第 ' + batch.index + '/' + batch.count + ' 批' : '') + (current ? ' · ' + current : '');
            detail.textContent = hasTransferSize
                ? '本次请求 ' + formatTransferBytes(loaded) + ' / ' + formatTransferBytes(requestTotal) + ' · ' + formatTransferBytes(speed) + '/s'
                : '等待传输数据…';
        },
        finish(processed, failedList) {
            const ok = processed - failedList.length;
            progress.value = 1;
            if (!failedList.length) {
                text.textContent = '上传成功 · ' + ok + '/' + total + ' 个文件';
                detail.textContent = '';
                host.classList.add('up-done');
            }
            else {
                text.textContent = '上传结束 · 成功 ' + ok + ' · 失败 ' + failedList.length;
                detail.textContent = failedList.slice(0, 10).map((f) => f.path + ' — ' + f.error).join('\n');
                host.classList.add('up-fail');
            }
            clearTimeout(host._t);
            host._t = setTimeout(() => host.classList.add('hidden'), failedList.length ? 12000 : 2500);
        },
    };
    api.update(0, '', 0, 0, 0, '准备上传');
    return api;
}
// fetch 没有上传方向的 progress 事件；XHR.upload 提供真实请求体字节数。
function uploadWithProgress(url, body, onProgress, contentType) {
    return new Promise((resolve, reject) => {
        const xhr = new XMLHttpRequest();
        const startedAt = performance.now();
        let latestLoaded = 0;
        let latestTotal = 0;
        let latestSpeed = 0;
        xhr.open('POST', url);
        xhr.setRequestHeader('Authorization', 'Bearer ' + state.token);
        if (contentType)
            xhr.setRequestHeader('Content-Type', contentType);
        xhr.upload.onprogress = (event) => {
            latestLoaded = event.loaded;
            latestTotal = event.lengthComputable ? event.total : 0;
            const seconds = Math.max((performance.now() - startedAt) / 1000, .001);
            latestSpeed = event.loaded / seconds;
            onProgress(event.loaded, latestTotal, latestSpeed, '正在传输');
        };
        xhr.upload.onload = () => onProgress(latestLoaded, latestTotal, latestSpeed, '数据已发送，等待服务器确认');
        xhr.onerror = () => reject(new Error(t('网络连接中断')));
        xhr.onabort = () => reject(new Error(t('上传已取消')));
        xhr.onload = () => {
            let data = {};
            try {
                data = JSON.parse(xhr.responseText || '{}');
            }
            catch (_) { }
            resolve({ ok: xhr.status >= 200 && xhr.status < 300, status: xhr.status, data });
        };
        onProgress(0, 0, 0, '正在连接');
        xhr.send(body);
    });
}
function splitUploadChunks(items) {
    const chunks = [];
    for (const item of items) {
        const size = item.file.size || 0;
        const last = chunks[chunks.length - 1];
        if (!last || (last.items.length && (last.items.length >= BATCH_MAX_FILES || last.bytes + size > BATCH_MAX_BYTES)))
            chunks.push({ items: [], bytes: 0 });
        chunks[chunks.length - 1].items.push(item);
        chunks[chunks.length - 1].bytes += size;
    }
    return chunks;
}
// uploadCollected uses durable, independently verified chunks for every file.
window.AideTransfers.mount({ api, t, notice: toast, token: () => state.token, scope: () => state.config?.workspaceId || '', target: () => currentFileTarget(), base: () => state.dir || '.', blocked: () => lockScreen.locked || !state.token, refresh: () => loadFiles() });
async function uploadCollected(items, target) {
    if (!items.length)
        return { succeeded: 0, failed: [] };
    return window.AideTransfers.upload(items, target, state.dir || '.');
}
// uploadDroppedFiles 兼容旧的扁平 FileList 调用（单文件拖拽入口）。
async function uploadDroppedFiles(files) {
    const target = currentFileTarget();
    if (!target.writable) {
        toast(t('当前目录为只读，无法上传'));
        return;
    }
    const items = Array.from(files || []).map((f) => ({ file: f, relativePath: f.name }));
    if (!items.length)
        return;
    await uploadCollected(items, target);
}
['dragenter', 'dragover'].forEach((type) => $('files').addEventListener(type, (event) => { event.preventDefault(); if (currentFileTarget().writable)
    $('files').classList.add('drop-ready'); }));
['dragleave', 'drop'].forEach((type) => $('files').addEventListener(type, (event) => { event.preventDefault(); $('files').classList.remove('drop-ready'); }));
$('files').addEventListener('drop', action(async (event) => {
    event.preventDefault();
    $('files').classList.remove('drop-ready');
    const items = await collectDroppedItems(event.dataTransfer);
    if (items.length)
        await uploadCollected(items, currentFileTarget());
}));
// Chat composer files are temporary by definition: keep them out of the project
// tree and under the gitignored .cache so they cannot look like project content.
const COMPOSER_ATTACHMENT_DIR = '.cache/aide/attachments';
// Chat composer files are stored in the writable workspace, then attached through
// the same attachment state and send path as files selected from the file panel.
let composerFileQueue = Promise.resolve();
function composerUploadName(file) {
    const base = String(file.name || 'attachment').replace(/\\/g, '/').split('/').pop().replace(/[\x00-\x1f]/g, '_').trim();
    return base || 'attachment';
}
function composerTransferFiles(transfer) {
    const files = Array.from(transfer?.files || []);
    if (files.length)
        return files;
    return Array.from(transfer?.items || [])
        .filter((item) => item.kind === 'file')
        .map((item) => item.getAsFile())
        .filter(Boolean);
}
async function prepareComposerImageFile(file) {
    const type = String(file.type || '').toLowerCase();
    const supported = new Set(['image/png', 'image/jpeg', 'image/gif', 'image/webp']);
    // Keep supported bytes and animation intact. SVG is left as a document instead
    // of loading external resources through an image decoder.
    if (supported.has(type) || type === 'image/svg+xml' || !type.startsWith('image/'))
        return file;
    if (typeof createImageBitmap !== 'function' || typeof document === 'undefined')
        return file;
    let bitmap;
    try {
        bitmap = await createImageBitmap(file);
        if (!bitmap.width || !bitmap.height)
            return file;
        const canvas = document.createElement('canvas');
        canvas.width = bitmap.width;
        canvas.height = bitmap.height;
        const context = canvas.getContext('2d');
        if (!context)
            return file;
        context.drawImage(bitmap, 0, 0);
        const blob = await new Promise(resolve => canvas.toBlob(resolve, 'image/png'));
        if (!blob)
            return file;
        const original = composerUploadName(file);
        const stem = original.replace(/\.[^.]+$/, '') || 'pasted-image';
        return new File([blob], stem + '.png', { type: 'image/png', lastModified: file.lastModified });
    }
    catch (_) {
        // Some browsers cannot decode TIFF/HEIC/AVIF. Keep the original bytes and
        // extension as a file reference rather than mislabeling them as PNG.
        return file;
    }
    finally {
        bitmap?.close();
    }
}
function composerUploadTarget() {
    const workspaceId = recoveryScope(), sessionId = state.session?.id, token = state.token;
    const current = () => !lockScreen.locked && recoveryScope() === workspaceId &&
        state.token === token && state.session?.id === sessionId &&
        (!state.pendingSessionId || state.pendingSessionId === sessionId);
    return { workspaceId, token, current };
}
function queueComposerFiles(files, { active = () => true, target = composerUploadTarget() } = {}) {
    const incoming = Array.from(files || []).filter((file) => file && typeof file.size === 'number');
    if (!incoming.length)
        return Promise.resolve({ added: 0, failed: 0 });
    const { workspaceId, token, current } = target;
    const canAttach = () => current() && active();
    composerFileQueue = composerFileQueue.catch(() => { }).then(async () => {
        if (lockScreen.locked || !token || !workspaceId) {
            toast(t('请先解锁并连接工作区，再添加附件'));
            return { added: 0, failed: incoming.length };
        }
        let added = 0;
        for (const original of incoming) {
            if (!canAttach())
                break;
            try {
                const file = await prepareComposerImageFile(original);
                if (!canAttach())
                    break;
                const name = composerUploadName(file);
                const path = COMPOSER_ATTACHMENT_DIR + '/chat-' + crypto.randomUUID() + '-' + name;
                const query = new URLSearchParams({ path, workspaceId });
                const response = await fetch('/api/file/upload?' + query, {
                    method: 'POST',
                    headers: { Authorization: 'Bearer ' + token, 'Content-Type': file.type || 'application/octet-stream' },
                    body: file
                });
                let result = {};
                try {
                    result = await response.json();
                }
                catch (_) { }
                if (!response.ok)
                    throw new Error(result.error || t('附件上传失败'));
                if (!canAttach())
                    break;
                attachFileEntry({ path }, { root: 'workspace' });
                added++;
            }
            catch (error) {
                toast(t('添加附件失败：{0}', error.message || String(error)));
            }
        }
        return { added, failed: incoming.length - added };
    });
    return composerFileQueue;
}
const taskForm = $('task-form');
taskForm.dataset.dropLabel = t('释放文件即可添加为附件');
function composerTransferHasFiles(transfer) {
    return Array.from(transfer?.types || []).includes('Files') ||
        Array.from(transfer?.items || []).some((item) => item.kind === 'file');
}
taskForm.addEventListener('dragenter', (event) => {
    if (!composerTransferHasFiles(event.dataTransfer))
        return;
    event.preventDefault();
    taskForm.classList.add('drag-over');
});
taskForm.addEventListener('dragover', (event) => {
    if (!composerTransferHasFiles(event.dataTransfer))
        return;
    event.preventDefault();
    if (event.dataTransfer)
        event.dataTransfer.dropEffect = 'copy';
    taskForm.classList.add('drag-over');
});
taskForm.addEventListener('dragleave', (event) => {
    if (!taskForm.contains(event.relatedTarget))
        taskForm.classList.remove('drag-over');
});
taskForm.addEventListener('drop', action(async (event) => {
    const files = composerTransferFiles(event.dataTransfer);
    if (!files.length && !composerTransferHasFiles(event.dataTransfer))
        return;
    event.preventDefault();
    taskForm.classList.remove('drag-over');
    if (!files.length) {
        toast(t('未能读取附件，请重新选择文件。'));
        return;
    }
    await queueComposerFiles(files);
}));
// 单条任务上限 20000 字节（internal/server/workflow.go）；超出时把粘贴内容落成
// 工作区临时 Markdown 附件，输入框只保留一句可编辑的引用，避免直接 400。
const PROMPT_MAX_BYTES = 20000;
function composerByteLength(text) { return new TextEncoder().encode(text).length; }
function queuePastedText(text, start, end, name, replaceAll) {
    const prompt = $('prompt');
    const target = composerUploadTarget();
    const restore = (value) => {
        if (replaceAll)
            prompt.value = value;
        else
            prompt.setRangeText(value, start, end, 'end');
        prompt.dispatchEvent(new Event('input', { bubbles: true }));
    };
    return queueComposerFiles([new File([text], name, { type: 'text/markdown' })], { target }).then((result) => {
        if (!target.current())
            return;
        if (!result?.added) {
            restore(text);
            return;
        } // 附件失败时保留原文，不能让粘贴内容丢失
        restore(t('（长文本已转为附件：{0}）', name));
        toast(t('粘贴内容已转为附件：{0}（{1} 字符）', name, Array.from(text).length));
    });
}
$('prompt').addEventListener('paste', (event) => {
    const clipboard = event.clipboardData;
    const files = composerTransferFiles(clipboard);
    const text = typeof clipboard?.getData === 'function' ? clipboard.getData('text/plain') || '' : '';
    const prompt = $('prompt');
    const start = prompt.selectionStart ?? prompt.value.length;
    const end = prompt.selectionEnd ?? start;
    const projected = text ? prompt.value.slice(0, start) + text + prompt.value.slice(end) : prompt.value;
    const oversized = !!text && composerByteLength(projected) > PROMPT_MAX_BYTES;
    if (!files.length) {
        if (text && oversized) {
            event.preventDefault();
            const stamp = new Date().toISOString().replace(/[:.]/g, '-');
            const name = '粘贴文本-' + stamp + '.md';
            const markerBytes = composerByteLength(t('（长文本已转为附件：{0}）', name));
            // 输入框本身已接近上限时连现有草稿一起转存，避免"原文+引用"仍然超限。
            const keepDraft = composerByteLength(prompt.value) <= PROMPT_MAX_BYTES - markerBytes;
            void queuePastedText(keepDraft ? text : projected, start, end, name, !keepDraft);
        }
        else if (!text && composerTransferHasFiles(clipboard)) {
            event.preventDefault();
            toast(t('未能读取附件，请重新选择文件。'));
        }
        return;
    }
    event.preventDefault();
    if (text) {
        if (oversized) {
            const stamp = new Date().toISOString().replace(/[:.]/g, '-');
            const name = '粘贴文本-' + stamp + '.md';
            const markerBytes = composerByteLength(t('（长文本已转为附件：{0}）', name));
            const keepDraft = composerByteLength(prompt.value) <= PROMPT_MAX_BYTES - markerBytes;
            void queuePastedText(keepDraft ? text : projected, start, end, name, !keepDraft);
        }
        else {
            prompt.setRangeText(text, start, end, 'end');
            prompt.dispatchEvent(new Event('input', { bubbles: true }));
        }
    }
    const stamp = new Date().toISOString().replace(/[:.]/g, '-');
    const attachments = files.map((blob, index) => {
        if (blob.name || !blob.type.startsWith('image/'))
            return blob;
        const ext = { 'image/jpeg': 'jpg', 'image/png': 'png', 'image/webp': 'webp', 'image/gif': 'gif', 'image/svg+xml': 'svg', 'image/bmp': 'bmp', 'image/tiff': 'tiff', 'image/heic': 'heic', 'image/heif': 'heif', 'image/avif': 'avif', 'image/x-icon': 'ico' }[blob.type] || 'bin';
        return new File([blob], `pasted-image-${stamp}-${index + 1}.${ext}`, { type: blob.type || 'application/octet-stream', lastModified: Date.now() });
    });
    void queueComposerFiles(attachments);
});
$('task-form').onsubmit = action(async (event) => {
    event.preventDefault();
    if (state.submitting || state.approvalModeBusy)
        return; // Enter 连击与点击不可重复创建 run
    const prompt = composerPromptValue().trim();
    if (!prompt && !state.attachments.length)
        return; // 允许仅附件发送
    if (state.mode !== 'pw' && !state.config?.configured) {
        openSettings();
        return;
    }
    if (composerByteLength(prompt) > PROMPT_MAX_BYTES) {
        toast(t('任务文字超过 20,000 字节，请缩短文字或改用附件。'));
        return;
    }
    if (state.previewOverLimit) {
        toast(state.contextMeter?.draftNotice || t("上下文预算超限：请缩短任务或减少附件后再发送"));
        return;
    }
    const mcpDraftReviewed = !!state.session?.mcpDraftWorkspace;
    if (mcpDraftReviewed) {
        if (!state.session.pendingPrompt) {
            toast(t('草稿不可用。请解锁并切回原工作区。'));
            return;
        }
        if (state.mode === 'pw') {
            toast(t('请切换到对话或 AI 工作流后发送 MCP 草稿。'));
            return;
        }
        if (!window.confirm(t('确定发送已核对的 MCP 任务草稿？这会启动 Aide，工具仍按当前权限和审批策略处理。')))
            return;
    }
    const sendMotion = window.aideExperience?.beginSend($('send'));
    state.submitting = true;
    updateSendEnabled(); // 先显示提交态，再等待创建会话/启动任务请求
    cancelContextPreview(); // 输入防抖请求不再和正式发送争用服务端会话锁
    const autoReview = composerAutoReview();
    const draftSession = state.session; // R07：捕获发送时对象，后续等待不得覆盖新选择
    const submittedSelection = sessionModelPreferences(draftSession);
    const submittedScope = recoveryScope(), submittedDraft = { text: composerPromptValue(), attachments: state.attachments.map((a) => ({ ...a })) };
    const clearSubmittedDraft = async () => {
        await window.AideContinuity?.sentChatDraft(submittedScope, draftSession?.id || '', submittedDraft).catch(recoveryFailure);
        const cached = sessionDrafts.get(chatDraftKey(draftSession?.id || '', submittedScope));
        if (chatContent(cached) === chatContent(submittedDraft))
            sessionDrafts.delete(chatDraftKey(draftSession?.id || '', submittedScope));
    };
    let created = null;
    let accepted = false;
    let stopContextCompactionWatch = null;
    try {
        const selectionSave = window.AideSessionModelSelection?.flush(draftSession);
        if (selectionSave)
            await selectionSave;
        if (!draftSession) {
            created = await api('/sessions', { method: 'POST', body: JSON.stringify({ title: t("新会话") }) });
            if (!state.session)
                state.session = created; // 仅当用户仍停留在空白页时接管；点击已切走的会话不被空壳抢占
        }
        const target = draftSession || created;
        if (created)
            await window.AideSessionModelSelection?.applyDraft(created, submittedSelection);
        // 小秘会话键盘输入走 assistant-message，由后端按直接文字消息处理，不经过语音环境过滤。
        if (target.kind === 'assistant') {
            try {
                const previousText = $('timeline')?.querySelectorAll('.assistant-msg .am-text');
                const previousBubble = previousText?.[previousText.length - 1];
                const resp = await api(`/sessions/${target.id}/assistant-message`, { method: 'POST', body: JSON.stringify({ text: prompt, avatarFeedback: !!window.aideAvatarEnabled?.() }) });
                if (resp.avatarCue)
                    window.aideAvatarCue?.(resp.avatarCue);
                // locked：弹密码门，不清空输入，解锁后重发
                if (resp.action === 'locked') {
                    toast(resp.reason || t('小秘已锁定，请在小秘会话中解锁'));
                    openAssistantGate(target.id, target.title || '小秘');
                    return;
                }
                // 小秘文字会话不经过 aide 的 run/done 流；直接朗读本次小秘回复。
                // 静默/忽略动作没有面向用户的回复，不触发 TTS。
                await clearSubmittedDraft();
                if (recoveryScope() === submittedScope && state.session?.id === target.id && chatContent({ text: composerPromptValue(), attachments: state.attachments }) === chatContent(submittedDraft)) {
                    $('prompt').value = '';
                    state.attachments = [];
                    state.promptQuotes = [];
                    renderAttachments();
                }
                // 转交成功后立即打开后端刚创建的 aide 会话。此前固定回到小秘，
                // 导致新会话虽已出现在侧栏，主区域仍停留在欢迎页或小秘历史。
                if (state.session?.id !== target.id || recoveryScope() !== submittedScope)
                    return;
                await selectSession(window.aideAssistantLive?.snapshot().enabled ? target.id : (resp.dispatched?.sessionId || target.id));
                // Refresh/select first: selectSession cancels old speech. Starting TTS
                // before it either killed the new reply or skipped it in companion mode.
                if (resp.action !== 'silent' && resp.action !== 'ignore' && resp.reply && recoveryScope() === submittedScope && state.session?.id === target.id) {
                    if (window.aideAssistantLive?.snapshot().enabled)
                        window.aideAssistantLive.reply(resp.reply);
                    else
                        speakReply(resp.reply);
                }
                // 按 action 分流提示
                if (state.session?.id === target.id && resp.action !== 'silent' && resp.action !== 'ignore') {
                    const currentBubble = [...($('timeline')?.querySelectorAll('.assistant-msg .am-text') || [])].at(-1);
                    if (currentBubble && currentBubble !== previousBubble && currentBubble.textContent === prompt)
                        sendMotion?.land(currentBubble, false);
                }
                if (resp.action === 'dispatch' && resp.dispatched) {
                    if (resp.dispatched.started)
                        toast(t('已启动 aide 会话 #{0}，任务已开始', resp.dispatched.number || '?'));
                    else
                        toast(t('已创建 aide 会话 #{0}，但任务未启动：{1}', resp.dispatched.number || '?', resp.dispatched.startError || t('请检查模型配置')));
                }
                else if (resp.action === 'ask') {
                    toast(resp.reply || t('小秘想追问'));
                }
                else if (resp.action === 'silent') {
                    toast(t('（已忽略）'));
                }
                else if (resp.reply) {
                    toast(resp.reply);
                }
                else {
                    toast(t('已发送'));
                }
                window.aideAvatarFeedback?.(resp.action === 'ask' ? 'awaiting_clarification' : 'completed');
                return;
            }
            catch (err) {
                window.aideAvatarFeedback?.('error');
                toast(err.message);
                return;
            }
        }
        const strategy = submittedSelection.strategy;
        // #41：小秘语音经 typeIntoPrompt 提交时，用 analyze 判定的 mode 一次性覆盖手动排队开关
        let queued = state.queueMode;
        if (voice.queuedOverride != null) {
            queued = voice.queuedOverride;
            voice.queuedOverride = null;
        }
        stopContextCompactionWatch = ensureContextCompactionWatch(target.id);
        const submitted = await api(`/sessions/${target.id}/runs`, { method: 'POST', body: JSON.stringify({ prompt, ...(mcpDraftReviewed ? { mcpDraftReviewed: true } : {}), autoReview, modelSelection: submittedSelection, parallelism: window.AideParallelChat?.value(state.mode, target.kind === 'assistant') || 1, mode: state.mode, attachments: submittedDraft.attachments, strategy, profile: strategy === 'auto' ? '' : submittedSelection.profile, queued, workflowPhase: state.workflowPhase || '', avatarFeedback: !!window.aideAvatarEnabled?.() }) });
        accepted = true;
        await stopContextCompactionWatch();
        stopContextCompactionWatch = null;
        await clearSubmittedDraft();
        if (recoveryScope() === submittedScope && state.session?.id === target.id && chatContent({ text: composerPromptValue(), attachments: state.attachments }) === chatContent(submittedDraft)) { // 只清空成功发送且未继续编辑的快照
            $('prompt').value = '';
            state.attachments = [];
            state.promptQuotes = [];
            renderAttachments();
        }
        if (state.session?.id === target.id) { // R07：提交完成后不得抢走用户已切换到的会话
            await selectSession(target.id);
            if (state.session?.id !== target.id || recoveryScope() !== submittedScope)
                return;
            reconcileAvatarRun(submitted.id || submitted.runId);
            $('conversation').scrollTo({ top: $('conversation').scrollHeight, behavior: 'instant' });
            const runId = submitted.id || submitted.runId;
            const box = [...($('timeline')?.querySelectorAll('article.run[data-run]') || [])].find(node => node.dataset.run === runId);
            if (submitted.steerAt) {
                // Queued messages may already have been promoted when the refresh returns.
                const steers = state.session.runs?.find((run) => run.id === runId)?.steers || [];
                const index = steers.findIndex((entry) => entry.at === submitted.steerAt);
                const queued = [...($('queue-bar')?.querySelectorAll('.queue-item') || [])].find(node => node.dataset.steerAt === submitted.steerAt);
                const bubble = queued || box?.querySelector(`.steer-message[data-steer-index="${index}"]`);
                if (bubble)
                    sendMotion?.land(bubble, false);
            }
            else if (submitted.id && box) {
                sendMotion?.land(box.querySelector('.user-message'));
            }
        }
    }
    catch (err) {
        if (stopContextCompactionWatch) {
            await stopContextCompactionWatch();
            stopContextCompactionWatch = null;
        }
        window.aideAvatarFeedback?.('error');
        // 任务未启动成功：删掉刚创建的空壳会话，避免侧栏残留“新会话”空项；正展示时退回空白页
        if (created && !accepted) {
            if (state.session?.id === created.id) {
                state.session = null;
                state.sessionJSON = '';
                renderSession();
            }
            await api(`/sessions/${created.id}`, { method: 'DELETE' }).catch(() => { });
            await loadSessions().catch(() => { });
        }
        throw err;
    }
    finally {
        sendMotion?.cancel();
        if (stopContextCompactionWatch)
            await stopContextCompactionWatch();
        state.submitting = false;
        updateSendEnabled();
        setSendMode(state.busy);
    }
});
$('queue-toggle')?.addEventListener('click', () => { state.queueMode = !state.queueMode; $('queue-toggle').classList.toggle('active', state.queueMode); setSendMode(state.busy); });
$('prompt').addEventListener('keydown', (event) => {
    if (shouldSendPromptOnKeydown(event)) {
        event.preventDefault();
        $('task-form').requestSubmit();
    }
});
function shouldSendPromptOnKeydown(event) {
    if (typeof window !== 'undefined' && window.AideKeybindings)
        return !event.isComposing && !event.repeat && window.AideKeybindings.matches('send', event);
    return event.key === 'Enter' && event.shiftKey && !event.ctrlKey && !event.metaKey && !event.altKey && !event.isComposing;
}
/* ── R08-04 上下文预览：与真实请求共用服务端构建器，口径如实标注为估算 ── */
state.previewSeq = { value: 0 };
state.previewTimer = 0;
state.previewController = null;
state.previewFingerprint = '';
state.previewOverLimit = false;
function cancelContextPreview() {
    clearTimeout(state.previewTimer);
    ++state.previewSeq.value;
    state.previewController?.abort();
    state.previewController = null;
}
function updateSendEnabled() {
    $('send').disabled = !!state.previewOverLimit || !!state.submitting || !!state.approvalModeBusy;
    syncComposerApproval();
    setSendMode(state.busy);
    $('send').classList.toggle('submitting', !!state.submitting);
    $('send').setAttribute('aria-busy', String(!!state.submitting));
    if (state.submitting) {
        $('composer-hint').textContent = t('正在提交…');
    }
    else if (state.previewOverLimit) {
        $('composer-hint').textContent = state.contextMeter?.draftNotice || t("⚠ 上下文预算超限：请缩短任务或减少附件");
    }
    else {
        $('composer-hint').textContent = window.AideKeybindings?.hint(t) || t("Shift + Enter 发送 · Enter 换行");
    }
}
function hideContextPreview() {
    state.contextPreview = null;
    state.previewOverLimit = false;
    state.previewFingerprint = '';
    $('context-preview').classList.add('hidden');
    state.contextMeterDraft = false;
    estimateContext();
    updateSendEnabled();
}
// ctx-bar 浮动 tooltip
let _ctxTooltip = null;
function showCtxTooltip(e, label, tokens, pct, color) {
    if (!_ctxTooltip) {
        _ctxTooltip = document.createElement('div');
        _ctxTooltip.className = 'ctx-tooltip';
        document.body.append(_ctxTooltip);
    }
    _ctxTooltip.replaceChildren();
    const _ttStrong = el('strong', '', label);
    _ttStrong.style.color = color;
    _ctxTooltip.append(_ttStrong, document.createElement('br'), document.createTextNode(tokens + ' tokens · ' + pct + '%'));
    _ctxTooltip.style.display = 'block';
    moveCtxTooltip(e);
}
function moveCtxTooltip(e) {
    if (!_ctxTooltip)
        return;
    const x = Math.min(e.clientX + 12, window.innerWidth - 160);
    const y = Math.min(e.clientY + 12, window.innerHeight - 60);
    _ctxTooltip.style.left = x + 'px';
    _ctxTooltip.style.top = y + 'px';
}
function hideCtxTooltip() {
    if (_ctxTooltip)
        _ctxTooltip.style.display = 'none';
}
function contextParts(bd) {
    return [
        [t("系统/策略提示"), bd.system, "#6366f1"],
        [t("历史摘要"), bd.summary, "#8b5cf6"],
        [t("历史用户消息"), bd.historyUser, "#0ea5e9"],
        [t("历史助手回复"), bd.historyAssistant, "#06b6d4"],
        [t("工具调用参数"), bd.toolCalls, "#64748b"],
        [t("工具结果"), bd.toolResults, "#f97316"],
        [t("本次用户输入"), bd.prompt, "#22c55e"],
        [t("附件/引用"), bd.attachments, "#f59e0b"],
        [t("阶段指令"), bd.instruction, "#ec4899"],
        [t("工具定义"), bd.toolSchemas, "#64748b"],
        [t("图片附件（保守上界）"), bd.images, "#a855f7"],
        [t("请求协议开销"), bd.protocol, "#94a3b8"],
        [t("上游实际 usage 校准"), bd.usageAdjustment, "#14b8a6"],
    ].filter(([, part]) => part && part.tokens > 0);
}
function contextPartText(part) {
    if (!part)
        return '';
    return part.bytes > 0
        ? t("{0} 字节 · ≈ {1} tokens", part.bytes, part.tokens)
        : t("≈ {0} tokens", part.tokens);
}
function renderContextPreview(data) {
    if (!data || !data.breakdown)
        return;
    state.contextPreview = data;
    state.previewFingerprint = data.fingerprint || '';
    state.previewOverLimit = !!data.overLimit && !data.canCompactHistory;
    $('context-preview').classList.toggle('over', !!data.overLimit);
    const bd = data.breakdown;
    const overText = data.overLimit ? ' · ' + t("⚠ 超限 {0}", Math.max(0, data.totalEstimate - data.contextWindow)) : '';
    $('cp-summary').textContent = t("输入估算 {0} tokens + 输出预留 {1} = {2} / 窗口 {3}", data.inputEstimate, data.outputReserve, data.totalEstimate, data.contextWindow) + overText + (data.canCompactHistory ? ' · ' + t('发送时将尝试压缩历史') : '');
    const detail = $('cp-detail');
    detail.replaceChildren();
    const parts = contextParts(bd);
    parts.forEach(([label, part]) => {
        const row = el('div', 'cp-row');
        row.append(el('span', '', label), el('span', '', contextPartText(part)));
        detail.append(row);
    });
    // 堆叠条按分项 token（而不是字符）显示；每段和标题的输入估算严格同口径。
    const total = parts.reduce((sum, [, part]) => sum + part.tokens, 0) || 1;
    const bar = el('div', 'ctx-bar');
    const cells = [];
    for (const [label, part, color] of parts) {
        const pct = ((part.tokens / total) * 100).toFixed(1);
        const cell = el('div', 'ctx-bar-cell');
        cell.style.width = pct + '%';
        cell.style.background = color;
        cell.dataset.label = label;
        cell.dataset.tokens = String(part.tokens);
        cell.dataset.pct = pct;
        cell.dataset.color = color;
        cell.addEventListener('mouseenter', (e) => {
            cells.forEach((c) => { if (c !== cell)
                c.classList.add('dimmed'); });
            showCtxTooltip(e, label, part.tokens, pct, color);
        });
        cell.addEventListener('mousemove', (e) => moveCtxTooltip(e));
        cell.addEventListener('mouseleave', () => {
            cells.forEach((c) => c.classList.remove('dimmed'));
            hideCtxTooltip();
        });
        cells.push(cell);
        bar.append(cell);
    }
    detail.append(bar);
    // 图例：可点击切换显示/隐藏
    const legend = el('div', 'ctx-legend');
    parts.forEach(([label, part, color], index) => {
        const item = el('div', 'ctx-legend-item');
        item.append(el('span', 'ctx-legend-dot', ''), el('span', '', label + ' · ' + part.tokens + 't'));
        item.querySelector('.ctx-legend-dot').style.background = color;
        item.onclick = () => {
            item.classList.toggle('hidden');
            if (cells[index])
                cells[index].style.display = item.classList.contains('hidden') ? 'none' : '';
        };
        legend.append(item);
    });
    detail.append(legend);
    detail.append(el('p', 'cp-note', data.estimationNote || ''));
    $('context-preview').classList.remove('hidden');
    renderContextMeter(data, true);
    updateSendEnabled();
}
async function refreshContextPreview() {
    const seq = ++state.previewSeq.value;
    state.previewController?.abort();
    const controller = new AbortController();
    state.previewController = controller;
    const scope = contextMeterScope();
    if (contextMeterTransitioning())
        return;
    const prompt = composerPromptValue().trim();
    if ((!prompt && !state.attachments?.length) || !state.config?.configured || state.mode === 'pw') {
        hideContextPreview();
        return;
    }
    $('context-preview').classList.remove('hidden');
    const showNotice = (notice, blocked = false) => {
        state.contextPreview = null;
        state.previewFingerprint = '';
        state.previewOverLimit = blocked;
        $('context-preview').classList.toggle('over', blocked);
        $('cp-summary').textContent = notice;
        $('cp-detail').replaceChildren();
        renderContextMeter({ draftNotice: notice }, true);
        updateSendEnabled();
    };
    try {
        if (composerByteLength(prompt) > PROMPT_MAX_BYTES) {
            showNotice(t('任务文字超过 20,000 字节，请缩短文字或改用附件。'), true);
            return;
        }
        showNotice(t('上下文预算计算中…（估算）'));
        const strategy = sessionModelPreferences().strategy;
        const profile = strategy === 'auto' ? '' : sessionModelPreferences().profile;
        const data = await api('/context-preview', { method: 'POST', signal: controller.signal, body: JSON.stringify({ modelSelection: sessionModelPreferences(), sessionId: state.session?.id || '', parallelism: window.AideParallelChat?.value(state.mode, state.session?.kind === 'assistant') || 1, prompt, mode: state.mode, attachments: state.attachments, strategy, profile, workflowPhase: state.workflowPhase || '', avatarFeedback: !!window.aideAvatarEnabled?.() }) });
        if (seq !== state.previewSeq.value || scope !== contextMeterScope() || contextMeterTransitioning())
            return; // 过期响应不得覆盖新预览（R08-04 草稿失效）
        renderContextPreview(data);
    }
    catch (error) {
        if (seq !== state.previewSeq.value || scope !== contextMeterScope() || contextMeterTransitioning())
            return;
        if (error?.name === 'AbortError')
            return;
        showNotice(t('草稿预算暂不可用，发送时将重新检查。'));
    }
    finally {
        if (state.previewController === controller)
            state.previewController = null;
    }
}
function scheduleContextPreview() {
    cancelContextPreview();
    state.previewFingerprint = '';
    state.previewTimer = setTimeout(() => action(refreshContextPreview).call(null), 300);
}
$('prompt').addEventListener('input', scheduleContextPreview);
$('prompt').addEventListener('input', () => scheduleChatRecovery(true));
$('prompt').addEventListener('select', () => scheduleChatRecovery(false));
$('prompt').addEventListener('scroll', () => scheduleChatRecovery(false));
window.addEventListener('pagehide', persistChatDraft);
document.addEventListener('visibilitychange', () => { if (document.hidden)
    persistChatDraft(); });
$('cp-toggle').onclick = () => {
    const detail = $('cp-detail');
    const open = detail.classList.toggle('hidden');
    $('cp-toggle').textContent = open ? t("组成明细 ▾") : t("组成明细 ▴");
    $('cp-toggle').setAttribute('aria-expanded', String(!open));
};
// The composer always owns run controls. Drafts can be sent while work continues.
function composerControlRun() {
    if (state.pendingSessionId || state.session?.kind === 'assistant')
        return null;
    return [...(state.session?.runs || [])].reverse().find((run) => ['running', 'awaiting_clarification'].includes(run.status)) || null;
}
function composerHasDraft() { return !!$('prompt')?.value.trim() || !!state.promptQuotes?.length || !!state.attachments?.length; }
function resizeComposerInput() {
    const input = $('prompt');
    if (!input?.style || !input.isConnected)
        return;
    const ceiling = Math.max(52, Math.min(200, window.innerHeight * .25));
    input.style.height = 'auto';
    input.style.height = Math.max(52, Math.min(ceiling, input.scrollHeight)) + 'px';
}
function syncTaskActionHub(run) {
    const slot = $('run-action-content'), title = $('run-control-task');
    if (!slot || !title)
        return;
    title.textContent = run?.prompt || '';
    title.title = run?.prompt || t('查看任务记录');
    title.hidden = !run;
    const activity = $('run-control-activity');
    if (activity) {
        const tool = state.runPhase?.[run?.id]?.tools?.filter((item) => item.status === 'running').at(-1);
        activity.textContent = run?.status === 'running' ? [tool?.tool || tool?.name || '', run?.parallelism > 1 ? t('并行 {0}×', run.parallelism) : ''].filter(Boolean).join(' · ') : '';
        activity.hidden = !activity.textContent;
    }
    title.onclick = () => {
        const article = [...document.querySelectorAll('#timeline .run')].find((node) => node.dataset.run === run?.id);
        article?.scrollIntoView({ block: 'start', behavior: window.aideUI?.scrollBehavior?.() ?? 'instant' });
    };
    const signature = JSON.stringify([typeof recoveryScope === 'function' ? recoveryScope() : '', typeof window !== 'undefined' ? window.aideI18n?.language() : '', state.session?.id, run?.id, run?.status, run?.pendingQuestion, run?.approvalState, run?.autoReview]);
    if (slot.dataset.signature === signature)
        return;
    slot.dataset.signature = signature;
    slot.replaceChildren();
    if (run?.status === 'awaiting_clarification')
        renderClarification(run, slot, true);
    slot.hidden = !slot.childElementCount;
}
function setSendMode(running) {
    if (typeof resizeComposerInput === 'function')
        resizeComposerInput();
    const btn = $('send');
    if (!btn)
        return;
    syncPauseControl();
    const run = composerControlRun();
    const reconciling = !!run && !!state.runPhase?.[run.id]?.done;
    const draft = composerHasDraft();
    const stopping = !!run && (run.stopRequested || stopRequests.has(JSON.stringify([recoveryScope(), state.session.id, run.id])));
    const pausing = !!run && (run.pauseRequested || state.pauseRequests?.has(recoveryScope() + ':' + state.session.id + ':' + run.id));
    const finishing = stopping || pausing;
    const stopMode = !!run && !draft;
    btn.textContent = stopMode ? '■' : '↑';
    btn.classList.toggle('stop-mode', stopMode);
    btn.dataset.action = stopMode ? 'stop' : 'send';
    btn.hidden = stopMode; // The named stop action lives in the task strip; drafts reveal Send.
    const label = stopMode ? (reconciling ? t('正在同步结果…') : stopping ? t('正在停止本轮…') : t('停止本轮')) : run ? t(run.status === 'awaiting_clarification' ? '发送回答' : state.queueMode ? '排队发送' : '发送插话') : t('发送任务');
    btn.title = label;
    btn.setAttribute('aria-label', label);
    // Context budget and submission only restrict sending; stopping remains available.
    btn.disabled = stopMode ? stopping || reconciling : !!state.previewOverLimit || !!state.submitting || !!state.approvalModeBusy || finishing;
    if (typeof syncTaskActionHub === 'function')
        syncTaskActionHub(run);
    const controls = $('run-controls');
    if (controls) {
        const last = state.session?.runs?.at(-1);
        const resumable = !run && !state.pendingSessionId && ['paused', 'interrupted'].includes(last?.status) && last.canResume;
        controls.hidden = !run && !resumable;
        $('run-control-status').textContent = reconciling ? t('正在同步结果…') : stopping ? t('正在停止本轮…') : pausing ? t('正在暂停任务…') : resumable ? t('已暂停，可从检查点继续') : run?.status === 'awaiting_clarification' ? t('等待你的回答或审批') : run?.pw ? t('PW 流程运行中 · 等待节点状态') : t('正在运行 · 可随时插话');
        const stop = $('stop-active-run');
        stop.hidden = !run;
        stop.disabled = stopping || reconciling;
        const resume = $('resume-active-run');
        resume.hidden = !resumable;
        $('run-control-more').hidden = !run || finishing || reconciling || run.status === 'awaiting_clarification';
    }
    const queue = $('queue-toggle');
    if (queue) {
        queue.classList.toggle('active', !!state.queueMode);
        queue.textContent = t(state.queueMode ? '排队' : '插话');
        queue.title = t(state.queueMode ? '排队：当前回答完成后处理' : '插话：调整当前任务');
        queue.setAttribute('aria-pressed', String(state.queueMode));
        queue.disabled = state.session?.kind === 'assistant' || run?.status === 'awaiting_clarification' || finishing;
    }
}
$('send').addEventListener('click', (event) => {
    if ($('send').dataset.action !== 'stop')
        return;
    event.preventDefault();
    const run = composerControlRun();
    if (run)
        action(() => stopRunById(run.id))();
});
$('stop-active-run')?.addEventListener('click', action(() => {
    const run = composerControlRun();
    if (run)
        return stopRunById(run.id);
}));
$('pause-current-run')?.addEventListener('click', action(() => {
    const run = currentPauseRun(), sessionId = state.session?.id;
    if (run) {
        $('run-control-more').open = false;
        return pauseRunById(run.id, sessionId);
    }
}));
$('resume-active-run')?.addEventListener('click', action(() => {
    const run = state.session?.runs?.at(-1);
    if (run && ['paused', 'interrupted'].includes(run.status) && run.canResume)
        return resumeRunById(run.id);
}));
$('prompt').addEventListener('input', () => setSendMode(state.busy));
const MODEL_PROVIDER_PRESETS = [
    { id: 'deepseek', name: 'DeepSeek', baseURL: 'https://api.deepseek.com' },
    { id: 'openai', name: 'OpenAI', baseURL: 'https://api.openai.com/v1' },
    { id: 'gemini', name: 'Google Gemini', baseURL: 'https://generativelanguage.googleapis.com/v1beta', protocol: 'gemini' },
    { id: 'qwen', name: '通义千问 / DashScope', baseURL: 'https://dashscope.aliyuncs.com/compatible-mode/v1' },
    { id: 'xiaomi-mimo', name: '小米 MiMo（按量计费）', baseURL: 'https://api.xiaomimimo.com/v1' },
    { id: 'xiaomi-mimo-token-plan', name: '小米 MiMo Token Plan（中国集群）', baseURL: 'https://token-plan-cn.xiaomimimo.com/v1' },
    { id: 'moonshot', name: 'Moonshot / Kimi', baseURL: 'https://api.moonshot.cn/v1' },
    { id: 'zhipu', name: '智谱 GLM', baseURL: 'https://open.bigmodel.cn/api/paas/v4' },
    { id: 'siliconflow', name: '硅基流动', baseURL: 'https://api.siliconflow.cn/v1' },
    { id: 'ollama', name: 'Ollama（本机）', baseURL: 'http://host.docker.internal:11434/v1' },
    { id: 'custom', name: '自定义 OpenAI 兼容服务', baseURL: '' },
];
function makeModelProviderID(base) {
    const clean = String(base || 'provider').toLowerCase().replace(/[^a-z0-9_-]+/g, '-').replace(/^-+|-+$/g, '').slice(0, 32) || 'provider';
    let id = clean, suffix = 2;
    while (state.modelDraft.providers.some((provider) => provider.id === id))
        id = `${clean}-${suffix++}`;
    return id;
}
function openSettings() {
    const config = state.config || {};
    const models = JSON.parse(JSON.stringify(config.models || []));
    let providers = JSON.parse(JSON.stringify(config.modelProviders || []));
    if (!providers.length)
        providers = [{ id: 'default', name: 'DeepSeek / 自定义', baseURL: config.baseURL || 'https://api.deepseek.com', protocol: 'openai-compatible', activeKeyId: 'legacy', keys: [{ id: 'legacy', label: 'API Key', hasKey: !!config.hasKey }] }];
    models.forEach((model) => { if (!model.providerId)
        model.providerId = 'default'; });
    state.modelDraft = { providers, models, activeModel: config.activeModel || config.model || models[0]?.id || '', expandedProviders: new Set(), providerSecrets: new Map() };
    const select = $('provider-preset');
    select.replaceChildren();
    for (const preset of MODEL_PROVIDER_PRESETS)
        select.add(new Option(t(preset.name), preset.id));
    renderModelList();
    $('settings-dialog').showModal();
}
$('settings-button').onclick = openSettings;
$('add-model-provider').onclick = () => {
    const preset = MODEL_PROVIDER_PRESETS.find((item) => item.id === $('provider-preset').value) || MODEL_PROVIDER_PRESETS.at(-1);
    const id = makeModelProviderID(preset.id);
    state.modelDraft.providers.push({ id, name: preset.name, baseURL: preset.baseURL, protocol: preset.protocol || 'openai-compatible', keys: [], activeKeyId: '' });
    state.modelDraft.expandedProviders.add(id);
    renderModelList();
};
$('settings-form').onsubmit = action(async (event) => {
    event.preventDefault();
    const draft = state.modelDraft;
    if (!draft.models.length) {
        toast(t('请至少添加一个模型'));
        return;
    }
    if (!draft.providers.length) {
        toast(t('请至少保留一个提供商'));
        return;
    }
    const duplicate = new Set();
    for (const model of draft.models) {
        if (duplicate.has(model.id)) {
            toast(t('模型 ID 重复：{0}', model.id));
            return;
        }
        duplicate.add(model.id);
    }
    const providerKeyWrites = [];
    const modelProviders = draft.providers.map((provider) => {
        for (const key of provider.keys || []) {
            const apiKey = draft.providerSecrets.get(`${provider.id}:${key.id}`) || '';
            if (apiKey)
                providerKeyWrites.push({ providerId: provider.id, keyId: key.id, apiKey });
        }
        return { id: provider.id, name: provider.name, baseURL: provider.baseURL.trim(), protocol: provider.protocol || 'openai-compatible', reasoningEffortFormat: provider.reasoningEffortFormat || '', kvCacheEngine: provider.kvCacheEngine || '', activeKeyId: provider.activeKeyId || '', keys: (provider.keys || []).map(({ id, label }) => ({ id, label })) };
    });
    const active = draft.models.find((model) => model.id === draft.activeModel) || draft.models[0];
    try {
        await api('/settings', { method: 'PUT', body: JSON.stringify({ baseURL: draft.providers.find((provider) => provider.id === active.providerId)?.baseURL || state.config?.baseURL || '', models: draft.models, modelProviders, providerKeyWrites, activeModel: active.id }) });
        $('settings-dialog').close();
        await refreshConfig({ modelConnectionsSaved: true });
        toast(t('模型设置已保存，当前模型为 {0}', active.name || active.id));
        if (typeof scheduleContextPreview === 'function')
            scheduleContextPreview();
    }
    catch (error) {
        toast(t('模型设置保存失败：{0}', error.message));
    }
});
// 虚拟形象：aide 与小秘共用一个形象；任务事件决定场景，模型只能选择场景内的动作。
(() => {
    const key = 'aide.virtual-avatars.v2', legacyKey = 'aide.virtual-avatars.v1';
    const sceneList = [
        ['idle', '日常待机', ['眨眼甩尾', '趴在输入框边缘发呆', '歪头观察']],
        ['listening', '聆听语音', ['侧头竖耳', '双手托脸认真听']],
        ['thinking', '思考推理', ['托腮想问题', '挠头后灵光一闪', '抱小鲸皱眉思考']],
        ['searching', '查找资料', ['举放大镜左右寻找', '翻找资料盒']],
        ['reading', '阅读文件', ['翻书做笔记', '趴桌逐行阅读']],
        ['creating', '写作与编程', ['认真敲键盘', '拿笔画图后擦改']],
        ['executing', '执行与检查', ['拿小工具修理', '盯进度后逐项打勾']],
        ['generating', '生成回答／吃 token', ['拿金币送入口中咀嚼', '抱碗一勺勺吃 token', '追住飘来的 token 再吃掉']],
        ['speaking', '朗读与讲解', ['张嘴讲话配手势', '拿教鞭指重点']],
        ['awaiting_user', '等你确认或补充', ['举问号牌探头', '捧问题卡轻轻招手']],
        ['waiting', '排队或等待响应', ['抱沙漏晃脚', '看一眼钟再耐心等待']],
        ['completed', '任务完成', ['双手鼓掌', '举起完成的小卡片', '开心跳一下再挥手']],
        ['error', '出错或受挫', ['鼓腮叉腰', '急得抱头后擦泪', '跺脚挥拳闹脾气再消气']],
        ['paused', '暂停或停止', ['放下工具坐好', '双手做暂停手势']],
        ['sleeping', '休息与锁屏', ['趴睡吹鼻泡', '抱小鲸蜷着睡', '打哈欠后靠着睡着']],
        ['notification', '提醒与唤醒', ['揉眼伸懒腰招手', '轻摇铃铛指向提醒']]
    ];
    const scenes = Object.fromEntries(sceneList.map(([id, name, variants]) => [id, { name, variants }]));
    const legacyMotion = { generating: 'eating', executing: 'working', completed: 'done', error: 'tantrum' };
    const canonical = (motion) => ({ eating: 'generating', working: 'executing', done: 'completed', tantrum: 'error', failed: 'error', cancelled: 'paused', interrupted: 'paused', awaiting_approval: 'awaiting_user', awaiting_clarification: 'awaiting_user' }[motion] || motion);
    const builtinPack = () => ({ id: 'builtin-whale', name: '小鲸鱼 - 精致增强动态包', builtin: true, revision: 5, assets: [{ id: 'whale-enhanced-animation-pack', name: '小鲸', motion: 'idle', src: '/avatars/xiaomi-enhanced/idle-v1.webp', poster: '/avatars/xiaomi-enhanced/idle-v1-poster.webp', manifest: '/avatars/xiaomi-enhanced/manifest.json' }] });
    const builtinOriginalPack = () => ({ id: 'builtin-whale-original', name: '小鲸鱼 - 原画动态包', builtin: true, revision: 5, assets: [{ id: 'whale-original-animation-pack', name: '小鲸', motion: 'idle', src: '/avatars/xiaomi-original/idle-v1.webp', poster: '/avatars/xiaomi-original/idle-v1-poster.webp', manifest: '/avatars/xiaomi-original/manifest.json' }] });
    const normalizePlaybackRate = (value) => Number.isFinite(Number(value)) && Number(value) > 0 ? Math.max(0.25, Math.min(4, Number(value))) : 1;
    const defaults = () => ({ version: 6, avatar: { enabled: false, chat: true, lock: true, opacity: 100, playbackRate: 1, smoothFrames: true, activePack: 'builtin-whale', packs: [builtinPack(), builtinOriginalPack()] } });
    const normalize = (value) => ({ ...value, enabled: !!value?.enabled, chat: value?.chat !== false, lock: value?.lock !== false, opacity: Math.max(25, Math.min(100, Number(value?.opacity) || 100)), playbackRate: normalizePlaybackRate(value?.playbackRate), smoothFrames: value?.smoothFrames !== false, activePack: String(value?.activePack || ''), packs: Array.isArray(value?.packs) ? value.packs.filter((pack) => pack && typeof pack.id === 'string' && Array.isArray(pack.assets)) : [] });
    function migrate(parsed) {
        if (parsed?.version === 6) {
            const avatar = normalize(parsed.avatar);
            const needsCompanion = avatar.packs.some((pack) => pack.id === 'builtin-whale' && pack.builtin && pack.revision !== 5);
            avatar.packs = avatar.packs.map((pack) => pack.id === 'builtin-whale' && pack.builtin && pack.revision !== 5 ? builtinPack() : pack);
            if (needsCompanion && !avatar.packs.some((pack) => pack.id === 'builtin-whale-original'))
                avatar.packs.push(builtinOriginalPack());
            return { version: 6, avatar, ...(parsed.migration ? { migration: parsed.migration } : {}) };
        }
        const old = Object.fromEntries(['xiaomi', 'aide'].map((id) => {
            const value = parsed?.[id] || {};
            if (Array.isArray(value.items))
                return [id, normalize({ ...value, packs: value.items.map((item, index) => ({ id: item.id || id + '-import-' + index, name: item.name || '导入的形象 ' + (index + 1), assets: [{ id: item.id || id + '-asset-' + index, name: '待机', motion: 'idle', src: item.src }] })), activePack: value.active || value.items[0]?.id || '', enabled: value.enabled ?? !!value.active })];
            return [id, normalize(value)];
        }));
        const preferred = Object.keys(old).find((id) => old[id].enabled && old[id].packs.some((pack) => pack.id === old[id].activePack && !pack.builtin)) || Object.keys(old).find((id) => old[id].enabled) || 'xiaomi';
        const avatar = { ...old[preferred], packs: [] }, idMap = new Map(), fingerprints = new Map();
        for (const id of ['xiaomi', 'aide'])
            for (const pack of old[id].packs) {
                if (pack.builtin && /^builtin-(aide|xiaomi|whale)$/.test(pack.id)) {
                    if (!avatar.packs.some((item) => item.id === 'builtin-whale'))
                        avatar.packs.push(builtinPack(), builtinOriginalPack());
                    idMap.set(id + ':' + pack.id, 'builtin-whale');
                    continue;
                }
                const fingerprint = JSON.stringify({ name: pack.name, assets: pack.assets.map(({ id: assetID, ...asset }) => asset) });
                let mapped = fingerprints.get(fingerprint);
                if (!mapped) {
                    mapped = pack.id;
                    let suffix = 1;
                    while (avatar.packs.some((item) => item.id === mapped))
                        mapped = pack.id + '-merged-' + suffix++;
                    avatar.packs.push(mapped === pack.id ? pack : { ...pack, id: mapped });
                    fingerprints.set(fingerprint, mapped);
                }
                idMap.set(id + ':' + pack.id, mapped);
            }
        const enabled = Object.values(old).filter((value) => value.enabled);
        avatar.enabled = enabled.length > 0;
        if (enabled.length) {
            avatar.chat = enabled.some((value) => value.chat);
            avatar.lock = enabled.some((value) => value.lock);
        }
        avatar.activePack = idMap.get(preferred + ':' + old[preferred].activePack) || avatar.packs[0]?.id || '';
        return { version: 6, avatar, migration: { fromVersion: parsed?.version || 1, preferences: Object.fromEntries(Object.entries(old).map(([id, { packs, ...preferences }]) => [id, preferences])) } };
    }
    function read(persistMigration = true) {
        let result;
        try {
            const current = localStorage.getItem(key), raw = current === null ? localStorage.getItem(legacyKey) : current;
            result = raw ? migrate(JSON.parse(raw)) : defaults();
        }
        catch {
            return defaults();
        }
        // Old tabs rewrite unknown v1 fields. Isolate the new settings without deleting their data.
        // Storage-event reads must never write back and trigger a cross-tab normalization loop.
        if (persistMigration)
            try {
                const serialized = JSON.stringify(result);
                if (localStorage.getItem(key) !== serialized)
                    localStorage.setItem(key, serialized);
            }
            catch { /* Keep readable custom packs even when persistence is unavailable. */ }
        return result;
    }
    let data = read(), p = data.avatar, refreshPreview = null;
    let remoteSaveTimer = 0;
    const save = () => { try {
        localStorage.setItem(key, JSON.stringify(data));
        clearTimeout(remoteSaveTimer);
        remoteSaveTimer = setTimeout(() => api('/virtual-avatar-settings', { method: 'PUT', body: JSON.stringify(data) }).catch((error) => console.warn('Virtual avatar settings could not sync to workspace storage:', error)), 250);
        return true;
    }
    catch {
        return false;
    } };
    const hasUserSettings = () => JSON.stringify(data) !== JSON.stringify(defaults());
    window.syncVirtualAvatarSettings = async () => {
        const remote = await api('/virtual-avatar-settings');
        if (remote.settings) {
            const next = migrate(remote.settings), wasEnabled = p.enabled;
            Object.assign(p, next.avatar);
            data = { ...next, avatar: p };
            try {
                localStorage.setItem(key, JSON.stringify(data));
            }
            catch { /* Keep workspace copy available if this browser storage is full. */ }
            update({ preserveSelection: true });
            refreshPreview?.();
            if (wasEnabled !== p.enabled)
                refreshContextBudget();
        }
        else {
            // A fresh origin auto-creates browser defaults. Do not let those defaults
            // overwrite real preferences still stored under another localhost port.
            if (hasUserSettings())
                await api('/virtual-avatar-settings', { method: 'PUT', body: JSON.stringify(data) });
        }
    };
    const refreshContextBudget = () => { if (typeof scheduleContextPreview === 'function')
        scheduleContextPreview(); };
    const activePack = () => p.packs.find((pack) => pack.id === p.activePack);
    const manifests = new Map();
    function manifestFor(asset) {
        if (!asset?.manifest)
            return null;
        let record = manifests.get(asset.manifest);
        if (!record) {
            record = { value: null };
            manifests.set(asset.manifest, record);
            fetch(asset.manifest, { credentials: 'same-origin' }).then((response) => { if (!response.ok)
                throw new Error('Avatar manifest unavailable'); return response.json(); }).then((value) => { if (value?.version !== 1 || !value.clips)
                throw new Error('Invalid avatar manifest'); record.value = value; update(); refreshPreview?.(); }).catch(() => { record.failed = true; refreshPreview?.(); });
        }
        return record.value;
    }
    const assetsFor = (scene) => (activePack()?.assets || []).filter((asset) => canonical(asset.motion) === scene);
    function availableClips(scene) {
        const assets = activePack()?.assets || [], manifestAsset = assets.find((asset) => asset.manifest), manifest = manifestFor(manifestAsset);
        if (manifest) {
            const IDs = manifest.scenes?.[scene] || [scene, legacyMotion[scene]].filter(Boolean);
            const existing = IDs.filter((id) => manifest.clips[id]);
            if (existing.length)
                return existing.map((id, index) => ({ id, asset: manifestAsset, index: /-v([1-9]\d*)$/.test(id) ? Number(id.match(/-v([1-9]\d*)$/)[1]) - 1 : index, clip: manifest.clips[id], variant: manifest.variants?.[id] }));
        }
        const images = assetsFor(scene).filter((asset) => !asset.manifest);
        return images.map((asset, index) => ({ id: asset.id, asset, index: Number.isInteger(asset.variant) ? asset.variant - 1 : index }));
    }
    function fallbackClip(scene) {
        const available = availableClips(scene);
        if (available.length)
            return available[0];
        const idle = availableClips('idle');
        if (idle.length)
            return idle[0];
        const asset = (activePack()?.assets || []).find((item) => canonical(item.motion) === 'idle') || activePack()?.assets?.[0];
        if (!asset)
            return null;
        const manifest = manifestFor(asset), first = manifest && Object.keys(manifest.clips)[0];
        return first ? { id: first, asset, index: 0, clip: manifest.clips[first] } : { id: 'idle', asset, index: 0 };
    }
    function setCharacter(slot, selection, scene, autoTransition = false) {
        if (!slot || !selection)
            return;
        const deferUntilLoop = autoTransition && slot.dataset.motion === scene;
        const { asset, id } = selection;
        slot.dataset.motion = scene;
        slot.dataset.clip = id;
        if (asset.manifest && window.AideAvatarPlayer) {
            slot.dataset.asset = asset.id;
            const player = window.AideAvatarPlayer.mount(slot, asset.manifest, id, { deferUntilLoop });
            player.setPlaybackRate?.(p.playbackRate);
            player.setInterpolationEnabled?.(p.smoothFrames);
            return player;
        }
        if (slot.dataset.asset === asset.id)
            return;
        window.AideAvatarPlayer?.unmount(slot);
        slot.dataset.asset = asset.id;
        slot.replaceChildren();
        const img = el('img', 'avatar-character');
        img.src = asset.src;
        img.alt = t('虚拟形象');
        slot.append(img);
    }
    const stage = el('div', 'composer-avatar-stage');
    stage.setAttribute('aria-hidden', 'true');
    const stageCharacter = el('div', 'avatar-character-slot'), stageMood = el('span', 'avatar-mood');
    stage.append(stageCharacter, stageMood);
    document.querySelector('.input-wrap')?.append(stage);
    let lockActor = null, feedback = null, idleSince = Date.now(), selection = null, selectedScene = '', selectedAt = 0, selectedPack = '', selectedCue = null, feedbackTimer = 0;
    let selectedElapsed = 0, selectedTick = 0, selectedRate = p.playbackRate;
    const signals = new Set(), cues = new Map(), lastClips = new Map();
    window.aideAvatarEnabled = () => !!p.enabled;
    window.aideAvatarSignal = (name, active) => { if (!['listening', 'speaking', 'waiting'].includes(name))
        return; active ? signals.add(name) : signals.delete(name); update(); };
    window.aideAvatarFeedback = (mode, detail = {}) => { const scene = canonical(mode); if (!scenes[scene])
        return; feedback = { scene, runId: detail?.runId || '', until: Date.now() + 6000 }; clearTimeout(feedbackTimer); feedbackTimer = setTimeout(() => { feedback = null; update(); }, 6050); update(); };
    window.aideAvatarCue = (cue) => {
        if (!p.enabled || !cue || !scenes[cue.scene] || !['calm', 'curious', 'happy', 'frustrated', 'sleepy'].includes(cue.emotion) || !Number.isInteger(cue.intensity) || cue.intensity < 1 || cue.intensity > 3)
            return false;
        const match = typeof cue.variant === 'string' ? cue.variant.match(new RegExp('^' + cue.scene + '-v([1-3])$')) : null;
        const variant = Number.isInteger(cue.variant) ? cue.variant : match ? Number(match[1]) : 0;
        if (variant < 1 || variant > scenes[cue.scene].variants.length)
            return false;
        cues.set(cue.scene, { ...cue, variant, until: Date.now() + 15000 });
        update();
        return true;
    };
    function toolScene(tool) {
        if (/search|browse|fetch|检索|搜索/i.test(tool))
            return 'searching';
        if (/read|open_file|list_file|inspect|读取|阅读/i.test(tool))
            return 'reading';
        if (/write|edit|patch|create|generate|render|绘图|写入/i.test(tool))
            return 'creating';
        return 'executing';
    }
    function currentScene() {
        const runs = state.session?.runs || [], latest = runs[runs.length - 1], terminal = ['completed', 'failed', 'cancelled', 'interrupted'];
        const running = Object.entries(state.runPhase || {}).find(([id, phase]) => {
            if (!phase || phase.done || terminal.includes(phase.status))
                return false;
            if (!state.session)
                return true;
            const run = runs.find((item) => item.id === id);
            return !!run && !terminal.includes(run.status);
        });
        if (signals.has('listening') || $('voice-btn')?.classList.contains('recording')) {
            idleSince = Date.now();
            return 'listening';
        }
        const waitingStatus = running?.[1]?.status || latest?.status;
        if (['awaiting_approval', 'awaiting_clarification', 'paused'].includes(waitingStatus)) {
            idleSince = Date.now();
            return canonical(waitingStatus);
        }
        if (feedback && feedback.until > Date.now() && (!running || feedback.runId === running[0]) && !state.submitting) {
            idleSince = Date.now();
            return feedback.scene;
        }
        if (signals.has('speaking')) {
            idleSince = Date.now();
            return 'speaking';
        }
        if (running) {
            idleSince = Date.now();
            const phase = running[1];
            if (phase.stalled || phase.phase === 'waiting')
                return 'waiting';
            if (phase.phase === 'generating')
                return 'generating';
            if (phase.phase === 'tool')
                return toolScene(phase.toolName || '');
            return 'thinking';
        }
        if (state.submitting) {
            idleSince = Date.now();
            return 'thinking';
        }
        if (signals.has('waiting') || state.busy) {
            idleSince = Date.now();
            return 'waiting';
        }
        if (Date.now() - idleSince > 45000)
            return 'sleeping';
        return 'idle';
    }
    const moodFor = (scene) => ({ idle: '陪你呢', listening: '我在听～', thinking: '让我想想…', searching: '找找看…', reading: '认真读一读', creating: '灵感变成作品', executing: '认真干活！', generating: '嗯！token 好吃', speaking: '讲给你听', awaiting_user: '等你告诉我', waiting: '耐心等一会', completed: '做好啦！', error: '遇到问题了', paused: '先歇一歇', sleeping: '呼…再睡一会', notification: '有新提醒啦' }[scene]);
    function choose(scene, preserveSelection = false) {
        const pack = activePack()?.id || '', choices = availableClips(scene), now = Date.now(), cue = cues.get(scene);
        // Account for time at the previous rate before accepting a newly saved multiplier.
        if (selection)
            selectedElapsed += Math.max(0, now - selectedTick) * selectedRate;
        selectedTick = now;
        selectedRate = p.playbackRate;
        const spec = selection?.clip, duration = spec?.frames?.reduce((sum, _, index) => sum + Math.min(10000, Math.max(40, Number(spec.durations?.[index]) || Number(spec.duration) || 160)), 0) || 0;
        const changed = scene !== selectedScene || pack !== selectedPack || !selection;
        const desired = cue?.until > now ? choices.find((choice) => choice.index === cue.variant - 1) : null;
        const canChange = !preserveSelection && now - selectedAt >= 4000 && selectedElapsed >= duration;
        if (changed || canChange && (choices.length > 1 || desired && desired.id !== selection?.id) || selection && !choices.some((item) => item.id === selection.id) && choices.length) {
            const last = lastClips.get(pack + ':' + scene), nextIndex = Math.max(0, (choices.findIndex((item) => item.id === last) + 1) % Math.max(1, choices.length));
            selection = desired || choices[nextIndex] || fallbackClip(scene);
            selectedScene = scene;
            selectedPack = pack;
            selectedAt = now;
            selectedCue = desired ? cue : null;
            selectedElapsed = 0;
            selectedTick = now;
            selectedRate = p.playbackRate;
            if (selection)
                lastClips.set(pack + ':' + scene, selection.id);
            if (desired)
                cues.delete(scene);
        }
        return selection;
    }
    function clearCharacter(slot) { window.AideAvatarPlayer?.unmount(slot); slot.replaceChildren(); delete slot.dataset.asset; delete slot.dataset.clip; }
    function update(options = {}) {
        const scene = currentScene(), clip = p.enabled ? choose(scene, options.preserveSelection === true) : null, shown = !!(p.chat && clip);
        stage.classList.toggle('visible', shown);
        $('task-form')?.classList.toggle('has-avatar', shown);
        stage.style.setProperty('--avatar-opacity', String(p.opacity / 100));
        stage.dataset.motion = scene;
        const cue = selectedCue;
        stage.dataset.emotion = cue?.scene === scene ? cue.emotion : 'calm';
        stage.dataset.intensity = String(cue?.scene === scene ? cue.intensity : 1);
        if (stageMood.textContent !== t(moodFor(scene)))
            stageMood.textContent = t(moodFor(scene));
        if (shown) {
            const player = setCharacter(stageCharacter, clip, scene, true), choices = availableClips(scene);
            const next = choices[(choices.findIndex((item) => item.id === clip.id) + 1) % Math.max(1, choices.length)];
            if (next)
                player?.preload?.(next.id);
        }
        else
            clearCharacter(stageCharacter);
        const host = $('lock-avatars');
        if (!host)
            return;
        const lockScreenElement = $('lock-screen'), lockVisible = lockScreenElement && !lockScreenElement.hidden && !lockScreenElement.classList.contains('joining');
        if (p.enabled && p.lock && clip && lockVisible) {
            if (!lockActor) {
                lockActor = el('div', 'lock-avatar-actor');
                lockActor.setAttribute('aria-hidden', 'true');
            }
            lockActor.style.setProperty('--avatar-opacity', String(p.opacity / 100));
            setCharacter(lockActor, clip, scene, true);
            if (lockActor.parentElement !== host)
                host.append(lockActor);
        }
        else if (lockActor) {
            clearCharacter(lockActor);
            lockActor.remove();
            lockActor = null;
        }
    }
    function modeFromName(name) {
        const value = name.toLowerCase();
        const exact = sceneList.find(([id]) => new RegExp('(^|[. _-])' + id + '([. _-]|$)').test(value));
        if (exact)
            return exact[0];
        if (/listen|record|聆听|倾听|录音/.test(value))
            return 'listening';
        if (/think|reason|思考|推理/.test(value))
            return 'thinking';
        if (/eat|token|snack|吃|投喂/.test(value))
            return 'generating';
        if (/sleep|nap|睡|打盹/.test(value))
            return 'sleeping';
        if (/tantrum|rage|angry|闹脾气|大吵|error|fail|错误|失败/.test(value))
            return 'error';
        if (/done|success|完成|成功/.test(value))
            return 'completed';
        if (/work|tool|run|执行|工作|工具/.test(value))
            return 'executing';
        return 'idle';
    }
    function renderer() {
        const host = el('div', 'virtual-avatar-settings');
        host.append(el('p', 'section-desc', t('aide 与小秘共用一个形象。可分别选择聊天框和锁屏显示；关闭后不显示。素材与设置保存在此工作区，并缓存在当前浏览器。')));
        const body = el('div', 'avatar-settings-body');
        host.append(body);
        let previewScene = 'idle', previewIndex = 0;
        const draw = () => {
            body.replaceChildren();
            let refreshPacks = () => { }, refreshSpeed = () => { }, refreshSmoothing = () => { };
            const preview = el('div', 'avatar-preview-card'), previewActor = el('div', 'avatar-preview-actor'), sample = el('div', 'avatar-character-slot');
            previewActor.append(sample);
            const info = el('div', 'avatar-preview-info');
            info.append(el('div', 'avatar-preview-copy', t(activePack()?.name || '选择一个素材包')));
            const mood = el('div', 'avatar-preview-status'), availability = el('div', 'avatar-preview-availability'), controls = el('div', 'avatar-demo-controls');
            const sceneSelect = el('select', 'avatar-scene-select');
            sceneSelect.setAttribute('aria-label', t('预览场景'));
            for (const [id, name] of sceneList) {
                const option = el('option', '', t(name));
                option.value = id;
                sceneSelect.append(option);
            }
            sceneSelect.value = previewScene;
            const variantSelect = el('select', 'avatar-variant-select');
            variantSelect.setAttribute('aria-label', t('动作变体'));
            const refresh = () => { const choices = availableClips(previewScene); variantSelect.replaceChildren(); const optionCount = Math.max(scenes[previewScene].variants.length, choices.reduce((count, choice) => Math.max(count, choice.index + 1), 0)); for (let index = 0; index < optionCount; index++) {
                const available = choices.find((choice) => choice.index === index), label = available?.variant?.label || scenes[previewScene].variants[index] || available?.id || t('动作 {0}', index + 1), option = el('option', '', t(label) + (available ? '' : ' · ' + t('未提供')));
                option.value = String(index);
                option.disabled = !available;
                variantSelect.append(option);
            } if (!choices.some((choice) => choice.index === previewIndex))
                previewIndex = choices[0]?.index || 0; variantSelect.value = String(previewIndex); variantSelect.disabled = !choices.length; const chosen = choices.find((choice) => choice.index === previewIndex) || fallbackClip(previewScene); previewActor.dataset.motion = previewScene; mood.textContent = t(moodFor(previewScene)); availability.textContent = choices.length ? (chosen?.clip?.frames ? t('{0} 帧 · {1} 套可用动作', chosen.clip.frames.length, choices.length) : t('{0} 套可用动作', choices.length)) : t('此素材包尚未提供该场景，展示可用形象'); if (chosen)
                setCharacter(sample, chosen, previewScene);
            else
                clearCharacter(sample); };
            sceneSelect.onchange = () => { previewScene = sceneSelect.value; previewIndex = 0; refresh(); };
            variantSelect.onchange = () => { previewIndex = Number(variantSelect.value) || 0; refresh(); };
            controls.append(sceneSelect, variantSelect);
            info.append(mood, controls, availability);
            preview.append(previewActor, info);
            body.append(preview);
            refreshPreview = () => { refresh(); refreshPacks(); refreshSpeed(); refreshSmoothing(); };
            refresh();
            const options = el('div', 'avatar-options');
            function toggle(label, value, disabled, onchange) { const wrapper = el('label', 'avatar-option'), input = el('input'); input.type = 'checkbox'; input.checked = value; input.disabled = disabled; input.onchange = () => onchange(input.checked); wrapper.append(input, el('span', '', t(label))); options.append(wrapper); }
            toggle('启用虚拟形象', p.enabled, false, (value) => { p.enabled = value; save(); update(); draw(); refreshContextBudget(); });
            toggle('在聊天框显示', p.chat, !p.enabled, (value) => { p.chat = value; save(); update(); });
            toggle('在锁屏界面显示', p.lock, !p.enabled, (value) => { p.lock = value; save(); update(); });
            const opacity = el('label', 'avatar-opacity');
            opacity.append(el('span', '', t('形象透明度')));
            const range = el('input');
            range.type = 'range';
            range.min = '25';
            range.max = '100';
            range.value = String(p.opacity);
            const output = el('output', '', range.value + '%');
            range.oninput = () => { p.opacity = Number(range.value); output.textContent = range.value + '%'; save(); update(); };
            opacity.append(range, output);
            options.append(opacity);
            const playback = el('div', 'avatar-playback'), speedLabel = el('label', '', t('播放速度')), speedField = el('div', 'avatar-speed-field'), speedInput = el('input', 'avatar-speed-input');
            speedInput.id = 'avatar-playback-rate';
            speedInput.type = 'number';
            speedInput.min = '0.25';
            speedInput.max = '4';
            speedInput.step = 'any';
            speedInput.inputMode = 'decimal';
            speedInput.value = String(p.playbackRate);
            speedInput.setAttribute('aria-label', t('播放速度倍率'));
            speedInput.setAttribute('aria-describedby', 'avatar-playback-help');
            speedLabel.htmlFor = speedInput.id;
            const speedUnit = el('span', 'avatar-speed-unit', '×');
            speedUnit.setAttribute('aria-hidden', 'true');
            speedField.append(speedInput, speedUnit);
            const resetSpeed = el('button', 'quiet avatar-speed-reset', t('恢复 1 倍'));
            resetSpeed.type = 'button';
            const speedHelp = el('small', 'avatar-speed-help', t('0.25–4 倍；0.5 为半速，1 为原速，2 为双倍速。'));
            speedHelp.id = 'avatar-playback-help';
            refreshSpeed = () => { speedInput.value = String(p.playbackRate); const frameAnimation = !!activePack()?.assets.some((asset) => asset.manifest); speedInput.disabled = !frameAnimation; resetSpeed.disabled = !frameAnimation; speedHelp.textContent = t(frameAnimation ? '0.25–4 倍；0.5 为半速，1 为原速，2 为双倍速。' : '此素材按自身速度播放；倍率适用于内置帧动画。'); };
            const applySpeed = () => { const value = Number(speedInput.value); if (!Number.isFinite(value) || value < 0.25 || value > 4)
                return false; const previous = p.playbackRate; p.playbackRate = value; if (!save()) {
                p.playbackRate = previous;
                speedInput.value = String(previous);
                toast(t('播放速度未能保存，请检查浏览器存储空间'));
                return false;
            } update({ preserveSelection: true }); refresh(); return true; };
            speedInput.oninput = applySpeed;
            speedInput.onchange = () => { if (!applySpeed()) {
                speedInput.value = String(p.playbackRate);
                toast(t('请输入 0.25 到 4 之间的播放倍率'));
            } };
            speedInput.onblur = () => { speedInput.value = String(p.playbackRate); };
            speedInput.onkeydown = (event) => { if (event.key === 'Enter') {
                event.preventDefault();
                speedInput.onchange();
                speedInput.blur();
            } };
            resetSpeed.onclick = () => { speedInput.value = '1'; applySpeed(); };
            playback.append(speedLabel, speedField, resetSpeed, speedHelp);
            options.append(playback);
            refreshSpeed();
            const smoothing = el('div', 'avatar-smoothing'), smoothLabel = el('label', 'avatar-option'), smoothInput = el('input'), smoothHelp = el('small', 'avatar-speed-help');
            smoothInput.type = 'checkbox';
            smoothInput.setAttribute('aria-label', t('自动平滑补帧'));
            smoothInput.setAttribute('aria-describedby', 'avatar-smoothing-help');
            smoothHelp.id = 'avatar-smoothing-help';
            smoothLabel.append(smoothInput, el('span', '', t('自动平滑补帧')));
            refreshSmoothing = () => { smoothInput.checked = p.smoothFrames; const supported = !!activePack()?.assets.some((asset) => asset.manifest); smoothInput.disabled = !supported; smoothHelp.textContent = t(supported ? '平滑相邻画面，不改变播放速度。大幅动作若出现重影，可关闭。' : '此素材由浏览器直接播放，暂不支持平滑补帧。'); };
            smoothInput.onchange = () => { const previous = p.smoothFrames; p.smoothFrames = smoothInput.checked; if (!save()) {
                p.smoothFrames = previous;
                refreshSmoothing();
                toast(t('补帧设置未能保存，请检查浏览器存储空间'));
                return;
            } update({ preserveSelection: true }); refresh(); };
            smoothing.append(smoothLabel, smoothHelp);
            options.append(smoothing);
            refreshSmoothing();
            body.append(options);
            const heading = el('div', 'avatar-pack-heading');
            heading.append(el('h4', '', t('素材包')), el('small', '', t('支持 PNG、JPG、动态 WebP 和 GIF。按场景英文名命名，可用 -v1、-v2、-v3 区分动作；未匹配时作为待机图。')));
            body.append(heading);
            const form = el('div', 'avatar-pack-form'), name = el('input', 'avatar-pack-name');
            name.type = 'text';
            name.maxLength = 50;
            name.placeholder = t('新素材包名称');
            name.setAttribute('aria-label', t('新素材包名称'));
            const upload = el('label', 'avatar-upload');
            upload.append(el('span', '', t('添加素材包')));
            const files = el('input');
            files.type = 'file';
            files.multiple = true;
            files.accept = 'image/png,image/jpeg,image/webp,image/gif';
            upload.append(files);
            form.append(name, upload);
            body.append(form);
            const list = el('div', 'avatar-pack-list');
            body.append(list);
            const packRefreshers = [];
            for (const pack of p.packs) {
                const row = el('article', 'avatar-pack' + (pack.id === p.activePack ? ' active' : '')), head = el('div', 'avatar-pack-row'), radio = el('input');
                radio.type = 'radio';
                radio.name = 'avatar-active-pack';
                radio.checked = pack.id === p.activePack;
                radio.setAttribute('aria-label', t('激活素材包 {0}', pack.name));
                radio.onchange = () => { p.activePack = pack.id; save(); update(); draw(); };
                const badge = el('span', 'avatar-pack-count');
                head.append(radio, el('strong', '', pack.name), badge);
                const remove = el('button', 'quiet avatar-delete-pack', t('删除'));
                remove.type = 'button';
                remove.onclick = () => { if (!confirm(t('删除素材包「{0}」？', pack.name)))
                    return; p.packs = p.packs.filter((item) => item.id !== pack.id); if (p.activePack === pack.id)
                    p.activePack = p.packs[0]?.id || ''; save(); update(); draw(); };
                head.append(remove);
                row.append(head);
                const thumbs = el('div', 'avatar-pack-assets');
                row.append(thumbs);
                list.append(row);
                packRefreshers.push(() => {
                    const asset = pack.assets.find((item) => item.manifest), manifest = manifestFor(asset);
                    const entries = manifest ? sceneList.map(([scene, name]) => { const ids = (manifest.scenes?.[scene] || [scene, legacyMotion[scene]].filter(Boolean)).filter((id) => manifest.clips[id]); return { scene, name, ids }; }).filter((item) => item.ids.length) : [];
                    const clipIDs = new Set(entries.flatMap((item) => item.ids));
                    badge.textContent = manifest ? t('{0} 个场景 · {1} 套动作', entries.length, clipIDs.size) : asset ? t(manifests.get(asset.manifest)?.failed ? '动作读取失败' : '正在读取动作…') : t('{0} 项', pack.assets.length);
                    const posters = entries.length ? entries.slice(0, 8).map((item) => { const id = item.ids[0], clip = manifest.clips[id], source = manifest.variants?.[id]?.poster || clip.poster || (pack.builtin && /-v[1-3]$/.test(id) ? id + '-poster.webp' : ''); const poster = source ? (source.startsWith('/') || source.startsWith('https:') || source.startsWith('http:') || source.startsWith('data:') ? source : asset.manifest.replace(/[^/]*$/, '') + source) : asset.poster; return { name: item.name, poster }; }) : pack.assets.slice(0, 8);
                    thumbs.replaceChildren();
                    for (const item of posters) {
                        const thumb = el('div', 'avatar-asset-thumb'), image = el('img');
                        image.src = item.poster || item.src;
                        image.alt = '';
                        image.loading = 'lazy';
                        image.decoding = 'async';
                        thumb.append(image, el('small', '', t(item.name || item.motion)));
                        thumbs.append(thumb);
                    }
                });
            }
            refreshPacks = () => packRefreshers.forEach((refresh) => refresh());
            refreshPacks();
            if (!p.packs.length)
                list.append(el('div', 'avatar-empty', t('还没有素材包，可添加图片创建一个。')));
            files.onchange = async () => {
                const picked = Array.from(files.files || []);
                files.value = '';
                if (!picked.length)
                    return;
                if (picked.length > 48) {
                    toast(t('一个素材包最多添加 48 张图片'));
                    return;
                }
                if (picked.some((file) => !/^image\/(png|jpeg|webp|gif)$/.test(file.type) || file.size > 800 * 1024)) {
                    toast(t('请添加 PNG、JPG、WebP 或 GIF；每张不超过 800 KB'));
                    return;
                }
                if (JSON.stringify(data).length + Math.ceil(picked.reduce((sum, file) => sum + file.size, 0) * 1.4) > 3.5 * 1024 * 1024) {
                    toast(t('浏览器形象素材空间即将不足，请删除不用的素材包'));
                    return;
                }
                try {
                    const assets = await Promise.all(picked.map((file) => new Promise((resolve, reject) => { const reader = new FileReader(); reader.onload = () => resolve({ id: crypto.randomUUID(), name: file.name, motion: modeFromName(file.name), ...(/-v[1-3]\.[^.]+$/.test(file.name) ? { variant: Number(file.name.match(/-v([1-3])\.[^.]+$/)[1]) } : {}), src: String(reader.result) }); reader.onerror = reject; reader.readAsDataURL(file); })));
                    assets.sort((a, b) => a.name.localeCompare(b.name, undefined, { numeric: true }));
                    const pack = { id: crypto.randomUUID(), name: name.value.trim() || picked[0].name.replace(/\.[^.]+$/, ''), builtin: false, assets }, previous = { activePack: p.activePack, enabled: p.enabled };
                    p.packs.push(pack);
                    p.activePack = pack.id;
                    p.enabled = true;
                    if (!save()) {
                        p.packs.pop();
                        Object.assign(p, previous);
                        toast(t('浏览器存储空间不足，素材包未保存'));
                        return;
                    }
                    name.value = '';
                    update();
                    draw();
                    if (!previous.enabled)
                        refreshContextBudget();
                }
                catch {
                    toast(t('素材读取失败，请重新添加'));
                }
            };
        };
        draw();
        return host;
    }
    window.renderVirtualAvatarSettings = renderer;
    const observer = new MutationObserver(update);
    observer.observe(document.body, { attributes: true, attributeFilter: ['class'] });
    if ($('lock-screen'))
        observer.observe($('lock-screen'), { attributes: true, attributeFilter: ['hidden', 'class'] });
    for (const control of [$('voice-btn'), $('voice-stop'), $('send')])
        if (control)
            observer.observe(control, { attributes: true, attributeFilter: ['class'] });
    window.addEventListener('storage', (event) => { if (event.key === key) {
        const next = read(false), wasEnabled = p.enabled;
        Object.assign(p, next.avatar);
        data = { ...next, avatar: p };
        update({ preserveSelection: true });
        refreshPreview?.();
        if (wasEnabled !== p.enabled)
            refreshContextBudget();
    } });
    window.setInterval(update, 800);
    update();
})();
function attachFileEntry(file, target = { root: file.root, source: file.source || '' }) {
    if (target.source && state.sources.find((src) => src.id === target.source)?.aiVisible === false) {
        toast(t('该来源对工作区 AI 不可见，请先开启可见性'));
        return false;
    }
    const att = { root: target.source ? 'source' : target.root, path: file.path };
    if (target.source)
        att.source = target.source;
    if (file.dir)
        att.directory = true;
    if (!state.attachments.some((a) => a.root === att.root && a.path === att.path && (a.source || '') === (att.source || ''))) {
        state.attachments.push(att);
    }
    renderAttachments();
    $('prompt').focus();
    return true;
}
$('attach-file').onclick = () => {
    if (state.file.content !== $('editor').value) {
        toast(t('请先保存修改，再附加到任务'));
        return;
    }
    if (attachFileEntry(state.file))
        $('editor-dialog').close();
};
$('new-file').onclick = openNewItemMenu;
let newItemTarget = null;
function selectedNewItemTarget() {
    if (!newItemTarget || newItemTarget.location !== fileLocationKey() || newItemTarget.dir !== state.dir) {
        throw new Error(t('目录已切换，请重新打开新建菜单'));
    }
    if (!currentFileTarget().writable)
        throw new Error(t('引用为只读'));
    return newItemTarget;
}
$('new-file-form').onsubmit = action(async (event) => {
    event.preventDefault();
    const target = selectedNewItemTarget();
    const path = $('new-file-path').value.trim();
    if (!path)
        return;
    state.file = { path, root: target.root, source: target.source, wsId: target.source ? 'source:' + target.source : '', hash: '', content: '', fresh: true };
    $('new-file-dialog').close();
    showEditor();
});
$('new-folder-form').onsubmit = action(async (event) => {
    event.preventDefault();
    const target = selectedNewItemTarget();
    await api('/directory', { method: 'POST', body: JSON.stringify({ root: target.root, source: target.source || undefined, parentPath: target.dir, name: $('new-folder-name').value }) });
    $('new-folder-dialog').close();
    await loadFiles();
});
$('terminal-toggle').onclick = () => {
    const terminal = $('terminal-body'), closing = !terminal.classList.contains('hidden');
    if (closing)
        leaveUISurface(terminal, () => terminal.classList.add('hidden'));
    else {
        window.aideExperience?.reopen(terminal);
        terminal.classList.remove('hidden');
    }
    $('terminal-state').textContent = closing ? t("展开 ＋") : t("收起 −");
};
function commandIsSSH() {
    const mode = wsState.config?.workspace?.mode;
    return mode ? mode === 'ssh' : !!state.config?.sandbox?.remote;
}
function commandWorkspaceRestriction() {
    const mode = state.config?.sandbox?.mode || state.config?.sandboxMode || 'workspace-write';
    return commandIsSSH() && mode !== 'danger-full-access'
        ? t('SSH 工作区当前受沙箱限制，尚不能执行远程命令。请在权限设置中检查沙箱模式；完全访问会同时放开 AI 的执行范围。') : '';
}
function renderCommandWorkspaceStatus() {
    const workspaceKey = JSON.stringify([wsState.config?.workspace?.mode || 'local', wsState.config?.workspace?.host || '', wsState.config?.workspace?.path || state.config?.workspaceDisplay || '']);
    if (state.commandWorkspaceKey !== workspaceKey) {
        state.commandWorkspaceKey = workspaceKey;
        state.commandCwd = '.';
    }
    const cwd = state.commandCwd || '.';
    const reason = commandWorkspaceRestriction(), active = !!state.commandSessionID;
    $('command-policy').hidden = !reason;
    $('command-policy-text').textContent = reason;
    const base = commandIsSSH() ? wsState.config?.workspace?.path || '.' : state.config?.workspaceDisplay || '/workspace';
    const display = cwd === '.' ? base : base.replace(/\/+$/, '') + '/' + cwd;
    $('command-location').textContent = commandIsSSH()
        ? t('远程目录：{0}', display)
        : t('本地目录：{0}', display);
    $('command-location').title = t('独立 cd 命令会保留到此目录；路径不能越过工作区');
    $('command-interactive').disabled = !commandIsSSH() || !!reason;
    $('command-run').disabled = !!reason || (!!state.commandAbort && !active);
    const label = $('command-run').querySelector('i18n-text');
    label.dataset.i18n = active ? '发送' : '运行';
    label.textContent = t(label.dataset.i18n);
}
$('command-permissions').onclick = action(async () => {
    settingsPanel.active = 'permissions';
    settingsPanel.activeChild = '';
    await openSettingsSheet();
}, { feedback: false });
async function sendInteractiveTerminalBytes(input) {
    const sessionID = state.commandSessionID;
    if (!sessionID)
        return;
    const response = await fetch('/api/command/' + encodeURIComponent(sessionID) + '/input', { method: 'POST', headers: { Authorization: 'Bearer ' + state.token, 'Content-Type': 'application/json' }, body: JSON.stringify({ input }) });
    if (!response.ok)
        throw new Error((await response.json()).error || t('交互终端输入失败'));
}
$('command').addEventListener('keydown', (event) => {
    if (state.commandSessionID) {
        if (event.key === 'Enter') {
            event.preventDefault();
            $('command-form').requestSubmit();
            return;
        }
        const commandInput = $('command');
        if (event.key === 'Tab') {
            event.preventDefault();
            const bytes = commandInput.value + '\t';
            commandInput.value = '';
            sendInteractiveTerminalBytes(bytes).catch((error) => toast(error.message));
            return;
        }
        if (event.ctrlKey && ['c', 'd', 'z', 'l'].includes(event.key.toLowerCase())) {
            event.preventDefault();
            const control = { c: '\x03', d: '\x04', z: '\x1a', l: '\x0c' }[event.key.toLowerCase()];
            commandInput.value = '';
            sendInteractiveTerminalBytes(control).catch((error) => toast(error.message));
            return;
        }
        if (!commandInput.value && (event.key === 'ArrowUp' || event.key === 'ArrowDown')) {
            event.preventDefault();
            sendInteractiveTerminalBytes(event.key === 'ArrowUp' ? '\x1b[A' : '\x1b[B').catch((error) => toast(error.message));
            return;
        }
    }
    if (event.key !== 'ArrowUp' && event.key !== 'ArrowDown' || !state.commandHistory.length)
        return;
    event.preventDefault();
    if (event.key === 'ArrowUp') {
        if (state.commandHistoryIndex === state.commandHistory.length)
            state.commandHistoryDraft = $('command').value;
        state.commandHistoryIndex = Math.max(0, state.commandHistoryIndex - 1);
        $('command').value = state.commandHistory[state.commandHistoryIndex];
    }
    else {
        state.commandHistoryIndex = Math.min(state.commandHistory.length, state.commandHistoryIndex + 1);
        $('command').value = state.commandHistoryIndex === state.commandHistory.length ? state.commandHistoryDraft : state.commandHistory[state.commandHistoryIndex];
    }
    $('command').setSelectionRange($('command').value.length, $('command').value.length);
});
$('command-form').onsubmit = action(async (event) => {
    event.preventDefault();
    if (state.commandAbort && state.commandSessionID) {
        const input = $('command').value;
        $('command').value = '';
        try {
            await sendInteractiveTerminalBytes(input + '\r');
        }
        catch (error) {
            if (!$('command').value)
                $('command').value = input;
            throw error;
        }
        return;
    }
    if (state.commandAbort)
        return;
    const command = $('command').value.trim();
    if (!command)
        return;
    const restriction = commandWorkspaceRestriction();
    if (restriction) {
        renderCommandWorkspaceStatus();
        toast(restriction);
        return;
    }
    if (state.commandHistory.at(-1) !== command)
        state.commandHistory.push(command);
    if (state.commandHistory.length > 100)
        state.commandHistory.shift();
    state.commandHistoryIndex = state.commandHistory.length;
    state.commandHistoryDraft = '';
    $('command').value = '';
    const interactive = $('command-interactive').checked && commandIsSSH();
    const abort = new AbortController();
    state.commandAbort = abort;
    state.commandSessionID = '';
    $('command-run').disabled = true;
    $('command-stop').classList.remove('hidden');
    $('terminal-output').textContent += '\n\n❯ ' + command + '\n';
    let accepted = false;
    try {
        const response = await fetch('/api/command', { method: 'POST', signal: abort.signal, headers: { Authorization: 'Bearer ' + state.token, 'Content-Type': 'application/json' }, body: JSON.stringify({ command, cwd: state.commandCwd || '.', interactive }) });
        if (!response.ok)
            throw new Error((await response.json()).error);
        accepted = true;
        const reader = response.body.getReader();
        const decoder = new TextDecoder();
        let pending = '';
        while (true) {
            const { value, done } = await reader.read();
            if (done)
                break;
            pending += decoder.decode(value, { stream: true });
            let index;
            while ((index = pending.indexOf('\n')) >= 0) {
                const line = pending.slice(0, index);
                pending = pending.slice(index + 1);
                if (!line)
                    continue;
                const item = JSON.parse(line);
                if (item.type === 'session') {
                    state.commandSessionID = item.id;
                    renderCommandWorkspaceStatus();
                    $('terminal-output').textContent += t("\n[交互终端已就绪；Enter 发送，Tab 补全，Ctrl+C 中断]\n");
                }
                else if (item.type === 'cwd') {
                    state.commandCwd = item.cwd || '.';
                    renderCommandWorkspaceStatus();
                    $('terminal-output').textContent += t("\n[当前目录：{0}]\n", item.display || item.cwd || '.');
                }
                else if (item.type === 'output')
                    $('terminal-output').textContent += item.text;
                else if (item.type === 'exit')
                    $('terminal-output').textContent += t("\n[退出码 {0} · {1} ms] {2}\n", item.code, item.elapsedMS, item.error || '');
                if ($('terminal-output').textContent.length > 180000)
                    $('terminal-output').textContent = $('terminal-output').textContent.slice(-160000);
                $('terminal-output').scrollTop = $('terminal-output').scrollHeight;
            }
        }
    }
    catch (error) {
        if (error.name === 'AbortError')
            $('terminal-output').textContent += t("\n[已停止命令]\n");
        else {
            if (!accepted && !$('command').value)
                $('command').value = command;
            $('terminal-output').textContent += t('\n[命令错误] {0}\n', error.message);
            throw error;
        }
    }
    finally {
        state.commandAbort = null;
        state.commandSessionID = '';
        renderCommandWorkspaceStatus();
        $('command-stop').classList.add('hidden');
    }
}, { feedback: false }); // The command stream owns its lifecycle; later submits are PTY input.
$('command-stop').onclick = () => state.commandAbort?.abort();
$('login-dialog').addEventListener('cancel', (event) => event.preventDefault());
$('login-form').onsubmit = async (event) => { event.preventDefault(); state.token = $('access-token').value.trim(); try {
    await initialize();
    localStorage.setItem('aide-token', state.token);
    $('access-token').value = '';
    $('login-dialog').close();
    await finishStartup();
}
catch (error) {
    window.AideStartupProgress?.finish();
    $('login-error').textContent = error.message;
} };
/* ── 设置面板（FR-58~FR-60）：品牌 logo 入口；结构由 /settings-schema.json 数据驱动；
   设置值一律经 window.aideUI 的 JSON 文档管理。必须位于 initialize() 之外：
   未登录时 initialize() 会抛错返回，设置面板仍需可用。 ── */
const settingsPanel = { schema: null, rendered: false, trigger: null, refreshers: [], active: '', activeChild: '' };
async function loadSettingsSchema() {
    if (settingsPanel.schema)
        return settingsPanel.schema;
    if (!settingsPanel.schemaRequest)
        settingsPanel.schemaRequest = (async () => {
            const response = await fetch('/settings-schema.json', { cache: 'no-store' });
            if (!response.ok)
                throw new Error(t('设置面板定义加载失败'));
            settingsPanel.schema = await response.json();
            return settingsPanel.schema;
        })().finally(() => { settingsPanel.schemaRequest = null; });
    return settingsPanel.schemaRequest;
}
function renderSandboxModeControl(control) {
    const wrap = el('div', 'settings-control'), track = el('div', 'segmented');
    wrap.append(el('div', 'control-label', control.label));
    track.dataset.control = control.id;
    track.setAttribute('role', 'group');
    track.setAttribute('aria-label', control.label);
    let busy = false;
    const mode = () => state.config?.sandbox?.mode || state.config?.sandboxMode || 'workspace-write';
    const buttons = (control.options || []).map((option) => {
        const button = el('button', '', option.label);
        button.type = 'button';
        button.dataset.value = option.value;
        button.onclick = action(async () => {
            if (busy || option.value === mode())
                return;
            if (option.value === 'danger-full-access' && !confirm(t('完全访问会放开 AI 和命令面板的执行权限，确认切换？')))
                return;
            busy = true;
            apply();
            try {
                await api('/settings', { method: 'PUT', body: JSON.stringify({ sandboxMode: option.value, activeModel: state.config?.activeModel || '' }) });
                await refreshConfig();
            }
            finally {
                busy = false;
                apply();
            }
        });
        return button;
    });
    const apply = () => buttons.forEach((button) => { button.disabled = busy; button.setAttribute('aria-pressed', String(button.dataset.value === mode())); });
    track.append(...buttons);
    wrap.append(track);
    settingsPanel.refreshers.push({ apply });
    apply();
    return wrap;
}
function renderSegmentedControl(control) {
    if (control.id === 'sandboxMode')
        return renderSandboxModeControl(control);
    const wrap = el('div', 'settings-control');
    const head = el('div', 'control-label');
    const value = el('span', 'control-value');
    head.append(el('span', '', control.label), value);
    const track = el('div', 'segmented');
    track.setAttribute('data-control', control.id);
    if (control.palette || control.id === 'theme')
        track.dataset.palette = control.palette || window.aideUI?.get('palette') || 'blue';
    track.setAttribute('role', 'group');
    track.setAttribute('aria-label', control.label);
    const thumb = el('span', 'segmented-thumb');
    thumb.setAttribute('aria-hidden', 'true');
    const buttons = (control.options || []).map((option) => {
        const b = el('button', '', option.label);
        b.type = 'button';
        b.dataset.value = option.value;
        b.setAttribute('aria-pressed', 'false');
        return b;
    });
    const apply = () => {
        const current = window.aideUI ? window.aideUI.get(control.id) : (control.options[0] || {}).value;
        if (control.id === 'theme' && window.aideUI)
            track.dataset.palette = window.aideUI.get('palette') || 'blue';
        const rowActive = !control.palette || window.aideUI?.get('palette') === control.palette;
        const active = rowActive ? (buttons.find((b) => b.dataset.value === current) || buttons[0]) : null;
        buttons.forEach((b) => b.setAttribute('aria-pressed', b === active ? 'true' : 'false'));
        // 不在头部右侧重复显示当前选项文字：分段按钮 + 滑块已表达选中态，
        // 否则「跟随系统」会同时出现在头部右上与激活按钮上，造成重复且遮挡预览。
        value.textContent = '';
        thumb.style.width = (active ? active.offsetWidth : 0) + 'px';
        thumb.style.transform = 'translateX(' + (active ? active.offsetLeft : 0) + 'px)';
    };
    track.addEventListener('click', (event) => {
        const b = event.target.closest('button[data-value]');
        if (b && window.aideUI) {
            if (control.palette)
                window.aideUI.setAppearance(control.palette, b.dataset.value);
            else
                window.aideUI.set(control.id, b.dataset.value);
        }
    });
    if (window.aideUI) {
        const unsub = window.aideUI.subscribe(apply);
        window.addEventListener('resize', apply);
        settingsPanel.refreshers.push({ apply: apply, unsub: unsub });
    }
    track.append(thumb, ...buttons);
    wrap.append(head, track);
    requestAnimationFrame(apply);
    return wrap;
}
function renderCheckboxControl(control) {
    const row = el('label', 'settings-file-checkbox');
    const input = document.createElement('input');
    input.type = 'checkbox';
    input.dataset.control = control.id;
    const copy = el('span', 'settings-file-copy');
    copy.append(el('strong', '', t(control.label)), el('span', '', t(control.description || '')));
    const apply = () => { input.checked = fileRenderEnabled(control.id); };
    input.addEventListener('change', () => window.aideUI?.set(control.id, input.checked));
    const unsub = window.aideUI?.subscribe(apply);
    settingsPanel.refreshers.push({ apply, unsub });
    apply();
    row.append(input, copy);
    return row;
}
function renderComputerControlSettings() {
    const wrap = el('div', 'settings-control computer-control-settings');
    const cfg = state.config || {};
    const permissions = el('section', 'computer-permissions');
    const permissionTitle = el('strong', '', t('系统授权状态'));
    const permissionSummary = el('p', 'muted', t('正在查询 Aide 电脑控制与系统授权…'));
    const permissionList = el('div', 'computer-permission-list');
    const executionHint = el('small', 'muted', '');
    const refreshPermissions = el('button', 'quiet computer-permission-refresh', t('刷新授权状态'));
    refreshPermissions.type = 'button';
    const permissionHeading = el('div', 'computer-permission-heading');
    permissionHeading.append(permissionTitle, refreshPermissions);
    const permissionNames = { screenRecording: t('屏幕录制'), accessibility: t('辅助功能') };
    let permissionBusy = false;
    const showPermissions = (status) => {
        executionHint.textContent = status.virtualPointers === true && status.backgroundControl === true ? t('每个会话显示独立颜色的虚拟光标。支持后台操作的软件可同时工作，需要系统鼠标或键盘的操作会排队。') : t('当前控制服务未提供虚拟光标或后台操作能力。');
        permissionList.replaceChildren();
        const platform = status.platform || '';
        const items = status.permissions || (platform === 'macos' ? { screenRecording: { required: true, granted: status.screenRecording === true, supported: true }, accessibility: { required: true, granted: status.accessibility === true, supported: true } } : platform === 'windows' ? { screenRecording: { required: false, granted: true, supported: true }, accessibility: { required: false, granted: false, supported: false } } : platform === 'linux-x11' ? { screenRecording: { required: false, granted: true, supported: true }, accessibility: { required: false, granted: false, supported: false } } : {});
        const allGranted = platform === 'macos' && items.screenRecording?.granted === true && items.accessibility?.granted === true;
        permissionSummary.textContent = allGranted ? t('Aide 已获得所需的 macOS 权限，可以读取允许应用的界面。') : platform === 'macos' ? t('权限由 Aide 主程序向 macOS 申请。点击申请后会打开对应隐私设置；若列表没有 Aide，点“添加”并选择 ~/Applications/Aide.app，再启用权限。返回后刷新，必要时重启 Aide。') : platform === 'windows' ? t('Windows 使用当前桌面用户权限；屏幕捕获与输入操作无需单独授权。') : platform === 'linux-x11' ? t('Linux 当前通过 X11 会话运行；屏幕捕获和输入使用当前桌面会话权限。') : t('电脑控制服务已连接。');
        for (const key of ['screenRecording', 'accessibility']) {
            const item = items[key];
            if (!item)
                continue;
            const row = el('div', 'computer-permission-row');
            const info = el('div', 'computer-permission-info');
            const label = el('span', 'computer-permission-name', permissionNames[key]);
            const value = el('span', 'computer-permission-state', item.supported === false ? t('当前平台不适用') : item.granted ? t('已授权') : item.required ? t('未授权') : t('无需单独授权'));
            value.classList.toggle('is-granted', item.granted === true);
            value.classList.toggle('is-missing', item.required === true && item.granted !== true);
            info.append(label, value);
            row.append(info);
            if (platform === 'macos') {
                const route = key === 'screenRecording' ? 'screen-recording' : 'accessibility';
                const button = el('button', 'quiet computer-permission-action', item.granted ? t('查看设置') : t('授权{0}', permissionNames[key]));
                button.type = 'button';
                button.disabled = permissionBusy;
                button.classList.toggle('needs-permission', item.granted !== true);
                button.onclick = action(async () => {
                    if (permissionBusy)
                        return;
                    permissionBusy = true;
                    for (const item of permissions.querySelectorAll('button'))
                        item.disabled = true;
                    try {
                        const result = await api('/computer-control/permissions/' + route, { method: 'POST', body: '{}' });
                        permissionBusy = false;
                        await loadPermissions();
                        if (result[key] !== true)
                            permissionSummary.textContent = t('Aide 已发起{0}授权。若列表没有 Aide，点“添加”并选择 ~/Applications/Aide.app；开启权限后返回刷新。macOS 需要你手动确认。', permissionNames[key]);
                    }
                    catch (error) {
                        permissionSummary.textContent = t('权限请求失败：{0}', error.message);
                    }
                    finally {
                        permissionBusy = false;
                        for (const item of permissions.querySelectorAll('button'))
                            item.disabled = false;
                    }
                });
                row.append(button);
            }
            permissionList.append(row);
        }
    };
    const loadPermissions = async () => {
        if (permissionBusy)
            return;
        try {
            showPermissions(await api('/computer-control/status'));
        }
        catch (error) {
            const message = String(error.message || '');
            permissionSummary.textContent = message.startsWith('Aide 电脑控制服务不可用：') ? message : t('Aide 电脑控制服务不可用：{0}', message);
            permissionList.replaceChildren();
        }
    };
    refreshPermissions.onclick = action(loadPermissions);
    permissions.append(permissionHeading, permissionSummary, permissionList);
    void loadPermissions();
    const enabledRow = el('label', 'settings-file-checkbox'), enabled = document.createElement('input');
    enabled.type = 'checkbox';
    enabled.checked = cfg.computerControlEnabled === true;
    const enabledCopy = el('span', 'settings-file-copy');
    enabledCopy.append(el('strong', '', t('启用电脑控制')), el('span', '', t('允许 Aide 读取指定应用的界面；辅助审批可处理常规操作，手动模式下仍逐次确认。')));
    enabledRow.append(enabled, enabledCopy);
    const label = el('label', 'control-label', t('已记住的应用'));
    const apps = document.createElement('textarea');
    apps.id = 'computer-control-allowed-apps';
    apps.rows = 4;
    label.htmlFor = apps.id;
    apps.value = Array.isArray(cfg.computerControlAllowedApps) ? cfg.computerControlAllowedApps.join('\n') : '';
    apps.placeholder = t('每行一个应用名称，例如 TextEdit、Safari 或 notepad.exe');
    apps.setAttribute('aria-label', t('允许控制的应用，每行一个'));
    const hint = el('small', 'muted', t('Aide 会在首次访问目标应用时请求授权。这里列出已记住的应用，也可手动添加或移除；截图仅覆盖授权应用的窗口。'));
    const save = el('button', 'quiet', t('保存电脑控制设置'));
    save.type = 'button';
    let busy = false;
    const persist = async () => {
        if (busy)
            return;
        busy = true;
        save.disabled = enabled.disabled = true;
        try {
            const allowedApps = [...new Set(apps.value.split(/\r?\n/).map((value) => value.trim()).filter(Boolean))];
            await api('/settings', { method: 'PUT', body: JSON.stringify({ computerControlEnabled: enabled.checked, computerControlAllowedApps: allowedApps }) });
            await refreshConfig();
            toast(t('电脑控制设置已保存'));
        }
        catch (error) {
            toast(t('电脑控制设置保存失败：{0}', error.message));
        }
        finally {
            busy = false;
            save.disabled = enabled.disabled = false;
        }
    };
    save.onclick = action(persist);
    enabled.onchange = action(persist);
    wrap.append(permissions, enabledRow, executionHint, label, apps, hint, save);
    return wrap;
}
function renderKVCacheControl() {
    const wrap = el('div', 'settings-control execution-policy-form kv-cache-control');
    const intro = el('p', 'section-desc', t('实验性功能：以固定内存或固定磁盘总预算统一管理云端前缀缓存、llama.cpp 槽位 KV 与 vLLM / LMCache；同时启用真实 KV 引擎时共享该总预算。缓存失效只回退普通请求，不复用模型答案。'));
    const warning = el('p', 'section-desc', t('真实 KV 由推理引擎持有。修改容量、路径或适配器会清理上一代缓存；引擎需要按下方配置重启。TTL 管理 Aide 的 llama.cpp 条目，LMCache 内部回收由引擎执行；物理清理前须停止 vLLM。配置写入成功不代表已经发生缓存命中。'));
    const enabledRow = el('label', 'settings-file-checkbox'), enabled = document.createElement('input');
    enabled.type = 'checkbox';
    const enabledCopy = el('span', 'settings-file-copy');
    enabledCopy.append(el('strong', '', t('启用实验性 KV Cache 统一代理')), el('span', '', t('默认关闭；只有显式适配的模型连接才会改变请求或绑定本地引擎槽位。')));
    enabledRow.append(enabled, enabledCopy);
    const form = el('div', 'execution-policy-fields');
    const makeField = (label, input) => {
        const row = el('label', 'execution-policy-field');
        row.append(el('span', '', t(label)), input);
        input.setAttribute('aria-label', t(label));
        form.append(row);
        return input;
    };
    const backend = makeField('缓存存储', document.createElement('select'));
    for (const [value, label] of [['memory', '本地内存（固定上限）'], ['disk', '固定磁盘路径（固定上限）']]) {
        const option = el('option', '', t(label));
        option.value = value;
        backend.append(option);
    }
    const capacity = makeField('固定容量（MiB）', document.createElement('input'));
    capacity.type = 'number';
    capacity.min = '16';
    capacity.max = '1048576';
    capacity.step = '1';
    const diskPath = makeField('固定磁盘路径', document.createElement('input'));
    diskPath.type = 'text';
    diskPath.placeholder = t('必须是绝对路径；llama.cpp 与 Aide 需共享此目录');
    const ttl = makeField('缓存生命周期（分钟）', document.createElement('input'));
    ttl.type = 'number';
    ttl.min = '1';
    ttl.max = '43200';
    ttl.step = '1';
    const features = {};
    const featureRows = el('div', 'kv-cache-features');
    for (const [key, label] of [['cloudPrefix', '云端前缀缓存'], ['llamaCpp', 'llama.cpp 真实 KV'], ['vllm', 'vLLM / LMCache 真实 KV']]) {
        const row = el('label', 'settings-file-checkbox'), input = document.createElement('input');
        input.type = 'checkbox';
        row.append(input, el('span', '', t(label)));
        featureRows.append(row);
        features[key] = input;
    }
    const syncBackend = () => { diskPath.closest('.execution-policy-field').hidden = backend.value !== 'disk'; };
    backend.onchange = syncBackend;
    const status = el('p', 'section-desc', t('正在读取缓存状态…'));
    const stats = el('div', 'execution-policy-grid');
    const engine = el('div', 'kv-cache-engine');
    const buttons = el('div', 'execution-policy-actions');
    const save = el('button', '', t('保存固定缓存配置'));
    const clear = el('button', 'quiet', t('清空并释放缓存'));
    const refresh = el('button', 'quiet', t('刷新状态'));
    buttons.append(save, clear, refresh);
    wrap.append(intro, warning, enabledRow, form, featureRows, status, stats, engine, buttons);
    let busy = false;
    const setBusy = (value) => { busy = value; save.disabled = clear.disabled = refresh.disabled = value; };
    const fill = (result) => {
        const cfg = result.config || {}, data = result.stats || {};
        enabled.checked = cfg.enabled === true;
        backend.value = cfg.backend || 'memory';
        capacity.value = String(cfg.capacityMiB || 1024);
        diskPath.value = cfg.diskPath || '';
        ttl.value = String(cfg.ttlMinutes || 1440);
        for (const key of Object.keys(features))
            features[key].checked = cfg[key] === true;
        syncBackend();
        const used = Number(data.usedBytes || 0) / 1048576, total = Number(data.capacityBytes || 0) / 1048576;
        status.textContent = result.lastError || data.lastError || t('固定总预算 {0} MiB，已观测 {1} MiB；代次 {2}。', total.toFixed(1), used.toFixed(2), data.generation || 0);
        stats.replaceChildren();
        const cards = [
            ['缓存条目 / 活跃租用', `${data.entryCount || 0} / ${data.activeLeases || 0}`],
            ['KV 恢复 / 复用 Token', `${data.restores || 0} / ${data.restoredTokens || 0}`],
            ['上游 cached_tokens', String(data.cachedTokens || 0)],
            ['LRU 回收 / TTL 释放', `${data.evictions || 0} / ${data.expirations || 0}`],
            ['溢出回滚', String(data.overflowRollbacks || 0)],
        ];
        for (const [label, value] of cards) {
            const card = el('div', 'execution-policy-stat');
            card.append(el('strong', '', value), el('span', '', t(label)));
            stats.append(card);
        }
        engine.replaceChildren();
        if (result.engineRestartRequired)
            engine.append(el('p', 'section-desc', t('引擎启动配置已生成，重启后生效；Aide 不伪造运行中引擎的命中状态。')));
        if (Array.isArray(result.llamaLaunchArgs) && result.llamaLaunchArgs.length)
            engine.append(el('p', 'section-desc', t('llama.cpp 启动参数：{0}', result.llamaLaunchArgs.join(' '))));
        if (result.lmcacheConfigPath)
            engine.append(el('p', 'section-desc', t('vLLM / LMCache 配置：{0}', result.lmcacheConfigPath)));
        for (const note of result.notes || [])
            engine.append(el('small', 'muted', t(note)));
        if (state.config)
            state.config.kvCache = cfg;
    };
    const payload = () => ({
        enabled: enabled.checked, backend: backend.value, capacityMiB: Math.trunc(Number(capacity.value)),
        diskPath: backend.value === 'disk' ? diskPath.value.trim() : '', ttlMinutes: Math.trunc(Number(ttl.value)),
        cloudPrefix: features.cloudPrefix.checked, llamaCpp: features.llamaCpp.checked, vllm: features.vllm.checked,
    });
    const load = async () => { if (busy)
        return; setBusy(true); try {
        fill(await api('/kv-cache'));
    }
    catch (error) {
        status.textContent = t('读取 KV Cache 状态失败：{0}', error.message);
    }
    finally {
        setBusy(false);
    } };
    save.onclick = action(async () => {
        if (busy)
            return;
        const body = payload();
        if (!Number.isInteger(body.capacityMiB) || body.capacityMiB < 16 || body.capacityMiB > 1048576 || !Number.isInteger(body.ttlMinutes) || body.ttlMinutes < 1 || body.ttlMinutes > 43200) {
            status.textContent = t('请输入有效的固定容量和生命周期。');
            return;
        }
        setBusy(true);
        try {
            fill(await api('/kv-cache', { method: 'PUT', body: JSON.stringify(body) }));
            toast(t('KV Cache 固定配置已保存'));
        }
        catch (error) {
            status.textContent = t('KV Cache 配置保存失败：{0}', error.message);
        }
        finally {
            setBusy(false);
        }
    });
    clear.onclick = action(async () => {
        if (busy || !confirm(t('清空并释放全部 KV Cache？进行中的 llama.cpp 租用完成后才会清理；须先停止 vLLM，之后的请求将重新建立缓存。')))
            return;
        setBusy(true);
        try {
            fill(await api('/kv-cache', { method: 'DELETE' }));
            toast(t('KV Cache 已清空并释放'));
        }
        catch (error) {
            status.textContent = t('KV Cache 清理失败：{0}', error.message);
        }
        finally {
            setBusy(false);
        }
    });
    refresh.onclick = action(load);
    load();
    return wrap;
}
function renderAboutProject(control) {
    const card = el('article', 'about-project');
    const hero = el('header', 'about-identity');
    const mark = el('span', 'about-mark', 'a');
    mark.setAttribute('aria-hidden', 'true');
    const name = el('h4', 'about-name', 'aide.');
    const identity = el('div', 'about-title');
    identity.append(name, el('p', 'about-phase-name', t('研究、开发与生产力')));
    const version = el('div', 'about-version');
    const number = el('strong');
    const updateVersion = () => { number.textContent = state.config?.version ? 'v' + state.config.version : t('开发版本'); };
    settingsPanel.refreshers.push({ apply: updateVersion, onConfig: updateVersion });
    updateVersion();
    version.append(el('span', 'about-label', t('当前版本')), number);
    hero.append(mark, identity, version);
    function externalLink(label, url) {
        const link = el('a', 'about-link', label);
        link.href = url;
        link.target = '_blank';
        link.rel = 'noopener noreferrer';
        const arrow = el('span', 'about-link-arrow', '↗');
        arrow.setAttribute('aria-hidden', 'true');
        link.append(arrow);
        return link;
    }
    const repository = control.repository;
    const meta = el('dl', 'about-meta');
    const addFact = (label, value) => {
        const pair = el('div'), detail = el('dd');
        detail.append(value);
        pair.append(el('dt', 'about-label', label), detail);
        meta.append(pair);
    };
    addFact(t('版权'), document.createTextNode('© 2026 Skye Lan'));
    addFact(t('许可证'), externalLink('MIT', repository + '/blob/main/LICENSE'));
    const source = externalLink('skyelan1999/aide', repository);
    source.setAttribute('aria-label', t('在新标签页打开 aide 的 GitHub 仓库'));
    addFact(t('源代码'), source);
    card.append(hero, meta);
    const deps = el('section', 'about-deps');
    const heading = el('header', 'about-deps-heading');
    const depsTitle = el('h4', '', t('第三方开源软件'));
    depsTitle.id = 'about-deps-title';
    heading.append(depsTitle, externalLink(t('许可清单'), repository + '/tree/main/legal/third_party'));
    const depList = el('table', 'about-dep-list');
    depList.setAttribute('role', 'table');
    depList.setAttribute('aria-labelledby', depsTitle.id);
    const tableHead = depList.createTHead(), columns = tableHead.insertRow();
    tableHead.setAttribute('role', 'rowgroup');
    columns.setAttribute('role', 'row');
    for (const label of [t('组件'), t('版本'), t('许可证')]) {
        const column = el('th', '', label);
        column.scope = 'col';
        column.setAttribute('role', 'columnheader');
        columns.append(column);
    }
    const tableBody = depList.createTBody();
    tableBody.setAttribute('role', 'rowgroup');
    const dependencies = [
        { name: "draw.io / diagrams.net", ver: "31.5.2", license: "Apache-2.0", url: "https://github.com/jgraph/drawio", note: t("离线图表编辑") },
        { name: "Three.js", ver: "0.128.0", license: "MIT", url: "https://github.com/mrdoob/three.js", note: t("STL 3D 模型预览") },
        { name: "marked.js", ver: "12.0.2", license: "MIT", url: "https://github.com/markedjs/marked", note: t("Markdown 渲染") },
        { name: "mermaid.js", ver: "10.9.8", license: "MIT", url: "https://github.com/mermaid-js/mermaid", note: t("流程图渲染") },
    ];
    for (const d of dependencies) {
        const row = tableBody.insertRow();
        row.className = 'about-dep-row';
        row.setAttribute('role', 'row');
        const component = el('th', 'about-component-title');
        component.scope = 'row';
        component.setAttribute('role', 'rowheader');
        const description = el('div', 'about-component');
        description.append(externalLink(d.name, d.url), el('span', 'about-component-use', d.note));
        component.append(description);
        const version = el('td', 'about-component-version', d.ver), license = el('td', 'about-component-license', d.license);
        version.setAttribute('role', 'cell');
        license.setAttribute('role', 'cell');
        row.append(component, version, license);
    }
    deps.append(heading, depList);
    card.append(deps);
    return card;
}
function renderSoftwareUpdates() {
    const wrap = el('div', 'settings-control software-updates');
    const releaseIntro = t('上传经过校验的完整升级包到非活动槽，再由本机启动器安全切换。A/B 槽共用会话、设置和工作区数据；切换期间服务会短暂重启。');
    const intro = el('p', 'section-desc', releaseIntro);
    const modeNotice = el('p', 'section-desc');
    modeNotice.hidden = true;
    const top = el('div', 'settings-row');
    const check = el('button', 'primary', t('检查更新'));
    const status = el('div', 'software-update-status', t('点击检查官方 Release'));
    top.append(status, check);
    const detail = el('div', 'software-update-detail');
    const slots = el('div', 'software-update-slots');
    const slotsTitle = el('div', 'software-update-slots-title');
    const refreshSlots = el('button', 'quiet', t('刷新槽状态'));
    slotsTitle.append(el('h4', '', t('A/B 软件槽')), refreshSlots);
    const uploadRow = el('div', 'software-update-upload');
    const file = el('input');
    file.type = 'file';
    file.accept = '.zip,application/zip';
    file.setAttribute('aria-label', t('选择 aide 完整发行 ZIP 包或升级 ZIP 包'));
    const folder = el('input');
    folder.type = 'file';
    folder.multiple = true;
    folder.setAttribute('webkitdirectory', '');
    folder.setAttribute('directory', '');
    folder.setAttribute('aria-label', t('选择解压后的 aide 升级文件夹'));
    const upload = el('button', 'quiet', t('上传到非活动槽'));
    const slotStatus = el('small', 'software-update-slot-status', t('正在读取 A/B 槽状态…'));
    const progress = el('div', 'software-update-progress');
    const progressCaption = el('span', 'software-update-progress-caption');
    const progressTrack = el('div', 'software-update-progress-track');
    const progressFill = el('div', 'software-update-progress-fill');
    const progressValue = el('span', 'software-update-progress-value');
    let onlinePollRunning = false;
    let onlineInstallButton = null;
    progressTrack.append(progressFill);
    progress.append(progressCaption, progressTrack, progressValue);
    progress.hidden = true;
    const zipPicker = el('label', 'software-update-picker');
    zipPicker.append(el('span', '', t('选择完整发行包或升级 ZIP')), file);
    const folderPicker = el('label', 'software-update-picker');
    folderPicker.append(el('span', '', t('选择解压后的升级文件夹')), folder);
    const selection = el('small', 'software-update-selection', t('完整发行 ZIP 同时支持首次启动和应用内升级；macOS 自动解压后可直接选择解压文件夹。'));
    const packageHint = el('small', '', t('完整发行包同时包含各平台启动器与一个校验过的 Docker 镜像。可用同一 ZIP 首次启动，也可上传到非活动槽；宿主启动代理负责切换，数据卷共用。'));
    slotsTitle.hidden = true;
    slots.hidden = true;
    uploadRow.hidden = true;
    slotStatus.hidden = true;
    selection.hidden = true;
    uploadRow.append(zipPicker, folderPicker, upload);
    wrap.append(intro, modeNotice, top, detail, slotsTitle, slots, uploadRow, slotStatus, progress, selection, packageHint);
    function renderSwitchProgress(pending) {
        if (!pending) {
            progress.hidden = true;
            return;
        }
        progress.hidden = false;
        const percent = Math.max(0, Math.min(100, Number(pending.progress) || 0));
        progressFill.style.width = percent + '%';
        progressValue.textContent = percent + '%';
        progressCaption.textContent = pending.status === 'downloading' || pending.status === 'looking-up' || pending.status === 'verifying' || pending.status === 'staging'
            ? t('在线安装进度') : t('切换进度');
        const age = pending.createdAt ? Date.now() - Date.parse(pending.createdAt) : 0;
        if (pending.message)
            slotStatus.textContent = pending.message;
        else if (pending.status === 'requested' && age > 15000)
            slotStatus.textContent = t('切换请求已排队 {0} 秒，启动器尚未响应；请确认正在运行本机 start.command。', Math.floor(age / 1000));
        else
            slotStatus.textContent = t('已提交切换请求，等待宿主启动器…');
    }
    async function pollOnlineDownload() {
        if (onlinePollRunning)
            return;
        onlinePollRunning = true;
        const deadline = Date.now() + 60 * 60 * 1000;
        try {
            while (Date.now() < deadline) {
                await new Promise((resolve) => setTimeout(resolve, 1800));
                let latest;
                try {
                    latest = await api('/updates/slots');
                }
                catch (_) {
                    continue;
                }
                const download = latest.download;
                if (!download)
                    break;
                if (download.status !== 'complete' && download.status !== 'failed')
                    renderSwitchProgress(download);
                else {
                    slotStatus.textContent = download.message || t('在线安装已完成');
                    break;
                }
            }
            await loadSlots();
        }
        finally {
            onlinePollRunning = false;
        }
        if (onlineInstallButton)
            onlineInstallButton.disabled = false;
    }
    file.onchange = () => {
        if (file.files?.length) {
            folder.value = '';
            selection.textContent = t('已选择文件：{0}', file.files[0].name);
        }
    };
    const isMacFolderMetadata = (item) => {
        const relativePath = item.webkitRelativePath || item.name || '';
        const parts = relativePath.replaceAll('\\', '/').split('/');
        const name = parts[parts.length - 1] || '';
        return name === '.DS_Store' || name.startsWith('._') || parts.includes('__MACOSX');
    };
    const folderPackageSelection = () => {
        const groups = new Map();
        const files = (folder.files ? [...folder.files] : []).filter((item) => !isMacFolderMetadata(item));
        for (const item of files) {
            const relativePath = (item.webkitRelativePath || item.name || '').replaceAll('\\', '/');
            const parts = relativePath.split('/');
            const name = parts[parts.length - 1] || '';
            if (name !== 'manifest.json' && name !== 'SHA256SUMS' && !name.endsWith('-image.tar.gz'))
                continue;
            const parent = parts.slice(0, -1).join('/');
            if (!groups.has(parent))
                groups.set(parent, []);
            groups.get(parent).push(item);
        }
        const candidates = [...groups.values()].filter((items) => items.filter((item) => (item.webkitRelativePath || item.name || '').split('/').pop() === 'manifest.json').length === 1 &&
            items.filter((item) => (item.webkitRelativePath || item.name || '').split('/').pop() === 'SHA256SUMS').length === 1 &&
            items.filter((item) => (item.webkitRelativePath || item.name || '').split('/').pop().endsWith('-image.tar.gz')).length === 1);
        return { files: candidates.length === 1 ? candidates[0] : [], ignoredCount: files.length - (candidates.length === 1 ? 3 : 0) };
    };
    const folderPackageError = t('所选目录中未找到同一文件夹内的 manifest.json、SHA256SUMS 和 Docker 镜像归档。若 macOS 已自动解压，请选择完整发行包文件夹；可忽略其中的启动器和工作区文件。');
    folder.onchange = () => {
        if (folder.files?.length) {
            file.value = '';
            const selected = folderPackageSelection();
            selection.textContent = selected.files.length
                ? t('已在所选目录中定位升级包：3 个必需文件；忽略其他 {0} 个文件', selected.ignoredCount)
                : t('所选目录有 {0} 个文件，但未找到完整的应用内升级包', folder.files.length);
        }
    };
    async function loadSlots() {
        const result = await api('/updates/slots');
        const sourceMode = result.runtimeMode === 'source';
        modeNotice.hidden = !sourceMode;
        modeNotice.textContent = sourceMode ? t('当前由源代码启动；源码更新无需应用内升级。通过 git pull 更新代码，再运行 build 编译并启动。A/B 软件槽只适用于 Release 镜像。') : '';
        intro.textContent = sourceMode ? t('此处可检查公开 Release。当前由源代码启动，更新时运行 git pull，再运行 build 编译并启动。') : releaseIntro;
        packageHint.textContent = sourceMode ? t('源码启动无需应用内升级；Release 完整发行包同时包含首次启动运行文件和 A/B 升级所需镜像。') : t('完整发行包同时包含各平台启动器与一个校验过的 Docker 镜像。可用同一 ZIP 首次启动，也可上传到非活动槽；宿主启动代理负责切换，数据卷共用。');
        slotsTitle.hidden = sourceMode;
        slots.hidden = sourceMode;
        uploadRow.hidden = sourceMode;
        selection.hidden = sourceMode;
        slotStatus.hidden = sourceMode;
        slots.replaceChildren();
        for (const name of ['A', 'B']) {
            const slot = result.slots?.[name] || {};
            const card = el('article', 'software-update-slot' + (result.activeSlot === name ? ' active' : ''));
            const head = el('div', 'software-update-slot-head');
            const isActive = result.activeSlot === name;
            const hasPendingPackage = !isActive && Boolean(slot.packageId);
            head.append(el('strong', '', t('槽 {0}', name)), el('span', 'software-update-slot-badge', isActive ? t('正在运行') : hasPendingPackage ? t('待手动激活') : t('待机')));
            const slotHint = isActive
                ? (slot.imageId ? t('当前活动版本') : t('等待宿主启动器同步镜像信息'))
                : hasPendingPackage
                    ? t('升级包已校验并暂存；手动激活后导入镜像并重启工作台')
                    : slot.imageId ? t('此版本已安装，可手动切换') : t('未安装');
            card.append(head, el('div', 'software-update-slot-version', slot.version ? 'v' + slot.version : t('尚无软件包')), el('small', 'muted', slotHint));
            if (result.activeSlot !== name && (hasPendingPackage || slot.imageId)) {
                const switchButton = el('button', 'quiet', hasPendingPackage ? t('手动激活槽 {0}', name) : t('手动切换到槽 {0}', name));
                switchButton.onclick = action(async () => {
                    if (!confirm(t('手动激活槽 {0} 会导入该槽镜像并短暂重启 aide；用户数据卷保持共用。若新版本健康检查失败会自动回滚。继续？', name)))
                        return;
                    switchButton.disabled = true;
                    slotStatus.textContent = t('已提交切换请求，等待宿主启动器…');
                    await api('/updates/switch', { method: 'POST', body: JSON.stringify({ target: name }) });
                    const deadline = Date.now() + 180000;
                    while (Date.now() < deadline) {
                        await new Promise((resolve) => setTimeout(resolve, 2500));
                        try {
                            const latest = await api('/updates/slots');
                            if (!latest.pending) {
                                slotStatus.textContent = latest.lastMessage || t('切换已完成');
                                await loadSlots();
                                return;
                            }
                            renderSwitchProgress(latest.pending);
                        }
                        catch (_) { /* app is restarting; continue polling */ }
                    }
                    slotStatus.textContent = t('仍在等待切换结果。服务重新就绪后可刷新槽状态。');
                    switchButton.disabled = false;
                });
                card.append(switchButton);
            }
            slots.append(card);
        }
        if (result.pending)
            renderSwitchProgress(result.pending);
        else if (result.download && result.download.status !== 'complete' && result.download.status !== 'failed') {
            renderSwitchProgress(result.download);
            pollOnlineDownload();
        }
        else {
            progress.hidden = true;
            if (result.download?.status === 'failed')
                slotStatus.textContent = result.download.message || t('在线安装失败');
            else
                slotStatus.textContent = result.lastMessage || t('A/B 槽状态已同步');
        }
    }
    refreshSlots.onclick = action(loadSlots);
    upload.onclick = action(async () => {
        const zipFiles = file.files ? [...file.files] : [];
        const selectedFolderPackage = folderPackageSelection();
        const folderFiles = selectedFolderPackage.files;
        if (zipFiles.length && folderFiles.length) {
            toast(t('请只选择 ZIP 包或升级文件夹中的一种'));
            return;
        }
        if (!zipFiles.length && !folderFiles.length) {
            slotStatus.textContent = folder.files?.length ? folderPackageError : t('请先选择升级 ZIP 包或文件夹');
            return;
        }
        if (zipFiles.length && !/-(update-linux|full-linux)-(arm64|amd64)\.zip$/i.test(zipFiles[0].name)) {
            slotStatus.textContent = t('所选 ZIP 不含可用于 A/B 升级的完整镜像。请选择 aide 完整发行包或应用内升级 ZIP；轻量启动器 ZIP 不含镜像。');
            return;
        }
        upload.disabled = true;
        slotStatus.textContent = t('正在上传并校验升级包…');
        try {
            const form = new FormData();
            if (zipFiles.length) {
                form.append('package', zipFiles[0]);
            }
            else {
                const paths = [];
                for (const item of folderFiles) {
                    paths.push(item.webkitRelativePath || item.name);
                    form.append('files', item, item.name);
                }
                form.append('paths', JSON.stringify(paths));
            }
            progress.hidden = false;
            progressFill.style.width = '0%';
            progressValue.textContent = '0%';
            progressCaption.textContent = t('正在上传发行包');
            const response = await uploadWithProgress('/api/updates/packages', form, (loaded, total, speed, statusText) => {
                const percent = total > 0 ? Math.min(95, Math.round(loaded / total * 95)) : 0;
                progressFill.style.width = percent + '%';
                progressValue.textContent = percent + '%';
                progressCaption.textContent = total > 0
                    ? t('{0} · {1} / {2} · {3}/s', statusText, formatTransferBytes(loaded), formatTransferBytes(total), formatTransferBytes(speed))
                    : statusText;
            });
            if (!response.ok)
                throw new Error(t(response.data.error) || t('升级包上传失败'));
            progressFill.style.width = '100%';
            progressValue.textContent = '100%';
            progressCaption.textContent = t('校验完成，正在暂存');
            file.value = '';
            folder.value = '';
            selection.textContent = t('完整发行 ZIP 同时支持首次启动和应用内升级；macOS 自动解压后可直接选择解压文件夹。');
            slotStatus.textContent = t('升级包已安装到槽 {0}', response.data.targetSlot);
            await loadSlots();
        }
        catch (error) {
            slotStatus.textContent = t('升级包校验失败：{0}', error.message);
            throw error;
        }
        finally {
            upload.disabled = false;
        }
    });
    action(loadSlots)();
    check.onclick = action(async () => {
        check.disabled = true;
        status.textContent = t('正在检查…');
        detail.replaceChildren();
        try {
            const result = await api('/updates');
            status.textContent = result.updateAvailable
                ? t('发现新版本：{0}（当前 {1}）', 'v' + result.latestVersion, 'v' + (result.currentVersion || 'dev'))
                : result.currentAhead
                    ? t('当前版本 {0} 比公开 Release 更新', 'v' + result.currentVersion)
                    : t('当前已是最新版本：{0}', 'v' + (result.currentVersion || 'dev'));
            const header = el('div', 'software-update-release');
            const link = el('a', '', t('查看 Release 页面'));
            link.href = result.releaseURL;
            link.target = '_blank';
            link.rel = 'noopener noreferrer';
            header.append(link);
            if (result.publishedAt)
                header.append(el('span', 'muted', new Date(result.publishedAt).toLocaleString()));
            detail.append(header);
            const notes = el('div', 'software-update-notes');
            notes.innerHTML = renderMarkdown(result.releaseNotes || t('此 Release 没有版本说明。'), false);
            detail.append(notes);
            const updateAssets = el('div', 'software-update-assets');
            const launcherAssets = el('div', 'software-update-assets');
            for (const asset of result.assets || []) {
                const platform = asset.name.match(/-(macos-arm64|windows-arm64|ubuntu-arm64)\.zip$/)?.[1] || asset.name;
                const labels = { 'macos-arm64': 'macOS · Apple Silicon', 'windows-arm64': 'Windows · ARM64', 'ubuntu-arm64': 'Ubuntu · ARM64' };
                const bundleMatch = asset.name.match(/-update-linux-(arm64|amd64)\.zip$/);
                const fullBundleMatch = asset.name.match(/-full-linux-(arm64|amd64)\.zip$/);
                const label = fullBundleMatch ? t('完整运行与升级包 · Linux {0}', fullBundleMatch[1]) : bundleMatch ? t('应用内升级包 · Linux {0}', bundleMatch[1]) : t(labels[platform] || asset.name);
                const a = el('a', 'quiet software-update-download', label);
                a.href = asset.url;
                a.target = '_blank';
                a.rel = 'noopener noreferrer';
                a.download = '';
                (bundleMatch || fullBundleMatch ? updateAssets : launcherAssets).append(a);
            }
            if (result.runtimeMode === 'source') {
                detail.append(el('p', 'muted', t('源码启动无需下载应用内升级包；更新源码后按开发流程重新启动即可。')));
            }
            else if (updateAssets.children.length) {
                detail.append(el('h4', '', t('完整运行与升级包（同一文件用于首次启动和 A/B 升级）')), updateAssets);
            }
            else {
                detail.append(el('p', 'muted', t('该 Release 没有完整运行与升级包。轻量启动器 ZIP 只用于联网安装，不能上传到 A/B 槽。')));
            }
            if (launcherAssets.children.length) {
                detail.append(el('h4', '', t('启动器下载（全新安装）')), launcherAssets);
            }
            if (result.runtimeMode === 'release-image' && result.onlineReleases?.length) {
                const onlineRow = el('div', 'software-update-online');
                const releasePicker = el('select');
                releasePicker.setAttribute('aria-label', t('选择在线安装版本'));
                for (const release of result.onlineReleases) {
                    const option = el('option', '', `${release.name || release.tag} · ${release.assetName}`);
                    option.value = release.tag;
                    releasePicker.append(option);
                }
                const onlineButton = el('button', 'primary', t('在线安装到非活动槽'));
                onlineInstallButton = onlineButton;
                onlineButton.onclick = action(async () => {
                    const selected = result.onlineReleases.find((release) => release.tag === releasePicker.value);
                    if (!selected)
                        return;
                    if (!confirm(t('将从官方 Release 下载 {0} 并校验后暂存到非活动槽；完成后仍需手动激活。允许选择同版本或较低版本，继续？', selected.name || selected.tag)))
                        return;
                    onlineButton.disabled = true;
                    slotStatus.textContent = t('正在请求在线安装…');
                    progress.hidden = false;
                    progressFill.style.width = '0%';
                    progressValue.textContent = '0%';
                    progressCaption.textContent = t('等待开始官方 Release 下载');
                    try {
                        const response = await api('/updates/online', { method: 'POST', body: JSON.stringify({ tag: selected.tag }) });
                        slotStatus.textContent = t('已提交在线安装，正在下载 {0}', selected.name || selected.tag);
                        pollOnlineDownload();
                    }
                    catch (error) {
                        slotStatus.textContent = t('在线安装失败：{0}', error.message);
                        onlineButton.disabled = false;
                        throw error;
                    }
                });
                onlineRow.append(releasePicker, onlineButton);
                detail.append(el('h4', '', t('在线安装 Release（无需先下载到本机）')), onlineRow);
            }
        }
        catch (error) {
            status.textContent = t('检查更新失败：{0}', error.message);
        }
        finally {
            check.disabled = false;
        }
    });
    return wrap;
}
function renderLanguageControl() {
    const wrap = el('div', 'settings-control language-control');
    wrap.append(el('span', '', t('界面语言')));
    const group = el('div', 'language-buttons');
    group.setAttribute('role', 'group');
    group.setAttribute('aria-label', t('界面语言'));
    for (const [value, name] of [['zh-CN', '中文'], ['en', 'English']]) {
        const button = el('button', '', name);
        button.type = 'button';
        button.dataset.languageButton = value;
        button.setAttribute('aria-pressed', String(window.aideI18n.language() === value));
        button.onclick = () => window.aideUI.set('language', value);
        group.append(button);
    }
    wrap.append(group, el('small', '', t('仅切换界面语言，不翻译聊天、文件或模型回答。')));
    return wrap;
}
function renderPermissionManager() {
    const wrap = el('div', 'settings-control permission-panel');
    const tools = [
        ['run_shell', t('执行 shell 命令'), t('沙箱内自动执行（60s 超时、受限环境），危险命令自动拦截')],
        ['write_file', t('写入文件'), t('生成修改提案，需你手动批准后才落盘')],
        ['list_files', t('列目录'), t('列出工作目录内容，结果返回给模型')],
        ['read_file', t('读文件'), t('读取文件内容返回给模型')],
        ['search_text', t('关键字搜索'), t('工作区文件正则关键字搜索')],
        ['semantic_search', t('语义搜索'), t('本地 TF-IDF 语义检索文件片段')],
        ['web_search', t('网页搜索'), t('DuckDuckGo 在线搜索当前信息')],
        ['spawn_subagent', t('子代理'), t('派生独立子会话处理子任务')],
        ['change_impact', t('需求变更影响分析'), t('只读检索本会话的影响分类、来源与复核记录')],
        ['workflow_inputs', t('阶段输入与来源'), t('分页读取已验收前置成果与工具回执')],
        ['task_acceptance', t('目标与验收'), t('读取当前目标的验收条件及历史用户复核')],
        ['project_knowledge', t('项目知识与决策'), t('读取项目记录，或提议待用户确认的新记录')],
        ['read_memory', t('读记忆'), t('读取持久化记忆文件')],
        ['write_memory', t('写记忆'), t('追加持久化记忆')],
        ['create_diagram', t('建图表'), t('创建 draw.io 图表文件')],
        ['office_create', t('生成 Office 文档'), t('生成 DOCX、XLSX 或 PPTX 文件')],
        ['office_document_search', t('检索 Office 文档'), t('检索已授权文档的原文或片段')],
        ['office_document_read', t('读取 Office 文档'), t('分页读取段落、单元格或幻灯片文本')],
        ['office_document_edit', t('修改 Office 文档'), t('按文件版本和原文校验后保存修改')],
        ['office_comments', t('读取 DOCX 批注'), t('读取内嵌批注及其锚定原文')],
        ['office_comment_edit', t('按批注修改 DOCX'), t('匹配批注锚点和原文后保存修改')],
    ];
    const disabled = new Set(state.config && state.config.disabledTools ? state.config.disabledTools : []);
    for (const [tool, label, desc] of tools) {
        const row = el('div', 'perm-row');
        const head = el('div', 'perm-head');
        const code = el('code', 'perm-tool', tool);
        const toggle = el('input');
        toggle.type = 'checkbox';
        toggle.checked = !disabled.has(tool);
        toggle.title = t('取消勾选即禁用该工具');
        toggle.onchange = action(async () => {
            const set = new Set(state.config && state.config.disabledTools ? state.config.disabledTools : []);
            if (toggle.checked)
                set.delete(tool);
            else
                set.add(tool);
            await api('/settings', { method: 'PUT', body: JSON.stringify({ disabledTools: Array.from(set), activeModel: state.config ? state.config.activeModel : '' }) });
            await refreshConfig();
            toast(t('工具权限已更新'));
        });
        head.append(code, toggle, el('span', 'perm-badge', label));
        row.append(head, el('p', 'perm-desc', desc));
        wrap.append(row);
    }
    wrap.append(el('p', 'section-desc', t('取消勾选后模型将看不到该工具，即使调用也会被拒绝。破坏性命令仍会被自动拦截。')));
    return wrap;
}
// 通用 number 渲染器：label + <input type=number> + 可选单位/描述；防抖 PUT /settings 自动保存
function renderNumberControl(control) {
    const wrap = el('div', 'settings-control number-control');
    const head = el('div', 'control-label');
    head.append(el('span', '', control.label));
    if (control.unit)
        head.append(el('span', 'control-value', control.unit));
    const input = el('input', 'number-input');
    input.type = 'number';
    if (control.min != null)
        input.min = control.min;
    if (control.max != null)
        input.max = control.max;
    if (control.step != null)
        input.step = control.step;
    if (control.placeholder != null)
        input.placeholder = control.placeholder;
    input.setAttribute('aria-label', control.label);
    const fallback = parseInt(control.placeholder, 10);
    const defaults = Number.isFinite(fallback) ? fallback : 60;
    const current = state.config && Number.isFinite(Number(state.config[control.id])) ? Number(state.config[control.id]) : defaults;
    input.value = current;
    let timer = null;
    const clampValue = (raw) => {
        let n = Number(raw);
        if (!Number.isFinite(n))
            n = defaults;
        if (control.min != null && n < control.min)
            n = control.min;
        if (control.max != null && n > control.max)
            n = control.max;
        const step = Number(control.step);
        if (control.step != null && Number.isFinite(step) && step !== 0)
            n = Math.round(n / step) * step;
        return n;
    };
    const scheduleSave = () => {
        clearTimeout(timer);
        timer = setTimeout(action(async () => {
            const text = input.value.trim();
            let value;
            if (text === '') {
                value = defaults;
                input.value = value;
                toast(t('已恢复默认值 {0}', value));
            }
            else {
                const clamped = clampValue(text);
                if (clamped !== Number(text))
                    input.value = clamped;
                value = clamped;
            }
            await api('/settings', { method: 'PUT', body: JSON.stringify({ [control.id]: value, activeModel: state.config ? state.config.activeModel : '' }) });
            await refreshConfig();
            toast(t('已保存'));
        }), 600);
    };
    input.addEventListener('input', scheduleSave);
    input.addEventListener('change', scheduleSave);
    wrap.append(head, input);
    if (control.description)
        wrap.append(el('small', '', control.description));
    return wrap;
}
// Execution policy is an authenticated, server-persisted document. Edits are
// drafts until Save succeeds; running tasks keep their recorded snapshot.
function renderExecutionPolicy() {
    const wrap = el('div', 'settings-control');
    const status = el('p', 'section-desc', t('正在加载执行策略…'));
    const form = el('div', 'execution-policy-form');
    const buttons = el('div', 'execution-policy-actions');
    const save = el('button', '', t('保存策略'));
    const reset = el('button', '', t('恢复默认'));
    const download = el('button', '', t('导出 JSON'));
    const upload = el('button', '', t('导入 JSON'));
    const file = el('input');
    file.type = 'file';
    file.accept = '.json,application/json';
    file.hidden = true;
    let defaults = null, inputs = {}, busy = false;
    const fields = [
        ['chatBudgetSec', '聊天执行预算（秒）', 30, 7200],
        ['workflowBudgetSec', '工作流执行预算（秒）', 30, 7200],
        ['toolMaxRounds', '工具调用最大轮次', 1, 200],
        ['completionReviews', '收尾检查次数（0 为关闭）', 0, 10],
        ['researchCorrections', '资料调查纠正次数（0 为关闭）', 0, 10],
        ['agentInstruction', '自主执行提示词'],
        ['researchInstruction', '资料调查提示词'],
        ['completionInstruction', '收尾检查提示词']
    ];
    const draft = () => {
        const p = { version: 1 };
        for (const [key, , min] of fields) {
            const input = inputs[key];
            if (min != null) {
                if (!input.checkValidity() || input.value.trim() === '')
                    throw new Error(t('请检查数值范围'));
                p[key] = Number(input.value);
            }
            else
                p[key] = input.value;
        }
        return p;
    };
    const fill = (p) => {
        form.replaceChildren();
        inputs = {};
        for (const [key, label, min, max] of fields) {
            const row = el('label', 'execution-policy-field');
            row.append(el('span', '', t(label)));
            const input = el(min == null ? 'textarea' : 'input');
            if (min != null) {
                input.type = 'number';
                input.min = min;
                input.max = max;
                input.step = 1;
                input.required = true;
            }
            else {
                input.rows = 5;
                input.maxLength = 12000;
            }
            input.setAttribute('aria-label', t(label));
            input.value = p[key] ?? '';
            input.oninput = () => { status.textContent = t('尚未保存'); };
            inputs[key] = input;
            row.append(input);
            form.append(row);
        }
    };
    const disabled = (value) => { busy = value; for (const b of [save, reset, download, upload])
        b.disabled = value; };
    save.onclick = action(async () => {
        if (busy)
            return;
        const p = draft();
        disabled(true);
        try {
            const result = await api('/execution-policy', { method: 'PUT', body: JSON.stringify(p) });
            fill(result.policy);
            status.textContent = t('已保存，新任务生效；运行任务保留原策略，续跑仅刷新本段预算。');
        }
        finally {
            disabled(false);
        }
    });
    reset.onclick = () => { if (!defaults || busy)
        return; fill(defaults); status.textContent = t('默认策略已载入，点击保存后生效。'); };
    download.onclick = action(async () => {
        const blob = new Blob([JSON.stringify(draft(), null, 2) + '\n'], { type: 'application/json' });
        const url = URL.createObjectURL(blob);
        const a = el('a');
        a.href = url;
        a.download = 'execution-policy.json';
        a.click();
        setTimeout(() => URL.revokeObjectURL(url), 1000);
    });
    upload.onclick = () => { if (!busy)
        file.click(); };
    file.onchange = action(async () => {
        const selected = file.files?.[0];
        if (!selected)
            return;
        try {
            if (selected.size > 128 * 1024)
                throw new Error(t('策略文件不得超过 128 KiB'));
            const p = JSON.parse(await selected.text());
            const keys = ['version', ...fields.map((f) => f[0])];
            if (!p || p.version !== 1 || Object.keys(p).some((k) => !keys.includes(k)) || keys.some((k) => !(k in p)))
                throw new Error(t('策略格式无效'));
            for (const [key, , min, max] of fields) {
                if (min != null ? (!Number.isInteger(p[key]) || p[key] < min || p[key] > max) : (typeof p[key] !== 'string' || [...p[key]].length > 12000))
                    throw new Error(t('策略格式无效'));
            }
            fill(p);
            status.textContent = t('策略已导入，点击保存后生效。');
        }
        finally {
            file.value = '';
        }
    });
    disabled(true);
    buttons.append(save, reset, download, upload, file);
    wrap.append(el('p', 'section-desc', t('配置自主推进、资料调查和收尾规则。人工等待不计入执行预算；策略不授予工具权限。')), status, form, buttons);
    api('/execution-policy').then((result) => {
        defaults = result.defaults;
        fill(result.policy);
        disabled(false);
        status.textContent = result.warning ? t('配置读取异常，当前显示默认策略：{0}', result.warning) : t('修改后保存，新任务直接生效，无需重启。');
    }).catch((error) => { status.textContent = String(error.message || error); });
    return wrap;
}
function renderKnowledgeIndexPolicy() {
    const host = el('div', 'execution-policy-form'), status = el('p', 'section-desc', t('正在加载…')), fields = el('div');
    host.append(el('p', 'section-desc', t('按当前工作区保存本地索引预算与优先相对路径；不扩大来源权限，不代表全库已索引。')), status, fields);
    let snapshot = null, busy = false;
    const inputs = {};
    for (const [key, label, min, max] of [['fileBudget', '文件预算', 50, 4000], ['directoryBudget', '目录预算', 20, 1000], ['depthBudget', '目录深度', 1, 12]]) {
        const row = el('label', 'execution-policy-field'), input = el('input');
        input.type = 'number';
        input.min = min;
        input.max = max;
        input.step = 1;
        input.setAttribute('aria-label', t(label));
        row.append(el('span', '', t(label)), input);
        fields.append(row);
        inputs[key] = input;
    }
    const serviceRow = el('label', 'execution-policy-field'), service = el('select');
    service.setAttribute('aria-label', t('代码语言服务'));
    for (const [value, title] of [['', 'AST 名称候选'], ['go-types', 'Go 类型绑定（已索引快照）']]) {
        const option = el('option', '', t(title));
        option.value = value;
        service.append(option);
    }
    serviceRow.append(el('span', '', t('代码语言服务')), service);
    fields.append(serviceRow, el('p', 'section-desc', t('可选 Go 服务只检查已索引包，不运行项目代码或下载依赖；类型错误、接口动态调用仍保留未确认。')));
    const indexPathEditor = (labelText, kind) => {
        const wrap = el('section', 'index-path-editor'), heading = el('h3', '', t(labelText)), row = el('div', 'index-path-controls'), source = el('select'), pathInput = el('input'), browse = el('button', 'quiet', t('浏览目录')), add = el('button', 'quiet', t('添加路径')), items = el('div', 'index-path-items'), help = el('p', 'section-desc');
        source.setAttribute('aria-label', t('索引来源'));
        const sources = [{ id: 'workspace', name: t('工作区') }, ...(state.sources || []).map((s) => ({ id: s.id, name: s.name || s.id }))];
        for (const item of sources) {
            const o = el('option', '', item.name);
            o.value = item.id;
            source.append(o);
        }
        pathInput.type = 'text';
        pathInput.autocomplete = 'off';
        pathInput.spellcheck = false;
        pathInput.placeholder = t('相对路径，例如 src 或 docs/guide.md');
        pathInput.setAttribute('aria-label', t('索引相对路径'));
        browse.type = 'button';
        add.type = 'button';
        row.append(source, pathInput, browse, add);
        wrap.append(heading, row, items, help);
        let values = {};
        const render = () => {
            items.replaceChildren();
            const ids = Object.keys(values).sort();
            if (!ids.some((id) => values[id]?.length)) {
                items.append(el('span', 'muted', t(kind === 'scope' ? '未限定范围：按来源默认扫描' : '未设置优先路径')));
                return;
            }
            for (const id of ids) {
                for (const value of values[id] || []) {
                    const chip = el('span', 'index-path-chip'), text = el('span', '', (sources.find((s) => s.id === id)?.name || id) + ' · ' + value), remove = el('button', '', '×');
                    remove.type = 'button';
                    remove.setAttribute('aria-label', t('移除索引路径 {0}', value));
                    remove.onclick = () => { values[id] = values[id].filter((x) => x !== value); if (!values[id].length)
                        delete values[id]; render(); };
                    chip.append(text, remove);
                    items.append(chip);
                }
            }
        };
        const setValues = (data) => { values = {}; for (const [id, paths] of Object.entries(data || {})) {
            if (!sources.some((s) => s.id === id) && ![...source.options].some((o) => o.value === id)) {
                const o = el('option', '', id + ' · ' + t('来源未登记'));
                o.value = id;
                source.append(o);
            }
            if (Array.isArray(paths) && paths.length)
                values[id] = [...new Set(paths)];
        } render(); };
        const addPath = () => {
            const raw = pathInput.value.trim().replace(/\\/g, '/');
            if (!raw || raw.startsWith('/') || /^[a-z]:/i.test(raw) || raw.split('/').some((x) => x === '..' || x === '.' || !x)) {
                status.textContent = t('请输入来源内的安全相对路径');
                return;
            }
            const normalized = raw.split('/').join('/');
            values[source.value] = values[source.value] || [];
            if (!values[source.value].includes(normalized))
                values[source.value].push(normalized);
            pathInput.value = '';
            status.textContent = '';
            render();
        };
        add.onclick = addPath;
        pathInput.onkeydown = (event) => { if (event.key === 'Enter') {
            event.preventDefault();
            addPath();
        } };
        browse.onclick = () => {
            const id = source.value, root = id === 'workspace' ? 'workspace' : '';
            wsState.browse = { field: '', dir: '.', root, workspace: root === 'workspace', remote: false, source: root ? '' : id, indexMode: true, indexTarget: pathInput };
            $('ws-browse-dialog').showModal();
            action(loadBrowseDir)();
        };
        help.textContent = t(kind === 'scope' ? '范围留空表示按来源默认扫描；添加一个或多个目录后仅索引所选目录及其子目录。' : '优先路径在单批预算内先扫描；目录与文件都可添加。优先路径必须在已设置的范围中。');
        return { element: wrap, setValues, toObject: () => Object.fromEntries(Object.entries(values).filter(([, paths]) => paths.length).map(([id, paths]) => [id, [...new Set(paths)].sort()])) };
    };
    const priorityEditor = indexPathEditor('优先索引路径', 'priority'), scopeEditor = indexPathEditor('索引目录范围', 'scope');
    fields.append(priorityEditor.element, scopeEditor.element);
    fields.append(el('p', 'section-desc', t('优先扫描会先检查目标目录，再继续普通目录；索引范围只限制知识索引，不改变文件查看或 AI 文件访问权限。')));
    const actions = el('div', 'execution-policy-actions'), save = el('button', '', t('保存配置')), reload = el('button', '', t('重新加载'));
    actions.append(save, reload);
    host.append(actions);
    const disable = (v) => { busy = v; [...Object.values(inputs), ...host.querySelectorAll('.index-path-editor select,.index-path-editor input,.index-path-editor button'), service, save, reload].forEach((e) => e.disabled = v); };
    const fill = (data) => { snapshot = data; service.value = data.policy.languageService || ''; for (const key in inputs)
        inputs[key].value = data.policy[key]; priorityEditor.setValues(data.policy.priorityPaths); scopeEditor.setValues(data.policy.scopePaths); status.textContent = data.warning || t('保存后下次星图同步生效。'); };
    const load = async () => { disable(true); try {
        fill(await api('/knowledge-map/index-policy'));
    }
    catch (e) {
        status.textContent = e.message;
    }
    finally {
        disable(false);
    } };
    save.onclick = async () => { if (busy || !snapshot)
        return; disable(true); try {
        const policy = { version: 1, languageService: service.value, priorityPaths: priorityEditor.toObject(), scopePaths: scopeEditor.toObject() };
        for (const key in inputs) {
            if (!inputs[key].checkValidity())
                throw Error(t('索引预算超出允许范围'));
            policy[key] = Number(inputs[key].value);
        }
        fill(await api('/knowledge-map/index-policy', { method: 'PUT', body: JSON.stringify({ policy, workspaceId: snapshot.workspaceId, revision: snapshot.revision }) }));
    }
    catch (e) {
        status.textContent = e.message;
    }
    finally {
        disable(false);
    } };
    reload.onclick = load;
    load();
    return host;
}
function renderKnowledgeEmbeddingPolicy() {
    const host = el('div', 'execution-policy-form'), status = el('p', 'section-desc', t('正在加载…')), form = el('div'), inputs = {};
    host.append(el('p', 'section-desc', t('默认使用本地关键词检索。启用后，仅在文档 RAG 查询时将查询与已授权候选片段发送到此提供商；可能产生费用。原文搜索始终本地。')), status, form);
    for (const [key, label, type] of [['enabled', '启用向量混合检索', 'checkbox'], ['baseURL', 'Embedding API 地址', 'url'], ['model', 'Embedding 模型', 'text'], ['vectorWeight', '向量融合权重', 'number'], ['apiKey', 'Embedding API 密钥', 'password'], ['clearKey', '清除已保存的向量密钥', 'checkbox']]) {
        const row = el('label', 'execution-policy-field'), input = el('input');
        input.type = type;
        input.setAttribute('aria-label', t(label));
        if (key === 'vectorWeight') {
            input.min = '0';
            input.max = '1';
            input.step = '.05';
            input.required = true;
        }
        if (key === 'baseURL')
            input.placeholder = 'https://api.example.com/v1';
        if (key === 'apiKey') {
            input.autocomplete = 'new-password';
            input.spellcheck = false;
        }
        row.append(el('span', '', t(label)), input);
        form.append(row);
        inputs[key] = input;
    }
    const keyState = el('p', 'section-desc');
    form.append(keyState, el('p', 'section-desc', t('权重 0 仅使用关键词；1 仅使用向量排名。服务失败时回退关键词并显示诊断。密钥保存在保险库，不会读回浏览器。')));
    const buttons = el('div', 'execution-policy-actions'), save = el('button', '', t('保存配置')), reload = el('button', '', t('重新加载'));
    buttons.append(save, reload);
    host.append(buttons);
    let snapshot = null, busy = false;
    const disable = (value) => { busy = value; [...Object.values(inputs), save, reload].forEach((input) => input.disabled = value); };
    const fill = (data) => { snapshot = data; for (const key of ['enabled', 'baseURL', 'model', 'vectorWeight']) {
        if (key === 'enabled')
            inputs[key].checked = !!data.policy[key];
        else
            inputs[key].value = data.policy[key];
    } inputs.apiKey.value = ''; inputs.clearKey.checked = false; keyState.textContent = t(data.hasKey ? '密钥已保存；留空保持原密钥。' : '未保存密钥；支持无需密钥的本机提供商。'); status.textContent = t('配置按当前工作区保存，下一次检索生效。'); };
    const load = async () => { disable(true); try {
        fill(await api('/knowledge-map/embedding-policy'));
    }
    catch (error) {
        status.textContent = error.message;
    }
    finally {
        disable(false);
    } };
    save.onclick = async () => {
        if (busy || !snapshot)
            return;
        try {
            if (!inputs.vectorWeight.checkValidity() || !inputs.baseURL.checkValidity())
                throw Error(t('请检查地址和 0–1 范围内的融合权重。'));
            if (inputs.enabled.checked && (!inputs.baseURL.value.trim() || !inputs.model.value.trim()))
                throw Error(t('启用向量检索需要地址和模型名称。'));
            if (inputs.apiKey.value && inputs.clearKey.checked)
                throw Error(t('不能同时保存和清除密钥。'));
            disable(true);
            const policy = { enabled: inputs.enabled.checked, baseURL: inputs.baseURL.value.trim(), model: inputs.model.value.trim(), vectorWeight: Number(inputs.vectorWeight.value), generation: snapshot.policy.generation };
            fill(await api('/knowledge-map/embedding-policy', { method: 'PUT', body: JSON.stringify({ policy, workspaceId: snapshot.workspaceId, revision: snapshot.revision, apiKey: inputs.apiKey.value, clearKey: inputs.clearKey.checked }) }));
        }
        catch (error) {
            status.textContent = error.message;
        }
        finally {
            disable(false);
        }
    };
    reload.onclick = load;
    load();
    return host;
}
function renderManagedWorktrees() {
    const wrap = el('div', 'settings-control');
    wrap.append(el('h4', '', t('任务工作树')), el('p', 'section-desc', t('从固定 Git 提交创建隔离目录，不复制未提交修改。切换工作区后新任务绑定该工作树；归档保留全部文件。')));
    const status = el('p', 'section-desc'), list = el('div');
    const name = el('input');
    name.placeholder = 'task-name';
    name.setAttribute('aria-label', t('工作树名称'));
    const ref = el('input');
    ref.value = 'HEAD';
    ref.setAttribute('aria-label', t('起始 Git 版本'));
    const create = el('button', '', t('创建工作树')), refresh = el('button', '', t('刷新'));
    let workspaceId = '', busy = false;
    const load = async () => {
        const result = await api('/worktrees');
        workspaceId = result.workspaceId;
        create.disabled = !result.supported || busy;
        list.replaceChildren();
        for (const entry of result.worktrees) {
            const card = el('div', 'execution-policy-field');
            card.append(el('strong', '', entry.name + ' · ' + entry.state), el('code', '', entry.workspacePath), el('small', '', entry.baseCommit));
            if (entry.error)
                card.append(el('p', 'section-desc', entry.error));
            if (entry.state === 'ready') {
                const select = el('button', '', t('切换到此工作树'));
                select.onclick = action(async () => { await loadWorkspaceConfig(); wsState.config.workspace.mode = 'local'; wsState.config.workspace.path = entry.workspacePath; openWorkspaceSheet(); toast(t('工作树路径已填入，保存后切换。')); });
                const archive = el('button', '', t('归档并保留文件'));
                archive.onclick = action(async () => { archive.disabled = true; try {
                    await api('/worktrees/' + encodeURIComponent(entry.id) + '/archive', { method: 'POST', body: '{}' });
                    await load();
                }
                finally {
                    archive.disabled = false;
                } });
                card.append(select, archive);
            }
            list.append(card);
        }
        status.textContent = result.supported ? t('仅在当前本地 Git 工作区内创建；有 checkout 过滤器时需人工处理。') : t('SSH 工作区暂不支持托管工作树。');
    };
    create.onclick = action(async () => {
        if (busy)
            return;
        busy = true;
        create.disabled = true;
        try {
            await api('/worktrees', { method: 'POST', body: JSON.stringify({ name: name.value.trim(), ref: ref.value.trim(), workspaceId }) });
            await load();
        }
        finally {
            busy = false;
            create.disabled = false;
        }
    });
    refresh.onclick = action(load);
    wrap.append(status, name, ref, create, refresh, list);
    load().catch((error) => { status.textContent = String(error.message || error); create.disabled = true; });
    return wrap;
}
// Layer editors save validated documents through authenticated APIs.
function renderHarnessConfig() {
    const wrap = el('div', 'settings-control');
    wrap.append(el('p', 'section-desc', t('配置 Skills、子代理和 Hooks。全局与工作区数组按整组覆盖；保存仅影响新任务。Hooks 使用现有命令审批和沙箱。')));
    for (const workspace of [false, true]) {
        wrap.append(renderConfigDocument('/harness-config' + (workspace ? '/workspace' : ''), workspace ? '当前工作区扩展配置' : '全局扩展配置', 'config', 'effectiveConfig', workspace));
    }
    return wrap;
}
function renderConfigDocument(endpoint, title, storedKey, effectiveKey, workspace) {
    const wrap = el('div', 'execution-policy-form');
    const status = el('p', 'section-desc', t('正在加载…'));
    const input = el('textarea');
    input.rows = 12;
    input.spellcheck = false;
    input.setAttribute('aria-label', t(title));
    const effective = el('pre', 'section-desc');
    effective.style.whiteSpace = 'pre-wrap';
    const details = el('details');
    details.append(el('summary', '', t('查看合并后的配置')), effective);
    const buttons = el('div', 'execution-policy-actions');
    const save = el('button', '', t('保存配置')), reload = el('button', '', t('重新加载')), clear = el('button', '', t('清除覆盖'));
    const exportButton = el('button', '', t('导出 JSON'));
    let workspaceId = '', busy = true;
    const disable = (value) => { busy = value; [save, reload, clear, exportButton].forEach((b) => b.disabled = value); input.disabled = value; };
    const fill = (result) => {
        workspaceId = result.workspaceId || '';
        input.value = JSON.stringify(result[storedKey], null, 2);
        effective.textContent = JSON.stringify(result[effectiveKey], null, 2);
        status.textContent = result.warning || t('保存后新任务生效；运行任务保留原策略，续跑仅刷新本段预算。');
    };
    const target = () => endpoint + (workspace ? '?workspaceId=' + encodeURIComponent(workspaceId) : '');
    const draft = () => { const value = JSON.parse(input.value); if (!value || Array.isArray(value) || typeof value !== 'object')
        throw new Error(t('配置必须是 JSON 对象')); if (new Blob([input.value]).size > 128 * 1024)
        throw new Error(t('配置不得超过 128 KiB')); return value; };
    save.onclick = action(async () => { if (busy)
        return; const value = draft(); disable(true); try {
        fill(await api(target(), { method: 'PUT', body: JSON.stringify(value) }));
    }
    finally {
        disable(false);
    } });
    const load = async () => { disable(true); try {
        fill(await api(endpoint));
    }
    finally {
        disable(false);
    } };
    reload.onclick = action(load);
    clear.onclick = action(async () => { if (busy)
        return; disable(true); try {
        await api(target(), { method: 'DELETE' });
        fill(await api(endpoint));
    }
    finally {
        disable(false);
    } });
    exportButton.onclick = action(async () => { const url = URL.createObjectURL(new Blob([JSON.stringify(draft(), null, 2)], { type: 'application/json' })); const link = el('a'); link.href = url; link.download = title + '.json'; link.click(); setTimeout(() => URL.revokeObjectURL(url), 1000); });
    input.oninput = () => { status.textContent = t('尚未保存'); };
    buttons.append(save, reload, exportButton);
    if (workspace || storedKey === 'config')
        buttons.append(clear);
    wrap.append(el('h4', '', t(title)), status, input, buttons, details);
    disable(true);
    load().catch((error) => { status.textContent = String(error.message || error); save.disabled = true; clear.disabled = true; });
    return wrap;
}
function renderMarkdownHistoryControl() {
    const row = el('div', 'settings-control');
    const label = el('label', 'settings-file-checkbox');
    const check = document.createElement('input');
    check.type = 'checkbox';
    check.disabled = true;
    const copy = el('span', 'settings-file-copy');
    copy.append(el('strong', '', t('Markdown 历史版本追踪')), el('span', '', t('服务端插件状态；所有会话共享。直接修改原文，保存时去重，并追踪引用资源。')));
    label.append(check, copy);
    row.append(label);
    api('/plugins').then((data) => { const plugin = (data.plugins || []).find((p) => p.id === 'markdown-history'); if (!plugin) {
        copy.append(el('small', '', t('需要安装 Markdown 历史版本插件。')));
        return;
    } check.checked = plugin.enabled; check.disabled = false; check.onchange = async () => { check.disabled = true; try {
        await api('/plugins/markdown-history', { method: 'PUT', body: JSON.stringify({ enabled: check.checked }) });
    }
    catch (e) {
        check.checked = !check.checked;
        toast(e.message);
    }
    finally {
        check.disabled = false;
    } }; }).catch((e) => copy.append(el('small', '', e.message)));
    return row;
}
function renderModelConnectionsControl(control) {
    const wrap = el('div', 'settings-control');
    const button = el('button', 'quiet', t('管理模型连接…'));
    button.type = 'button';
    button.onclick = () => { closeSettingsSheet(); openSettings(); };
    wrap.append(el('p', 'section-desc', t('管理提供商、API 密钥和可用模型。')), button);
    return wrap;
}
const controlRenderers = { keybindings: () => { const onCleanup = (unsub) => settingsPanel.refreshers.push({ apply: () => { }, unsub }), wrap = window.AideKeybindings.render({ t, onCleanup }); wrap.append(window.AideDesktopCapture.render({ t, onCleanup })); return wrap; }, 'computer-control': renderComputerControlSettings, 'model-connections': renderModelConnectionsControl, 'recovery-storage': () => window.AideRecoveryManager.render({ t, error: (e) => toast(e.message || String(e)), isActive: () => $('settings-sheet').classList.contains('open') }),
    "knowledge-index-policy": renderKnowledgeIndexPolicy,
    "knowledge-embedding-policy": renderKnowledgeEmbeddingPolicy,
    "capabilities": () => window.aideCapabilities.render({ api, t, blocked: () => lockScreen.locked || !state.token, active: () => settingsPanel.active === 'accessibility' && settingsPanel.activeChild === 'interface-tests' && $('settings-sheet').classList.contains('open') }),
    "markdown-history": renderMarkdownHistoryControl,
    'workbench-background': () => window.AideBackground.renderSettings({ t }), checkbox: renderCheckboxControl, 'managed-worktrees': renderManagedWorktrees, 'harness-config': renderHarnessConfig, 'workspace-policy': () => renderConfigDocument('/execution-policy/workspace', '当前工作区执行策略覆盖', 'overrides', 'effectivePolicy', true), 'execution-policy': renderExecutionPolicy, 'kv-cache': renderKVCacheControl, language: renderLanguageControl, 'about-project': renderAboutProject, 'software-updates': renderSoftwareUpdates, segmented: renderSegmentedControl, 'profiles-manager': renderProfilesManager, 'token-stats': renderTokenStats, 'active-usage': () => window.AideUsageAnalytics.renderActive({ t }), 'network-usage': () => window.AideUsageAnalytics.renderNetwork({ api, t }), 'storage-usage': () => window.AideUsageAnalytics.renderStorage({ api, t }), 'conversation-insights': () => window.AideConversationInsights.render({ api, t }), 'sessions-manage': renderSessionsManage, 'permission-manager': renderPermissionManager, number: renderNumberControl, 'system-logs': renderSystemLogsControl, 'virtual-avatars': () => window.renderVirtualAvatarSettings() };
function renderSystemLogsControl() {
    const wrap = el('div', 'settings-control system-logs-control');
    const toolbar = el('div', 'system-logs-toolbar');
    const filter = el('select');
    filter.setAttribute('aria-label', t('日志级别'));
    [['all', '全部级别'], ['debug', 'DEBUG'], ['info', 'INFO'], ['warn', 'WARN'], ['error', 'ERROR']].forEach(([value, label]) => {
        const option = el('option', '', t(label));
        option.value = value;
        filter.append(option);
    });
    const refresh = el('button', 'quiet', t('刷新'));
    const download = el('button', 'primary', t('下载日志'));
    const crashDiagnostics = el('button', 'quiet', t('崩溃与异常诊断'));
    if (typeof window.AideCrash?.open === 'function') {
        crashDiagnostics.type = 'button';
        crashDiagnostics.onclick = () => window.AideCrash.open();
        toolbar.append(filter, refresh, download, crashDiagnostics);
    }
    else
        toolbar.append(filter, refresh, download);
    const range = el('div', 'system-logs-range');
    const startField = el('label', 'system-logs-date-field');
    const startLabel = el('span', '', t('开始日期时间'));
    const startInput = el('input');
    startInput.type = 'datetime-local';
    startInput.setAttribute('aria-label', t('开始日期时间'));
    startField.append(startLabel, startInput);
    const endField = el('label', 'system-logs-date-field');
    const endLabel = el('span', '', t('截至日期时间'));
    const endInput = el('input');
    endInput.type = 'datetime-local';
    endInput.setAttribute('aria-label', t('截至日期时间'));
    endField.append(endLabel, endInput);
    range.append(startField, endField);
    const status = el('small', 'system-logs-status', t('正在加载日志…'));
    const list = el('div', 'system-logs-list');
    wrap.append(toolbar, range, status, list);
    let loading = false;
    const query = (limit) => {
        const params = new URLSearchParams({ level: filter.value, limit: String(limit) });
        const start = startInput.value ? new Date(startInput.value) : null;
        const end = endInput.value ? new Date(endInput.value) : null;
        if (start && end && start.getTime() > end.getTime())
            return null;
        if (start)
            params.set('start', start.toISOString());
        if (end)
            params.set('end', end.toISOString());
        return params;
    };
    const load = async () => {
        if (loading)
            return;
        const params = query(500);
        if (!params) {
            status.textContent = t('开始日期时间不能晚于截至日期时间');
            return;
        }
        loading = true;
        refresh.disabled = true;
        try {
            const data = await api('/system-logs?' + params.toString());
            list.replaceChildren();
            for (const entry of data.entries || []) {
                const row = el('article', 'system-log-entry level-' + entry.level);
                const meta = el('div', 'system-log-meta');
                meta.append(el('time', '', new Date(entry.time).toLocaleString()), el('span', 'system-log-level', entry.level.toUpperCase()));
                row.append(meta, el('pre', 'system-log-message', entry.message));
                list.append(row);
            }
            status.textContent = data.count ? t('显示 {0} 条日志（最多保留 {1} 条）', data.count, data.capacity) : t('当前筛选下没有日志');
        }
        catch (error) {
            status.textContent = t('日志加载失败：{0}', error.message);
        }
        finally {
            loading = false;
            refresh.disabled = false;
        }
    };
    refresh.onclick = action(load);
    filter.onchange = () => action(load)();
    startInput.onchange = () => action(load)();
    endInput.onchange = () => action(load)();
    download.onclick = action(async () => {
        const params = query(5000);
        if (!params) {
            status.textContent = t('开始日期时间不能晚于截至日期时间');
            return;
        }
        params.set('download', '1');
        const response = await fetch('/api/system-logs?' + params.toString(), { headers: { Authorization: 'Bearer ' + state.token } });
        if (!response.ok)
            throw new Error(t('日志下载失败'));
        const blob = await response.blob();
        const url = URL.createObjectURL(blob);
        const anchor = el('a');
        anchor.href = url;
        anchor.download = 'aide-system-logs.jsonl';
        document.body.append(anchor);
        anchor.click();
        anchor.remove();
        setTimeout(() => URL.revokeObjectURL(url), 1000);
        toast(t('日志已下载'));
    });
    action(load)();
    return wrap;
}
// 设置面板「会话与数据」：归档会话列表（恢复/删除）+ 全部导出按钮
function renderSessionsManage() {
    const wrap = el('div', 'settings-control sessions-manage');
    const head = el('div', 'sessions-manage-head');
    const exportBtn = el('button', 'primary', t("全部导出"));
    exportBtn.title = t("导出全部会话数据为 JSON 文件（含归档）");
    exportBtn.onclick = action(async () => {
        const res = await fetch('/api/export', { headers: { 'Authorization': 'Bearer ' + state.token } });
        if (!res.ok)
            throw new Error(t("导出失败"));
        const blob = await res.blob();
        const url = URL.createObjectURL(blob);
        const a = document.createElement('a');
        a.href = url;
        const cd = res.headers.get('Content-Disposition') || '';
        const m = cd.match(/filename="([^"]+)"/);
        a.download = m ? m[1] : 'aide-sessions.json';
        a.click();
        setTimeout(() => URL.revokeObjectURL(url), 5000);
        toast(t("已导出全部会话数据"));
    });
    const refresh = el('button', 'quiet', t("刷新"));
    refresh.onclick = action(renderArchivedList);
    const delAll = el('button', 'danger-outline', t("全部删除"));
    delAll.title = t("永久删除全部归档会话");
    delAll.onclick = action(async () => {
        const items = await api('/sessions?archived=1');
        const count = items.length;
        if (count === 0) {
            toast(t("没有已归档会话"));
            return;
        }
        if (!confirm(t("将永久删除全部 {0} 个归档会话，此操作不可恢复，是否继续？", count)))
            return;
        const res = await api('/sessions/archived/all', { method: 'DELETE' });
        if (res.failed > 0) {
            toast(t("已删除 {0} 个，{1} 个失败", res.deleted, res.failed));
        }
        else {
            toast(t("已删除全部 {0} 个归档会话", res.deleted));
        }
        await renderArchivedList();
        await loadSessions();
    });
    head.append(exportBtn, refresh, delAll);
    const list = el('div', 'archived-list');
    async function renderArchivedList() {
        const items = await api('/sessions?archived=1');
        list.replaceChildren();
        if (!items.length) {
            list.append(el('p', 'muted', t("没有已归档会话。")));
            delAll.disabled = true;
            delAll.style.opacity = '0.4';
            delAll.style.cursor = 'not-allowed';
            return;
        }
        else {
            delAll.disabled = false;
            delAll.style.opacity = '';
            delAll.style.cursor = '';
        }
        for (const it of items) {
            const row = el('div', 'archived-item');
            const label = el('span', 'archived-title', it.title);
            label.title = it.title;
            const restore = el('button', 'quiet', t("恢复"));
            restore.onclick = action(async () => { await api(`/sessions/${it.id}`, { method: 'PATCH', body: JSON.stringify({ archived: false }) }); await renderArchivedList(); await loadSessions(); });
            const del = el('button', 'quiet danger-text', t("删除"));
            del.onclick = action(async () => {
                if (!confirm(t("确定删除这个会话？此操作不可撤销。")))
                    return;
                await api(`/sessions/${it.id}`, { method: 'DELETE' });
                await renderArchivedList();
                await loadSessions();
                if (state.session?.id === it.id) {
                    clearTimeout(state.poll);
                    closeStream();
                    composerOutputRate?.reset();
                    state.session = null;
                    state.sessionJSON = '';
                    renderSession();
                }
            });
            row.append(label, restore, del);
            list.append(row);
        }
    }
    wrap.append(head, list);
    renderArchivedList();
    return wrap;
}
function renderControlsInto(host, controls, description) {
    if (description)
        host.append(el('p', 'section-desc', description));
    for (const control of controls || []) {
        if (control.advanced) {
            const details = el('details', 'settings-advanced'), summary = el('summary', '', control.label), body = el('div', 'settings-advanced-body');
            details.append(summary, body);
            let initialized = false;
            details.addEventListener('toggle', () => { if (details.open && !initialized) {
                initialized = true;
                renderControlsInto(body, [{ ...control, advanced: false }]);
                requestAnimationFrame(() => settingsPanel.refreshers.forEach((r) => r.apply()));
            } });
            host.append(details);
            continue;
        }
        let node;
        try {
            const renderer = controlRenderers[control && control.type];
            if (!renderer) {
                node = el('div', 'settings-control control-unsupported', t('暂不支持的设置项（type={0}）', (control && control.type) || 'unknown'));
            }
            else {
                node = renderer(control);
            }
        }
        catch (e) {
            console.warn('render control failed', control && control.id, e);
            node = el('div', 'settings-control control-error', t('该设置项渲染失败（{0}）', (control && (control.id || control.type)) || '?'));
        }
        host.append(node);
    }
}
function cleanupSettingsRefreshers() {
    // 关闭或重渲染时都退订，避免隐藏的设置页继续监听外观和窗口变化。
    for (const r of settingsPanel.refreshers) {
        try {
            if (r.unsub)
                r.unsub();
        }
        catch (_) { }
        window.removeEventListener('resize', r.apply);
    }
    settingsPanel.refreshers = [];
}
// A single optical system: 24px geometry, rounded joins and balanced negative space.
const settingsIconPaths = {
    general: 'M21 4h-7M10 4H3M21 12h-9M8 12H3M21 20h-5M12 20H3M14 2v4M8 10v4M16 18v4',
    files: 'M3 7a2 2 0 0 1 2-2h4l2 3h8a2 2 0 0 1 2 2v7a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V7Z',
    ai: 'M12 3 19 6v5c0 4.4-2.7 7.6-7 9-4.3-1.4-7-4.6-7-9V6l7-3ZM9 12l2 2 4-4',
    assistant: 'M12 2a3 3 0 0 0-3 3v7a3 3 0 0 0 6 0V5a3 3 0 0 0-3-3ZM5 10v2a7 7 0 0 0 14 0v-2M12 19v3M8 22h8',
    communication: 'M21 15a2 2 0 0 1-2 2H7l-4 4V5a2 2 0 0 1 2-2h14a2 2 0 0 1 2 2v10ZM8 11h.01M12 11h.01M16 11h.01',
    data: 'M20 6c0 1.66-3.58 3-8 3S4 7.66 4 6s3.58-3 8-3 8 1.34 8 3ZM4 6v6c0 1.66 3.58 3 8 3s8-1.34 8-3V6M4 12v6c0 1.66 3.58 3 8 3s8-1.34 8-3v-6',
    system: 'M4 5a2 2 0 0 1 2-2h12a2 2 0 0 1 2 2v10a2 2 0 0 1-2 2H6a2 2 0 0 1-2-2V5ZM8 21h8M12 17v4',
    'data-analysis': 'M3 20h18M5 20v-5M12 20V10M19 20V4'
};
function settingsGroupIcon(id) {
    const ns = 'http://www.w3.org/2000/svg';
    const icon = document.createElementNS(ns, 'svg');
    icon.setAttribute('class', 'settings-nav-icon');
    icon.setAttribute('fill', 'none');
    icon.setAttribute('stroke', 'currentColor');
    icon.setAttribute('stroke-width', '1.45');
    icon.setAttribute('stroke-linejoin', 'round');
    icon.setAttribute('stroke-linecap', 'round');
    icon.setAttribute('viewBox', '0 0 24 24');
    icon.setAttribute('aria-hidden', 'true');
    icon.setAttribute('focusable', 'false');
    const path = document.createElementNS(ns, 'path');
    path.setAttribute('d', settingsIconPaths[id] || settingsIconPaths.general);
    icon.append(path);
    return icon;
}
function keepSettingsButtonInView(button) {
    const list = button?.parentElement;
    if (!list || !button)
        return;
    const item = button.getBoundingClientRect(), bounds = list.getBoundingClientRect();
    if (item.left < bounds.left)
        list.scrollLeft += item.left - bounds.left;
    else if (item.right > bounds.right)
        list.scrollLeft += item.right - bounds.right;
    if (item.top < bounds.top)
        list.scrollTop += item.top - bounds.top;
    else if (item.bottom > bounds.bottom)
        list.scrollTop += item.bottom - bounds.bottom;
}
function renderSettingsSheet() {
    const nav = $('settings-nav');
    const content = $('settings-content');
    cleanupSettingsRefreshers();
    nav.replaceChildren();
    content.replaceChildren();
    for (const save of settingsAutosaves)
        save.cleanup();
    const schema = window.aideI18n ? window.aideI18n.schema(settingsPanel.schema || {}) : (settingsPanel.schema || {});
    const model = window.AideSettingsNavigation.build(schema);
    const page = window.AideSettingsNavigation.resolve(model, settingsPanel.active, settingsPanel.activeChild);
    if (!page)
        return;
    settingsPanel.active = page.sectionId;
    settingsPanel.activeChild = page.childId;
    const group = model.groups.find((group) => group.pages.some((item) => item.id === page.id));
    const select = (target, source) => {
        if (target.id === page.id) {
            if (source === 'search')
                sub.querySelector('.active')?.focus({ preventScroll: true });
            return;
        }
        const oldMarker = sub.querySelector('.settings-tab-indicator');
        const before = oldMarker?.getBoundingClientRect();
        const subScroll = sub.scrollLeft;
        const navScroll = { left: navList.scrollLeft, top: navList.scrollTop };
        settingsPanel.active = target.sectionId;
        settingsPanel.activeChild = target.childId;
        renderSettingsSheet();
        content.scrollTop = 0;
        const nextList = nav.querySelector('.settings-nav-list');
        nextList.scrollLeft = navScroll.left;
        nextList.scrollTop = navScroll.top;
        const sameGroup = group.pages.some((item) => item.id === target.id);
        const nextTabs = content.querySelector('.settings-subnav');
        if (sameGroup)
            nextTabs.scrollLeft = subScroll;
        const activeTab = nextTabs.querySelector('.active');
        const activeGroup = nextList.querySelector('.active');
        const focusTarget = source === 'tab' ? activeTab : activeGroup;
        focusTarget?.focus({ preventScroll: true });
        keepSettingsButtonInView(activeTab);
        keepSettingsButtonInView(activeGroup);
        const direction = sameGroup && group.pages.indexOf(target) < group.pages.indexOf(page) ? -1 : 1;
        window.aideExperience?.revealContent(content.querySelector('.settings-page-body'), direction);
        if (sameGroup && before)
            window.aideExperience?.moveSettingsIndicator(activeTab.querySelector('.settings-tab-indicator'), before);
    };
    const search = el('input', 'settings-nav-search');
    search.type = 'search';
    search.placeholder = t('搜索设置');
    search.setAttribute('aria-label', t('搜索设置'));
    search.value = settingsPanel.search || '';
    const navList = el('div', 'settings-nav-list');
    nav.append(search, navList);
    const renderNavList = () => {
        navList.replaceChildren();
        const query = search.value.trim();
        settingsPanel.search = query;
        if (query) {
            const matches = window.AideSettingsNavigation.search(model, query);
            if (!matches.length) {
                navList.append(el('p', 'settings-nav-empty', t('没有匹配的设置项')));
                return;
            }
            for (const match of matches) {
                const button = el('button', 'settings-nav-item settings-nav-result' + (match.page.id === page.id ? ' active' : ''));
                button.type = 'button';
                button.append(el('span', '', match.page.title), el('small', '', match.group.title));
                button.setAttribute('aria-current', match.page.id === page.id ? 'page' : 'false');
                button.onclick = () => select(match.page, 'search');
                navList.append(button);
            }
            return;
        }
        for (const item of model.groups) {
            const button = el('button', 'settings-nav-item' + (item.id === group.id ? ' active' : ''));
            button.append(settingsGroupIcon(item.id), el('span', 'settings-nav-label', item.title));
            button.type = 'button';
            button.setAttribute('aria-current', item.id === group.id ? 'page' : 'false');
            button.onclick = () => { const remembered = settingsPanel.groupPages?.[item.id]; select(item.pages.find((page) => page.id === remembered) || item.pages[0], 'group'); };
            navList.append(button);
        }
    };
    search.addEventListener('input', renderNavList);
    search.addEventListener('keydown', (event) => {
        if (event.key === 'Escape' && search.value) {
            event.preventDefault();
            event.stopPropagation();
            search.value = '';
            renderNavList();
        }
        else if (event.key === 'ArrowDown' || (event.key === 'Enter' && search.value.trim() && !event.isComposing)) {
            const first = navList.querySelector('button');
            if (first) {
                event.preventDefault();
                if (event.key === 'Enter')
                    first.click();
                else
                    first.focus();
            }
        }
    });
    navList.addEventListener('keydown', (event) => {
        if (!search.value.trim() || event.isComposing)
            return;
        const buttons = Array.from(navList.querySelectorAll('button'));
        const index = buttons.indexOf(document.activeElement);
        if (index < 0)
            return;
        if (event.key === 'Escape') {
            event.preventDefault();
            event.stopPropagation();
            search.value = '';
            renderNavList();
            search.focus();
        }
        else if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
            event.preventDefault();
            if (event.key === 'ArrowUp' && index === 0)
                search.focus();
            else
                buttons[Math.min(buttons.length - 1, index + (event.key === 'ArrowDown' ? 1 : -1))].focus();
        }
    });
    renderNavList();
    (settingsPanel.groupPages ||= {})[group.id] = page.id;
    const heading = el('div', 'settings-page-heading');
    heading.append(el('h3', 'settings-page-title', group.title));
    content.append(heading);
    const sub = el('div', 'settings-subnav');
    sub.setAttribute('role', 'tablist');
    sub.setAttribute('aria-label', group.title);
    for (const item of group.pages) {
        const active = item.id === page.id;
        const button = el('button', 'settings-subnav-item' + (active ? ' active' : '') + (item.id === 'danger' ? ' danger-text' : ''), item.title);
        button.type = 'button';
        button.id = 'settings-tab-' + item.id;
        button.setAttribute('role', 'tab');
        button.setAttribute('aria-controls', 'settings-current-page');
        button.setAttribute('aria-selected', String(active));
        button.tabIndex = active ? 0 : -1;
        if (active) {
            const marker = el('span', 'settings-tab-indicator');
            marker.setAttribute('aria-hidden', 'true');
            button.append(marker);
        }
        button.onclick = () => select(item, 'tab');
        sub.append(button);
    }
    sub.addEventListener('keydown', (event) => {
        if (event.altKey || event.ctrlKey || event.metaKey || event.shiftKey)
            return;
        const index = group.pages.indexOf(page), count = group.pages.length;
        let next;
        switch (event.key) {
            case 'ArrowLeft':
                next = (index + count - 1) % count;
                break;
            case 'ArrowRight':
                next = (index + 1) % count;
                break;
            case 'Home':
                next = 0;
                break;
            case 'End':
                next = count - 1;
                break;
            default: return;
        }
        event.preventDefault();
        select(group.pages[next], 'tab');
    });
    content.append(sub);
    const body = el('section', 'settings-page-body');
    body.id = 'settings-current-page';
    body.tabIndex = 0;
    body.setAttribute('role', 'tabpanel');
    body.setAttribute('aria-labelledby', 'settings-tab-' + page.id);
    content.append(body);
    // Also reveal the selected tab on deep links where the strip starts scrolled to zero.
    if (sub.scrollWidth > sub.clientWidth)
        keepSettingsButtonInView(sub.querySelector('.active'));
    if (page.id === 'notifications')
        document.getElementById('reminder-center')?.messageUI?.renderNotifications(body);
    else if (page.id === 'messages')
        document.getElementById('reminder-center')?.messageUI?.renderSettings(body);
    else
        renderControlsInto(body, page.controls || [], page.description);
    settingsPanel.rendered = true;
}
function setSettingsOpen(open) {
    $('settings-backdrop').classList.toggle('open', open);
    $('settings-sheet').classList.toggle('open', open);
    document.querySelectorAll('[aria-controls="settings-sheet"]').forEach((b) => b.setAttribute('aria-expanded', String(open)));
    if (open)
        $('settings-sheet-close').focus();
}
async function openSettingsSheet() {
    const sequence = settingsPanel.openSequence = (settingsPanel.openSequence || 0) + 1;
    const current = () => sequence === settingsPanel.openSequence && $('settings-sheet').classList.contains('open');
    closeTrajectory();
    setSettingsOpen(true);
    const content = $('settings-content');
    if (!settingsPanel.schema) {
        $('settings-nav').replaceChildren();
        const loading = el('p', 'settings-loading', t('正在加载…'));
        loading.setAttribute('role', 'status');
        content.replaceChildren(loading);
        content.setAttribute('aria-busy', 'true');
    }
    try {
        if (!settingsPanel.schema)
            await loadSettingsSchema();
        if (!current())
            return;
        renderSettingsSheet();
        content.removeAttribute('aria-busy');
        requestAnimationFrame(() => { if (current())
            settingsPanel.refreshers.forEach((r) => r.apply()); });
    }
    catch (error) {
        if (current()) {
            content.removeAttribute('aria-busy');
            content.replaceChildren(el('p', 'settings-loading', t('设置面板定义加载失败')));
            throw error;
        }
    }
}
function closeSettingsSheet() {
    void flushSettingsAutosaves().catch(() => { });
    settingsPanel.openSequence = (settingsPanel.openSequence || 0) + 1;
    settingsPanel.search = '';
    cleanupSettingsRefreshers();
    $('settings-content').removeAttribute('aria-busy');
    setSettingsOpen(false);
    if (settingsPanel.trigger) {
        // Keyboard navigation returns to the control which opened preferences.
        settingsPanel.trigger.focus({ preventScroll: true });
    }
    settingsPanel.trigger = null;
}
function bindSettingsTrigger(button) {
    if (!button)
        return;
    // Navigation already paints loading and owns request generations; allow close/reopen.
    button.onclick = action(async () => { settingsPanel.trigger = button; await openSettingsSheet(); }, { feedback: false });
}
bindSettingsTrigger($('brand-button'));
bindSettingsTrigger($('brand-mini'));
$('settings-sheet-close').onclick = closeSettingsSheet;
$('settings-backdrop').onclick = () => { if ($('trajectory-sheet').classList.contains('open'))
    closeTrajectory();
else if ($('workspace-sheet').classList.contains('open'))
    closeWorkspaceSheet();
else
    closeSettingsSheet(); };
document.addEventListener('keydown', (event) => { if (event.key === 'Escape' && !document.querySelector('dialog[open]')) {
    if ($('trajectory-sheet').classList.contains('open'))
        closeTrajectory();
    else if ($('workspace-sheet').classList.contains('open'))
        closeWorkspaceSheet();
    else if ($('settings-sheet').classList.contains('open'))
        closeSettingsSheet();
} });
/* ── 模型参数 Profile 与策略路由（FR-61~FR-64）：数据经 GET/PUT /api/profiles，
   持久化于工程目录 profiles.json；聊天栏策略按钮可选 auto 或手动 profile。 ── */
async function loadProfiles() { state.profiles = await api('/profiles'); refreshStrategyUI(); }
function profileName(id) { const p = state.profiles?.profiles.find((p) => p.id === id); return p?.system ? t(p.name) : (p?.name || id); }
function sessionModelPreferences(session = state.session) {
    return window.AideSessionModelSelection?.current(session) || { strategy: state.profiles?.strategy || 'auto', profile: state.profiles?.activeProfile || 'default', model: state.config?.activeModel || state.config?.model || '', reasoningEffort: state.config?.reasoningEffort || 'auto' };
}
function activeModel() { return state.config?.models?.find((m) => m.id === sessionModelPreferences().model); }
function modelProviderName(providerId) {
    return state.config?.modelProviders?.find((provider) => provider.id === providerId)?.name || '';
}
function profilesPayloadFrom(source) {
    return {
        strategy: source?.strategy || 'auto',
        activeProfile: source?.activeProfile || 'default',
        profiles: (source?.profiles || []).filter((p) => !p.system)
    };
}
async function saveProfilesFrom(source) {
    const saved = await api('/profiles', { method: 'PUT', body: JSON.stringify(profilesPayloadFrom(source)) });
    state.profiles = saved;
    refreshStrategyUI();
    return saved;
}
/* 设置面板里的 Profile 管理器：本地编辑副本 + 防抖保存；系统配置只读（FR-62） */
const profilesManager = { local: null, timer: null, host: null };
const paramDefs = [
    { key: 'temperature', label: '温度 temperature', min: 0, max: 2, step: 0.1, placeholder: '1' },
    { key: 'top_p', label: 'Top P', min: 0, max: 1, step: 0.05, placeholder: '1' },
    { key: 'max_tokens', label: '最大 Tokens', min: 1, max: 393216, step: 1, placeholder: '8192', integer: true },
    { key: 'frequency_penalty', label: '频率惩罚', min: -2, max: 2, step: 0.1, placeholder: '0' },
    { key: 'presence_penalty', label: '存在惩罚', min: -2, max: 2, step: 0.1, placeholder: '0' }
];
profilesManager.refresh = function () {
    this.local = JSON.parse(JSON.stringify(state.profiles || { strategy: 'auto', activeProfile: 'default', profiles: [] }));
    if (this.host)
        this.render();
};
profilesManager.scheduleSave = function () {
    clearTimeout(this.timer);
    this.timer = setTimeout(action(async () => { try {
        await saveProfilesFrom(this.local);
    }
    catch (error) {
        this.refresh();
    } }), 700);
};
profilesManager.save = function () {
    clearTimeout(this.timer);
    return saveProfilesFrom(this.local).catch((error) => { this.refresh(); throw error; });
};
profilesManager.flush = async function () {
    clearTimeout(this.timer);
    if (this.local)
        await saveProfilesFrom(this.local);
};
profilesManager.render = function () {
    const host = this.host;
    if (!host || !this.local)
        return;
    host.replaceChildren();
    for (const profile of this.local.profiles || [])
        host.append(this.card(profile));
};
profilesManager.card = function (profile) {
    const isSystem = !!profile.system;
    const card = el('div', 'profile-card' + (isSystem ? ' system' : ''));
    const head = el('div', 'profile-card-head');
    if (isSystem) {
        head.append(el('span', 'profile-name', profileName(profile.id)), el('span', 'profile-badge', t("🔒 系统配置 · 不可修改")));
    }
    else {
        const nameInput = el('input', 'profile-name-input');
        nameInput.value = profile.name || '';
        nameInput.maxLength = 32;
        nameInput.setAttribute('aria-label', t("配置名称"));
        nameInput.addEventListener('input', () => { profile.name = nameInput.value.trim(); this.scheduleSave(); });
        head.append(nameInput, el('span', 'profile-badge', profile.id));
        const del = el('button', 'profile-delete', '－');
        del.type = 'button';
        del.title = t("删除配置");
        del.setAttribute('aria-label', t("删除配置 {0}", profile.name));
        del.onclick = () => { if (confirm(t("删除配置「{0}」？", profile.name))) {
            const index = this.local.profiles.indexOf(profile);
            if (index >= 0) {
                this.local.profiles.splice(index, 1);
                if (this.local.activeProfile === profile.id)
                    this.local.activeProfile = 'default';
            }
            this.render();
            this.save();
        } };
        head.append(del);
    }
    const grid = el('div', 'profile-params');
    for (const def of paramDefs) {
        const label = el('label', 'param-field');
        label.append(el('span', '', t(def.label)));
        const input = el('input');
        input.type = 'number';
        input.min = def.min;
        input.max = def.max;
        input.step = def.step;
        input.placeholder = def.placeholder;
        input.disabled = isSystem;
        const raw = profile.params[def.key];
        input.value = (raw === undefined || raw === null) ? '' : raw;
        input.addEventListener('input', () => {
            const text = input.value.trim();
            if (text === '') {
                delete profile.params[def.key];
            }
            else {
                const value = def.integer ? parseInt(text, 10) : parseFloat(text);
                if (!Number.isNaN(value))
                    profile.params[def.key] = value;
            }
            this.scheduleSave();
        });
        label.append(input);
        grid.append(label);
    }
    const rfLabel = el('label', 'param-field');
    rfLabel.append(el('span', '', t("输出格式")));
    const select = el('select');
    for (const v of ['text', 'json_object']) {
        const o = el('option', '', v === 'text' ? t("文本 text") : t("JSON 对象 json_object"));
        o.value = v;
        select.append(o);
    }
    select.value = profile.params.response_format || 'text';
    select.disabled = isSystem;
    select.addEventListener('change', () => { profile.params.response_format = select.value; this.scheduleSave(); });
    rfLabel.append(select);
    grid.append(rfLabel);
    const stopLabel = el('label', 'param-field wide');
    stopLabel.append(el('span', '', t("停止词 stop（逗号分隔）")));
    const stopInput = el('input');
    stopInput.type = 'text';
    stopInput.placeholder = t("无");
    stopInput.disabled = isSystem;
    stopInput.value = (profile.params.stop || []).join(', ');
    stopInput.addEventListener('input', () => {
        const parts = stopInput.value.split(/[,，]/).map((s) => s.trim()).filter(Boolean).slice(0, 16);
        if (parts.length)
            profile.params.stop = parts;
        else
            delete profile.params.stop;
        this.scheduleSave();
    });
    stopLabel.append(stopInput);
    grid.append(stopLabel);
    card.append(head, grid);
    return card;
};
function renderProfilesManager(control) {
    const wrap = el('div', 'settings-control profiles-manager');
    const head = el('div', 'control-label');
    head.append(el('span', '', control.label));
    const add = el('button', 'profiles-add', t("＋ 新建配置"));
    add.type = 'button';
    add.onclick = action(async () => {
        await profilesManager.load();
        const def = (state.profiles.profiles.find((p) => p.id === 'default') || {}).params || {};
        profilesManager.local.profiles.push({ id: 'u-' + Math.random().toString(36).slice(2, 8), name: t("自定义配置"), params: JSON.parse(JSON.stringify(def)) });
        profilesManager.render();
        await profilesManager.save();
        toast(t("已添加配置，可修改名称与参数"));
    });
    head.append(add);
    const list = el('div', 'profile-list');
    wrap.append(head, list);
    profilesManager.host = list;
    profilesManager.load = async function () { if (!state.profiles)
        await loadProfiles(); };
    profilesManager.load().then(() => profilesManager.refresh()).catch((error) => toast(error.message));
    return wrap;
}
/* 聊天栏策略按钮（FR-63） */
function composerModelStatus(choice) {
    const assistant = state.session?.kind === 'assistant';
    const binding = state.xiaomiModelSettings;
    const auto = !assistant && state.config?.modelRouter?.available === true && choice.modelRouter === 'auto';
    const model = assistant ? String(binding?.effectiveModel || '').trim() : choice.model;
    const selected = state.config?.models?.find((m) => m.id === model);
    return { model, auto, configured: assistant ? binding?.configured === true : state.config?.configured === true,
        label: auto ? 'Auto' : [selected?.name || model, modelProviderName(selected?.providerId)].filter(Boolean).join(' · ') };
}
function refreshStrategyUI() {
    if (state.mode === 'pw' && (!state.config?.professionalWorkflow || state.session?.kind === 'assistant'))
        setMode('chat');
    const pwButton = $('pw-mode');
    if (pwButton)
        pwButton.classList.toggle('hidden', !state.config?.professionalWorkflow || state.session?.kind === 'assistant');
    const choice = sessionModelPreferences();
    const display = composerModelStatus(choice);
    $('model-name').textContent = display.configured ? t('{0} · API 已配置', display.label) : t('先配置模型，即可开始真实 AI 对话');
    const p = state.profiles && { ...state.profiles, strategy: choice.strategy, activeProfile: choice.profile };
    if (!p)
        return;
    const xiaomiOwnsModel = document.body.classList.contains('assistant-mode') && !state.xiaomiModelSettings?.fallbackModel && ['custom', 'configured'].includes(state.xiaomiModelSettings?.source);
    const xiaomiModelName = String(state.xiaomiModelSettings?.model || '').trim();
    const routerAvailable = !document.body.classList.contains('assistant-mode') && state.config?.modelRouter?.available === true;
    const autoModel = routerAvailable && choice.modelRouter === 'auto';
    const modelName = display.label;
    const assistantMode = document.body.classList.contains('assistant-mode');
    const label = (p.strategy === 'auto' ? t("策略 · 自动") : t("策略 · {0}", profileName(p.activeProfile))) + (modelName ? ' · ' + modelName : '') + (assistantMode ? '' : ' · ' + composerApprovalLabel());
    $('strategy-label').textContent = label;
    $('strategy-label').title = label + ' · ' + t('当前会话独立配置') + ' · ' + t('推理强度') + ': ' + choice.reasoningEffort;
    const menu = $('strategy-menu');
    const parallelPicker = $('chat-parallelism')?.closest('.parallel-picker');
    const reasoningScroll = menu.querySelector('.strategy-reasoning-col')?.scrollTop || 0;
    menu.replaceChildren();
    // 左栏：策略；右栏：模型（各自独立滚动，互不挤压）
    const left = el('div', 'strategy-menu-col');
    left.append(el('div', 'strategy-menu-sep', t("策略")));
    left.append(strategyMenuOption('auto', '', t("自动路由"), t("按 routing-policy.json 规则匹配"), p.strategy === 'auto'));
    left.append(el('div', 'strategy-menu-sep', t("手动")));
    for (const profile of p.profiles) {
        const selected = p.strategy === 'manual' && p.activeProfile === profile.id;
        left.append(strategyMenuOption('profile', profile.id, profileName(profile.id), profile.system ? t("系统配置") : t("自定义配置"), selected));
    }
    const right = el('div', 'strategy-menu-col');
    right.classList.toggle('locked', xiaomiOwnsModel);
    right.setAttribute('aria-disabled', String(xiaomiOwnsModel));
    right.append(el('div', 'strategy-menu-sep', t("模型")));
    if (routerAvailable)
        right.append(strategyMenuOption('modelRouter', 'auto', 'Auto', t('按任务自动选择已配置模型 · 离线能力档案'), autoModel));
    if (xiaomiOwnsModel)
        right.append(el('small', 'strategy-menu-locked-note', t('小秘模型由语音助理设置管理')));
    const modelOptions = xiaomiOwnsModel
        ? [{ id: xiaomiModelName, name: xiaomiModelName || t('小秘独立模型') }]
        : (state.config?.models || []);
    for (const m of modelOptions) {
        const selected = xiaomiOwnsModel || (!autoModel && choice.model === m.id);
        const description = xiaomiOwnsModel ? t('由小秘模型设置管理') : [modelProviderName(m.providerId), t("{0} · {1}K 上下文", m.id, (m.contextWindow || 65536) / 1024)].filter(Boolean).join(' · ');
        right.append(strategyMenuOption('model', m.id, m.name, description, selected, xiaomiOwnsModel));
    }
    const manageModels = el('button', 'model-picker-manage', t("⚙ 管理模型…"));
    manageModels.type = 'button';
    manageModels.disabled = xiaomiOwnsModel;
    if (xiaomiOwnsModel)
        manageModels.title = t('小秘使用独立模型来源，模型由小秘设置管理');
    manageModels.onclick = () => { closeStrategyMenu(); openSettings(); };
    right.append(manageModels);
    const reasoningCol = el('div', 'strategy-menu-col strategy-reasoning-col');
    reasoningCol.append(el('div', 'strategy-menu-sep', t("推理强度")));
    const curEffort = choice.reasoningEffort || 'auto';
    const reasoningOptions = window.AideSessionModelSelection?.reasoningOptions(choice.model) || ['auto', 'off', 'low', 'medium', 'high'];
    for (const [val, name, desc] of [['auto', t("自动"), t("使用模型默认推理强度")], ['off', t("关闭"), t("不启用推理")], ['minimal', t("最小"), 'minimal'], ['low', t("低"), t("快速响应")], ['medium', t("中"), t("均衡")], ['high', t("高"), t("深度推理")], ['xhigh', t("超高"), 'xhigh'], ['max', t("最高"), 'max'], ['ultra', t("极高"), 'ultra']].filter(([value]) => reasoningOptions.includes(value))) {
        reasoningCol.append(strategyMenuOption('reasoning', val, name, desc, curEffort === val));
    }
    reasoningCol.append(el('div', 'strategy-menu-sep strategy-parallel-title', t('并行倍率')));
    const parallelValue = window.AideParallelChat?.value('chat', false) || 1;
    for (const [value, description] of window.AideParallelChat.choices) {
        reasoningCol.append(strategyMenuOption('parallel', String(value), value + 'X', t(description), parallelValue === value, state.mode !== 'chat' || assistantMode));
    }
    if (parallelPicker) {
        parallelPicker.hidden = true;
        reasoningCol.append(parallelPicker);
    }
    menu.append(left, right, reasoningCol);
    menu.classList.toggle('with-approval', !assistantMode);
    if (!assistantMode) {
        const approvalCol = el('div', 'strategy-menu-col strategy-approval-col');
        approvalCol.append(el('div', 'strategy-menu-sep', t('审批 · 全局')));
        const enabled = composerAutoReview();
        const sessionMode = currentSessionApprovalMode();
        const busy = !!state.approvalModeBusy || !!state.submitting;
        approvalCol.append(strategyMenuOption('approval', 'manual', t('手动审批'), t('未记住的操作由你确认'), !sessionMode && !enabled, busy), strategyMenuOption('approval', 'assisted', t('辅助审批'), t('所有会话立即生效'), !sessionMode && enabled, busy), el('div', 'strategy-menu-sep', t('审批 · 仅当前会话')), strategyMenuOption('sessionApproval', 'assisted_auto', t('辅助通过审批'), t('辅助审核后自动处理；未明确通过则自动拒绝'), sessionMode === 'assisted_auto', busy), strategyMenuOption('sessionApproval', 'full_auto', t('全部通过审批'), t('所有审批自动通过，不经过辅助审核'), sessionMode === 'full_auto', busy), el('small', 'strategy-approval-note', t('会话模式不影响其他会话。高风险模式须确认“我熟知并已确认风险”，再通过密码或指纹授权；切换与自动处理写入防篡改审计日志。')));
        if (state.approvalPolicy?.rememberedRules) {
            const manage = el('button', 'strategy-option', t('管理审批授权'));
            manage.type = 'button';
            manage.onclick = () => { closeStrategyMenu(); openApprovalRules(); };
            approvalCol.append(manage);
            const clear = el('button', 'strategy-option', t('清空审批记忆 · {0}', state.approvalPolicy.rememberedRules));
            clear.type = 'button';
            clear.onclick = action(async () => {
                if (!confirm(t('清空所有长期审批规则？审批模式保持不变。')))
                    return;
                await api('/approval-policy/rules', { method: 'DELETE' });
                await refreshApprovalPolicy();
                toast(t('审批记忆已清空'));
            });
            approvalCol.append(clear);
        }
        menu.append(approvalCol);
    }
    window.AideParallelChat?.sync();
    reasoningCol.scrollTop = reasoningScroll;
}
let approvalRulesDialog = null;
window.LockCluster?.on('effective', (locked) => { if (locked)
    approvalRulesDialog?.close(); });
window.addEventListener('pagehide', () => approvalRulesDialog?.close());
async function openApprovalRules() {
    if (lockScreen.locked || !state.token)
        return;
    approvalRulesDialog?.close();
    const dialog = el('dialog', 'outcome-dialog'), head = el('header', 'outcome-head'), title = el('h2', '', t('审批授权'));
    approvalRulesDialog = dialog;
    title.id = 'approval-rules-title';
    dialog.setAttribute('aria-labelledby', title.id);
    const close = el('button', 'icon-button', '×'), reload = el('button', 'quiet', t('重新读取'));
    close.type = reload.type = 'button';
    close.setAttribute('aria-label', t('关闭对话框'));
    close.onclick = () => dialog.close();
    const content = el('div', 'outcome-content'), feedback = el('p', 'muted');
    feedback.hidden = true;
    let timer = null, epoch = 0, loading = false, changing = false, signature = '', shownRevision = null, rows = new Map();
    const valid = () => dialog.open && !lockScreen.locked && !!state.token;
    const editing = () => [...rows.values()].some((entry) => entry.expiry.value !== entry.initial || entry.row.contains(document.activeElement));
    const statusText = (rule) => t(rule.active ? '有效' : '已到期') + ' · ' + new Date(rule.createdAt).toLocaleString();
    const notice = (text) => { feedback.textContent = text; feedback.hidden = !text; };
    head.append(title, reload, close);
    dialog.append(head, content);
    document.body.append(dialog);
    dialog.addEventListener('close', () => { epoch++; if (timer !== null)
        clearInterval(timer); timer = null; if (approvalRulesDialog === dialog)
        approvalRulesDialog = null; dialog.remove(); $('strategy-button')?.focus(); }, { once: true });
    dialog.showModal();
    async function load(background = false) {
        if (!valid() || loading || (background && (changing || document.hidden)))
            return;
        loading = true;
        const current = ++epoch;
        if (!background)
            content.replaceChildren(el('p', 'muted', t('正在读取授权…')));
        try {
            const data = await api('/approval-policy/rules');
            if (!valid() || current !== epoch)
                return;
            notice('');
            const nextSignature = JSON.stringify(data);
            if (background && nextSignature === signature)
                return;
            if (background && editing()) {
                const currentRules = new Map(data.rules.map((rule) => [rule.id, rule]));
                for (const [id, entry] of rows) {
                    const rule = currentRules.get(id);
                    entry.status.textContent = rule ? statusText(rule) : t('审批规则已变化，请重新读取');
                    entry.save.disabled = entry.revoke.disabled = !rule || data.revision !== shownRevision;
                }
                if (data.revision !== shownRevision)
                    notice(t('审批规则已变化，请重新读取'));
                return;
            }
            signature = nextSignature;
            shownRevision = data.revision;
            rows = new Map();
            content.replaceChildren(el('p', 'muted', t('只匹配相同工作区、根目录和完整命令或文件提案；撤销及到期影响后续检查，不取消已经执行的操作。')), feedback);
            if (!data.rules.length)
                content.append(el('p', 'muted', t('没有已记住的授权')));
            for (const rule of data.rules) {
                const row = el('section', 'outcome-section'), status = el('p', 'muted', statusText(rule));
                row.append(el('h3', '', t(rule.kind === 'shell' ? '命令授权' : '文件提案授权')), el('p', 'muted', rule.workspace + ' · ' + (rule.root?.displayHost || rule.root?.containerAbs || '—')), el('code', 'outcome-digest', rule.fingerprint), status);
                const label = el('label', '', t('到期时间（留空表示永久）')), expiry = el('input');
                expiry.type = 'datetime-local';
                expiry.setAttribute('aria-label', t('到期时间（留空表示永久）'));
                if (rule.expiresAt) {
                    const date = new Date(rule.expiresAt);
                    if (!isNaN(date.getTime()))
                        expiry.value = new Date(date.getTime() - date.getTimezoneOffset() * 60000).toISOString().slice(0, 16);
                }
                label.append(expiry);
                row.append(label);
                const actions = el('div', 'outcome-actions'), save = el('button', 'quiet', t('保存有效期')), revoke = el('button', 'quiet', t('撤销授权'));
                save.type = revoke.type = 'button';
                rows.set(rule.id, { row, status, expiry, initial: expiry.value, save, revoke });
                async function change(method) {
                    if (!valid() || changing || loading || save.disabled || revoke.disabled)
                        return;
                    if (method === 'DELETE' && !confirm(t('撤销此条授权？后续相同操作将重新审批。')))
                        return;
                    changing = true;
                    save.disabled = revoke.disabled = reload.disabled = true;
                    try {
                        await api('/approval-policy/rules/' + encodeURIComponent(rule.id), { method, body: JSON.stringify({ revision: data.revision, expiresAt: expiry.value ? new Date(expiry.value).toISOString() : '' }) });
                        await refreshApprovalPolicy();
                    }
                    catch (e) {
                        if (valid())
                            toast(e.message);
                    }
                    finally {
                        changing = false;
                        reload.disabled = false;
                        if (valid())
                            await load();
                    }
                }
                save.onclick = () => change('PUT');
                revoke.onclick = () => change('DELETE');
                actions.append(save, revoke);
                row.append(actions);
                content.append(row);
            }
        }
        catch (e) {
            if (valid() && current === epoch) {
                if (background)
                    notice(e.message);
                else
                    content.replaceChildren(el('p', 'task-error', e.message));
            }
        }
        finally {
            if (current === epoch)
                loading = false;
        }
    }
    reload.onclick = () => { if (changing || loading || !valid())
        return; if (editing() && !confirm(t('当前有效期尚未保存，重新读取将放弃输入。继续？')))
        return; return load(); };
    await load();
    if (valid())
        timer = setInterval(() => load(true), 3000);
}
function strategyMenuOption(kind, value, name, desc, selected, disabled = false) {
    const b = el('button', 'strategy-option' + (selected ? ' selected' : ''));
    b.type = 'button';
    b.disabled = disabled;
    if (disabled && kind !== 'approval' && kind !== 'sessionApproval')
        b.title = kind === 'parallel' ? t('并行分析仅用于普通对话') : t('小秘使用独立模型来源，模型由小秘设置管理');
    b.setAttribute('role', 'menuitemradio');
    b.setAttribute('aria-checked', String(selected));
    b.append(el('span', 'strategy-option-check', selected ? '✓' : ''), el('span', '', name), el('small', '', desc));
    b.onclick = action(async () => {
        if (kind === 'parallel') {
            window.AideParallelChat?.set(value);
            refreshStrategyUI();
            return;
        }
        if (kind === 'approval') {
            await setComposerAutoReview(value === 'assisted');
            closeStrategyMenu();
            return;
        }
        if (kind === 'sessionApproval') {
            await setSessionApprovalMode(value);
            closeStrategyMenu();
            return;
        }
        if (state.session?.kind !== 'assistant' && window.AideSessionModelSelection) {
            const owner = state.session?.id || '', scope = recoveryScope();
            const patch = kind === 'modelRouter' ? { modelRouter: 'auto' } : kind === 'model' ? { model: value, modelRouter: '' } : kind === 'reasoning' ? { reasoningEffort: value } : kind === 'auto' ? { strategy: 'auto' } : { strategy: 'manual', profile: value };
            await window.AideSessionModelSelection.change(patch);
            if ((state.session?.id || '') !== owner || recoveryScope() !== scope)
                return;
            closeStrategyMenu();
            toast(t('已保存当前会话配置'));
            return;
        }
        await profilesManager.flush();
        const source = profilesManager.local || state.profiles;
        if (kind === 'model') {
            await api('/settings', { method: 'PUT', body: JSON.stringify({ activeModel: value }) });
            closeStrategyMenu();
            await refreshConfig();
            const modelName = state.config.models?.find((m) => m.id === value)?.name || value;
            toast(t("已切换模型：{0}", modelName));
            return;
        }
        if (kind === 'reasoning') {
            await api('/settings', { method: 'PUT', body: JSON.stringify({ reasoningEffort: value }) });
            closeStrategyMenu();
            await refreshConfig();
            const eff = ({ auto: t("自动"), off: t("关闭"), minimal: t("最小"), low: t("低"), medium: t("中"), high: t("高"), ultra: t("极高") }[value] || value);
            toast(t("已切换推理强度：{0}", eff));
            return;
        }
        if (kind === 'auto')
            source.strategy = 'auto';
        else {
            source.strategy = 'manual';
            source.activeProfile = value;
        }
        await saveProfilesFrom(source);
        closeStrategyMenu();
        toast(kind === 'auto' ? t("已切换为自动路由策略") : t("已切换为手动策略 · {0}", profileName(value)));
    });
    return b;
}
function openStrategyMenu() {
    window.aideExperience?.reopen($('strategy-menu'));
    $('strategy-menu').classList.remove('hidden');
    window.AideParallelChat?.sync();
    $('strategy-button').setAttribute('aria-expanded', 'true');
}
function closeStrategyMenu() {
    leaveUISurface($('strategy-menu'), () => $('strategy-menu').classList.add('hidden'));
    $('strategy-button').setAttribute('aria-expanded', 'false');
}
$('strategy-button').onclick = action(async () => {
    if (!$('strategy-menu').classList.contains('hidden')) {
        closeStrategyMenu();
        return;
    }
    try {
        if (!state.profiles)
            await loadProfiles();
        if (document.body.classList.contains('assistant-mode'))
            state.xiaomiModelSettings = await api('/xiaomi/model');
        refreshStrategyUI();
        openStrategyMenu();
    }
    catch (error) {
        toast(error.message);
    }
});
document.addEventListener('click', (event) => { if (!$('strategy-menu').classList.contains('hidden') && !event.target.closest('.strategy-picker'))
    closeStrategyMenu(); });
document.addEventListener('keydown', (event) => { if (event.key === 'Escape' && !$('strategy-menu').classList.contains('hidden'))
    closeStrategyMenu(); });
/* ── Token 消耗统计（FR-90）：git 提交热力图样式 ── */
function fmtStatTokens(n) { return window.AideModelTokenChart.formatTokens(n); }
function renderTokenStats(control) {
    // R08：计价与费用是服务端事实源（/api/token-pricing + 逐调用快照），前端只展示
    let pricing = { priceIn: 2, priceOut: 8 };
    let scopeConfig = state.config || {};
    let scopeRequest = 0;
    const wrap = el('div', 'settings-control token-stats');
    const head = el('div', 'token-head');
    head.append(el('span', 'token-title', t("Token 消耗")), el('span', 'control-value', ''));
    const chips = el('div', 'token-chips');
    const grid = el('div', 'token-heatmap');
    const legend = el('div', 'token-legend');
    const tip = el('div', 'token-tip');
    const detail = el('div', 'token-day-detail hidden');
    const priceRow = el('div', 'token-price-row');
    const priceFields = el('div', 'token-price-fields');
    const currencyLabel = el('label', '', t('计价币种'));
    const currencySelect = el('select', 'token-price-currency');
    currencySelect.setAttribute('aria-label', t('计价币种'));
    for (const currency of ['CNY', 'USD']) {
        const option = el('option', '', currency);
        option.value = currency;
        currencySelect.append(option);
    }
    currencyLabel.append(currencySelect);
    const priceNote = el('small', 'token-price-note', '');
    const defaultTitle = el('div', 'token-title', t('默认计价标准'));
    const balanceHost = el('div', '');
    wrap.append(head, chips, defaultTitle, priceRow, balanceHost, grid, legend, tip, detail);
    const pieWrap = el('div', 'model-pie-wrap');
    wrap.append(pieWrap);
    const failBox = el('p', 'task-error', '');
    wrap.append(failBox);
    const loadStats = async () => {
        failBox.textContent = '';
        const data = await api('/token-stats');
        const days = data.days || {};
        const totalsObj = data.totals || {};
        const todayStats = data.today || {};
        const unpriced = data.unpricedTotals || {};
        // Statistics retain historical snapshots; the editor resolves its selected scope separately.
        await loadScopePricing(data.pricing);
        const cost = data.cost ?? 0;
        const costByCurrency = data.costByCurrency || { CNY: cost };
        const estimatedByCurrency = data.estimatedCostByCurrency || { CNY: data.estimatedCost ?? 0 };
        const money = (amount, currency = 'CNY', digits = 2) => (currency === 'USD' ? '$' : '¥') + Number(amount || 0).toFixed(digits);
        const moneyTotals = (amounts, digits = 2) => Object.entries(amounts || {}).filter(([, value]) => Number(value) !== 0).map(([currency, value]) => money(value, currency, digits)).join(' · ') || '—';
        const callRecords = data.callRecords || [];
        const dayCost = {};
        const dayEstimated = {};
        const dayCache = {};
        callRecords.forEach((c) => {
            const k = (c.time || '').slice(0, 10);
            const currency = c.currency || 'CNY';
            dayCost[k] ||= {};
            dayCost[k][currency] = (dayCost[k][currency] || 0) + (c.cost || 0);
            if (c.defaulted || c.costEstimated) {
                dayEstimated[k] ||= {};
                dayEstimated[k][currency] = (dayEstimated[k][currency] || 0) + (c.cost || 0);
            }
            if (c.cacheKnown) {
                const entry = dayCache[k] || { hit: 0, miss: 0, knownCalls: 0 };
                entry.hit += c.cacheHit || 0;
                entry.miss += c.cacheMiss || 0;
                entry.knownCalls++;
                dayCache[k] = entry;
            }
        });
        // R08：费用仅由服务端逐调用记录汇总；未计价历史（旧版汇总）单独提示，不并入费用
        const metrics = head.querySelector('.control-value');
        metrics.replaceChildren();
        const metric = (label, value, caption) => {
            const card = el('div', 'usage-metric');
            card.append(el('span', 'usage-label', label), el('strong', 'usage-value', value), el('small', 'usage-caption', caption));
            return card;
        };
        metrics.append(metric(t("累计用量"), fmtStatTokens(totalsObj.total || 0), t("tokens · {0} 次调用", totalsObj.calls || 0)), metric(t("已计价费用"), moneyTotals(costByCurrency), t("按调用时刻的费率快照")));
        if (Object.values(estimatedByCurrency).some((value) => Number(value) > 0))
            metrics.append(metric(t("刊例价估算"), moneyTotals(estimatedByCurrency), t("与已计价费用分开统计")));
        chips.replaceChildren();
        chips.append(el('span', 'token-chip', todayStats.priced !== false ? t("今日 {0} tokens · {1}", fmtStatTokens(todayStats.total || 0), moneyTotals(dayCost[Object.keys(days).sort().pop()])) : t("今日 {0} tokens · 未计价", fmtStatTokens(todayStats.total || 0))), el('span', 'token-chip', t("调用 {0} 次", totalsObj.calls || 0)));
        const modelCostByCurrency = data.modelCostByCurrency || { CNY: data.modelCost || {} };
        Object.entries(modelCostByCurrency).forEach(([currency, models]) => Object.entries(models || {}).forEach(([model, value]) => {
            const chip = el('span', 'token-chip', model + ' ' + money(value, currency));
            chip.title = t("该模型逐调用计价快照合计");
            chips.append(chip);
        }));
        const keyCostByCurrency = data.keyCostByCurrency || { CNY: data.keyCost || {} };
        Object.entries(keyCostByCurrency).forEach(([currency, costs]) => Object.entries(costs || {}).forEach(([identity, value]) => {
            const aggregate = data.perKey?.[identity] || {};
            const provider = (scopeConfig.modelProviders || []).find((p) => p.id === aggregate.providerId || identity.startsWith(p.id + ':'));
            const key = (provider?.keys || []).find((k) => k.id === aggregate.keyId || identity === provider.id + ':' + k.id);
            const label = [provider?.name || aggregate.providerId, key?.label || aggregate.keyLabel || aggregate.keyId || t('未记录密钥')].filter(Boolean).join(' · ');
            const cost = typeof value === 'number' ? value : value.cost || 0;
            const chip = el('span', 'token-chip', label + ' ' + money(cost, currency));
            const estimated = Number((data.keyEstimatedCostByCurrency?.[currency] || data.keyEstimatedCost || {})[identity] || 0);
            chip.title = t('该密钥逐调用快照合计，包含估算；历史记录不按当前费率重算。');
            if (estimated > 0)
                chip.textContent += t('（其中估算 {0}）', money(estimated, currency, 4));
            chips.append(chip);
        }));
        if (unpriced.total) {
            const chip = el('span', 'token-chip', t("未计价历史 {0} tokens · {1} 次", fmtStatTokens(unpriced.total), unpriced.calls || 0));
            chip.title = t("旧版统计没有逐调用与计价证据，费用未知；未按当前费率冒充已发生费用");
            chips.append(chip);
        }
        window.AideModelTokenChart.render(pieWrap, data.perModel, { t, format: fmtStatTokens });
        grid.replaceChildren();
        const today = new Date();
        const start = new Date(today);
        start.setDate(start.getDate() - 111);
        start.setDate(start.getDate() - ((start.getDay() + 6) % 7));
        const cols = [];
        let cursor = new Date(start);
        while (cursor <= today) {
            const col = [];
            for (let dow = 0; dow < 7; dow++) {
                const d = new Date(cursor);
                d.setDate(d.getDate() + dow);
                col.push(d);
            }
            cols.push(col);
            cursor.setDate(cursor.getDate() + 7);
        }
        const maxVal = Math.max(1, ...Object.values(days).map((d) => d.total || 0));
        const level = (v) => v <= 0 ? 0 : v <= maxVal * 0.25 ? 1 : v <= maxVal * 0.5 ? 2 : v <= maxVal * 0.75 ? 3 : 4;
        const showTip = (cell, date, day, weekTotal) => {
            tip.replaceChildren();
            const pricedDay = day.priced !== false;
            const fee = pricedDay ? t("费用 {0}", moneyTotals(dayCost[date], 4)) : t("费用未知（旧数据未计价）");
            tip.append(el('strong', '', date + ' · ' + fmtStatTokens(day.total || 0) + ' tokens'), el('br'), el('span', '', t("输入 {0} · 输出 {1}", fmtStatTokens(day.prompt || 0), fmtStatTokens(day.completion || 0))), el('br'), el('span', '', t("调用 {0} 次 · {1}{2}", day.calls || 0, fee, day.estimated ? t("（用量为估算）") : '')), el('br'), el('span', '', t("所在周合计 {0} tokens", fmtStatTokens(weekTotal))));
            tip.classList.add('show');
            const rect = cell.getBoundingClientRect();
            // 浮窗的定位上下文是 .token-stats（position:relative），坐标必须相对它而非 settings-sheet
            const parentRect = tip.offsetParent.getBoundingClientRect();
            const tipW = tip.offsetWidth;
            const tipH = tip.offsetHeight;
            const centerX = rect.left - parentRect.left + rect.width / 2;
            const left = Math.min(Math.max(centerX - tipW / 2, 0), Math.max(parentRect.width - tipW, 0));
            let top = rect.top - parentRect.top - tipH - 8;
            if (top < 0)
                top = rect.bottom - parentRect.top + 8; // 上方放不下时翻到格子下方
            tip.style.left = left + 'px';
            tip.style.top = top + 'px';
        };
        for (const col of cols) {
            const colEl = el('div', 'token-week');
            const weekTotal = col.reduce((sum, d) => sum + ((days[d.toISOString().slice(0, 10)] || {}).total || 0), 0);
            for (const d of col) {
                const key = d.toISOString().slice(0, 10);
                const day = days[key] || {};
                const cell = el('button', 'token-cell tk-' + level(day.total || 0));
                cell.type = 'button';
                cell.setAttribute('aria-label', t("{0} · {1} tokens，查看当日明细", key, fmtStatTokens(day.total || 0)));
                cell.addEventListener('focus', () => showTip(cell, key, day, weekTotal));
                cell.addEventListener('blur', () => tip.classList.remove('show'));
                if (d > today) {
                    cell.classList.add('future');
                    cell.disabled = true;
                }
                cell.tabIndex = key === today.toISOString().slice(0, 10) ? 0 : -1;
                cell.addEventListener('keydown', (event) => {
                    const delta = { ArrowUp: -1, ArrowDown: 1, ArrowLeft: -7, ArrowRight: 7 }[event.key];
                    if (delta === undefined)
                        return;
                    event.preventDefault();
                    const cells = [...grid.querySelectorAll('button:not(:disabled)')];
                    const next = cells[Math.max(0, Math.min(cells.length - 1, cells.indexOf(cell) + delta))];
                    cells.forEach((item) => { item.tabIndex = item === next ? 0 : -1; });
                    next.focus();
                });
                cell.addEventListener('mouseenter', () => showTip(cell, key, day, weekTotal));
                cell.addEventListener('mouseleave', () => tip.classList.remove('show'));
                cell.addEventListener('click', () => {
                    grid.querySelectorAll('button').forEach((item) => { item.tabIndex = item === cell ? 0 : -1; });
                    detail.classList.remove('hidden');
                    detail.replaceChildren();
                    const pricedDay = day.priced !== false;
                    const fee = pricedDay ? t("费用 {0}（调用快照；其中估算 {1}）", moneyTotals(dayCost[key], 4), moneyTotals(dayEstimated[key], 4)) : t("费用未知：旧数据没有逐调用与计价证据，未按当前费率冒充");
                    detail.append(el('strong', '', key), el('span', '', t("输入 {0} tokens · 输出 {1} tokens", fmtStatTokens(day.prompt || 0), fmtStatTokens(day.completion || 0))), el('span', '', t("调用 {0} 次 · 合计 {1} tokens{2}", day.calls || 0, fmtStatTokens(day.total || 0), day.estimated ? t("（用量为估算）") : '')), el('span', '', fee));
                    if (dayCache[key])
                        detail.append(el('span', '', t("缓存命中 {0} · 未命中 {1} tokens（{2} 次调用有缓存明细）", fmtStatTokens(dayCache[key].hit), fmtStatTokens(dayCache[key].miss), dayCache[key].knownCalls)));
                    const calls = callRecords.filter((c) => (c.time || '').slice(0, 10) === key);
                    if (calls.length) {
                        const list = el('div', '');
                        list.setAttribute('aria-label', t('当日模型与密钥费用明细'));
                        for (const call of calls) {
                            const provider = (scopeConfig.modelProviders || []).find((p) => p.id === call.providerId);
                            const modelKey = (provider?.keys || []).find((k) => k.id === call.keyId);
                            const identity = [provider?.name || call.providerId, modelKey?.label || call.keyLabel || call.keyId || t('未记录密钥')].filter(Boolean).join(' · ');
                            list.append(el('p', '', [call.model || t('未记录模型'), identity, money(call.cost || 0, call.currency || 'CNY', 6), call.costEstimated || call.defaulted ? t('估算') : t('调用快照')].join(' · ')));
                        }
                        detail.append(list);
                    }
                    tip.classList.remove('show');
                    detail.scrollIntoView({ block: 'nearest' });
                });
                colEl.append(cell);
            }
            grid.append(colEl);
        }
        legend.replaceChildren();
        legend.append(el('span', '', t("少")));
        for (let i = 1; i <= 4; i++)
            legend.append(el('span', 'token-cell tk-' + i));
        legend.append(el('span', '', t("多")), el('small', '', pricing.official ? t("按插件费率与调用用量快照计算 · 悬停查看明细") : t("计价可配置 · 悬停查看明细")));
    };
    const mkPrice = (key, label) => {
        const lab = el('label', '', label);
        const input = el('input', '');
        input.type = 'number';
        input.min = 0;
        input.step = 0.1;
        input.value = key === 'priceIn' ? pricing.priceIn : pricing.priceOut;
        input.setAttribute('aria-label', label);
        input.dataset.price = key;
        input.addEventListener('change', () => {
            // R08：费率是服务端事实源；留空/非法必须显式拒绝（0 是合法免费，不等于留空）
            if (input.value.trim() === '') {
                toast(t("费率不能留空：0 表示免费，请输入明确的数字"));
                input.value = key === 'priceIn' ? pricing.priceIn : pricing.priceOut;
                return;
            }
            const v = parseFloat(input.value);
            if (!Number.isFinite(v) || v < 0) {
                toast(t("费率必须是 ≥ 0 的数字"));
                input.value = key === 'priceIn' ? pricing.priceIn : pricing.priceOut;
                return;
            }
            // 以两个输入框的当前值为准（避免第二次修改用过期的模块缓存覆盖第一次的值）
            const readOther = (key) => { const raw = wrap.querySelector('input[data-price="' + key + '"]')?.value; const n = parseFloat(raw); return Number.isFinite(n) && n >= 0 ? n : pricing[key]; };
            const next = { scope: 'default', priceIn: readOther('priceIn'), priceOut: readOther('priceOut'), currency: currencySelect.value };
            next[key] = v;
            action(async () => {
                try {
                    await api('/token-pricing', { method: 'PUT', body: JSON.stringify(next) });
                    action(loadStats).call(null);
                }
                catch (error) {
                    toast(t("费率保存失败: {0}", error.message));
                    action(loadStats).call(null);
                }
            })();
        });
        lab.append(input);
        return lab;
    };
    priceFields.append(currencyLabel, mkPrice('priceIn', t("输入费率 /百万")), mkPrice('priceOut', t("输出费率 /百万")));
    currencySelect.addEventListener('change', () => wrap.querySelector('input[data-price="priceIn"]')?.dispatchEvent(new Event('change')));
    priceRow.append(priceFields, priceNote);
    async function loadScopePricing(fallback) {
        const request = ++scopeRequest;
        const resolved = await api('/token-pricing?scope=default');
        if (request !== scopeRequest || !wrap.isConnected)
            return;
        pricing = resolved || fallback || pricing;
        currencySelect.value = pricing.currency === 'USD' ? 'USD' : 'CNY';
        const standards = (pricing.standards || []).map((name) => t('{0} 计价标准已启用', name));
        priceNote.textContent = standards.length ? standards.join(' · ') + '。' + t('未匹配插件时使用手动默认单价；历史费用不会重算。') : t('未启用计价插件，使用手动默认单价；历史费用不会重算。');
        for (const field of ['priceIn', 'priceOut']) {
            const input = wrap.querySelector('input[data-price="' + field + '"]');
            if (input && document.activeElement !== input)
                input.value = pricing[field] ?? 0;
        }
    }
    action(async () => {
        scopeConfig = await api('/config');
        balanceHost.append(window.AideAccountBalancePool.create({ api, t, config: scopeConfig, scope: recoveryScope, active: () => !lockScreen.locked && !!$('settings-sheet')?.classList.contains('open') && wrap.getClientRects().length > 0 }));
        await loadStats();
    })();
    return wrap;
}
/* ── 模型列表管理（FR-67 / FR-68）：设置弹窗内增删、标记当前、自动获取候选 ── */
function renderModelList() {
    const host = $('model-list');
    host.replaceChildren();
    const draft = state.modelDraft;
    if (!draft)
        return;
    const presets = [32768, 65536, 128000, 200000, 256000, 1000000];
    for (const provider of draft.providers) {
        const card = el('section', 'model-provider-card');
        const summary = el('div', 'model-provider-summary');
        const expand = el('button', 'model-provider-expand');
        expand.type = 'button';
        expand.setAttribute('aria-expanded', String(draft.expandedProviders.has(provider.id)));
        expand.textContent = draft.expandedProviders.has(provider.id) ? '⌄' : '›';
        expand.title = t('展开提供商设置');
        expand.onclick = () => { draft.expandedProviders.has(provider.id) ? draft.expandedProviders.delete(provider.id) : draft.expandedProviders.add(provider.id); renderModelList(); };
        const providerName = el('input', 'model-provider-name');
        providerName.value = provider.name;
        providerName.maxLength = 48;
        providerName.setAttribute('aria-label', t('提供商名称'));
        providerName.addEventListener('input', () => { provider.name = providerName.value; });
        const providerModels = draft.models.filter((model) => model.providerId === provider.id);
        const activeProvider = providerModels.some((model) => model.id === draft.activeModel);
        const meta = el('span', 'model-provider-meta', t('模型 {0} · 密钥 {1}{2}', providerModels.length, (provider.keys || []).length, activeProvider ? ` · ${t('当前')}` : ''));
        const removeProvider = el('button', 'model-icon-action danger', '×');
        removeProvider.type = 'button';
        removeProvider.title = t('删除提供商和其模型');
        removeProvider.setAttribute('aria-label', t('删除提供商和其模型'));
        removeProvider.disabled = draft.providers.length <= 1;
        removeProvider.onclick = () => {
            draft.providers = draft.providers.filter((item) => item !== provider);
            draft.models = draft.models.filter((model) => model.providerId !== provider.id);
            for (const key of provider.keys || [])
                draft.providerSecrets.delete(`${provider.id}:${key.id}`);
            if (draft.activeModel && !draft.models.some((model) => model.id === draft.activeModel))
                draft.activeModel = draft.models[0]?.id || '';
            renderModelList();
        };
        summary.append(expand, providerName, meta, removeProvider);
        card.append(summary);
        if (draft.expandedProviders.has(provider.id)) {
            const body = el('div', 'model-provider-body');
            const protocolLabel = el('label', 'model-provider-field', t('API 协议'));
            const protocol = el('select');
            for (const [value, label] of [['openai-compatible', 'OpenAI / Chat Completions'], ['gemini', 'Gemini / generateContent']])
                protocol.add(new Option(label, value));
            protocol.value = provider.protocol || 'openai-compatible';
            protocol.setAttribute('aria-label', `${provider.name} ${t('API 协议')}`);
            protocol.addEventListener('change', () => { provider.protocol = protocol.value; syncProtocolFields(); });
            protocolLabel.append(protocol);
            body.append(protocolLabel);
            const endpointLabel = el('label', 'model-provider-field', t('API 地址'));
            const endpoint = el('input');
            endpoint.type = 'url';
            endpoint.required = true;
            endpoint.value = provider.baseURL || '';
            endpoint.placeholder = 'https://api.example.com/v1';
            endpoint.setAttribute('aria-label', `${provider.name} ${t('API 地址')}`);
            endpoint.addEventListener('input', () => { provider.baseURL = endpoint.value; });
            endpointLabel.append(endpoint);
            body.append(endpointLabel);
            const reasoningLabel = el('label', 'model-provider-field', t('推理参数格式'));
            const reasoningFormat = el('select');
            for (const [value, label] of [['', t('默认格式')], ['openai', t('OpenAI reasoning_effort')], ['codex-bridge', t('Codex Bridge reasoning_effort')]])
                reasoningFormat.add(new Option(label, value));
            reasoningFormat.value = provider.reasoningEffortFormat || '';
            reasoningFormat.setAttribute('aria-label', `${provider.name} ${t('推理参数格式')}`);
            reasoningFormat.addEventListener('change', () => { provider.reasoningEffortFormat = reasoningFormat.value; });
            reasoningLabel.append(reasoningFormat);
            body.append(reasoningLabel);
            const cacheLabel = el('label', 'model-provider-field', t('KV Cache 适配'));
            const cacheFormat = el('select');
            for (const [value, label] of [
                ['', t('自动（仅官方 OpenAI 使用前缀键）')], ['off', t('关闭缓存适配')],
                ['openai', t('OpenAI 兼容前缀缓存')], ['llamacpp', t('llama.cpp 槽位 KV')], ['vllm', t('vLLM / LMCache KV')],
            ])
                cacheFormat.add(new Option(label, value));
            cacheFormat.value = provider.kvCacheEngine || '';
            cacheFormat.setAttribute('aria-label', `${provider.name} ${t('KV Cache 适配')}`);
            cacheFormat.addEventListener('change', () => { provider.kvCacheEngine = cacheFormat.value; });
            cacheLabel.append(cacheFormat);
            body.append(cacheLabel);
            const cacheNote = el('p', 'model-empty-note', t('真实 KV 必须显式选择本地引擎；自动模式不会把普通兼容服务误判为 llama.cpp 或 vLLM。'));
            body.append(cacheNote);
            function syncProtocolFields() {
                const display = provider.protocol === 'gemini' ? 'none' : '';
                reasoningLabel.style.display = display;
                cacheLabel.style.display = display;
                cacheNote.style.display = display;
            }
            syncProtocolFields();
            const keySection = el('div', 'model-key-section');
            const keyHeader = el('div', 'model-subsection-head');
            keyHeader.append(el('strong', '', t('API 密钥')), el('span', 'model-provider-meta', t('本机加密保存 · {0}/{1}', (provider.keys || []).length, 12)));
            const addKey = el('button', 'quiet model-compact-button', '+');
            addKey.type = 'button';
            addKey.title = t('添加密钥');
            addKey.setAttribute('aria-label', t('添加密钥'));
            addKey.onclick = () => {
                const keyID = `key-${(window.crypto?.randomUUID?.() || `${Date.now()}-${Math.random().toString(36).slice(2)}`).replace(/[^a-zA-Z0-9_-]/g, '').slice(0, 42)}`;
                const newKey = { id: keyID, label: t('密钥 {0}', (provider.keys || []).length + 1), hasKey: false };
                provider.keys ||= [];
                provider.keys.push(newKey);
                provider.activeKeyId = keyID;
                renderModelList();
            };
            addKey.disabled = (provider.keys || []).length >= 12;
            keyHeader.append(addKey);
            keySection.append(keyHeader);
            if (!(provider.keys || []).length)
                keySection.append(el('p', 'model-empty-note', t('本机服务可不填；云服务请添加密钥。')));
            for (const key of provider.keys || []) {
                const keyRow = el('div', 'model-key-row');
                const keySelect = el('button', 'model-key-select' + (provider.activeKeyId === key.id ? ' active' : ''), provider.activeKeyId === key.id ? '●' : '○');
                keySelect.type = 'button';
                keySelect.title = t('设为当前密钥');
                keySelect.setAttribute('aria-pressed', String(provider.activeKeyId === key.id));
                keySelect.onclick = () => { provider.activeKeyId = key.id; renderModelList(); };
                const keyName = el('input', 'model-key-name');
                keyName.value = key.label;
                keyName.maxLength = 48;
                keyName.setAttribute('aria-label', t('密钥名称'));
                keyName.addEventListener('input', () => { key.label = keyName.value; });
                const secret = el('input', 'model-key-secret');
                secret.type = 'password';
                secret.autocomplete = 'new-password';
                secret.spellcheck = false;
                secret.placeholder = key.hasKey ? t('已加密保存；留空保持不变') : t('粘贴 API 密钥');
                secret.value = draft.providerSecrets.get(`${provider.id}:${key.id}`) || '';
                secret.setAttribute('aria-label', `${provider.name} · ${key.label} · ${t('API 密钥')}`);
                secret.addEventListener('input', () => draft.providerSecrets.set(`${provider.id}:${key.id}`, secret.value));
                const keyStatus = el('span', 'model-key-status' + (key.hasKey ? ' saved' : ''), key.hasKey ? t('已保存') : t('未保存'));
                const deleteKey = el('button', 'model-icon-action danger', '×');
                deleteKey.type = 'button';
                deleteKey.title = t('删除密钥');
                deleteKey.setAttribute('aria-label', t('删除密钥'));
                deleteKey.onclick = () => { provider.keys = provider.keys.filter((item) => item !== key); draft.providerSecrets.delete(`${provider.id}:${key.id}`); if (provider.activeKeyId === key.id)
                    provider.activeKeyId = provider.keys[0]?.id || ''; renderModelList(); };
                keyRow.append(keySelect, keyName, secret, keyStatus, deleteKey);
                keySection.append(keyRow);
            }
            body.append(keySection);
            const modelsHead = el('div', 'model-subsection-head model-models-heading');
            modelsHead.append(el('strong', '', t('模型')), el('span', 'model-provider-meta', t('切换当前模型后立即生效')));
            const fetch = el('button', 'quiet model-compact-button', '⟳');
            fetch.type = 'button';
            fetch.title = t('自动获取模型');
            fetch.setAttribute('aria-label', t('自动获取模型'));
            fetch.onclick = action(async () => {
                fetch.disabled = true;
                try {
                    const data = await api('/models', { method: 'POST', body: JSON.stringify({ providerId: provider.id, baseURL: provider.baseURL, protocol: provider.protocol || 'openai-compatible', apiKey: draft.providerSecrets.get(`${provider.id}:${provider.activeKeyId}`) || '' }) });
                    let added = 0;
                    for (const id of data.models || []) {
                        if (draft.models.some((model) => model.id === id))
                            continue;
                        draft.models.push({ id, name: id, providerId: provider.id, contextWindow: 65536 });
                        added++;
                        if (!draft.activeModel)
                            draft.activeModel = id;
                    }
                    renderModelList();
                    toast(t('获取到 {0} 个模型，新增 {1} 个', (data.models || []).length, added));
                }
                finally {
                    fetch.disabled = false;
                }
            });
            modelsHead.append(fetch);
            body.append(modelsHead);
            const addRow = el('div', 'model-add-row');
            const modelID = el('input');
            modelID.type = 'text';
            modelID.placeholder = t('模型 ID，例如 deepseek-chat');
            modelID.setAttribute('aria-label', t('模型 ID'));
            const addModel = el('button', 'quiet model-compact-button', '+');
            addModel.type = 'button';
            addModel.title = t('添加模型');
            addModel.setAttribute('aria-label', t('添加模型'));
            addModel.onclick = () => {
                const id = modelID.value.trim();
                if (!id) {
                    toast(t('请输入模型 ID'));
                    modelID.focus();
                    return;
                }
                if (draft.models.length >= 64) {
                    toast(t('模型最多 64 个'));
                    return;
                }
                if (draft.models.some((model) => model.id === id)) {
                    toast(t('模型 ID 重复：{0}', id));
                    return;
                }
                draft.models.push({ id, name: id, providerId: provider.id, contextWindow: 65536 });
                if (!draft.activeModel)
                    draft.activeModel = id;
                renderModelList();
            };
            modelID.addEventListener('keydown', (event) => { if (event.key === 'Enter') {
                event.preventDefault();
                addModel.click();
            } });
            addRow.append(modelID, addModel);
            body.append(addRow);
            for (const model of providerModels) {
                const modelRow = el('div', 'model-row-compact' + (model.id === draft.activeModel ? ' active' : ''));
                const active = el('button', 'model-key-select' + (model.id === draft.activeModel ? ' active' : ''), model.id === draft.activeModel ? '●' : '○');
                active.type = 'button';
                active.title = t('设为当前模型');
                active.setAttribute('aria-pressed', String(model.id === draft.activeModel));
                active.onclick = () => { draft.activeModel = model.id; renderModelList(); };
                const modelInput = el('input', 'model-id-input');
                modelInput.value = model.id;
                modelInput.maxLength = 64;
                modelInput.setAttribute('aria-label', t('模型 ID'));
                modelInput.addEventListener('change', () => {
                    const id = modelInput.value.trim();
                    if (!id) {
                        modelInput.value = model.id;
                        return;
                    }
                    if (draft.models.some((other) => other !== model && other.id === id)) {
                        toast(t('模型 ID 重复：{0}', id));
                        modelInput.value = model.id;
                        return;
                    }
                    const oldID = model.id;
                    model.id = id;
                    if (draft.activeModel === oldID)
                        draft.activeModel = id;
                });
                const displayName = el('input', 'model-name-input');
                displayName.value = model.name || model.id;
                displayName.maxLength = 32;
                displayName.placeholder = t('显示名称');
                displayName.setAttribute('aria-label', t('模型显示名称'));
                displayName.addEventListener('input', () => { model.name = displayName.value; });
                const advanced = el('details', 'model-advanced');
                const summary = el('summary', '', t('高级参数与能力'));
                advanced.append(summary);
                const context = el('input', 'model-context-input');
                context.type = 'number';
                context.min = 1024;
                context.max = 2097152;
                context.step = 1;
                context.value = model.contextWindow || 65536;
                context.setAttribute('aria-label', t('上下文窗口'));
                context.addEventListener('input', () => { const value = parseInt(context.value, 10); if (Number.isInteger(value))
                    model.contextWindow = value; });
                const contextLabel = el('label', 'model-provider-field', t('上下文窗口（tokens）'));
                contextLabel.append(context);
                advanced.append(contextLabel);
                const voiceAPI = el('select');
                voiceAPI.setAttribute('aria-label', model.id + ': ' + t('语音接口（自动识别不准时设置）'));
                for (const [value, label] of [['', '自动识别'], ['openai-realtime', 'OpenAI Realtime'], ['openai-speech', 'OpenAI Speech'], ['qwen-tts', '千问 TTS'], ['qwen-realtime', '千问实时通话'], ['mimo-tts', 'MiMo TTS']]) {
                    const option = el('option', '', t(label));
                    option.value = value;
                    voiceAPI.append(option);
                }
                voiceAPI.value = model.voiceAPI || '';
                voiceAPI.onchange = () => { model.voiceAPI = voiceAPI.value; };
                const voiceField = el('label', 'model-provider-field', t('语音接口'));
                voiceField.append(voiceAPI);
                advanced.append(voiceField);
                model.capabilities ||= {};
                if (model.vision && !model.capabilities.vision)
                    model.capabilities.vision = 'supported';
                const capabilities = el('div', 'model-capabilities');
                for (const [key, label] of [['tool_calls', t('工具调用')], ['vision', t('图片输入')], ['structured_output', t('结构化输出')], ['reasoning', t('推理参数')], ['audio_input', t('音频输入')], ['audio_output', t('音频输出')]]) {
                    const field = el('label', 'model-capability');
                    field.append(el('span', '', label));
                    const select = el('select');
                    select.setAttribute('aria-label', `${model.id}: ${label}`);
                    for (const [value, text] of [['unknown', t('未知')], ['supported', t('支持')], ['unsupported', t('不支持')]])
                        select.add(new Option(text, value));
                    select.value = model.capabilities[key] || 'unknown';
                    select.addEventListener('change', () => { if (select.value === 'unknown')
                        delete model.capabilities[key];
                    else
                        model.capabilities[key] = select.value; if (key === 'vision')
                        model.vision = select.value === 'supported'; });
                    field.append(select);
                    capabilities.append(field);
                }
                advanced.append(capabilities);
                const del = el('button', 'model-icon-action danger', '×');
                del.type = 'button';
                del.title = t('删除模型');
                del.setAttribute('aria-label', t('删除模型'));
                del.onclick = () => { draft.models = draft.models.filter((item) => item !== model); if (draft.activeModel === model.id)
                    draft.activeModel = draft.models[0]?.id || ''; renderModelList(); };
                modelRow.append(active, modelInput, displayName, advanced, del);
                body.append(modelRow);
            }
            card.append(body);
        }
        host.append(card);
    }
}
/* ── 上下文统计：与 /context-preview 共用服务端请求构造，避免浏览器自行猜测。 ── */
function fmtTokens(n) { return window.AideModelTokenChart.formatTokens(n); }
state.contextMeterSeq = state.contextMeterSeq || { value: 0 };
state.contextMeterKey = state.contextMeterKey || '';
state.contextMeterDraft = state.contextMeterDraft || false;
function contextMeterKey() {
    const messages = state.session?.messages || [];
    const signature = messages.map((m) => [m.role, (m.content || '').length, (m.toolCalls || []).map((c) => (c.function?.arguments || '').length).join(',')].join(':')).join('|');
    const session = state.session;
    const lastRun = session?.runs?.at(-1);
    const anchor = lastRun?.contextAnchor;
    return [state.config?.workspaceId || '', session?.id || 'new', session?.messagesTotal ?? messages.length, session?.compactedMessages || 0,
        session?.compactedAt || '', (session?.compact || '').length, anchor?.headerFingerprint || '',
        anchor?.usage?.prompt || 0, anchor?.usage?.completion || 0, anchor?.promptEstimate || 0, anchor?.scope || '',
        JSON.stringify(sessionModelPreferences()), activeModel()?.contextWindow || 0, window.AideParallelChat?.value(state.mode, session?.kind === 'assistant') || 1, state.mode || 'chat', state.workflowPhase || '', !!window.aideAvatarEnabled?.(), signature].join('~');
}
function contextUsageTotal(usage) {
    return Math.max(0, Number(usage?.total) || (Number(usage?.prompt) || 0) + (Number(usage?.completion) || 0));
}
function formatUsageTokens(value) {
    return fmtTokens(value);
}
function currentContextUsage() {
    const runs = state.session?.runs || [];
    if (contextUsageTotal(state.session?.sessionUsage) > 0)
        return { usage: state.session.sessionUsage, lifetime: true };
    // Older servers may omit lifetime usage; never present a paginated run as the session total.
    const run = [...runs].reverse().find((run) => contextUsageTotal(run.usage) > 0);
    return { usage: run?.usage || null, lifetime: false };
}
function latestRequestContext() {
    const run = state.session?.runs?.at(-1);
    if (!run)
        return null;
    const anchor = run.contextAnchor;
    if (anchor)
        return { label: anchor.scope === 'parallel_merge' ? '最近主汇总请求' : '最近主请求', inputEstimate: anchor.promptEstimate, contextWindow: anchor.contextWindow, usage: anchor.usage };
    const progress = run.parallel;
    if (progress?.mainContext)
        return { label: '最近主汇总请求', ...progress.mainContext };
    if (progress?.plannerContext)
        return { label: '最近规划请求', ...progress.plannerContext };
    return null;
}
function renderParallelContextDetail(detail) {
    const run = state.session?.runs?.at(-1);
    if (!(run?.parallelism > 1))
        return;
    const row = (label, context) => {
        if (context)
            detail.append(el('p', 'context-card-actual', label + ' · ' + requestContextReadout(context)));
    };
    row(t('标题辅助请求'), run.topicContext);
    const progress = run.parallel;
    const history = progress?.plannerHistory || [];
    history.forEach((context, index) => row(t('第 {0} 轮规划请求', index + 1), context));
    if (!history.length || JSON.stringify(history.at(-1)) !== JSON.stringify(progress.plannerContext))
        row(t('规划请求'), progress?.plannerContext);
}
function requestContextReadout(request) {
    if (!request)
        return t('暂无逐请求数据');
    const actual = !request.usage?.estimated && request.usage?.prompt > 0;
    const input = actual ? request.usage.prompt : request.inputEstimate;
    if (!Number.isFinite(input))
        return t('暂无逐请求数据');
    const output = actual ? request.usage.completion || 0 : 0;
    const parts = [actual ? t('上游实际') : t('估算'), t('输入 {0}', fmtTokens(input))];
    if (actual)
        parts.push(t('输出 {0}', fmtTokens(output)));
    if (request.contextWindow > 0) {
        parts.push(t('窗口 {0}', fmtTokens(request.contextWindow)));
        if (input + output > request.contextWindow)
            parts.push(t('超过该次配置窗口'));
    }
    else {
        parts.push(t('未记录当时窗口'));
    }
    return parts.join(' · ');
}
function paintSavedCompaction() {
    const session = state.session;
    const saved = session?.lastCompaction;
    const folded = session?.compactedMessages || 0;
    const lines = [];
    if (folded > 0)
        lines.push(t('累计折叠 {0} 条早期消息', folded));
    if (saved) {
        lines.push(t('上次折叠 {0} 条，保留 {1} 条', saved.folded, saved.kept));
        if (saved.beforeTokens > 0 && Number.isFinite(saved.afterTokens)) {
            const before = saved.beforeTokens, after = saved.afterTokens;
            lines.push(t('活动历史估算 {0} → {1} tokens', before.toLocaleString(), after.toLocaleString()));
            if (before > after)
                lines.push(t('减少约 {0}%', Math.round((before - after) / before * 100)));
        }
    }
    if (session?.compactedAt) {
        const when = new Date(session.compactedAt);
        if (Number.isFinite(when.getTime()))
            lines.push(when.toLocaleString());
    }
    $('context-saved-compaction').textContent = lines.length ? lines.join(' · ') : t('暂无已保存的压缩记录');
}
function paintContextUsage(data) {
    const { usage, lifetime } = currentContextUsage();
    const run = state.session?.runs?.at(-1);
    const scopeLabel = t(lifetime || !usage ? '会话消耗' : '最近任务消耗');
    $('context-card-label').textContent = scopeLabel;
    $('context-usage-heading').textContent = scopeLabel;
    $('context-stat').textContent = usage ? formatUsageTokens(contextUsageTotal(usage)).replace(/\.0(?=[KMB])/, '') : '—';
    $('context-usage-kind').textContent = usage?.estimated ? t('含估算') : '';
    const totalDetail = usage ? t('输入 {0} tokens · 输出 {1} tokens · 合计 {2} tokens', (usage.prompt || 0).toLocaleString(), (usage.completion || 0).toLocaleString(), contextUsageTotal(usage).toLocaleString()) : t('等待上游用量回传');
    $('context-usage-summary').textContent = totalDetail + (usage ? ' · ' + t(usage.estimated ? '含估算' : '上游实际') : '');
    const runUsage = run?.usage;
    const runSummary = $('context-run-summary');
    runSummary.hidden = !(lifetime && contextUsageTotal(runUsage) > 0);
    $('context-run-label').textContent = t('最近任务');
    $('context-run-total').textContent = runSummary.hidden ? '' : t('{0} tokens', contextUsageTotal(runUsage).toLocaleString());
    paintSavedCompaction();
    const request = latestRequestContext();
    $('context-request-summary').textContent = (request?.label ? t(request.label) + ' · ' : '') + requestContextReadout(request);
    renderContextRuntime(run);
    paintContextUsageRings(run, request);
    if ($('context-usage-dialog').open) {
        paintContextEnvironmentList(run, request);
        const detail = $('context-card-detail');
        detail.replaceChildren();
        renderParallelContextDetail(detail);
    }
    renderContextCompactionState($('context-compaction-slot'));
}
function renderContextMeter(data, isDraft) {
    if (!data?.breakdown && !(isDraft && data?.draftNotice))
        return;
    state.contextMeter = data;
    state.contextMeterDraft = !!isDraft;
    if (isDraft) {
        state.contextMeterKey = '';
        ++state.contextMeterSeq.value;
        state.contextMeterController?.abort();
        state.contextMeterPendingKey = '';
    }
    paintContextUsage(data);
}
const contextCompactionTimers = new Map();
const environmentCompactionTimers = new Map();
const contextCompactionElapsedTimers = new Map();
function isTerminalContextCompaction(phase) {
    return phase === 'completed' || phase === 'failed' || phase === 'cancelled';
}
function sessionCompactionVisualState(sessionID) {
    const event = state.contextCompactions.get(sessionID);
    if (!event || (event.phase !== 'started' && event.phase !== 'folding'))
        return '';
    return Date.now() - (event.updatedAt || event.startedAt || Date.now()) >= 180_000 ? 'stalled' : 'compacting';
}
function renderSessionCompactionIndicators() {
    document.querySelectorAll('.session-item[data-session-id], .assistant-entry[data-session-id]').forEach((item) => {
        const visual = sessionCompactionVisualState(item.dataset.sessionId);
        item.classList.toggle('compacting', visual === 'compacting');
        item.classList.toggle('compaction-stalled', visual === 'stalled');
        if (visual)
            item.dataset.compactionState = visual;
        else
            delete item.dataset.compactionState;
        const activity = item.querySelector?.('.session-activity-badge');
        if (activity) {
            const kind = item.classList.contains('loading') ? 'loading' : visual;
            const labels = { loading: '载入中', compacting: '整理中', stalled: '整理停滞' };
            activity.hidden = !kind;
            activity.dataset.activity = kind || '';
            activity.textContent = kind ? t(labels[kind]) : '';
        }
    });
}
const contextCompactionWatches = new Map();
function clearContextCompactionState(sessionID) {
    const id = sessionID || state.session?.id || '';
    if (!id)
        return;
    state.contextCompactions.delete(id);
    clearTimeout(contextCompactionTimers.get(id));
    contextCompactionTimers.delete(id);
    clearInterval(contextCompactionElapsedTimers.get(id));
    contextCompactionElapsedTimers.delete(id);
    renderSessionCompactionIndicators();
    if (state.session?.id !== id)
        return;
    const card = $('context-card');
    card?.classList.remove('is-compacting', 'was-compacted', 'is-compaction-stalled', 'is-compaction-failed');
    if (card)
        delete card.dataset.compactionDetail;
    renderContextCompactionState($('context-card-detail'));
}
function ensureContextCompactionWatch(sessionID) {
    if (!sessionID)
        return null;
    return contextCompactionWatches.get(sessionID) || startContextCompactionWatch(sessionID);
}
function startContextCompactionWatch(sessionID) {
    const existing = contextCompactionWatches.get(sessionID);
    if (existing)
        return existing;
    let stopped = false;
    let inFlight = null;
    let timer = null;
    const watchStartedAt = Date.now();
    const finish = () => {
        if (stopped)
            return;
        stopped = true;
        clearInterval(timer);
        contextCompactionWatches.delete(sessionID);
    };
    const refresh = async (force = false) => {
        if (stopped && !force)
            return;
        if (inFlight) {
            await inFlight;
            if (force)
                return refresh(true);
            return;
        }
        inFlight = (async () => {
            try {
                const data = await api(`/sessions/${sessionID}/compaction-progress`);
                if (!data?.event?.phase) {
                    const local = state.contextCompactions.get(sessionID);
                    if (local && !isTerminalContextCompaction(local.phase) && Date.now() - (local.at || 0) > 3000) {
                        // 服务端已没有这条压缩记录（完成清理、重启或压缩线程退出）：
                        // 不能把上一次的快照当成仍在进行，否则卡片会永久停在“等待模型返回”。
                        clearContextCompactionState(sessionID);
                        finish();
                    }
                    return;
                }
                const terminal = isTerminalContextCompaction(data.event.phase);
                if (!terminal || Number(data.updatedAt || 0) >= watchStartedAt) {
                    showContextCompaction({ ...data.event, updatedAt: Number(data.updatedAt || 0) });
                }
                if (terminal)
                    finish();
            }
            catch (_) { /* Status polling must never block or fail task submission. */ }
        })();
        try {
            await inFlight;
        }
        finally {
            inFlight = null;
        }
    };
    void refresh();
    timer = setInterval(() => { void refresh(); }, 650);
    const stop = async () => {
        finish();
        if (inFlight)
            await inFlight;
    };
    contextCompactionWatches.set(sessionID, stop);
    return stop;
}
function showEnvironmentCompaction(event) {
    const environmentId = String(event?.environmentId || '');
    if (!environmentId)
        return false;
    const run = [...(state.session?.runs || [])].reverse().find((item) => item?.environments?.results?.some((result) => result?.id === environmentId));
    const result = run?.environments?.results?.find((item) => item?.id === environmentId);
    if (!result)
        return false;
    const previous = result.compaction;
    const record = {
        ...event,
        startedAt: Number(event.startedAt) || Number(previous?.startedAt) || Date.now(),
        updatedAt: Number(event.updatedAt) || Date.now(),
    };
    result.compaction = record;
    clearTimeout(environmentCompactionTimers.get(environmentId));
    const terminal = isTerminalContextCompaction(record.phase);
    const timer = setTimeout(() => {
        if (result.compaction?.updatedAt !== record.updatedAt)
            return;
        // Preserve the last recorded worker outcome for its assignment detail.
        environmentCompactionTimers.delete(environmentId);
        paintContextCompactionRings();
    }, terminal ? 10000 : 180000);
    environmentCompactionTimers.set(environmentId, timer);
    paintContextCompactionRings();
    return true;
}
function showContextCompaction(event) {
    if (!event || !event.phase)
        return;
    const targetSession = event.sessionId || state.session?.id || '';
    if (!targetSession)
        return;
    const previous = state.contextCompactions.get(targetSession);
    const startedAt = event.startedAt || previous?.startedAt || ((event.phase === 'started' || event.phase === 'folding') ? Date.now() : 0);
    const record = {
        ...event,
        startedAt,
        updatedAt: Number(event.updatedAt) || Date.now(),
        at: Date.now(),
        sessionId: targetSession,
    };
    state.contextCompactions.set(targetSession, record);
    clearTimeout(contextCompactionTimers.get(targetSession));
    const running = event.phase === 'started' || event.phase === 'folding';
    renderSessionCompactionIndicators();
    if (running && !contextCompactionElapsedTimers.has(targetSession)) {
        contextCompactionElapsedTimers.set(targetSession, setInterval(() => {
            if (state.session?.id === targetSession)
                renderContextCompactionState($('context-card-detail'));
        }, 1000));
    }
    if (!running) {
        clearInterval(contextCompactionElapsedTimers.get(targetSession));
        contextCompactionElapsedTimers.delete(targetSession);
    }
    if (isTerminalContextCompaction(event.phase)) {
        const stamp = record.at;
        const timer = setTimeout(() => {
            if (state.contextCompactions.get(targetSession)?.at !== stamp)
                return;
            state.contextCompactions.delete(targetSession);
            contextCompactionTimers.delete(targetSession);
            clearInterval(contextCompactionElapsedTimers.get(targetSession));
            contextCompactionElapsedTimers.delete(targetSession);
            renderSessionCompactionIndicators();
            if (state.session?.id !== targetSession)
                return;
            $('context-card')?.classList.remove('was-compacted', 'is-compacting', 'is-compaction-stalled', 'is-compaction-failed');
            if ($('context-card'))
                delete $('context-card').dataset.compactionDetail;
            renderContextCompactionState($('context-card-detail'));
            if (state.contextMeter && !state.contextMeterDraft)
                renderContextMeter(state.contextMeter, false);
        }, 10000);
        contextCompactionTimers.set(targetSession, timer);
    }
    if (targetSession !== (state.session?.id || ''))
        return;
    const card = $('context-card');
    if (!card)
        return;
    card.classList.toggle('is-compacting', event.phase === 'started' || event.phase === 'folding');
    card.classList.toggle('was-compacted', event.phase === 'completed');
    renderContextCompactionState($('context-card-detail'));
    if (running)
        ensureContextCompactionWatch(targetSession);
}
function renderContextCompactionState(detail) {
    renderSessionCompactionIndicators();
    detail = $('context-compaction-slot') || detail;
    if (!detail)
        return;
    const sessionID = state.session?.id || '';
    const event = state.contextCompactions.get(sessionID);
    const card = $('context-card');
    const inProgress = event?.phase === 'started' || event?.phase === 'folding';
    const inlineState = $('context-request-state');
    const stalledForMs = inProgress ? Math.max(0, Date.now() - (event.updatedAt || event.startedAt || Date.now())) : 0;
    const stalled = inProgress && stalledForMs >= 180_000;
    const running = inProgress && !stalled;
    const failed = event?.phase === 'failed';
    const cancelled = event?.phase === 'cancelled';
    const count = state.session?.compactedMessages || 0;
    if (inlineState) {
        const label = stalled ? t('压缩停滞') : running ? t('压缩中') : failed ? t('压缩失败') : cancelled ? t('压缩已取消') : event?.phase === 'completed' ? t(event.folded || event.afterTokens ? '压缩完成' : '无需压缩') : count > 0 ? t('已折叠 {0} 条', count) : '';
        inlineState.hidden = !label;
        inlineState.textContent = label;
        inlineState.dataset.state = stalled ? 'stalled' : running ? 'compacting' : failed ? 'failed' : cancelled ? 'cancelled' : 'idle';
        inlineState.title = event?.text || label;
    }
    const trigger = $('context-compaction-action');
    if (trigger) {
        trigger.disabled = !sessionID || !!inProgress;
        trigger.hidden = !!failed || !!stalled;
    }
    card?.classList.toggle('is-compacting', !!running);
    card?.classList.toggle('is-compaction-stalled', !!stalled);
    card?.classList.toggle('is-compaction-failed', failed || stalled);
    card?.classList.toggle('was-compacted', event?.phase === 'completed');
    if (card) {
        if (!event)
            delete card.dataset.compactionDetail;
        else if (inProgress)
            card.dataset.compactionDetail = ' · ◌ ' + t('上下文压缩中');
        else if (event.phase === 'completed')
            card.dataset.compactionDetail = ' · ✓ ' + (event.text || t('压缩完成'));
        else
            card.dataset.compactionDetail = ' · × ' + (event.text || t('压缩失败，原会话内容已保留'));
    }
    for (const retry of [$('context-compaction-retry'), $('context-ring-retry')]) {
        if (retry) {
            retry.hidden = !(failed || stalled);
            retry.disabled = !!inProgress && !stalled;
        }
    }
    detail.querySelectorAll('.context-compaction-status').forEach((row) => row.remove());
    paintContextCompactionRings();
    if (!event)
        return;
    const row = el('div', 'context-compaction-status ' + (stalled ? 'stalled' : (running ? 'running' : event.phase)));
    row.setAttribute('role', 'status');
    row.setAttribute('aria-live', inProgress ? 'off' : 'polite');
    if (inProgress) {
        row.append(el('span', 'context-compaction-stall-icon', stalled ? 'Ⅱ' : '◌'));
        const stage = event.phase === 'folding' ? t('正在保存摘要') : event.batchStage === 'reduce' ? t('正在合并摘要') : t('正在整理早期消息');
        let progress = stalled ? t('进度已停滞 · 最近 {0} 分钟无更新，仍在等待模型返回', Math.floor(stalledForMs / 60_000)) : stage;
        if (event.batch > 0 && event.batches > 0)
            progress += ' · ' + t('批次 {0}/{1}', event.batch, event.batches);
        if (event.retryAttempt > 0)
            progress += ' · ' + t('第 {0} 次重试', event.retryAttempt);
        row.append(el('span', '', progress));
        const detailText = event.folded > 0
            ? t('{0} 条早期消息 · 当前约 {1}', event.folded, fmtTokens(event.beforeTokens || 0))
            : (event.beforeTokens > 0 ? t('当前约 {0}', fmtTokens(event.beforeTokens)) : '');
        if (detailText)
            row.append(el('strong', '', detailText));
        const elapsedSeconds = Math.max(0, Math.floor((Date.now() - (event.startedAt || event.at || Date.now())) / 1000));
        const elapsedText = elapsedSeconds < 60
            ? t('已用时 {0} 秒', elapsedSeconds)
            : t('已用时 {0} 分 {1} 秒', Math.floor(elapsedSeconds / 60), elapsedSeconds % 60);
        row.append(el('strong', 'context-compaction-elapsed', elapsedText));
    }
    else if (event.phase === 'completed') {
        row.append(el('span', 'context-compaction-check', '✓'));
        row.append(el('span', '', event.folded ? t(event.preflight ? '发送前已压缩 {0} 条 · 活动上下文估算' : '已压缩 {0} 条 · 活动上下文估算', event.folded) : (event.text || t('无需压缩'))));
        if (event.beforeTokens > 0 && Number.isFinite(event.afterTokens)) {
            row.append(el('strong', '', t('活动历史估算 {0} → {1} tokens', event.beforeTokens.toLocaleString(), event.afterTokens.toLocaleString())));
        }
    }
    else {
        row.append(el('span', 'context-compaction-check', ''));
        row.append(el('span', '', event.text || t('压缩未完成，原会话内容已保留')));
    }
    detail.append(row);
}
function contextMeterScope() {
    return JSON.stringify([state.config?.workspaceId || '', state.session?.id || '']);
}
function contextMeterTransitioning() {
    return !!state.pendingSessionId && state.pendingSessionId !== state.session?.id;
}
function contextRunDuration(run) {
    const started = Date.parse(run?.created || '');
    if (!Number.isFinite(started))
        return '';
    const active = ['running', 'awaiting_clarification', 'awaiting_approval', 'queued'].includes(run?.status);
    let ended = active ? Date.now() : 0;
    if (!active) {
        const records = [
            ...(run?.orchestrationEvents || []),
            ...(run?.requestSnapshots || []),
            ...(run?.toolUses || []),
            ...(run?.parallel?.parts || []),
        ];
        for (const record of records) {
            const stamp = Date.parse(record?.completedAt || '');
            if (Number.isFinite(stamp))
                ended = Math.max(ended, stamp);
        }
    }
    if (!ended || ended < started)
        return '';
    const seconds = Math.max(0, Math.floor((ended - started) / 1000));
    const hours = Math.floor(seconds / 3600);
    const minutes = Math.floor((seconds % 3600) / 60);
    const rest = seconds % 60;
    return hours > 0
        ? hours + ':' + String(minutes).padStart(2, '0') + ':' + String(rest).padStart(2, '0')
        : minutes + ':' + String(rest).padStart(2, '0');
}
function renderContextRuntime(run) {
    const node = $('context-runtime');
    if (!node)
        return;
    const duration = contextRunDuration(run);
    node.textContent = duration ? t('运行时间') + ' ' + duration : '';
    node.title = duration ? t('运行时间') + ' ' + duration : '';
    const compact = $('context-runtime-compact');
    compact.textContent = duration;
    compact.title = node.title;
    compact.setAttribute('aria-label', node.title);
}
setInterval(() => {
    const run = state.session?.runs?.at(-1);
    if (['running', 'awaiting_clarification', 'awaiting_approval', 'queued'].includes(run?.status))
        renderContextRuntime(run);
}, 1000);
function contextCompactionForLane(lane) {
    if (lane?.main)
        return state.session?.id ? state.contextCompactions.get(state.session.id) : null;
    return lane?.result?.compaction || lane?.part?.compaction || null;
}
function paintContextCompactionRing(ring, lane) {
    const compaction = contextCompactionForLane(lane);
    const phase = compaction?.phase || '';
    const active = phase === 'started' || phase === 'folding';
    const updatedAt = Number(compaction?.updatedAt) || 0;
    const stalled = active && updatedAt > 0 && Date.now() - updatedAt >= 180000;
    let label = '';
    if (active)
        label = t(stalled ? '压缩停滞' : '压缩中');
    if (phase === 'completed')
        label = compaction.folded || compaction.afterTokens ? t('压缩完成') : t('无需压缩');
    if (phase === 'failed' || phase === 'cancelled')
        label = t(phase === 'failed' ? '压缩失败' : '压缩已取消');
    if (label && compaction.beforeTokens > 0 && Number.isFinite(compaction.afterTokens))
        label += ' · ' + t('活动历史估算 {0} → {1} tokens', compaction.beforeTokens.toLocaleString(), compaction.afterTokens.toLocaleString());
    else if (label && compaction.text)
        label += ' · ' + compaction.text;
    ring.dataset.compactionState = phase ? (stalled ? 'stalled' : phase) : '';
    if (ring.dataset.slot !== undefined) {
        const recent = !updatedAt || Date.now() - updatedAt <= 10000;
        ring.classList.toggle('is-compacting', active && !stalled);
        ring.classList.toggle('is-compaction-stalled', stalled);
        ring.classList.toggle('was-compacted', phase === 'completed' && recent && !!(compaction.folded || compaction.afterTokens));
        ring.classList.toggle('is-compaction-failed', phase === 'failed' && recent);
        ring._ringDescription = [ring._laneDescription, label].filter(Boolean).join(' · ');
        ring.setAttribute('aria-label', ring._ringDescription);
        const tip = $('context-ring-tip');
        if (tip.dataset.slot === ring.dataset.slot)
            tip.textContent = ring._ringDescription;
    }
    else {
        const stateLabel = ring.querySelector('.context-lane-compaction');
        stateLabel.textContent = label;
        stateLabel.hidden = !label;
    }
}
function paintContextCompactionRings() {
    for (const host of [$('context-parallel-rings'), $('context-environment-list')]) {
        if (host)
            for (const node of host.children)
                paintContextCompactionRing(node, node._aideContextLane);
    }
}
function contextRingButton(index) {
    const ring = el('button', 'usage-ring');
    ring.type = 'button';
    ring.dataset.slot = String(index);
    ring.setAttribute('aria-controls', 'context-ring-tip');
    ring.setAttribute('aria-expanded', 'false');
    ring.append(el('span', 'usage-ring-face'), el('span', 'usage-ring-center'));
    const tip = $('context-ring-tip');
    const show = () => {
        ring.parentElement?.children[tip.dataset.slot]?.setAttribute('aria-expanded', 'false');
        tip.dataset.slot = ring.dataset.slot;
        tip.textContent = ring._ringDescription;
        tip.hidden = false;
        ring.setAttribute('aria-expanded', 'true');
    };
    const hide = () => {
        ring.setAttribute('aria-expanded', 'false');
        if (tip.dataset.slot !== ring.dataset.slot)
            return;
        tip.hidden = true;
        delete tip.dataset.slot;
    };
    ring.onpointerenter = (event) => { if (event.pointerType !== 'touch')
        show(); };
    ring.onpointerleave = () => { if (document.activeElement !== ring)
        hide(); };
    ring.onfocus = show;
    ring.onblur = hide;
    ring.onclick = () => { ring.focus(); show(); };
    ring.onkeydown = (event) => { if (event.key === 'Escape' && !tip.hidden) {
        event.stopPropagation();
        hide();
    } };
    return ring;
}
function paintContextUsageRings(run, request) {
    const host = $('context-parallel-rings');
    const environments = run?.environments;
    const count = Math.max(1, Math.min(10, Number(environments?.capacity || run?.parallelism) || 1));
    const isLegacyAnalysis = !environments && count > 1 && !!run?.parallel?.parts?.length;
    let jobs = environments?.results || [];
    if (jobs.length > count - 1) {
        // The service has job IDs, not numbered slots. Keep active jobs visible as slots refill.
        const running = jobs.filter(job => job.status === 'running');
        const others = jobs.filter(job => job.status !== 'running');
        const remaining = Math.max(0, count - 1 - running.length);
        jobs = running.concat(remaining ? others.slice(-remaining) : []);
    }
    if (host.children.length !== count) {
        $('context-ring-tip').hidden = true;
        delete $('context-ring-tip').dataset.slot;
        host.replaceChildren(...Array.from({ length: count }, (_, index) => contextRingButton(index)));
    }
    host.style.setProperty('--ring-count', String(count));
    const statuses = { queued: '等待资源', running: '执行中', completed: '已完成', failed: '失败', cancelled: '已取消', interrupted: '已中断' };
    for (let i = 0; i < count; i++) {
        const main = i === 0 && !isLegacyAnalysis;
        const job = environments && i > 0 ? jobs[i - 1] : null;
        const part = isLegacyAnalysis ? run.parallel.parts[i] : null;
        const assignment = job || part;
        const context = main ? request : assignment?.context;
        const actual = !context?.usage?.estimated && context?.usage?.prompt > 0;
        const input = actual ? context.usage.prompt : context?.inputEstimate;
        const output = actual ? context.usage.completion || 0 : 0;
        const measured = Number.isFinite(input) && context?.contextWindow > 0;
        const percent = measured ? Math.max(0, Math.round((input + output) / context.contextWindow * 1000) / 10) : 0;
        const ring = host.children[i];
        ring.style.setProperty('--ring-progress', Math.min(100, percent) + '%');
        ring.dataset.contextState = context ? (actual ? 'actual' : 'estimated') : 'empty';
        ring.dataset.windowKnown = String(measured);
        const laneName = main ? t('主环境') : (environments ? t('执行环境 {0}', i + 1) : t('第 {0} 路', i + 1));
        const pieces = [laneName, t('容量 {0}', count), job?.assignment || part?.title];
        if (assignment?.status)
            pieces.push(t(statuses[assignment.status] || '未知'));
        pieces.push(!main && !assignment ? t('未分配执行环境') : requestContextReadout(context));
        if (measured)
            pieces.push(t('窗口占用 {0}%', percent));
        if (!context && contextUsageTotal(assignment?.usage) > 0)
            pieces.push(t('累计消耗') + ' ' + fmtTokens(contextUsageTotal(assignment.usage)));
        ring._laneDescription = pieces.filter(Boolean).join(' · ');
        ring._aideContextLane = { main, result: job, part };
    }
}
function paintContextEnvironmentList(run, request) {
    const host = $('context-environment-list');
    const group = $('context-environments');
    const environments = run?.environments;
    const capacity = Math.max(1, Number(environments?.capacity || run?.parallelism) || 1);
    group.hidden = capacity <= 1;
    host.replaceChildren();
    if (group.hidden)
        return;
    const jobs = environments?.results || [];
    const parts = run?.parallel?.parts || [];
    $('context-parallel-badge').textContent = t('容量 {0}', capacity);
    $('context-env-description').textContent = environments
        ? t('含主环境 · 活跃子环境 {0} · 已分配任务 {1}', environments.active || 0, jobs.length)
        : t('独立分析任务 {0} 个', parts.length);
    const statuses = { queued: '等待资源', running: '执行中', completed: '已完成', failed: '失败', cancelled: '已取消', interrupted: '已中断' };
    const appendLane = (label, context, lane, status) => {
        const item = el('li', 'context-lane');
        item._aideContextLane = lane;
        const name = el('strong', '', label);
        const description = el('small', '', requestContextReadout(context));
        const usage = contextUsageTotal(lane.result?.usage || lane.part?.usage);
        if (!context && usage > 0)
            description.textContent += ' · ' + t('累计消耗') + ' ' + fmtTokens(usage);
        item.append(name);
        if (status)
            item.append(el('span', 'context-lane-status', t(statuses[status] || '未知')));
        item.append(description);
        const stateLabel = el('span', 'context-lane-compaction');
        item.append(stateLabel);
        paintContextCompactionRing(item, lane);
        host.append(item);
    };
    appendLane(t('主环境'), request, { main: true });
    if (environments) {
        for (const [index, job] of jobs.entries()) {
            appendLane(job.assignment || t('执行环境 {0}', index + 1), job.context, { result: job }, job.status);
        }
    }
    else {
        for (const [index, part] of parts.entries()) {
            appendLane(part.title || t('第 {0} 路', index + 1), part.context, { part }, part.status);
        }
    }
}
function clearContextMeterDisplay() {
    $('context-card-label').textContent = t('会话消耗');
    $('context-stat').textContent = '—';
    $('context-usage-kind').textContent = '';
    const inline = $('context-request-state');
    inline.textContent = '';
    inline.hidden = true;
    inline.title = '';
    delete inline.dataset.state;
    $('context-compaction-slot').replaceChildren();
    $('context-saved-compaction').textContent = t('暂无已保存的压缩记录');
    $('context-compaction-action').disabled = true;
    $('context-compaction-action').hidden = false;
    $('context-compaction-retry').hidden = true;
    $('context-ring-retry').hidden = true;
    $('context-environments').open = false;
    $('context-environments').hidden = true;
    $('context-parallel-rings').replaceChildren();
    $('context-environment-list').replaceChildren();
    $('context-ring-tip').hidden = true;
    delete $('context-ring-tip').dataset.slot;
    $('context-card-detail').replaceChildren();
    $('context-usage-heading').textContent = t('会话消耗');
    $('context-usage-summary').textContent = t('等待上游用量回传');
    $('context-request-summary').textContent = t('暂无逐请求数据');
    $('context-run-summary').hidden = true;
    $('context-run-total').textContent = '';
    renderContextRuntime(null);
    const card = $('context-card');
    delete card.dataset.compactionDetail;
    card.classList.remove('is-compacting', 'was-compacted', 'is-compaction-stalled', 'is-compaction-failed');
    hideCtxTooltip();
}
function resetContextMeter() {
    cancelContextPreview();
    ++state.contextMeterSeq.value;
    state.contextMeterController?.abort();
    state.contextMeterController = null;
    state.contextMeterPendingKey = '';
    state.contextMeterKey = '';
    state.contextMeter = null;
    state.contextMeterDraft = false;
    state.contextPreview = null;
    state.previewOverLimit = false;
    state.previewFingerprint = '';
    state.contextMeterScope = contextMeterScope();
    $('context-preview').classList.add('hidden');
    $('context-preview').classList.remove('over');
    clearContextMeterDisplay();
    updateSendEnabled();
}
async function refreshContextMeter() {
    if (!state.config?.configured || state.contextMeterDraft || contextMeterTransitioning())
        return;
    const key = contextMeterKey();
    if (key === state.contextMeterKey && state.contextMeter) {
        renderContextMeter(state.contextMeter, false);
        return;
    }
    if (key === state.contextMeterPendingKey)
        return;
    state.contextMeterController?.abort();
    const controller = new AbortController();
    state.contextMeterController = controller;
    state.contextMeterPendingKey = key;
    state.contextMeter = null;
    paintContextUsage(null);
    const seq = ++state.contextMeterSeq.value;
    const strategy = sessionModelPreferences().strategy;
    const profile = strategy === 'auto' ? '' : sessionModelPreferences().profile;
    try {
        const data = await api('/context-preview', { method: 'POST', signal: controller.signal, body: JSON.stringify({ modelSelection: sessionModelPreferences(), sessionId: state.session?.id || '', parallelism: window.AideParallelChat?.value(state.mode, state.session?.kind === 'assistant') || 1, prompt: '', mode: state.mode || 'chat', strategy, profile, workflowPhase: state.workflowPhase || '', avatarFeedback: !!window.aideAvatarEnabled?.(), baseline: true }) });
        if (seq !== state.contextMeterSeq.value || contextMeterKey() !== key || state.contextMeterDraft || contextMeterTransitioning() || !state.config?.configured)
            return;
        if (!data?.breakdown)
            return;
        state.contextMeterKey = key; // 只缓存属于当前会话的成功响应。
        renderContextMeter(data, false);
    }
    catch (_) {
        // 保持未知状态；失败不提交缓存键，下次刷新可以重试。
    }
    finally {
        if (state.contextMeterController === controller) {
            state.contextMeterController = null;
            state.contextMeterPendingKey = '';
        }
    }
}
function estimateContext() {
    if (state.contextMeterScope !== contextMeterScope() || !state.config?.configured)
        resetContextMeter();
    if (!state.config?.configured) {
        if (!contextMeterTransitioning())
            paintContextUsage(null);
        return;
    }
    paintContextUsage(state.contextMeter);
    refreshContextMeter();
}
/* ── 插件系统（FR-72~75，协议 docs/plugin-protocol.md）：右侧面板 + 上传/搜索/启停/删除/surface ── */
function reviewPluginWorkbenchProposal(id) {
    if (document.body.classList.contains('file-view-mode')) {
        // Keep the file draft in continuity storage while exposing the host review UI.
        document.body.classList.remove('file-view-mode');
        $('file-view').classList.add('hidden');
        const saved = { ...history.state };
        delete saved.aideFileRoute;
        history.replaceState(saved, '', location.pathname + location.search);
        document.title = t('aide · AI 开发工作台');
    }
    return selectSession(id);
}
function pluginGuideServices() { return { api, t, blocked: () => lockScreen.locked || !state.token, scope: () => recoveryScope() + ':' + chatRecoveryEpoch, settings: openPluginSettings, files: () => { if (window.AidePluginWorkbenchTabs?.read()) {
        history.replaceState(history.state, '', location.pathname + location.search);
        pluginPageKey = '';
        document.title = t('aide · AI 开发工作台');
    } closeSidePanels(); $('files-toggle').click(); }, openWorkbench: (plugin) => window.AidePluginWorkbench.open(plugin, pluginWorkbenchServices()) }; }
function pluginWorkbenchServices() { return { api, t, toast, guide: (plugin) => window.AidePluginGuide.open(plugin, { ...pluginGuideServices(), inWorkbench: true }), reviewProposal: reviewPluginWorkbenchProposal, blocked: () => lockScreen.locked || !state.token, scope: () => recoveryScope() + ':' + chatRecoveryEpoch, enabled: (id) => state.plugins.some((item) => item.id === id && item.enabled), openPage: (plugin, selection) => window.AidePluginWorkbenchTabs.open(plugin, { t, toast, selection, blocked: () => lockScreen.locked || !state.token, workspace: recoveryScope }) }; }
let pluginPageOpening = false, pluginPageKey = '';
async function openRoutedPluginWorkbench() {
    const route = window.AidePluginWorkbenchTabs?.read();
    if (!route || lockScreen.locked || !state.token || pluginPageOpening)
        return;
    const key = JSON.stringify(route);
    if (key === pluginPageKey)
        return;
    pluginPageOpening = true;
    const scope = recoveryScope(), epoch = chatRecoveryEpoch;
    try {
        if (route.workspace !== scope)
            throw Error(t('工作区已切换，请从当前工作区重新打开插件'));
        await loadPluginsPanel();
        if (lockScreen.locked || epoch !== chatRecoveryEpoch || scope !== recoveryScope())
            return;
        const plugin = state.plugins.find((p) => p.id === route.id && p.workbench?.protocol === 1);
        if (!plugin)
            throw Error(t('插件工作台不可用，请检查插件是否已启用'));
        if (!plugin.enabled || plugin.error || window.AidePluginGuide.fileFirst(plugin.id)) {
            pluginPageKey = key;
            await window.AidePluginGuide.open(plugin, pluginGuideServices());
            return;
        }
        const opened = await window.AidePluginWorkbench.open(plugin, { ...pluginWorkbenchServices(), inPage: true, selection: route.selection, onClose: () => { pluginPageKey = ''; } });
        if (opened) {
            pluginPageKey = key;
            document.title = (plugin.workbench.title || plugin.name) + ' · aide';
        }
    }
    catch (error) {
        toast(error.message);
    }
    finally {
        pluginPageOpening = false;
    }
}
async function loadPluginsPanel() {
    const data = await api('/plugins');
    state.plugins = data.plugins || [];
    if (state.config)
        state.config.modelRouter = data.modelRouter || { available: false };
    refreshStrategyUI();
    if (!fileContextMenuPlugin('compare')) {
        compareLeftSelection = null;
        closeFileContextMenu();
    }
    if (state.config)
        state.config.professionalWorkflow = !!data.professionalWorkflow;
    renderPluginList();
    window.AidePluginWorkbenchLauncher?.refresh();
    const surface = await api('/plugin-surface');
    renderPluginSurface(surface.plugins || []);
    window.AidePluginMarket?.syncInstalled?.(state.plugins);
}
const PLUGIN_I18N = {
    "技能": { en: "Skill" },
    "目标": { en: "Goal" },
    "计划": { en: "Plan" },
    "任务清单": { en: "Todo" },
    "反馈": { en: "Feedback" },
    "子代理": { en: "Sub-agent" },
    "终端": { en: "Terminal" },
    "工作流": { en: "Workflow" },
    "环境说明": { en: "Environment guide" },
    "SQLite 数据库": { en: "SQLite database" },
    "TCP 通讯": { en: "TCP communication" },
    "UDP 通讯": { en: "UDP communication" }
};
function trPlugin(text) {
    if (!text)
        return text;
    return t(text);
}
const pluginSettingsState = { plugin: null, mode: 'rendered', schema: null, renderedProperties: {} };
function pluginSettingDefault(schema) {
    if (Object.prototype.hasOwnProperty.call(schema || {}, 'default'))
        return schema.default;
    const type = schema?.type;
    return type === 'boolean' ? false : type === 'array' ? [] : type === 'object' ? {} : type === 'number' || type === 'integer' ? 0 : '';
}
function pluginSettingLabel(key, schema) { return t(schema?.title || key); }
function pluginSettingProperties(settings, schema) {
    const properties = {};
    for (const [key, value] of Object.entries(settings || {})) {
        const type = Array.isArray(value) ? 'array' : value === null ? 'string' : typeof value === 'number' ? Number.isInteger(value) ? 'integer' : 'number' : typeof value;
        properties[key] = { type, items: type === 'array' && value.length ? { type: typeof value[0] } : { type: 'string' } };
    }
    Object.assign(properties, schema?.properties && typeof schema.properties === 'object' ? schema.properties : {});
    return properties;
}
function renderPluginSettingField(key, schema, settings, requiredKeys = []) {
    const value = Object.prototype.hasOwnProperty.call(settings, key) ? settings[key] : pluginSettingDefault(schema);
    const label = el('label', 'plugin-setting-field', pluginSettingLabel(key, schema));
    if (schema.description)
        label.append(el('small', 'muted', t(schema.description)));
    const type = schema.type || (Array.isArray(value) ? 'array' : value === null ? 'string' : typeof value);
    let input;
    if (Array.isArray(schema.enum)) {
        input = document.createElement('select');
        for (const [index, item] of schema.enum.entries()) {
            const option = document.createElement('option');
            option.value = String(index);
            option.dataset.pluginEnumValue = JSON.stringify(item);
            option.textContent = String(item);
            input.append(option);
            if (JSON.stringify(item) === JSON.stringify(value))
                input.value = option.value;
        }
        input.dataset.pluginEnum = 'true';
    }
    else if (type === 'boolean') {
        input = document.createElement('input');
        input.type = 'checkbox';
        input.checked = !!value;
        label.classList.add('plugin-setting-checkbox');
    }
    else if (type === 'number' || type === 'integer') {
        input = document.createElement('input');
        input.type = 'number';
        input.step = type === 'integer' ? '1' : 'any';
        input.value = Number.isFinite(Number(value)) ? String(value) : '';
        if (Number.isFinite(schema.minimum))
            input.min = String(schema.minimum);
        if (Number.isFinite(schema.maximum))
            input.max = String(schema.maximum);
    }
    else if (type === 'array' || type === 'object') {
        input = document.createElement('textarea');
        input.rows = type === 'array' ? 4 : 6;
        if (type === 'array' && (schema.items?.type === 'string' || !schema.items?.type))
            input.value = Array.isArray(value) ? value.join('\n') : '';
        else
            input.value = JSON.stringify(value ?? (type === 'array' ? [] : {}), null, 2);
        input.dataset.pluginJsonType = type === 'array' && schema.items?.type === 'string' ? 'lines' : type;
        input.classList.add('plugin-setting-code');
    }
    else {
        input = document.createElement('input');
        input.type = schema.format === 'uri' || schema.format === 'url' ? 'url' : 'text';
        input.value = value == null ? '' : String(value);
    }
    input.dataset.pluginSettingKey = key;
    input.dataset.pluginSettingType = type;
    if (requiredKeys.includes(key) && type !== 'boolean')
        input.required = true;
    if (schema.placeholder)
        input.placeholder = schema.placeholder;
    label.append(input);
    return label;
}
function renderPluginSettingsFields(settings) {
    const host = $('plugin-settings-fields'), schema = pluginSettingsState.schema || {};
    host.replaceChildren();
    const properties = pluginSettingProperties(settings, schema);
    pluginSettingsState.renderedProperties = properties;
    if (schema.description)
        host.append(el('p', 'muted plugin-settings-template-description', t(schema.description)));
    const grid = el('div', 'plugin-settings-grid');
    const required = Array.isArray(schema.required) ? schema.required : [];
    for (const [key, field] of Object.entries(properties))
        grid.append(renderPluginSettingField(key, field || {}, settings, required));
    if (grid.childElementCount)
        host.append(grid);
    const extra = Object.fromEntries(Object.entries(settings || {}).filter(([key]) => !Object.prototype.hasOwnProperty.call(properties, key)));
    const extension = document.createElement('details');
    extension.className = 'plugin-settings-extra';
    const summary = document.createElement('summary');
    summary.textContent = t('扩展参数');
    extension.append(summary);
    extension.append(el('p', 'muted', t('添加 schema 未声明的插件参数；值使用合法 JSON。')));
    const extraInput = document.createElement('textarea');
    extraInput.id = 'plugin-settings-extra';
    extraInput.rows = 5;
    extraInput.spellcheck = false;
    extraInput.value = JSON.stringify(extra, null, 2);
    extension.append(extraInput);
    host.append(extension);
}
function readRenderedPluginSettings() {
    const settings = {}, schema = pluginSettingsState.schema || {}, properties = pluginSettingsState.renderedProperties || {};
    for (const input of $('plugin-settings-fields').querySelectorAll('[data-plugin-setting-key]')) {
        const key = input.dataset.pluginSettingKey, type = input.dataset.pluginSettingType, field = properties[key] || {};
        if (input.dataset.pluginEnum === 'true') {
            const selected = input.selectedOptions[0];
            try {
                settings[key] = JSON.parse(selected.dataset.pluginEnumValue);
            }
            catch {
                throw new Error(t('参数 {0} 的选项无效', key));
            }
        }
        else if (type === 'boolean')
            settings[key] = input.checked;
        else if (type === 'number' || type === 'integer') {
            if (input.value !== '')
                settings[key] = Number(input.value);
        }
        else if (type === 'array' || type === 'object') {
            const format = input.dataset.pluginJsonType;
            if (format === 'lines')
                settings[key] = input.value.split(/\r?\n/).map((value) => value.trim()).filter(Boolean);
            else {
                try {
                    settings[key] = JSON.parse(input.value || (type === 'array' ? '[]' : '{}'));
                }
                catch {
                    throw new Error(t('参数 {0} 不是有效的 JSON', key));
                }
            }
        }
        else
            settings[key] = input.value;
        if ((schema.required || []).includes(key) && (settings[key] === '' || settings[key] === undefined || settings[key] === null || (Array.isArray(settings[key]) && settings[key].length === 0)))
            throw new Error(t('参数 {0} 为必填项', key));
        if (Array.isArray(field.enum) && !field.enum.some((item) => String(item) === String(settings[key])))
            throw new Error(t('参数 {0} 的选项无效', key));
        if ((type === 'number' || type === 'integer') && settings[key] !== undefined && ((type === 'integer' && !Number.isInteger(settings[key])) || (Number.isFinite(field.minimum) && settings[key] < field.minimum) || (Number.isFinite(field.maximum) && settings[key] > field.maximum)))
            throw new Error(t('参数 {0} 超出允许范围', key));
    }
    let extra = {};
    try {
        extra = JSON.parse($('plugin-settings-extra').value || '{}');
    }
    catch {
        throw new Error(t('扩展参数必须是有效的 JSON 对象'));
    }
    if (!extra || typeof extra !== 'object' || Array.isArray(extra))
        throw new Error(t('扩展参数必须是 JSON 对象'));
    return Object.assign(settings, extra);
}
function parsePluginSettingsText() {
    let settings;
    try {
        settings = JSON.parse($('plugin-settings-json').value || '{}');
    }
    catch {
        throw new Error(t('插件设置必须是有效的 JSON 对象'));
    }
    if (!settings || typeof settings !== 'object' || Array.isArray(settings))
        throw new Error(t('插件设置必须是 JSON 对象'));
    return settings;
}
function setPluginSettingsMode(mode) {
    if (mode === pluginSettingsState.mode)
        return;
    try {
        if (pluginSettingsState.mode === 'rendered')
            $('plugin-settings-json').value = JSON.stringify(readRenderedPluginSettings(), null, 2);
        else
            renderPluginSettingsFields(parsePluginSettingsText());
    }
    catch (error) {
        toast(error.message);
        return;
    }
    pluginSettingsState.mode = mode;
    const rendered = mode === 'rendered';
    $('plugin-settings-fields').hidden = !rendered;
    $('plugin-settings-json-label').hidden = rendered;
    $('plugin-settings-rendered').classList.toggle('active', rendered);
    $('plugin-settings-rendered').setAttribute('aria-selected', String(rendered));
    $('plugin-settings-raw').classList.toggle('active', !rendered);
    $('plugin-settings-raw').setAttribute('aria-selected', String(!rendered));
    if (!rendered)
        $('plugin-settings-json').focus();
}
function openPluginSettings(plugin) {
    pluginSettingsState.plugin = plugin;
    pluginSettingsState.mode = 'rendered';
    pluginSettingsState.schema = plugin.settingsSchema || { type: 'object', title: t('通用参数'), properties: {}, additionalProperties: true };
    $('plugin-settings-title').textContent = t("{0} 设置", trPlugin(plugin.name));
    $('plugin-settings-description').textContent = plugin.description ? trPlugin(plugin.description) : plugin.id;
    $('plugin-autostart-setting').hidden = !plugin.daemon;
    $('plugin-autostart-enabled').checked = plugin.autoStart !== false;
    $('plugin-settings-template-name').textContent = t(pluginSettingsState.schema.title || t('通用参数'));
    const settings = plugin.settings && typeof plugin.settings === 'object' && !Array.isArray(plugin.settings) ? plugin.settings : {};
    $('plugin-settings-json').value = JSON.stringify(settings, null, 2);
    $('plugin-settings-fields').hidden = false;
    $('plugin-settings-json-label').hidden = true;
    $('plugin-settings-rendered').classList.add('active');
    $('plugin-settings-rendered').setAttribute('aria-selected', 'true');
    $('plugin-settings-raw').classList.remove('active');
    $('plugin-settings-raw').setAttribute('aria-selected', 'false');
    renderPluginSettingsFields(settings);
    $('plugin-settings-dialog').showModal();
    $('plugin-settings-rendered').focus();
}
$('plugin-autostart-enabled').onchange = async () => {
    const plugin = pluginSettingsState.plugin;
    const checkbox = $('plugin-autostart-enabled');
    if (!plugin?.daemon) {
        checkbox.checked = false;
        return;
    }
    const enabled = checkbox.checked;
    checkbox.disabled = true;
    try {
        await api('/plugins/' + encodeURIComponent(plugin.id) + '/autostart', { method: 'PUT', body: JSON.stringify({ enabled }) });
        plugin.autoStart = enabled;
        toast(enabled ? t('已开启 {0} 后台自启动', trPlugin(plugin.name)) : t('已关闭 {0} 后台自启动', trPlugin(plugin.name)));
    }
    catch (error) {
        checkbox.checked = !enabled;
        toast(error.message || t('后台自启动设置失败'));
    }
    finally {
        checkbox.disabled = false;
    }
};
$('plugin-settings-rendered').onclick = () => setPluginSettingsMode('rendered');
$('plugin-settings-raw').onclick = () => setPluginSettingsMode('raw');
function pluginUpgradeServices() { return { api, refresh: loadPluginsPanel, toast, t, el }; }
const pluginUpgradeSourceButton = el('button', 'quiet', t('升级来源'));
pluginUpgradeSourceButton.type = 'button';
pluginUpgradeSourceButton.dataset.i18n = '升级来源';
pluginUpgradeSourceButton.onclick = () => { const plugin = pluginSettingsState.plugin; if (!plugin)
    return; $('plugin-settings-dialog').close(); window.AidePluginUpgrade.openSource(plugin, pluginUpgradeServices()); };
$('plugin-settings-form').querySelector('.dialog-actions').prepend(pluginUpgradeSourceButton);
function renderPluginList() {
    const query = $('plugin-search').value.trim().toLowerCase();
    const host = $('plugin-list');
    host.replaceChildren();
    const matched = state.plugins.filter((p) => !query || (p.name + ' ' + (p.description || '') + ' ' + p.id).toLowerCase().includes(query));
    $('plugin-count').textContent = matched.length + ' / ' + state.plugins.length;
    if (!matched.length) {
        host.append(el('p', 'muted', query ? t("没有匹配的插件") : t("还没有插件。点击「＋ 上传」添加（协议 v1，DSH 形态）。")));
        return;
    }
    for (const p of matched) {
        const card = el('div', 'plugin-card' + (p.enabled ? '' : ' disabled'));
        const head = el('div', 'plugin-card-head');
        head.append(el('span', 'plugin-name', trPlugin(p.name)), el('span', 'plugin-badge', p.id));
        const settings = el('button', 'plugin-settings-button', '⚙ ' + t("设置"));
        settings.type = 'button';
        settings.title = t("插件设置");
        settings.onclick = () => openPluginSettings(p);
        head.append(settings);
        const del = el('button', 'plugin-delete', '－');
        del.type = 'button';
        del.title = t("删除插件");
        del.onclick = action(async () => { if (confirm(t("删除插件「{0}」？", trPlugin(p.name)))) {
            await api('/plugins/' + encodeURIComponent(p.id), { method: 'DELETE' });
            await loadPluginsPanel();
            toast(t("插件已删除"));
        } });
        head.append(del);
        card.append(head);
        if (p.description)
            card.append(el('p', 'plugin-desc', trPlugin(p.description)));
        if (p.error)
            card.append(el('p', 'task-error', '⚠ ' + p.error));
        const foot = el('div', 'plugin-card-foot');
        const guide = el('button', 'quiet', t('使用说明'));
        guide.type = 'button';
        guide.dataset.pluginGuide = p.id;
        guide.onclick = () => window.AidePluginGuide.open(p, pluginGuideServices());
        foot.append(guide);
        const toggle = el('button', 'plugin-toggle' + (p.enabled ? ' on' : ''), p.enabled ? t("停用插件") : t("启用插件"));
        toggle.type = 'button';
        toggle.onclick = action(async () => {
            await api('/plugins/' + encodeURIComponent(p.id), { method: 'PUT', body: JSON.stringify({ enabled: !p.enabled }) });
            await loadPluginsPanel();
            toast(p.enabled ? t("已停用插件：") + p.name : t("已启用插件：") + p.name);
        });
        if (p.workbench?.protocol === 1) {
            const needsFile = window.AidePluginGuide.fileFirst(p.id);
            const launch = el('button', 'quiet', t(needsFile ? '从项目文件打开' : '打开工作台'));
            launch.type = 'button';
            launch.disabled = !p.enabled || !!p.error;
            launch.title = !p.enabled ? t('先启用插件，再打开工作台') : p.error ? t('插件载入失败，请查看“使用说明”和错误详情') : '';
            launch.onclick = action(() => needsFile ? window.AidePluginGuide.open(p, pluginGuideServices()) : window.AidePluginWorkbench.open(p, pluginWorkbenchServices()));
            foot.append(launch);
        }
        foot.append(el('small', '', (p.version ? 'v' + p.version + ' · ' : '') + (p.enabled ? t("已启用") : t("已停用"))), window.AidePluginUpgrade.button(p, pluginUpgradeServices()), toggle);
        card.append(foot);
        host.append(card);
    }
}
function renderPluginSurface(entries) {
    const host = $('plugin-surface');
    host.replaceChildren();
    const active = entries.filter((e) => !e.error);
    if (!entries.length) {
        host.append(el('p', 'muted', t("暂无启用的插件。")));
        return;
    }
    for (const e of entries) {
        const box = el('div', 'surface-item');
        box.append(el('strong', '', t(e.name)));
        if (e.error) {
            box.append(el('p', 'task-error', '⚠ ' + e.error));
            host.append(box);
            continue;
        }
        const chips = el('div', 'surface-chips');
        for (const t of e.tools || [])
            chips.append(el('span', 'surface-chip tool', '⚒ ' + t.name));
        for (const sl of e.slots || [])
            chips.append(el('span', 'surface-chip slot', '▦ ' + t(sl.name)));
        for (const sv of e.provided || [])
            chips.append(el('span', 'surface-chip service', '◈ ' + sv));
        box.append(chips);
        host.append(box);
    }
    void active;
}
$('plugins-toggle').onclick = action(async () => {
    if (document.body.classList.contains('plugins-mode')) {
        closeSidePanels();
        return;
    }
    changeSidePanelState(() => {
        document.body.classList.remove('files-hidden');
        document.body.classList.remove('reminders-mode');
        document.body.classList.add('plugins-mode');
        state.panel = 'plugins';
        $('file-panel').classList.remove('mobile-open');
        syncPanelButtons();
    });
    await window.AidePluginMarket.open();
});
window.AidePluginMarket.mount({ api, raw: (path, options = {}) => fetch('/api' + path, { ...options, headers: { Authorization: 'Bearer ' + state.token, ...options.headers } }), t, el, refreshInstalled: loadPluginsPanel, paintInstalled: renderPluginList, blocked: () => lockScreen.locked || !state.token });
window.AidePluginWorkbenchLauncher.mount({ api, t, el, plugins: () => state.plugins, displayName: trPlugin, fileFirst: (id) => window.AidePluginGuide.fileFirst(id), openGuide: (plugin) => window.AidePluginGuide.open(plugin, pluginGuideServices()), openWorkbench: (plugin) => window.AidePluginWorkbench.open(plugin, pluginWorkbenchServices()), refreshPlugins: loadPluginsPanel, blocked: () => lockScreen.locked || !state.token, toast });
$('refresh-plugins').onclick = action(() => window.AidePluginMarket.refresh());
$('plugin-search').addEventListener('input', renderPluginList);
$('plugin-settings-form').onsubmit = action(async (event) => {
    event.preventDefault();
    const plugin = pluginSettingsState.plugin;
    if (!plugin)
        return;
    let settings;
    try {
        settings = pluginSettingsState.mode === 'raw' ? parsePluginSettingsText() : readRenderedPluginSettings();
        if (new Blob([JSON.stringify(settings)]).size > 32 * 1024)
            throw new Error(t('插件设置不能超过 32 KiB'));
    }
    catch (error) {
        toast(error.message || t("插件设置必须是有效的 JSON 对象"));
        if (pluginSettingsState.mode === 'raw')
            $('plugin-settings-json').focus();
        return;
    }
    const result = await api('/plugins/' + encodeURIComponent(plugin.id) + '/settings', { method: 'PUT', body: JSON.stringify({ settings }) });
    $('plugin-settings-dialog').close();
    pluginSettingsState.plugin = null;
    await loadPluginsPanel();
    toast(result.restartError ? t("插件设置已保存，但重启失败：{0}", result.restartError) : t("插件设置已保存"));
});
$('plugin-upload').onclick = () => { $('plugin-upload-form').reset(); $('plugin-file-name').textContent = ''; $('plugin-upload-dialog').showModal(); };
$('plugin-file-pick').addEventListener('change', () => {
    const file = $('plugin-file-pick').files[0];
    const isBundle = !!file && file.name.toLowerCase().endsWith('.zip');
    $('plugin-name').required = !isBundle;
    $('plugin-file-name').textContent = file ? t("已选择：") + file.name + (isBundle ? t("；ZIP 包使用 manifest.json 中的名称") : '') : '';
});
$('plugin-upload-form').onsubmit = action(async (event) => {
    event.preventDefault();
    const file = $('plugin-file-pick').files[0];
    if (!file) {
        toast(t("请选择插件文件"));
        return;
    }
    const isBundle = file.name.toLowerCase().endsWith('.zip');
    if (isBundle) {
        if (file.size > 24 * 1024 * 1024) {
            toast(t("插件 ZIP 包超过 24 MiB 限制"));
            return;
        }
        const body = new FormData();
        body.append('bundle', file);
        await api('/plugins/bundle', { method: 'POST', body });
    }
    else {
        if (file.size > 256 * 1024) {
            toast(t("插件文件超过 256 KiB 限制"));
            return;
        }
        const code = await new Promise((resolve, reject) => { const reader = new FileReader(); reader.onload = () => resolve(reader.result); reader.onerror = () => reject(new Error(t("读取文件失败"))); reader.readAsText(file); });
        await api('/plugins', { method: 'POST', body: JSON.stringify({ name: $('plugin-name').value.trim() || file.name.replace(/\.js$/, ''), description: $('plugin-desc').value.trim(), code }) });
    }
    $('plugin-upload-dialog').close();
    await loadPluginsPanel();
    toast(t("插件已上传并启用"));
});
/* ── 工作空间配置（FR-76~80）：点侧栏工作空间卡片弹出；本地/SSH·SFTP、文档、缓存、最近路径 ── */
const wsState = { config: null, browse: { field: '', root: 'workspace', dir: '.' } };
async function loadWorkspaceConfig() { wsState.config = await api('/workspace-config'); renderWorkspaceSummary(); }
function renderWorkspaceSummary() {
    const w = wsState.config?.workspace || {};
    const startupWarning = $('workspace-startup-warning');
    startupWarning.textContent = wsState.config?.startupWarning || '';
    startupWarning.hidden = !startupWarning.textContent;
    const sshMode = w.mode === 'ssh';
    $('workspace-summary').textContent = w.mode === 'ssh' ? (w.host || t("远程")) + ' · SSH/SFTP' : t("{0} · 本地", state.config?.workspaceDisplay || '/workspace');
    $('command-mode').textContent = w.mode === 'ssh' ? 'SSH · ' + (w.host || t("未配置主机")) : t("本地");
    const interactive = $('command-interactive');
    interactive.disabled = !sshMode;
    if (wsState.commandMode !== (sshMode ? 'ssh' : 'local'))
        interactive.checked = sshMode;
    wsState.commandMode = sshMode ? 'ssh' : 'local';
    renderCommandWorkspaceStatus();
}
function setWsMode(mode) {
    document.querySelectorAll('.ws-seg:not(.ws-auth) [data-mode]').forEach((b) => { const on = b.dataset.mode === mode; b.classList.toggle('active', on); b.setAttribute('aria-pressed', String(on)); });
    $('ws-local-fields').classList.toggle('hidden', mode !== 'local');
    $('ws-ssh-fields').classList.toggle('hidden', mode !== 'ssh');
    $('ws-test-row').classList.toggle('hidden', mode !== 'ssh');
    if (mode !== 'ssh')
        $('ws-test-status').textContent = '';
    syncWorkspaceLocationControls();
}
async function showFileProperties(file, target = { root: state.root, source: currentFileTarget().source }) {
    const data = await api('/file/properties?' + new URLSearchParams({ ...target, path: file.path }));
    const list = $('file-properties-list');
    list.replaceChildren();
    [[t('名称'), data.name], [t('类型'), data.type], [t('相对路径'), data.path], [t('大小'), data.dir ? t('—') : data.size == null ? t('未知') : formatFileSize(Number(data.size))], [t('修改时间'), data.modified || t('未知')]].forEach(([key, value]) => {
        list.append(el('dt', '', key), el('dd', '', String(value)));
    });
    $('file-properties-dialog').showModal();
}
function formatFileSize(bytes) {
    if (!Number.isFinite(bytes) || bytes < 1024)
        return Math.max(0, bytes || 0) + ' B';
    const units = ['KB', 'MB', 'GB', 'TB'];
    let value = bytes / 1024, index = 0;
    while (value >= 1024 && index < units.length - 1) {
        value /= 1024;
        index++;
    }
    return value.toFixed(value >= 10 ? 0 : 1) + ' ' + units[index];
}
async function deleteFileEntry(file, target = { root: state.root, source: currentFileTarget().source }) {
    const kind = file.dir ? t('文件夹') : t('文件');
    if (!window.confirm(t('确定永久删除{0}“{1}”及其全部内容？此操作不可撤销。', kind, file.name)))
        return;
    await api('/file/delete', { method: 'POST', body: JSON.stringify({ ...target, path: file.path }) });
    if (state.file?.path === file.path && (state.file.source || '') === target.source && state.file.root === target.root)
        $('editor-dialog').close();
    toast(t('已删除：{0}', file.name));
    await loadFiles();
}
function openNewItemMenu() {
    closeFileContextMenu();
    const target = currentFileTarget();
    if (!target.writable) {
        toast(t('引用为只读'));
        return;
    }
    newItemTarget = { root: state.root, source: target.source, dir: state.dir, location: fileLocationKey() };
    const anchor = $('new-file'), rect = anchor.getBoundingClientRect();
    const m = el('div', 'file-ctx-menu');
    const file = el('button', 'file-ctx-item', t('新建文件'));
    const folder = el('button', 'file-ctx-item', t('新建文件夹'));
    file.onclick = () => { closeFileContextMenu(); $('new-file-path').value = newItemTarget.dir === '.' ? '' : newItemTarget.dir + '/'; $('new-file-dialog').showModal(); };
    folder.onclick = () => { closeFileContextMenu(); $('new-folder-name').value = ''; $('new-folder-dialog').showModal(); $('new-folder-name').focus(); };
    m.append(file, folder);
    document.body.append(m);
    fileCtxMenuEl = m;
    m.style.left = Math.min(rect.left, innerWidth - 160) + 'px';
    m.style.top = (rect.bottom + 4) + 'px';
    setTimeout(() => { document.addEventListener('click', closeFileContextMenu); document.addEventListener('keydown', onFileCtxKey); }, 0);
}
function setWsAuth(auth) {
    document.querySelectorAll('.ws-auth [data-auth]').forEach((b) => { const on = b.dataset.auth === auth; b.classList.toggle('active', on); b.setAttribute('aria-pressed', String(on)); });
    $('ws-password-field').classList.toggle('hidden', auth !== 'password');
    $('ws-key-field').classList.toggle('hidden', auth !== 'key');
}
function syncWorkspaceLocationControls() {
    const ssh = document.querySelector('.ws-seg:not(.ws-auth) [data-mode].active')?.dataset.mode === 'ssh';
    for (const [field, location] of [['docs-path', 'docs-location'], ['cache-path', 'cache-location']]) {
        if (!ssh && $(location).value === 'workspace')
            $(location).value = 'local';
        const remote = ssh && $(location).value === 'workspace';
        $(field).placeholder = remote ? (field === 'cache-path' ? t('相对远程工作区的缓存目录；留空 = .cache') : t('相对远程工作区的目录；留空 = 工作区根目录')) : (field === 'docs-path' ? '/context' : '.cache');
    }
}
function renderWsRecent(id, list) {
    const host = $(id);
    host.replaceChildren();
    if (!list.length) {
        host.append(el('p', 'muted', t("暂无最近路径")));
        return;
    }
    list.forEach((value) => {
        const chip = el('button', 'ws-recent-chip', value);
        chip.type = 'button';
        chip.title = t("点击挂载：") + value;
        chip.onclick = action(async () => {
            const field = id === 'ws-recent' ? 'ws-path' : id === 'docs-recent' ? 'docs-path' : 'cache-path';
            $(field).value = value;
            await saveWorkspaceConfig();
            toast(t("已挂载路径：") + value);
        });
        host.append(chip);
    });
}
function fillWorkspaceSheet() {
    const c = wsState.config;
    const w = c.workspace || {};
    setWsMode(w.mode || 'local');
    $('ws-path').value = w.mode === 'local' ? (w.path || '') : '';
    $('ws-host').value = w.host || '';
    $('ws-port').value = w.port || 22;
    $('ws-user').value = w.username || '';
    $('ws-remote-path').value = w.mode === 'ssh' ? (w.path || '') : '';
    setWsAuth(w.auth || 'password');
    $('ws-password').value = '';
    $('ws-key').value = '';
    $('ws-passphrase').value = '';
    $('ws-vault-password').value = '';
    $('ws-password').placeholder = c.hasPassword ? t("已保存密码；留空保留") : t("设置远程密码");
    $('ws-key').placeholder = c.hasKey ? t("已保存私钥；留空保留") : t("粘贴私钥内容");
    $('ws-key-refpath').value = c.workspace?.keyRefPath || '';
    const km = c.workspace?.keyMode || 'paste';
    setWsKeyInput(km === 'ref' || km === 'copy' ? 'file' : 'paste');
    setWsKeyMode(km === 'copy' ? 'copy' : 'ref');
    const fpEl = $('ws-key-fingerprint');
    if (c.keyFingerprint) {
        fpEl.textContent = t("公钥指纹：") + c.keyFingerprint;
        fpEl.classList.remove('hidden');
    }
    else {
        fpEl.textContent = '';
        fpEl.classList.add('hidden');
    }
    const hint = $('ws-vault-hint');
    const vpField = $('ws-vault-password-field');
    if (!c.hasAccountPassword) {
        hint.textContent = '';
        hint.classList.add('hidden');
        vpField.classList.add('hidden');
    }
    else if (c.vaultLocked) {
        hint.textContent = t("凭证保险库已锁定：保存前请验证身份解锁");
        hint.classList.remove('hidden');
        vpField.classList.remove('hidden');
        vpField.querySelector('.ws-vault-fp')?.remove();
        if (state.config && state.config.hasPlatformCredential) {
            const fp = el('button', 'quiet ws-vault-fp');
            fp.type = 'button';
            fp.textContent = t('指纹解锁');
            fp.onclick = action(async () => {
                const res = await requestMasterAuth({ reason: t('解锁凭证保险库') });
                if (res === null)
                    return;
                if (typeof res === 'string' && res !== 'success') {
                    $('ws-vault-password').value = res;
                }
                await refreshConfig();
                await fillWorkspaceSheet();
            });
            vpField.append(fp);
        }
    }
    else {
        hint.textContent = '';
        hint.classList.add('hidden');
        vpField.classList.add('hidden');
    }
    $('docs-path').value = c.docs?.path || '';
    $('docs-location').value = c.docs?.location || 'local';
    $('cache-path').value = c.cache?.path || '';
    $('cache-location').value = c.cache?.location || 'local';
    syncWorkspaceLocationControls();
    $('ws-clear-secrets').checked = false;
    renderWsRecent('ws-recent', c.recent?.workspace || []);
    renderWsRecent('docs-recent', c.recent?.docs || []);
    renderWsRecent('cache-recent', c.recent?.cache || []);
    $('ws-test-status').textContent = '';
}
function collectWsConfig() {
    const mode = document.querySelector('.ws-seg:not(.ws-auth) [data-mode].active')?.dataset.mode || 'local';
    const auth = document.querySelector('.ws-auth [data-auth].active')?.dataset.auth || 'password';
    const keyAuth = auth === 'key';
    return {
        workspace: { mode, path: mode === 'local' ? $('ws-path').value.trim() : $('ws-remote-path').value.trim(), host: $('ws-host').value.trim(), port: parseInt($('ws-port').value, 10) || 22, username: $('ws-user').value.trim(), auth },
        docs: { path: $('docs-path').value.trim(), location: $('docs-location').value },
        cache: { path: $('cache-path').value.trim(), location: $('cache-location').value },
        password: $('ws-password').value,
        key: $('ws-key').value,
        passphrase: $('ws-passphrase').value,
        keyMode: keyAuth ? (document.querySelector('#ws-key-file [data-keymode].active')?.dataset.keymode || 'ref') : '',
        keyRefPath: keyAuth ? $('ws-key-refpath').value.trim() : '',
        vaultPassword: $('ws-vault-password').value,
        clearPassword: $('ws-clear-secrets').checked,
        clearKey: $('ws-clear-secrets').checked,
        clearPassphrase: $('ws-clear-secrets').checked
    };
}
async function restoreWorkspaceScene() {
    recoveryReady = false;
    workspaceSceneRestoring = true;
    clearTimeout(recoveryTimer);
    ++sessionSeq.value;
    clearTimeout(state.poll);
    closeStream();
    composerOutputRate?.reset();
    cancelContextPreview();
    ttsCancel();
    if ($('editor-dialog')?.open)
        $('editor-dialog').close();
    state.pendingSessionId = '';
    state.session = null;
    state.sessionJSON = '';
    state.live = {};
    state.liveStable = {};
    state.liveRound = {};
    state.liveTool = {};
    state.liveReasoning = {};
    state.runPhase = {};
    state.attachments = [];
    state.promptQuotes = [];
    state.file = null;
    state.root = 'workspace';
    state.source = '';
    state.dir = '.';
    state.fileDirs = {};
    state.fileSelection.clear();
    state.fileSearch = '';
    $('file-search').value = '';
    $('prompt').value = '';
    renderAttachments();
    renderSession();
    paintSessionSelection('', false);
    window.AideTaskOutcome?.close();
    const scope = recoveryScope();
    try {
        await Promise.all([loadSessions(), loadSourcesList()]);
        const scene = await window.AideContinuity?.readTab(scope, 'scene', 'workbench').catch(() => null);
        if (scope !== recoveryScope())
            return;
        if (scene) {
            state.fileDirs = scene.fileDirs || {};
            if (scene.root === 'workspace' || scene.root === 'context' && state.sources.some((s) => s.id === scene.source && s.enabled)) {
                state.root = scene.root;
                state.source = scene.source || '';
                state.dir = scene.dir || '.';
            }
        }
        document.querySelectorAll('[data-root]').forEach((b) => b.classList.toggle('active', b.dataset.root === state.root));
        renderSourceChips();
        await loadInitialFilePanel();
        if (scene?.session) {
            try {
                await selectSession(scene.session);
            }
            catch (e) {
                toast(t('上次会话暂不可用'));
            }
        }
        else {
            const draft = await window.AideContinuity?.readTab(scope, 'chat', '').catch(() => null);
            if (scope !== recoveryScope())
                return;
            if (draft) {
                restoreComposerPrompt(draft.text || '');
                state.attachments = draft.attachments || [];
                renderAttachments();
                restoreChatSelection(draft);
            }
        }
        if (scene?.openFile?.path && (scene.openFile.root === 'workspace' || scene.openFile.root === 'context' && state.sources.some((s) => s.id === scene.openFile.source && s.enabled))) {
            state.root = scene.openFile.root;
            state.source = scene.openFile.source || '';
            document.querySelectorAll('[data-root]').forEach((b) => b.classList.toggle('active', b.dataset.root === state.root));
            renderSourceChips();
            try {
                await openFile(scene.openFile.path);
            }
            catch (e) {
                toast(t('上次打开的文件暂不可用：{0}', e.message));
            }
        }
    }
    finally {
        workspaceSceneRestoring = false;
        if (scope === recoveryScope()) {
            recoveryReady = true;
            refreshChatDraftChoices();
        }
    }
}
async function saveWorkspaceConfig() {
    await persistChatDraft();
    wsState.config = await api('/workspace-config', { method: 'PUT', body: JSON.stringify(collectWsConfig()) });
    renderWorkspaceSummary();
    fillWorkspaceSheet();
    await refreshConfig();
    renderWorkspaceSummary();
    await loadSourcesList();
    try {
        await loadFiles();
    }
    catch (error) {
        // 系统文档是可选的叠加来源。它的本地路径失效时，不能把保存工作空间
        // （尤其是随后的 SSH/SFTP 连通性测试）整体判为失败；退回恒定可用的 /context，
        // 但只处理这一种确定情形，其他文件面板错误仍照常上抛。
        if (state.root !== 'context' || state.source !== 'system-docs')
            throw error;
        state.source = 'context';
        state.dir = '.';
        await loadFiles();
        toast(t('自动系统文档路径不可访问：{0}；已切换到内置引用。', error.message));
    }
}
function openWorkspaceSheet() {
    closeTrajectory();
    closeSettingsSheet();
    fillWorkspaceSheet();
    $('workspace-sheet').classList.add('open');
    $('settings-backdrop').classList.add('open');
}
function closeWorkspaceSheet() {
    $('workspace-sheet').classList.remove('open');
    $('settings-backdrop').classList.remove('open');
}
$('workspace-config-button').onclick = action(async () => { await loadWorkspaceConfig(); openWorkspaceSheet(); });
$('workspace-sheet-close').onclick = closeWorkspaceSheet;
$('ws-save').onclick = action(async () => { await saveWorkspaceConfig(); closeWorkspaceSheet(); toast(t("工作空间配置已保存")); });
$('ws-test').onclick = action(async () => {
    const status = $('ws-test-status');
    if ((document.querySelector('.ws-seg:not(.ws-auth) [data-mode].active')?.dataset.mode || 'local') !== 'ssh') {
        status.textContent = t('仅 SSH/SFTP 工作空间需要测试连接');
        return;
    }
    $('ws-test').disabled = true;
    status.textContent = t('正在保存配置并测试 SSH/SFTP 连接…');
    try {
        // 测试使用当前输入的主机、认证和目录，而非上一次保存的旧配置。保存后仍留在
        // 弹窗中，便于根据失败原因立刻修改重试；测试本身不会写入远端。
        await saveWorkspaceConfig();
        const result = await api('/workspace-config/test', { method: 'POST', body: '{}' });
        status.textContent = t('✓ SSH/SFTP 连接成功：{0}', result.path || t('远程目录'));
    }
    catch (error) {
        status.textContent = t('连接失败：{0}', error.message);
    }
    finally {
        $('ws-test').disabled = false;
    }
});
document.querySelectorAll('.ws-seg:not(.ws-auth) [data-mode]').forEach((b) => b.onclick = () => setWsMode(b.dataset.mode));
document.querySelectorAll('.ws-auth [data-auth]').forEach((b) => b.onclick = () => setWsAuth(b.dataset.auth));
$('docs-location').onchange = syncWorkspaceLocationControls;
$('cache-location').onchange = syncWorkspaceLocationControls;
function setWsKeyInput(which) {
    document.querySelectorAll('.ws-keyinput [data-keyinput]').forEach((b) => { const on = b.dataset.keyinput === which; b.classList.toggle('active', on); b.setAttribute('aria-pressed', String(on)); });
    $('ws-key-paste').classList.toggle('hidden', which !== 'paste');
    $('ws-key-file').classList.toggle('hidden', which !== 'file');
}
function setWsKeyMode(mode) {
    document.querySelectorAll('#ws-key-file [data-keymode]').forEach((b) => { const on = b.dataset.keymode === mode; b.classList.toggle('active', on); b.setAttribute('aria-pressed', String(on)); });
}
document.querySelectorAll('.ws-keyinput [data-keyinput]').forEach((b) => b.onclick = () => setWsKeyInput(b.dataset.keyinput));
document.querySelectorAll('#ws-key-file [data-keymode]').forEach((b) => b.onclick = () => setWsKeyMode(b.dataset.keymode));
$('ws-key-browse').onclick = () => openBrowse('ws-key-refpath');
/* 目录选择器：按宿主机真实目录浏览（root=local），显示与回填均为本机路径 */
function hostPathOf(dir, root = 'local') {
    const mount = (state.localMounts || []).find((e) => 'mount:' + e.id === root);
    const base = mount?.path || state.config?.hostLocal || '/local';
    if (dir === '.' || dir === '')
        return base;
    // Windows 的宿主机路径不能与容器内部的 POSIX 路径混用斜杠；否则回填的
    // C:\\Users\\… 无法作为下一次浏览的起点。
    if (/^[a-z]:[\\/]/i.test(base))
        return base.replace(/[\\/]+$/, '') + '\\' + dir.replace(/\//g, '\\');
    return base.replace(/\/$/, '') + '/' + dir;
}
/* 从输入值推导浏览起点：宿主机路径 → 本地挂载相对路径；空值/其他前缀回退根 */
function browseDirFromValue(value, root = 'local') {
    value = (value || '').trim();
    const mount = (state.localMounts || []).find((e) => 'mount:' + e.id === root);
    const base = (mount?.path || state.config?.hostLocal || '/local').replace(/\/$/, '');
    const windowsHost = /^[a-z]:[\\/]/i.test(base);
    const normalize = (input) => String(input || '').replace(/\\/g, '/').replace(/\/+$/, '');
    const sameHostPath = (left, right) => windowsHost ? left.toLowerCase() === right.toLowerCase() : left === right;
    const hostStartsWith = (candidate, prefix) => windowsHost ? candidate.toLowerCase().startsWith(prefix.toLowerCase() + '/') : candidate.startsWith(prefix + '/');
    if (value === '~')
        value = base;
    else if (value.startsWith('~/'))
        value = base + value.slice(1);
    const normalizedValue = normalize(value);
    for (const prefix of [normalize(base), '/local']) {
        if (sameHostPath(normalizedValue, prefix))
            return '.';
        if (hostStartsWith(normalizedValue, prefix)) {
            const parts = normalizedValue.slice(prefix.length + 1).split('/');
            const clean = [];
            for (const part of parts) {
                if (!part || part === '.')
                    continue;
                if (part === '..') {
                    if (!clean.length)
                        return '.';
                    clean.pop();
                }
                else
                    clean.push(part);
            }
            return clean.join('/') || '.';
        }
    }
    if (value && value !== '/workspace' && value !== '/context')
        throw new Error(t('该路径不在 Docker 挂载范围内，请先配置 AIDE_LOCAL_ROOT 并重新创建容器。'));
    return '.';
}
function isWorkspaceBrowseField(field) {
    return (field === 'docs-path' && $('docs-location').value === 'workspace') ||
        (field === 'cache-path' && $('cache-location').value === 'workspace');
}
function isRemoteWorkspaceBrowseField(field) { return field === 'ws-remote-path' || field === 'src-remote'; }
function browseWorkspaceDirFromValue(value) {
    const clean = String(value || '').trim().replace(/\\/g, '/').replace(/^\.\//, '').replace(/\/+$/, '');
    if (!clean || clean === '.')
        return '.';
    if (clean.startsWith('/'))
        throw new Error(t('远程绝对路径可直接输入；目录浏览仅显示当前工作空间范围'));
    const parts = [];
    for (const part of clean.split('/')) {
        if (!part || part === '.')
            continue;
        if (part === '..') {
            if (!parts.length)
                throw new Error(t('目录超出远程工作空间'));
            parts.pop();
        }
        else
            parts.push(part);
    }
    return parts.join('/') || '.';
}
function browseRemoteDirFromValue(value) {
    const remote = String(value || '').trim().replace(/\\/g, '/');
    if (!remote || remote === '~' || remote === '.')
        return '.';
    if (remote.startsWith('~/'))
        return remote.slice(2) || '.';
    if (/[\u0000\r\n]/.test(remote))
        throw new Error(t('远程目录不能包含换行或空字符'));
    return remote;
}
function browseRootForField(field) {
    if (isRemoteWorkspaceBrowseField(field))
        return 'remote';
    return isWorkspaceBrowseField(field) ? 'workspace' : 'local';
}
/* 当前路径不可用时逐级向上找到可用目录 */
async function resolveExistingDir(dir, root = 'local') {
    for (;;) {
        try {
            await api('/files?root=' + root + '&path=' + encodeURIComponent(dir));
            return dir;
        }
        catch (error) {
            if (dir === '.' || !dir.includes('/'))
                return '.';
            dir = dir.slice(0, dir.lastIndexOf('/'));
        }
    }
}
function openBrowse(field) {
    action(async () => {
        let root = browseRootForField(field);
        if (root === 'local' && field !== 'cache-path') {
            try {
                const info = await api('/local-mounts');
                state.localMounts = info.active.entries.filter((e) => !e.error);
            }
            catch (_) {
                state.localMounts = [];
            }
            const value = $(field).value.replace(/\\/g, '/');
            const mount = state.localMounts.find((e) => { const base = e.path.replace(/\/$/, ''); return /^[a-z]:/i.test(base) ? value.toLowerCase() === base.toLowerCase() || value.toLowerCase().startsWith(base.toLowerCase() + '/') : value === base || value.startsWith(base + '/'); });
            if (mount)
                root = 'mount:' + mount.id;
        }
        setupBrowseMountSelector(root, field);
        const workspace = root === 'workspace';
        const remote = root === 'remote';
        const start = remote ? browseRemoteDirFromValue($(field).value) : workspace ? browseWorkspaceDirFromValue($(field).value) : browseDirFromValue($(field).value, root);
        const sourceDraft = field === 'src-remote';
        const dir = sourceDraft ? start : await resolveExistingDir(start, root);
        wsState.browse = { field, dir, root, workspace, remote, sourceDraft };
        $('ws-browse-dialog').showModal();
        await loadBrowseDir();
    })();
}
async function loadBrowseDir() {
    const b = wsState.browse;
    const files = b.indexMode ? await api('/files?' + (b.source ? 'source=' + encodeURIComponent(b.source) + '&' : 'root=' + encodeURIComponent(b.root) + '&') + 'path=' + encodeURIComponent(b.dir)) : b.sourceDraft ? await browseSourceDraft(b.dir) : await api('/files?root=' + b.root + '&path=' + encodeURIComponent(b.dir));
    const readOnlyMount = (state.localMounts || []).some((e) => 'mount:' + e.id === b.root && e.readOnly);
    $('ws-browse-new').hidden = !!b.sourceDraft || !!b.indexMode || readOnlyMount;
    const sourceName = b.indexMode && b.source ? (state.sources || []).find((s) => s.id === b.source)?.name || b.source : '';
    $('ws-browse-path').textContent = b.indexMode ? t('索引来源：{0}', sourceName || t('工作区')) : b.remote ? t('可访问范围：远程账户目录') : b.workspace ? t('可访问范围：远程工作空间') : t('可访问范围：{0}', hostPathOf('.', b.root));
    $('ws-browse-address').value = b.indexMode || b.workspace || b.remote ? b.dir : hostPathOf(b.dir, b.root);
    $('ws-browse-parent').disabled = !b.remote && b.dir === '.';
    $('ws-browse-status').textContent = '';
    const list = $('ws-browse-list');
    list.replaceChildren();
    const dirs = files.filter((f) => f.dir);
    if (!dirs.length)
        list.append(el('p', 'muted', t("没有子目录")));
    dirs.forEach((d) => {
        const row = el('div', 'ws-browse-dir-row');
        const open = el('button', 'ws-browse-item', '▱ ' + d.name);
        open.type = 'button';
        open.onclick = action(async () => { b.dir = d.path; await loadBrowseDir(); });
        const rename = el('button', 'quiet ws-browse-rename', t('重命名'));
        rename.type = 'button';
        rename.title = t('重命名文件夹');
        rename.onclick = () => renameBrowseDirectory(d);
        row.append(open);
        if (!b.sourceDraft && !b.indexMode && !readOnlyMount)
            row.append(rename);
        list.append(row);
    });
}
async function browseAddress() {
    const b = wsState.browse, previous = b.dir;
    try {
        b.dir = b.indexMode ? browseWorkspaceDirFromValue($('ws-browse-address').value) : b.remote ? browseRemoteDirFromValue($('ws-browse-address').value) : b.workspace ? browseWorkspaceDirFromValue($('ws-browse-address').value) : browseDirFromValue($('ws-browse-address').value, b.root);
        await loadBrowseDir();
    }
    catch (error) {
        b.dir = previous;
        $('ws-browse-status').textContent = error.message;
    }
}
$('ws-browse-go').onclick = browseAddress;
$('ws-browse-address').onkeydown = (event) => { if (event.key === 'Enter') {
    event.preventDefault();
    browseAddress();
} };
$('ws-browse').onclick = () => openBrowse('ws-path');
function setupRemoteWorkspaceBrowse() {
    const input = $('ws-remote-path');
    if (!input || $('ws-remote-browse'))
        return;
    const row = el('div', 'ws-row');
    input.replaceWith(row);
    row.append(input);
    const browse = el('button', 'quiet', t('浏览…'));
    browse.id = 'ws-remote-browse';
    browse.type = 'button';
    browse.onclick = () => openBrowse('ws-remote-path');
    row.append(browse);
}
setupRemoteWorkspaceBrowse();
$('docs-browse').onclick = () => openBrowse('docs-path');
$('cache-browse').onclick = () => openBrowse('cache-path');
function browseParent(dir, remote) {
    if (!remote)
        return dir.includes('/') ? dir.slice(0, dir.lastIndexOf('/')) : '.';
    if (dir === '/')
        return '/';
    if (dir === '.')
        return '..';
    const trim = dir.replace(/\/+$/, '');
    const parent = trim.slice(0, trim.lastIndexOf('/'));
    return parent || (trim.startsWith('/') ? '/' : '.');
}
async function createBrowseDirectory() {
    const b = wsState.browse;
    const name = window.prompt(t('请输入新文件夹名称'));
    if (name === null)
        return;
    await api('/directory', { method: 'POST', body: JSON.stringify({ root: b.root, parentPath: b.dir, name }) });
    await loadBrowseDir();
}
async function renameBrowseDirectory(dir) {
    const b = wsState.browse;
    const newName = window.prompt(t('请输入新的文件夹名称'), dir.name);
    if (newName === null || newName.trim() === dir.name)
        return;
    await api('/directory/rename', { method: 'POST', body: JSON.stringify({ root: b.root, path: dir.path, newName }) });
    await loadBrowseDir();
}
function setupBrowseDirectoryActions() {
    const actions = $('ws-browse-select').parentElement;
    if ($('ws-browse-new'))
        return;
    const create = el('button', 'quiet', t('新建文件夹'));
    create.id = 'ws-browse-new';
    create.type = 'button';
    create.onclick = action(createBrowseDirectory);
    actions.prepend(create);
}
setupBrowseDirectoryActions();
$('ws-browse-parent').onclick = action(async () => { const b = wsState.browse; b.dir = browseParent(b.dir, b.remote); await loadBrowseDir(); });
$('ws-browse-select').onclick = () => { const b = wsState.browse; if (b.indexMode) {
    b.indexTarget.value = b.dir === '.' ? '' : b.dir;
    $('ws-browse-dialog').close();
    return;
} $(b.field).value = b.remote ? (b.dir === '.' ? '' : b.dir) : b.workspace ? (b.dir === '.' ? '' : b.dir) : b.field === 'ws-key-refpath' ? ((b.root.startsWith('mount:') ? '/mounts/' + b.root.slice(6) : '/local') + '/' + b.dir).replace(/\/+/g, '/') : hostPathOf(b.dir, b.root); $('ws-browse-dialog').close(); };
/* ── 引用多来源（FR-82~84） ── */
let editingSourceID = '';
function defaultContextSourceID() {
    const enabled = state.sources.filter((x) => x.enabled);
    return (enabled.find((x) => x.id === 'system-docs') || enabled.find((x) => x.id === 'context') || enabled[0] || {}).id || '';
}
function sourceUpdatePayload(change) {
    return state.sources.filter((x) => !x.builtin).map((src) => src.id === change.id ? { ...src, ...change } : src);
}
function sourceCanSetRW(src) { return ['local', 'skill', 'sftp', 'relay'].includes(src.type); }
async function downloadSourceRelay(src) {
    const token = state.token, binding = JSON.stringify(src.config), rw = src.rw, epoch = chatRecoveryEpoch, scope = recoveryScope();
    if (!token || lockScreen.locked)
        throw new Error(t('来源配置已变化，请重新下载'));
    const response = await fetch('/api/sources/' + encodeURIComponent(src.id) + '/relay-script', { headers: { Authorization: 'Bearer ' + token } });
    if (!response.ok) {
        const error = await response.json().catch(() => ({}));
        throw new Error(error.error || t('下载中继脚本失败'));
    }
    const blob = await response.blob();
    const current = state.sources.find((x) => x.id === src.id);
    if (lockScreen.locked || chatRecoveryEpoch !== epoch || recoveryScope() !== scope || state.token !== token || !current || JSON.stringify(current.config) !== binding || current.rw !== rw)
        throw new Error(t('来源配置已变化，请重新下载'));
    const url = URL.createObjectURL(blob), link = document.createElement('a');
    link.href = url;
    link.download = (src.type === 'sftp' ? 'aide-sftp-relay-' : 'aide-reference-relay-') + src.id + '.py';
    link.click();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
    toast(t('请在远程设备运行下载的脚本，然后检测中继'));
}
async function probeSourceRelay(src) {
    const result = await api('/sources/' + encodeURIComponent(src.id) + '/relay-probe', { method: 'POST' });
    if (!result.online)
        throw new Error(result.error || t('中继未连接，请检查远程脚本和网络'));
    if (src.type === 'sftp') {
        toast(t('中继及目标端口可达；SFTP 认证和主机密钥将在访问目录时检查'));
        return;
    }
    toast(result.rw && !result.remoteWritable ? t('中继已连接；远程脚本只读，写入前请重新下载部署') : t(result.remoteWritable && result.rw ? '中继已连接 · 读写' : '中继已连接 · 只读'));
    if (state.source === src.id)
        await loadFiles();
}
async function loadSourcesList() {
    state.sources = (await api('/sources')).sources || [];
    if (state.root === 'context' && !state.source)
        state.source = defaultContextSourceID();
    renderSourceChips();
}
function sourceIconSVG(type) {
    const p = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round">';
    if (type === 'local' || type === 'skill')
        return p + '<path d="M3 7a2 2 0 0 1 2-2h5l2 3h7a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2Z"/></svg>';
    if (type === 'relay' || type === 'sftp' || type === 'workspace-sftp' || type === 'ftp' || type === 'ftps')
        return p + '<rect x="3" y="4" width="18" height="7" rx="2"/><rect x="3" y="13" width="18" height="7" rx="2"/><path d="M7 7.5h.01M7 16.5h.01"/></svg>';
    if (type === 'link')
        return p + '<path d="M10 13a5 5 0 0 0 7.07.5l2-2a5 5 0 0 0-7.07-7.07l-1 1"/><path d="M14 11a5 5 0 0 0-7.07-.5l-2 2a5 5 0 0 0 7.07 7.07l1-1"/></svg>';
    if (type === 'smb')
        return p + '<rect x="2" y="9" width="20" height="11" rx="2"/><path d="M6 9V6a2 2 0 0 1 2-2h8a2 2 0 0 1 2 2v3"/><path d="M6 13h.01"/></svg>';
    if (type === 'mcp')
        return p + '<path d="M9 3v4M15 3v4M7 7h10v4a5 5 0 0 1-10 0Z"/><path d="M12 16v5"/></svg>';
    return p + '<path d="M14 3H7a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2V8Z"/><path d="M14 3v5h5"/></svg>';
}
function sourceLockSVG(locked) {
    const body = locked
        ? '<rect x="5" y="11" width="14" height="9" rx="2"/><path d="M8 11V8a4 4 0 0 1 8 0v3"/>'
        : '<rect x="5" y="11" width="14" height="9" rx="2"/><path d="M8 11V8a4 4 0 0 1 7.5-3.2"/>';
    return '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">' + body + '</svg>';
}
function renderSourceChips() {
    const host = $('source-chips');
    const visible = state.root === 'context';
    host.classList.toggle('hidden', !visible);
    if (!visible)
        return;
    const track = $('source-track');
    track.replaceChildren();
    const enabled = state.sources.filter((x) => x.enabled);
    const systemDocs = enabled.find((x) => x.id === 'system-docs');
    // /context remains a backend reference root, but its generic built-in chip is
    // redundant beside the configured system-docs source and is hidden from this list.
    const ordered = [systemDocs, ...enabled.filter((x) => !x.builtin && x.id !== 'context')].filter(Boolean);
    ordered.forEach((src) => {
        const displayName = src.builtin ? t(src.name) : src.name;
        const loc = src.type === 'relay' ? src.config.host + ':' + src.config.port + ' · ' + src.config.path : src.config.path || src.config.command || src.config.url || (src.config.host ? ('//' + src.config.host + (src.config.path || '')) : '');
        const wrap = el('div', 'src-chip' + (state.source === src.id ? ' active' : '') + (src.id === 'system-docs' ? ' system-docs' : ''));
        const main = el('button', 'src-main');
        main.type = 'button';
        main.title = t(src.rw ? '{0} · 读写' : '{0} · 只读', (src.type ? src.type + ' · ' : '') + (loc || displayName));
        main.setAttribute('aria-pressed', state.source === src.id ? 'true' : 'false');
        main.onclick = action(async () => { rememberFileLocation(); state.source = src.id; restoreFileLocation(); renderSourceChips(); await loadFiles(); });
        if (!src.builtin) {
            const edit = el('button', 'src-edit');
            edit.type = 'button';
            edit.title = t('编辑引用配置');
            edit.setAttribute('aria-label', t('编辑引用配置：{0}', displayName));
            edit.insertAdjacentHTML('beforeend', '<span class="src-ico">' + sourceIconSVG(src.type) + '</span>');
            edit.onclick = (ev) => { ev.stopPropagation(); openSourceEditor(src); };
            wrap.append(edit);
        }
        else {
            main.insertAdjacentHTML('beforeend', '<span class="src-ico">' + sourceIconSVG(src.type) + '</span>');
        }
        main.append(el('span', 'src-name', displayName));
        if (src.builtin)
            main.append(el('span', 'src-fixed', src.id === 'system-docs' ? t('固定') + ' · ' + t('读写') : t('内置')));
        wrap.append(main);
        const visibility = el('button', 'src-lock src-ai-visibility');
        visibility.type = 'button';
        visibility.title = t(src.aiVisible === false ? '对工作区不可见 · AI 不可使用' : '对工作区可见 · AI 可使用');
        visibility.setAttribute('aria-label', t('对工作区可见：{0}', displayName));
        visibility.setAttribute('aria-pressed', src.aiVisible === false ? 'false' : 'true');
        visibility.innerHTML = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M2 12s3.5-7 10-7 10 7 10 7-3.5 7-10 7-10-7-10-7Z"/><circle cx="12" cy="12" r="3"/>' + (src.aiVisible === false ? '<path d="m3 3 18 18"/>' : '') + '</svg>';
        visibility.onclick = (ev) => {
            ev.stopPropagation();
            action(async () => {
                visibility.disabled = true;
                try {
                    await api('/sources/ai-visibility', { method: 'PUT', body: JSON.stringify({ source: src.id, workspaceId: state.config?.workspaceId || '', visible: src.aiVisible === false }) });
                    window.AideBackground?.refreshStarlink?.();
                    await loadSourcesList();
                    scheduleContextPreview();
                }
                finally {
                    visibility.disabled = false;
                }
            })();
        };
        wrap.append(visibility);
        if (!src.builtin) {
            if (src.type === 'relay' || (src.type === 'sftp' && src.config.relayHost)) {
                [[t('下载脚本'), () => downloadSourceRelay(src)], [t('检测中继'), () => probeSourceRelay(src)]].forEach(([label, run]) => {
                    const button = el('button', 'src-test', label);
                    button.type = 'button';
                    button.title = label;
                    button.setAttribute('aria-label', label + '：' + displayName);
                    button.onclick = (ev) => { ev.stopPropagation(); action(async () => { button.disabled = true; try {
                        await run();
                    }
                    finally {
                        button.disabled = false;
                    } })(); };
                    wrap.append(button);
                });
            }
            if (src.type === 'mcp') {
                const test = el('button', 'src-test', t('测试 MCP'));
                test.type = 'button';
                test.title = t('测试 MCP 并发现工具');
                test.setAttribute('aria-label', t('测试 MCP 并发现工具'));
                test.onclick = (ev) => {
                    ev.stopPropagation();
                    action(async () => {
                        const result = await api('/sources/' + encodeURIComponent(src.id) + '/test', { method: 'POST' });
                        await loadSourcesList();
                        if (state.source === src.id)
                            await loadFiles();
                        const total = Array.isArray(result.tools) ? result.tools.length : 0;
                        const readOnly = Array.isArray(result.tools) ? result.tools.filter((x) => x.readOnly).length : 0;
                        toast(t('MCP 已发现 {0} 个工具，其中 {1} 个可只读调用', total, readOnly));
                    })();
                };
                wrap.append(test);
            }
            const lock = el('button', 'src-lock');
            lock.type = 'button';
            const canSetRW = sourceCanSetRW(src);
            const nextMode = canSetRW ? (src.rw ? t('切换为只读') : t('切换为读写')) : t('此来源只支持只读');
            lock.title = nextMode;
            lock.setAttribute('aria-label', nextMode);
            lock.setAttribute('aria-pressed', src.rw ? 'false' : 'true');
            lock.disabled = !canSetRW;
            lock.innerHTML = sourceLockSVG(!src.rw);
            lock.onclick = (ev) => {
                if (!canSetRW)
                    return;
                ev.stopPropagation();
                action(async () => {
                    await api('/sources', { method: 'PUT', body: JSON.stringify({ sources: sourceUpdatePayload({ id: src.id, rw: !src.rw }) }) });
                    await loadSourcesList();
                    if (state.source === src.id)
                        await loadFiles();
                    toast(src.type === 'relay' && !src.rw ? t('已允许读写；远程脚本也须允许写入，请重新下载部署') : src.rw ? t('已切换为只读') : t('已切换为读写'));
                })();
            };
            wrap.append(lock);
            const del = el('button', 'src-del');
            del.type = 'button';
            del.title = t("删除来源 {0}", displayName);
            del.setAttribute('aria-label', t("删除来源 {0}", displayName));
            del.innerHTML = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"><path d="M6 6l12 12M18 6 6 18"/></svg>';
            del.onclick = action(async (ev) => { ev.stopPropagation(); if (confirm(t('删除来源「{0}」？', displayName))) {
                await api('/sources', { method: 'PUT', body: JSON.stringify({ sources: state.sources.filter((x) => !x.builtin && x.id !== src.id) }) });
                await loadSourcesList();
                if (state.source === src.id) {
                    state.source = defaultContextSourceID();
                    state.dir = '.';
                    await loadFiles();
                }
            } });
            wrap.append(del);
        }
        track.append(wrap);
    });
}
$('source-add').onclick = () => {
    editingSourceID = '';
    $('source-form').reset();
    $('src-type').disabled = false;
    setSourceDialogMode(false);
    renderSourceFields();
    $('source-dialog').showModal();
};
function setSourceDialogMode(editing) {
    const title = document.querySelector('#source-dialog h2 i18n-text');
    const titleKey = editing ? '编辑引用配置' : '添加辅助资料来源';
    title.dataset.i18n = titleKey;
    title.textContent = t(titleKey);
    const submit = document.querySelector('#source-submit i18n-text');
    const submitKey = editing ? '保存来源配置' : '添加来源';
    submit.dataset.i18n = submitKey;
    submit.textContent = t(submitKey);
}
function openSourceEditor(src) {
    if (!src || src.builtin)
        return;
    editingSourceID = src.id;
    $('source-form').reset();
    $('src-type').value = src.type;
    renderSourceFields();
    $('src-type').disabled = true;
    $('src-name').value = src.name || '';
    $('src-rw').checked = !!src.rw;
    if (src.type === 'local' || src.type === 'skill')
        $('src-path').value = src.config.path || '';
    else if (src.type === 'relay') {
        $('src-host').value = src.config.host || '';
        $('src-port').value = src.config.port || 8767;
        $('src-remote').value = src.config.path || '';
    }
    else if (src.type === 'sftp') {
        $('src-host').value = src.config.host || '';
        $('src-port').value = src.config.port || 22;
        $('src-sftp-mode').value = src.config.relayHost ? 'relay' : 'direct';
        $('src-sftp-mode').dispatchEvent(new Event('change'));
        $('src-sftp-relay-host').value = src.config.relayHost || '';
        $('src-sftp-relay-port').value = src.config.relayPort || 8768;
        $('src-user').value = src.config.username || '';
        $('src-remote').value = src.config.path || '';
    }
    else if (src.type === 'mcp') {
        $('src-mcp-transport').value = src.config.transport || 'stdio';
        $('src-mcp-transport').dispatchEvent(new Event('change'));
        $('src-url').value = src.config.url || '';
        $('src-mcp-docker').checked = !!src.config.dockerGateway;
        $('src-command').value = src.config.command || '';
        $('src-mcp-args').value = (src.config.args || []).join('\n');
    }
    else {
        $('src-url').value = src.config.url || '';
        if ($('src-user'))
            $('src-user').value = src.config.username || '';
    }
    const keepSecretHint = src.hasSecret ? t('留空 = 保留现有凭据') : '';
    ['src-password', 'src-key', 'src-relay-key', 'src-sftp-relay-key'].forEach((id) => { if ($(id) && keepSecretHint)
        $(id).placeholder = keepSecretHint; });
    setSourceDialogMode(true);
    $('source-dialog').showModal();
}
function renderSourceFields() {
    const type = $('src-type').value;
    const mcpOption = [...$('src-type').options].find((option) => option.value === 'mcp');
    if (mcpOption) {
        mcpOption.textContent = t('MCP 工具服务');
        mcpOption.dataset.i18n = 'MCP 工具服务';
    }
    $('src-rw').disabled = !sourceCanSetRW({ type });
    if ($('src-rw').disabled)
        $('src-rw').checked = false;
    const host = $('src-fields');
    host.replaceChildren();
    const addField = (labelText, id, placeholder) => { const label = el('label', '', labelText); const input = el('input', ''); input.id = id; input.placeholder = placeholder || ''; input.autocomplete = 'off'; label.append(input); host.append(label); return input; };
    if (type === 'local' || type === 'skill') {
        const input = addField(t("本机路径（绝对路径）"), 'src-path', state.config?.hostLocal || '/local');
        const row = el('div', 'source-path-row');
        input.parentNode.append(row);
        row.append(input);
        const browse = el('button', 'quiet', t('浏览…'));
        browse.type = 'button';
        browse.onclick = () => openBrowse('src-path');
        row.append(browse);
    }
    else if (type === 'link' || type === 'ftp' || type === 'ftps' || type === 'smb') {
        addField(t("URL（如 ftp://host/dir 或 https://…）"), 'src-url', type === 'link' ? 'https://' : type + '://');
        if (type !== 'link') {
            addField(t('用户名'), 'src-user', '');
            addField(t('密码（可选）'), 'src-password', editingSourceID ? t('留空 = 保留现有凭据') : '').type = 'password';
        }
    }
    else if (type === 'mcp') {
        const transportLabel = el('label', '', t('MCP 传输方式'));
        const transport = el('select');
        transport.id = 'src-mcp-transport';
        [['stdio', t('本地程序（stdio）')], ['streamable-http', t('HTTP 网关（Streamable HTTP）')]].forEach(([value, title]) => { const option = el('option', '', title); option.value = value; transport.append(option); });
        transportLabel.append(transport);
        host.append(transportLabel);
        const urlInput = addField(t('MCP 网关地址'), 'src-url', 'http://host.docker.internal:8811/mcp');
        const tokenInput = addField(t('Bearer 令牌（可选，保存在加密保险库）'), 'src-password', editingSourceID ? t('留空 = 保留现有凭据') : '');
        tokenInput.type = 'password';
        const dockerLabel = el('label', 'checkbox source-mcp-flag');
        const dockerMode = el('input');
        dockerMode.id = 'src-mcp-docker';
        dockerMode.type = 'checkbox';
        dockerLabel.append(dockerMode, document.createTextNode(t('Docker Desktop 本机网关')));
        host.append(dockerLabel);
        const commandInput = addField(t('启动程序'), 'src-command', 'npx');
        const argsLabel = el('label', '', t('参数（每行一个）'));
        const args = el('textarea', '');
        args.id = 'src-mcp-args';
        args.rows = 4;
        args.placeholder = '-y\n@wisflux/docmost-local-mcp\n--base-url=http://docs.example.com';
        args.autocomplete = 'off';
        argsLabel.append(args);
        host.append(argsLabel);
        const template = el('button', 'quiet', t('填入 Docmost 模板'));
        template.type = 'button';
        template.onclick = () => { $('src-command').value = 'npx'; args.value = '-y\n@wisflux/docmost-local-mcp\n--base-url=http://docs.example.com'; };
        host.append(template);
        transport.onchange = () => { const httpMode = transport.value === 'streamable-http'; urlInput.parentNode.hidden = !httpMode; tokenInput.parentNode.hidden = !httpMode; dockerLabel.hidden = !httpMode; commandInput.parentNode.hidden = httpMode; argsLabel.hidden = httpMode; template.hidden = httpMode; };
        transport.onchange();
        host.append(el('p', 'muted', t('本地程序在 AIDE 容器内运行。Docker MCP 可连接宿主机 HTTP 网关；测试仅发现工具，AI 仍只调用服务明确声明为只读的工具。')));
    }
    else if (type === 'relay') {
        addField(t('中继主机'), 'src-host', '192.168.1.10').required = true;
        const port = addField(t('端口'), 'src-port', '8767');
        port.type = 'number';
        port.min = '1';
        port.max = '65535';
        port.value = '8767';
        port.required = true;
        addField(t('远程共享目录（绝对路径）'), 'src-remote', '/srv/refs 或 C:\\Refs').required = true;
        addField(t('中继密钥（可选，32 字节 Base64）'), 'src-relay-key', editingSourceID ? t('留空 = 保留现有凭据') : t('留空自动生成')).type = 'password';
        host.append(el('p', 'muted', t('先保存配置，再下载脚本到远程设备。安装 Python 3.10+ 和 cryptography（python -m pip install cryptography），用 python 脚本文件名.py 运行，再点击检测中继。')));
        host.append(el('p', 'muted', t('脚本含访问密钥，请保存在共享目录外。Aide 必须能连接中继端口；默认只读，修改共享目录或开放写入后需重新下载部署脚本。')));
    }
    else if (type === 'sftp') {
        addField(t("主机"), 'src-host', '192.168.1.10');
        addField(t("端口"), 'src-port', '22').type = 'number';
        addField(t("用户名"), 'src-user', 'root');
        const remoteInput = addField(t("远程目录"), 'src-remote', '/srv/refs');
        const remoteRow = el('div', 'source-path-row');
        remoteInput.parentNode.append(remoteRow);
        remoteRow.append(remoteInput);
        const browse = el('button', 'quiet', t('浏览…'));
        browse.type = 'button';
        browse.onclick = () => openBrowse('src-remote');
        remoteRow.append(browse);
        addField(t("密码（可选）"), 'src-password', editingSourceID ? t('留空 = 保留现有凭据') : t("留空 = 无密码认证")).type = 'password';
        addField(t("私钥（可选，优先于密码）"), 'src-key', editingSourceID ? t('留空 = 保留现有凭据') : t("粘贴私钥内容")).type = 'password';
        const modeLabel = el('label', '', t('SFTP 连接方式'));
        const mode = el('select');
        mode.id = 'src-sftp-mode';
        [['direct', t('直接连接')], ['relay', t('通过远程脚本中继')]].forEach(([value, text]) => { const option = el('option', '', text); option.value = value; mode.append(option); });
        modeLabel.append(mode);
        host.prepend(modeLabel);
        const relayHost = addField(t('中继主机'), 'src-sftp-relay-host', '192.168.1.20');
        const relayPort = addField(t('中继端口'), 'src-sftp-relay-port', '8768');
        relayPort.type = 'number';
        relayPort.min = '1';
        relayPort.max = '65535';
        relayPort.value = '8768';
        const relayKey = addField(t('中继密钥（可选，32 字节 Base64）'), 'src-sftp-relay-key', editingSourceID ? t('留空 = 保留现有凭据') : t('留空自动生成'));
        relayKey.type = 'password';
        const hint = el('p', 'muted', t('先保存，再下载脚本到能访问 SFTP 服务的远程设备运行。安装 Python 3.10+ 和 cryptography。脚本只连接指定的 SFTP 主机，不含 SFTP 密码或私钥；默认只读，读写锁在 Aide 控制。修改目标主机、端口或目录后需重新部署。'));
        const secretHint = el('p', 'muted', t('脚本含中继访问密钥，请保存在 SFTP 共享目录外并限制文件访问权限。'));
        host.append(hint, secretHint);
        mode.onchange = () => { const relay = mode.value === 'relay'; [relayHost.parentNode, relayPort.parentNode, relayKey.parentNode, hint, secretHint].forEach((node) => { node.hidden = !relay; }); relayHost.required = relay; browse.disabled = relay; browse.title = relay ? t('先保存并部署中继，再从来源浏览目录') : t('浏览…'); };
        mode.onchange();
    }
}
$('src-type').addEventListener('change', renderSourceFields);
async function browseSourceDraft(path) {
    if ($('src-sftp-mode')?.value === 'relay')
        throw new Error(t('先保存并部署中继，再从来源浏览目录'));
    const previous = editingSourceID ? state.sources.find((x) => x.id === editingSourceID) : null;
    const password = $('src-password').value, key = $('src-key').value;
    return api('/sources/browse', { method: 'POST', body: JSON.stringify({ id: editingSourceID, path, password, key, config: { host: $('src-host').value.trim(), port: Number($('src-port').value) || 22, username: $('src-user').value.trim(), auth: key ? 'key' : password ? 'password' : previous?.config.auth || 'none' } }) });
}
function suggestedSourceName(type) {
    if (type === 'local' || type === 'skill') {
        const parts = ($('src-path')?.value || '').trim().split(/[\\/]+/).filter(Boolean);
        return parts.pop() || (type === 'skill' ? 'Skill' : '本机');
    }
    if (type === 'sftp')
        return ($('src-host')?.value || '').trim() || 'SFTP';
    if (type === 'relay')
        return ($('src-host')?.value || '').trim() || t('远程中继目录');
    if (type === 'link' || type === 'ftp' || type === 'ftps' || type === 'smb') {
        const value = ($('src-url')?.value || '').trim();
        try {
            return new URL(value).hostname || type.toUpperCase();
        }
        catch {
            return type.toUpperCase();
        }
    }
    if (type === 'mcp') {
        if ($('src-mcp-transport')?.value === 'streamable-http') {
            try {
                return new URL(($('src-url')?.value || '').trim()).hostname;
            }
            catch {
                return 'MCP HTTP';
            }
        }
        const args = ($('src-mcp-args')?.value || '').split(/\r?\n/).map((x) => x.trim()).filter((x) => x && !x.startsWith('-'));
        const command = ($('src-command')?.value || '').trim();
        return args.pop()?.split(/[\\/]/).filter(Boolean).pop() || command.split(/[\\/]/).filter(Boolean).pop() || 'MCP';
    }
    return type;
}
$('source-form').onsubmit = action(async (event) => {
    event.preventDefault();
    const type = $('src-type').value;
    const name = $('src-name').value.trim() || suggestedSourceName(type);
    const previous = editingSourceID ? state.sources.find((x) => x.id === editingSourceID) : null;
    const id = previous?.id || 's-' + Math.random().toString(36).slice(2, 8);
    const src = { id, name, type, enabled: previous?.enabled ?? true, rw: $('src-rw').checked, config: {} };
    const secrets = {};
    if (type === 'local' || type === 'skill')
        src.config.path = $('src-path').value.trim();
    else if (type === 'relay') {
        src.config = { host: $('src-host').value.trim(), port: Number($('src-port').value), path: $('src-remote').value.trim() };
        const key = $('src-relay-key').value.trim();
        if (key)
            secrets[id] = { key };
    }
    else if (type === 'mcp') {
        src.config = $('src-mcp-transport')?.value === 'streamable-http' ? { transport: 'streamable-http', url: ($('src-url')?.value || '').trim(), dockerGateway: !!$('src-mcp-docker')?.checked } : { transport: 'stdio', command: ($('src-command')?.value || '').trim(), args: ($('src-mcp-args')?.value || '').split(/\r?\n/).filter((value) => value.length > 0) };
        if (src.config.transport === 'streamable-http' && $('src-password')?.value)
            secrets[id] = { password: $('src-password').value };
    }
    else if (type === 'sftp') {
        const pw = $('src-password').value, key = $('src-key').value;
        src.config = { path: $('src-remote').value.trim(), host: $('src-host').value.trim(), port: parseInt($('src-port').value, 10) || 22, username: $('src-user').value.trim(), auth: key ? 'key' : pw ? 'password' : previous?.config.auth || 'none' };
        if (pw || key)
            secrets[id] = { password: pw, key };
        if ($('src-sftp-mode').value === 'relay') {
            src.config.relayHost = $('src-sftp-relay-host').value.trim();
            src.config.relayPort = Number($('src-sftp-relay-port').value) || 8768;
            const relayKey = $('src-sftp-relay-key').value;
            if (relayKey)
                secrets[id] = { ...(secrets[id] || {}), relayKey };
        }
    }
    else {
        src.config.url = $('src-url').value.trim();
        if ($('src-user'))
            src.config.username = $('src-user').value.trim();
        if ($('src-password')?.value)
            secrets[id] = { password: $('src-password').value };
    }
    const payload = previous
        ? { sources: sourceUpdatePayload(src) }
        : { sources: [...state.sources.filter((x) => !x.builtin), src] };
    if (Object.keys(secrets).length)
        payload.secrets = secrets;
    await api('/sources', { method: 'PUT', body: JSON.stringify(payload) });
    $('source-dialog').close();
    editingSourceID = '';
    await loadSourcesList();
    if (type === 'relay' || (type === 'sftp' && src.config.relayHost)) {
        // Saving a new relay must work before the remote script exists.
        if (previous && state.source === id) {
            state.dir = '.';
            try {
                await loadFiles();
            }
            catch { }
        }
        toast(t('配置已保存，请下载脚本到远程设备运行后检测中继'));
        return;
    }
    state.source = id;
    state.dir = '.';
    await loadFiles();
    toast(previous ? t('来源配置已保存') : t("已添加来源：{0}", name));
});
/* ── Markdown 渲染：基于 marked v12（MIT，vendor/marked.min.js，GFM 全特性）
     输出经 DOM 消毒（去 script/style/iframe/事件属性/javascript: 链接），
     JS/TS 代码块后处理语法高亮；marked 不可用时回退纯文本转义。 ── */
function escapeHtml(str) { return String(str).replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;'); }
const JS_KEYWORDS = 'const|let|var|function|return|if|else|for|while|do|switch|case|break|continue|class|extends|new|try|catch|finally|throw|async|await|import|export|from|default|typeof|instanceof|in|of|yield|delete|void|this|super|null|undefined|true|false|static|get|set';
function highlightCode(code, lang) {
    let esc = escapeHtml(code);
    if (!/^(js|javascript|jsx|ts|typescript|mjs)$/i.test(lang || ''))
        return esc;
    esc = esc.replace(new RegExp('\\b(' + JS_KEYWORDS + ')\\b', 'g'), '<span class="tok-k">$1</span>');
    esc = esc.replace(/\b(\d+(?:\.\d+)?)\b/g, '<span class="tok-n">$1</span>');
    const protectedSegments = [];
    esc = esc.replace(/(\/\/[^\n]*)|(\/\*[\s\S]*?\*\/)|(&quot;(?:[^&]|&(?!quot;))*?&quot;|&#39;(?:[^&]|&(?!#39;))*?&#39;|`[^`]*`)/g, (m, comment) => {
        const index = protectedSegments.length;
        protectedSegments.push('<span class="' + (comment ? 'tok-c' : 'tok-s') + '">' + m + '</span>');
        return '\u0001' + index + '\u0002';
    });
    esc = esc.replace(/\u0001(\d+)\u0002/g, (_, i) => protectedSegments[+i]);
    return esc;
}
const BLOCKED_TAGS = new Set(['script', 'style', 'iframe', 'object', 'embed', 'form', 'meta', 'link', 'base', 'svg', 'math']);
function sanitizeHtml(html) {
    const doc = new DOMParser().parseFromString(html, 'text/html');
    doc.body.querySelectorAll('*').forEach((el) => {
        const tag = el.localName;
        if (BLOCKED_TAGS.has(tag)) {
            el.remove();
            return;
        }
        // GFM task lists are display-only. Rebuild checkboxes without form associations.
        if (el instanceof HTMLInputElement) {
            if (el.type !== 'checkbox') {
                el.remove();
                return;
            }
            const checkbox = doc.createElement('input');
            checkbox.type = 'checkbox';
            checkbox.disabled = true;
            checkbox.defaultChecked = el.defaultChecked;
            el.replaceWith(checkbox);
            return;
        }
        if (['button', 'label', 'select', 'option', 'optgroup', 'textarea', 'dialog'].includes(tag)) {
            el.replaceWith(...el.childNodes);
            return;
        }
        for (const attr of [...el.attributes]) {
            const name = attr.name.toLowerCase();
            if (name.startsWith('on')) {
                el.removeAttribute(attr.name);
                continue;
            }
            // Markdown may come from shared or remote documents. Inline CSS can
            // create viewport-level overlays that intercept the AIDE UI.
            if (name === 'style') {
                el.removeAttribute(attr.name);
                continue;
            }
            if (name.startsWith('form') || ['autofocus', 'accesskey', 'contenteditable', 'command', 'commandfor', 'popover', 'popovertarget', 'popovertargetaction'].includes(name)) {
                el.removeAttribute(attr.name);
                continue;
            }
            if (name === 'href' || name === 'src') {
                // 去掉 scheme 内的 tab/换行/空白等控制字符，堵住 java\tscript: / java\nscript: 绕过
                const norm = (attr.value || '').replace(/[\x00-\x20]/g, '');
                if (/^(javascript|vbscript|data:text\/html)/i.test(norm))
                    el.removeAttribute(attr.name);
            }
        }
        if (el instanceof HTMLAnchorElement) {
            for (const token of [...el.relList]) {
                if (token.toLowerCase() === 'opener')
                    el.relList.remove(token);
            }
            if (el.target && !['_self', '_parent', '_top'].includes(el.target.toLowerCase())) {
                el.relList.add('noopener', 'noreferrer');
            }
        }
    });
    return doc.body;
}
/* draw.io embed 正确协议：等 init 事件后再 load，save 事件回写 */
function setupDrawioFrame(container, xml, onSave, handlerKey) {
    container.innerHTML = '';
    const iframe = document.createElement('iframe');
    iframe.src = '/vendor/drawio/?embed=1&proto=json&spin=1';
    const immersive = document.body.classList.contains('file-view-mode');
    iframe.style.cssText = immersive
        ? 'width:100%;height:100%;border:0;'
        : 'width:100%;height:75vh;min-height:400px;border:0;border-radius:8px';
    iframe.setAttribute('allow', 'fullscreen');
    container.appendChild(iframe);
    let loaded = false;
    let timedOut = false;
    const timeoutId = setTimeout(() => {
        if (!loaded) {
            timedOut = true;
            container.innerHTML = `<div style="padding:40px;text-align:center;color:var(--text-dim);"><p>📐 ${t('draw.io 加载超时')}</p><p style="font-size:12px;margin-top:8px;">${t('本地 draw.io 加载失败，请刷新页面重试')}</p></div>`;
        }
    }, 15000);
    if (window[handlerKey])
        window.removeEventListener('message', window[handlerKey]);
    window[handlerKey] = (ev) => {
        if (ev.source !== iframe.contentWindow || ev.origin !== window.location.origin)
            return;
        let msg;
        try {
            msg = JSON.parse(ev.data);
        }
        catch (e) {
            return;
        }
        if (!msg || typeof msg !== 'object' || timedOut)
            return;
        if (msg.event === 'aide-preview-error') {
            clearTimeout(timeoutId);
            loaded = true;
            timedOut = true;
            iframe.remove();
            const error = document.createElement('p');
            error.style.cssText = 'padding:24px;color:var(--text-dim)';
            error.textContent = t('draw.io 内容超过安全预览限制，请下载后查看');
            container.replaceChildren(error);
        }
        else if (msg.event === 'init') {
            clearTimeout(timeoutId);
            loaded = true;
            iframe.contentWindow.postMessage(JSON.stringify({ action: 'load', xml: xml || '<mxfile host="aide-local"><diagram></diagram></mxfile>' }), window.location.origin);
        }
        else if (msg.event === 'save') {
            const newXml = msg.xml;
            if (newXml && onSave) {
                onSave(newXml);
                iframe.contentWindow.postMessage(JSON.stringify({ action: 'status', message: '已保存' }), window.location.origin);
            }
        }
        else if (msg.event === 'exit') {
            // draw.io 请求关闭，忽略（由用户控制弹窗）
        }
    };
    window.addEventListener('message', window[handlerKey]);
}
/* 图片预览器：缩放/平移/适应窗口/原始大小 */
function setupImagePreview(container, filePath, root, source, viewerSpec) {
    container.innerHTML = '';
    const imgUrl = fileRawUrl(filePath, root, source, viewerSpec);
    const viewer = el('div', 'img-viewer');
    const toolbar = el('div', 'img-toolbar');
    const info = el('span', 'img-info', filePath.split('/').pop());
    const dims = el('span', 'img-dims', '');
    const btnZoomIn = el('button', 'img-ctrl', '＋');
    const btnZoomOut = el('button', 'img-ctrl', '－');
    const btnFit = el('button', 'img-ctrl', t('适应'));
    const btnOrig = el('button', 'img-ctrl', '1:1');
    const btnClose = el('button', 'img-ctrl', '✕');
    btnZoomIn.title = t('放大');
    btnZoomOut.title = t('缩小');
    btnFit.title = t('适应窗口');
    btnOrig.title = t('原始大小');
    btnClose.title = t('关闭预览');
    toolbar.append(info, dims, btnZoomOut, btnZoomIn, btnFit, btnOrig, btnClose);
    const canvas = el('div', 'img-canvas');
    const img = el('img', 'img-preview');
    img.alt = filePath;
    img.src = imgUrl;
    canvas.append(img);
    viewer.append(toolbar, canvas);
    container.append(viewer);
    let scale = 1, tx = 0, ty = 0, dragging = false, startX = 0, startY = 0;
    const apply = () => { img.style.transform = `translate(${tx}px,${ty}px) scale(${scale})`; };
    const fit = () => {
        const cw = canvas.clientWidth, ch = canvas.clientHeight;
        const iw = img.naturalWidth || img.width, ih = img.naturalHeight || img.height;
        if (iw && ih) {
            scale = Math.min(cw / iw, ch / ih, 1);
            tx = 0;
            ty = 0;
            apply();
        }
    };
    img.onload = () => { dims.textContent = img.naturalWidth + '×' + img.naturalHeight; fit(); };
    img.onerror = () => { canvas.innerHTML = `<div style="color:var(--warn);padding:40px;text-align:center;">${t('图片加载失败')}</div>`; };
    btnZoomIn.onclick = () => { scale = Math.min(scale * 1.25, 8); apply(); };
    btnZoomOut.onclick = () => { scale = Math.max(scale / 1.25, 0.1); apply(); };
    btnFit.onclick = fit;
    btnOrig.onclick = () => { scale = 1; tx = 0; ty = 0; apply(); };
    btnClose.onclick = () => {
        const dlg = container.closest('dialog');
        if (dlg)
            dlg.close();
        else if (document.body.classList.contains('file-view-mode')) {
            history.back();
        }
    };
    canvas.onwheel = (e) => { e.preventDefault(); const f = e.deltaY < 0 ? 1.1 : 0.9; scale = Math.max(0.1, Math.min(8, scale * f)); apply(); };
    canvas.onmousedown = (e) => { dragging = true; startX = e.clientX - tx; startY = e.clientY - ty; canvas.style.cursor = 'grabbing'; };
    const onImgMove = (e) => { if (dragging) {
        tx = e.clientX - startX;
        ty = e.clientY - startY;
        apply();
    } };
    const onImgUp = () => { dragging = false; canvas.style.cursor = 'grab'; };
    window.addEventListener('mousemove', onImgMove);
    window.addEventListener('mouseup', onImgUp);
    bindViewerTeardown(container, () => {
        window.removeEventListener('mousemove', onImgMove);
        window.removeEventListener('mouseup', onImgUp);
    });
    canvas.style.cursor = 'grab';
}
/* STL 3D 模型预览器：Three.js + STLLoader + OrbitControls */
/* 动态确保 vendor 脚本加载（兜底 defer 未生效 / 缓存失败） */
const vendorLoads = new Map();
function ensureVendorScript(src, check) {
    if (check())
        return Promise.resolve();
    if (vendorLoads.has(src))
        return vendorLoads.get(src);
    const pending = new Promise((resolve, reject) => {
        const sc = document.createElement('script');
        sc.src = src;
        sc.async = false;
        sc.onload = () => check() ? resolve() : reject(new Error(t('{0} 加载后仍不可用', src)));
        sc.onerror = () => { sc.remove(); reject(new Error(t('无法加载 {0}', src))); };
        document.head.appendChild(sc);
    }).catch((error) => { vendorLoads.delete(src); throw error; });
    vendorLoads.set(src, pending);
    return pending;
}
async function ensureThreeStack() {
    await ensureVendorScript('/vendor/three.min.js', () => typeof THREE !== 'undefined');
    await ensureVendorScript('/vendor/STLLoader.js', () => typeof THREE !== 'undefined' && !!THREE.STLLoader);
    await ensureVendorScript('/vendor/OrbitControls.js', () => typeof THREE !== 'undefined' && !!THREE.OrbitControls);
}
/* 探测可用 WebGL 上下文（允许软件渲染降级），返回类型名或 null */
function detectWebGLContext() {
    const c = document.createElement('canvas');
    const opts = { failIfMajorPerformanceCaveat: false, antialias: true };
    for (const ty of ['webgl2', 'webgl', 'experimental-webgl']) {
        try {
            if (c.getContext(ty, opts))
                return ty;
        }
        catch (e) { }
    }
    return null;
}
/* STL 3D 模型预览器：Three.js + STLLoader + OrbitControls */
/* ── 查看器资源回收：切换文件/关闭页签/卸载页面时，统一释放 WebGL/Observer/全局监听 ── */
function teardownViewer(container) {
    window.AideMarkdownReader?.dispose(container);
    try {
        if (container && container._aideViewerTeardown)
            container._aideViewerTeardown();
    }
    catch (_) { }
    try {
        if (container)
            container._aideViewerTeardown = null;
    }
    catch (_) { }
}
function bindViewerTeardown(container, teardown) {
    if (!container || typeof teardown !== 'function')
        return;
    const dialog = container.closest('dialog');
    let released = false;
    const release = () => {
        if (released)
            return;
        released = true;
        dialog?.removeEventListener('close', release);
        window.removeEventListener('pagehide', release);
        if (container._aideViewerTeardown === release)
            container._aideViewerTeardown = null;
        teardown();
    };
    container._aideViewerTeardown = release;
    dialog?.addEventListener('close', release, { once: true });
    window.addEventListener('pagehide', release, { once: true });
}
async function setupStlPreview(container, filePath, root, source, viewerSpec) {
    container.innerHTML = '';
    const loading = el('div', 'stl-loading', t('正在加载 3D 预览组件…'));
    loading.style.cssText = 'padding:40px;text-align:center;color:var(--text-dim)';
    container.append(loading);
    let glType = null;
    try {
        await ensureThreeStack();
        glType = detectWebGLContext();
    }
    catch (e) {
        loading.remove();
        container.innerHTML = '<div style="padding:40px;text-align:center;color:var(--warn);">3D ' + t('预览组件加载失败：') + escapeHtml(e.message) + '</div>';
        return;
    }
    const rawUrl = fileRawUrl(filePath, root, source, viewerSpec);
    if (!glType) {
        loading.remove();
        const box = el('div', 'stl-nowebgl');
        box.style.cssText = 'padding:36px 32px;text-align:center;';
        box.innerHTML =
            '<div style="font-size:14px;font-weight:600;color:var(--warn);margin-bottom:8px;">' + t('当前浏览器未启用 WebGL，无法渲染 3D 模型') + '</div>' +
                '<div style="font-size:12px;color:var(--text-dim);margin-bottom:18px;line-height:1.7;">' + t('可改用系统浏览器打开，或在浏览器设置中开启硬件加速（GPU）。') + '</div>';
        const dl = el('a', 'stl-download', t('下载该 STL 文件'));
        dl.href = rawUrl;
        box.append(dl);
        container.append(box);
        return;
    }
    const viewer = el('div', 'stl-viewer');
    const toolbar = el('div', 'stl-toolbar');
    const info = el('span', 'stl-info', filePath.split('/').pop());
    const meta = el('span', 'stl-meta', t('加载中…'));
    const btnReset = el('button', 'stl-ctrl', t('重置视角'));
    const btnClose = el('button', 'stl-ctrl', '✕');
    toolbar.append(info, meta, btnReset, btnClose);
    const canvasWrap = el('div', 'stl-canvas');
    viewer.append(toolbar, canvasWrap);
    loading.remove();
    container.append(viewer);
    btnClose.onclick = () => {
        const dlg = container.closest('dialog');
        if (dlg)
            dlg.close();
        else if (document.body.classList.contains('file-view-mode'))
            history.back();
    };
    const scene = new THREE.Scene();
    scene.background = new THREE.Color(0x1a1a2e);
    const camera = new THREE.PerspectiveCamera(45, 1, 0.1, 10000);
    const renderer = new THREE.WebGLRenderer({ antialias: true, failIfMajorPerformanceCaveat: false });
    renderer.setPixelRatio(Math.min(window.devicePixelRatio, 2));
    canvasWrap.appendChild(renderer.domElement);
    scene.add(new THREE.AmbientLight(0xffffff, 0.5));
    const dl1 = new THREE.DirectionalLight(0xffffff, 0.8);
    dl1.position.set(5, 10, 7);
    scene.add(dl1);
    const dl2 = new THREE.DirectionalLight(0xffffff, 0.3);
    dl2.position.set(-5, -3, -5);
    scene.add(dl2);
    const grid = new THREE.GridHelper(20, 20, 0x444466, 0x333355);
    scene.add(grid);
    const controls = new THREE.OrbitControls(camera, renderer.domElement);
    controls.enableDamping = !!window.aideUI?.allowsMotion?.();
    controls.dampingFactor = 0.12;
    let animId = 0, resizeObs = null, stlGeometry = null, stlMaterial = null;
    let disposed = false;
    // OrbitControls emits change while damping still moves the camera. Each event
    // requests one paint; a stationary preview has no outstanding frame.
    const requestSTLPaint = () => {
        if (animId || disposed || document.hidden || !container.isConnected)
            return;
        animId = requestAnimationFrame(() => {
            animId = 0;
            if (disposed || document.hidden || !container.isConnected)
                return;
            controls.update();
            renderer.render(scene, camera);
        });
    };
    const syncSTLMotion = () => {
        cancelAnimationFrame(animId);
        animId = 0;
        controls.enableDamping = !!window.aideUI?.allowsMotion?.();
        requestSTLPaint();
    };
    document.addEventListener('visibilitychange', syncSTLMotion);
    window.addEventListener('aide:motion', syncSTLMotion);
    controls.addEventListener('change', requestSTLPaint);
    const teardown = () => {
        if (disposed)
            return;
        disposed = true;
        document.removeEventListener('visibilitychange', syncSTLMotion);
        window.removeEventListener('aide:motion', syncSTLMotion);
        controls.removeEventListener('change', requestSTLPaint);
        if (animId) {
            cancelAnimationFrame(animId);
            animId = 0;
        }
        if (resizeObs) {
            resizeObs.disconnect();
            resizeObs = null;
        }
        try {
            controls.dispose();
        }
        catch (_) { }
        if (stlGeometry) {
            try {
                stlGeometry.dispose();
            }
            catch (_) { }
        }
        if (stlMaterial) {
            try {
                stlMaterial.dispose();
            }
            catch (_) { }
        }
        try {
            renderer.dispose();
        }
        catch (_) { }
    };
    bindViewerTeardown(container, teardown);
    fetch(rawUrl).then((r) => { if (!r.ok)
        throw new Error('HTTP ' + r.status); return r.arrayBuffer(); })
        .then((buf) => {
        if (disposed)
            return;
        stlGeometry = new THREE.STLLoader().parse(buf);
        stlGeometry.computeVertexNormals();
        stlGeometry.computeBoundingBox();
        const mesh = new THREE.Mesh(stlGeometry, new THREE.MeshPhongMaterial({ color: 0x60a5fa, specular: 0x111111, shininess: 80 }));
        stlMaterial = mesh.material;
        const bb = stlGeometry.boundingBox;
        const center = new THREE.Vector3();
        bb.getCenter(center);
        mesh.position.sub(center);
        scene.add(mesh);
        grid.position.y = bb.min.y - center.y;
        const size = new THREE.Vector3();
        bb.getSize(size);
        const maxDim = Math.max(size.x, size.y, size.z);
        const camDist = Math.abs(maxDim / 2 / Math.tan(camera.fov * Math.PI / 360)) * 1.8;
        camera.position.set(camDist, camDist * 0.7, camDist);
        camera.near = camDist / 100;
        camera.far = camDist * 100;
        camera.updateProjectionMatrix();
        controls.target.set(0, 0, 0);
        controls.update();
        meta.textContent = Math.round(stlGeometry.attributes.position.count / 3) + ' ' + t('三角面') + ' · ' + size.x.toFixed(2) + '×' + size.y.toFixed(2) + '×' + size.z.toFixed(2);
        btnReset.onclick = () => { camera.position.set(camDist, camDist * 0.7, camDist); controls.target.set(0, 0, 0); controls.update(); };
        requestSTLPaint();
        const resize = () => { if (disposed)
            return; const w = canvasWrap.clientWidth, h = canvasWrap.clientHeight; if (w > 0 && h > 0) {
            camera.aspect = w / h;
            camera.updateProjectionMatrix();
            renderer.setSize(w, h);
            requestSTLPaint();
        } };
        resize();
        resizeObs = new ResizeObserver(resize);
        resizeObs.observe(canvasWrap);
    }).catch((err) => { canvasWrap.innerHTML = '<div style="padding:40px;text-align:center;color:var(--warn);">' + t('STL 加载失败：') + escapeHtml(err.message) + '</div>'; meta.textContent = t('解析失败'); });
}
/* URDF keeps XML editing and uses the same scoped raw API for its assets. */
async function setupUrdfPreview(container, filePath, root, source, viewerSpec, xmlText) {
    teardownViewer(container);
    let canceled = false;
    const token = state.token, scope = recoveryScope(), epoch = chatRecoveryEpoch;
    const isCurrent = () => token === state.token && scope === recoveryScope() && epoch === chatRecoveryEpoch && !lockScreen.locked;
    bindViewerTeardown(container, () => { canceled = true; });
    try {
        await ensureVendorScript('/urdf-preview.js?v=8', () => !!window.AideUrdfPreview);
    }
    catch (error) {
        if (!canceled && isCurrent() && container.isConnected) {
            const notice = el('div', 'urdf-error');
            notice.append(el('strong', '', t('URDF 预览不可用')), el('p', '', String(error.message || error)));
            container.replaceChildren(notice);
        }
        return;
    }
    if (canceled || !isCurrent() || !container.isConnected)
        return;
    return window.AideUrdfPreview.setup({ container, filePath, root, source, viewerSpec, xmlText, isCurrent, lockElement: $('lock-screen'), el, t, fileRawUrl, teardownViewer, bindViewerTeardown, ensureThreeStack, ensureVendorScript, detectWebGLContext });
}
/* Optional formats retain a download-only fallback when no file-handler plugin is enabled. */
function setupStepPreview(container, filePath, root, source, viewerSpec) {
    teardownViewer(container);
    const notice = el('div', 'file-preview-unavailable');
    notice.append(el('strong', '', t('STEP 预览需要 STEP Viewer 插件')), el('p', '', t('请在插件市场安装并启用 STEP Viewer。')));
    const download = el('a', 'stl-download', t('下载原始 STEP 文件'));
    download.href = fileRawUrl(filePath, root, source, viewerSpec);
    download.download = String(filePath).split('/').pop();
    notice.append(download);
    container.replaceChildren(notice);
}
async function setupZipPreview(container, filePath, root, source, viewerSpec) {
    teardownViewer(container);
    let canceled = false;
    bindViewerTeardown(container, () => { canceled = true; });
    container.innerHTML = '';
    const viewer = el('div', 'zip-viewer');
    const toolbar = el('div', 'zip-toolbar');
    const title = el('strong', '', filePath.split('/').pop());
    const meta = el('span', 'zip-meta', t('正在读取压缩包…'));
    const download = el('a', 'zip-download', t('下载 ZIP'));
    download.href = fileRawUrl(filePath, root, source, viewerSpec);
    download.download = filePath.split('/').pop();
    toolbar.append(title, meta, download);
    const list = el('div', 'zip-list');
    viewer.append(toolbar, list);
    container.append(viewer);
    try {
        const library = ensureVendorScript('/vendor/jszip.min.js?v=67', () => !!window.JSZip);
        const response = await fetch(fileRawUrl(filePath, root, source, viewerSpec));
        if (!response.ok)
            throw new Error('HTTP ' + response.status);
        const safety = window.AidePreviewSafety;
        const bytes = await safety.readBytes(response, safety.limits.zipBytes);
        safety.checkZipDirectory(bytes, { bytes: safety.limits.zipBytes, entries: safety.limits.zipEntries, partBytes: Infinity, expandedBytes: Infinity });
        if (canceled)
            return;
        await library;
        if (canceled)
            return;
        const zip = await window.JSZip.loadAsync(bytes, { createFolders: false });
        if (canceled)
            return;
        const entries = Object.values(zip.files).sort((a, b) => a.name.localeCompare(b.name, undefined, { numeric: true }));
        const files = entries.filter((entry) => !entry.dir).length;
        const dirs = entries.length - files;
        meta.textContent = t('{0} 个文件 · {1} 个文件夹', files, dirs);
        const pages = Math.max(1, Math.ceil(entries.length / safety.limits.zipPageRows));
        let page = 0;
        const pagination = el('div', 'zip-pagination');
        const previous = el('button', 'zip-prev', t('上一页'));
        const pageInfo = el('span', 'zip-page-info');
        const next = el('button', 'zip-next', t('下一页'));
        previous.type = next.type = 'button';
        pagination.append(previous, pageInfo, next);
        if (pages > 1)
            toolbar.append(pagination);
        function renderPage() {
            list.replaceChildren();
            const start = page * safety.limits.zipPageRows;
            for (const entry of entries.slice(start, start + safety.limits.zipPageRows)) {
                const row = el('div', 'zip-entry' + (entry.dir ? ' zip-entry-dir' : ''));
                row.append(el('span', 'zip-entry-icon', entry.dir ? '▱' : '≡'), el('span', 'zip-entry-name', entry.name));
                list.append(row);
            }
            if (!entries.length)
                list.append(el('div', 'zip-empty', t('压缩包为空')));
            previous.disabled = page === 0;
            next.disabled = page === pages - 1;
            pageInfo.textContent = (page + 1) + ' / ' + pages;
        }
        previous.onclick = () => { if (page > 0) {
            page--;
            renderPage();
        } };
        next.onclick = () => { if (page + 1 < pages) {
            page++;
            renderPage();
        } };
        renderPage();
    }
    catch (err) {
        if (canceled)
            return;
        meta.textContent = t('加载失败');
        list.append(el('div', 'zip-error', t('压缩包加载失败：') + (err.message || String(err))));
    }
}
/* ── PDF.js 内联预览器：离线 vendor、连续滚动、逐页 canvas、IntersectionObserver 懒渲染 ── */
/* 动态 import 同源 ES 模块；仅在打开 PDF 时加载一次并缓存 Promise */
let _pdfjsPromise = null;
function ensurePdfJs() {
    if (_pdfjsPromise)
        return _pdfjsPromise;
    _pdfjsPromise = (async () => {
        // @ts-expect-error -- same-origin vendor module is resolved by the browser at runtime, not by tsc.
        const pdfjs = await import('/vendor/pdfjs/pdf.min.mjs?v=13');
        pdfjs.GlobalWorkerOptions.workerSrc = '/vendor/pdfjs/pdf.worker.min.mjs?v=15';
        return pdfjs;
    })();
    return _pdfjsPromise;
}
async function setupPdfPreview(container, filePath, root, source, viewerSpec, previewOptions) {
    container.innerHTML = '';
    const rawUrl = previewOptions?.rawUrl || fileRawUrl(filePath, root, source, viewerSpec);
    const viewer = el('div', 'pdf-viewer');
    const toolbar = el('div', 'pdf-toolbar');
    const info = el('span', 'pdf-info', filePath.split('/').pop());
    info.title = t('PDF 页面最长边 8192 像素、画布最多 16 Mi 像素；空白或解码失败时自动尝试本地兼容预览（最长边 4096 像素）。');
    const meta = el('span', 'pdf-meta', t('加载中…'));
    const btnPrev = el('button', 'pdf-ctrl', '‹');
    const pageInput = el('input', 'pdf-page-input');
    pageInput.type = 'text';
    pageInput.inputMode = 'numeric';
    pageInput.value = '–';
    const pageTotal = el('span', 'pdf-page-total', '');
    const btnNext = el('button', 'pdf-ctrl', '›');
    const btnZoomOut = el('button', 'pdf-ctrl', '－');
    const btnZoomIn = el('button', 'pdf-ctrl', '＋');
    const btnFit = el('button', 'pdf-ctrl', t('适应宽度'));
    const btnClose = el('button', 'pdf-ctrl', '✕');
    btnPrev.title = t('上一页');
    btnNext.title = t('下一页');
    btnZoomOut.title = t('缩小');
    btnZoomIn.title = t('放大');
    btnFit.title = t('适应宽度');
    btnClose.title = t('关闭预览');
    toolbar.append(info, meta, btnPrev, pageInput, pageTotal, btnNext, btnZoomOut, btnZoomIn, btnFit, btnClose);
    let sheetSelect = null;
    if (previewOptions?.sheets?.length) {
        sheetSelect = el('select', 'office-sheet-select');
        sheetSelect.setAttribute('aria-label', t('工作表'));
        previewOptions.sheets.forEach((sheet, i) => { const option = el('option', '', sheet.name); option.value = String(i + 1); sheetSelect.append(option); });
        toolbar.insertBefore(sheetSelect, btnPrev);
    }
    const scroll = el('div', 'pdf-scroll');
    /* 预留：后续批注覆盖层（本次不实现） */
    const overlay = el('div', 'pdf-annot-overlay');
    overlay.hidden = true;
    viewer.append(toolbar, scroll, overlay);
    container.append(viewer);
    btnClose.onclick = () => {
        const dlg = container.closest('dialog');
        if (dlg)
            dlg.close();
        else if (document.body.classList.contains('file-view-mode'))
            history.back();
    };
    let cancelled = false, pdfDoc = null, loadingTask = null, io = null;
    const abort = new AbortController(), destroyedResources = new WeakSet();
    const destroyResource = (resource) => {
        if (!resource || destroyedResources.has(resource))
            return;
        destroyedResources.add(resource);
        try {
            Promise.resolve(resource.destroy()).catch(() => { });
        }
        catch (e) { }
    };
    const pageList = [], holders = [];
    const dpr = window.devicePixelRatio || 1;
    let scale = 1, baseWidth = 0, numPages = 0, sizeLimited = false, compatibilityUsed = false, preferOriginalFonts = false, originalFontsUsed = false, fontLookupFailed = false;
    let renderGeneration = 0; // 渲染代次：layoutPages/缩放使其递增，旧 renderVisible 循环发现过期即退出
    const setMeta = (txt) => { meta.textContent = txt + (originalFontsUsed ? ' · ' + t('同名字体预览') : compatibilityUsed ? ' · ' + t('兼容预览') : '') + (fontLookupFailed ? ' · ' + t('字体检查未完成') : '') + (sizeLimited ? ' · ' + t('预览尺寸已受限') : ''); };
    const fail = (msg) => { sizeLimited = false; scroll.innerHTML = ''; scroll.append(el('div', 'pdf-error', msg)); setMeta(t('加载失败')); };
    const teardown = () => {
        if (cancelled)
            return;
        cancelled = true;
        abort.abort();
        renderGeneration++;
        for (const h of holders) {
            if (!h)
                continue;
            h.compatAbort?.abort();
            if (h.renderTask) {
                try {
                    h.renderTask.cancel();
                }
                catch (e) { }
                h.renderTask = null;
            }
            h.canvas.width = h.canvas.height = 0;
        }
        if (io) {
            io.disconnect();
            io = null;
        }
        destroyResource(loadingTask || pdfDoc);
        loadingTask = null;
        pdfDoc = null;
    };
    bindViewerTeardown(container, teardown);
    const failPage = (message) => {
        if (cancelled)
            return;
        teardown();
        if (previewOptions?.onFailure)
            previewOptions.onFailure(message);
        else
            fail(message);
    };
    // Office PDFs use range requests against the authorized render snapshot.
    let pdfSource = {
        url: rawUrl,
        httpHeaders: previewOptions?.httpHeaders,
        disableStream: true,
        disableAutoFetch: true,
    };
    if (!previewOptions?.office) {
        try {
            const response = await fetch(rawUrl, { signal: abort.signal });
            if (!response.ok)
                throw new Error('HTTP ' + response.status);
            pdfSource = { data: await response.arrayBuffer() };
        }
        catch (error) {
            if (!cancelled)
                fail(t('无法读取 PDF：') + escapeHtml(error.message));
            return;
        }
    }
    if (cancelled)
        return;
    // 2) 加载本地 pdf.js 模块
    let pdfjs;
    try {
        pdfjs = await ensurePdfJs();
    }
    catch (e) {
        if (!cancelled)
            fail(t('PDF 渲染组件加载失败（离线 vendor 缺失？）：') + escapeHtml(e.message));
        return;
    }
    if (cancelled)
        return;
    // 3) 打开文档（加密 PDF 走 onPassword 回调）
    // Apply the worker's image guard before any full-resolution decode/resize.
    const task = loadingTask = pdfjs.getDocument({ ...pdfSource, disableEmbeddedFiles: true, useSystemFonts: false, cMapUrl: '/vendor/pdfjs/cmaps/', cMapPacked: true, standardFontDataUrl: '/vendor/pdfjs/standard_fonts/', maxImageSize: 16 * 1024 * 1024, canvasMaxAreaInBytes: 32 * 1024 * 1024 });
    task.onPassword = (updatePassword, reason) => {
        if (cancelled)
            return;
        // reason: 0 = NEED_PASSWORD，1 = INCORRECT_PASSWORD
        passwordPrompt(reason === 1 ? t('密码不正确，请重试') : t('该 PDF 已加密，请输入打开密码'))
            .then((pw) => {
            if (cancelled)
                return;
            if (pw == null) {
                teardown();
                fail(t('已取消：需要密码才能打开该 PDF'));
                return;
            }
            updatePassword(pw);
        });
    };
    try {
        const loaded = await task.promise;
        if (cancelled) {
            destroyResource(task);
            return;
        }
        pdfDoc = loaded;
    }
    catch (e) {
        if (cancelled)
            return;
        if (previewOptions?.office) {
            teardown();
            throw new Error(t("无法加载 Office 预览，请重试。"));
        }
        teardown();
        if (e && e.name === 'PasswordException')
            return; // 取消/错误已由 onPassword 给出提示
        fail(t('PDF 已损坏或无法解析：') + escapeHtml(e.message));
        return;
    }
    if (cancelled || !pdfDoc)
        return;
    numPages = pdfDoc.numPages;
    // Bound DOM placeholders and sequential metadata requests before either allocation loop.
    if (!Number.isSafeInteger(numPages) || numPages < 1 || numPages > 2000) {
        teardown();
        fail(t('PDF 页数无效或超过预览上限（2000 页），请拆分后查看'));
        return;
    }
    // Unembedded fonts can use a matching local original face. Embedded PDF
    // fonts stay in PDF.js and are never replaced by the local font profile.
    const fontURL = new URL(rawUrl, location.href);
    if (!previewOptions && fontURL.origin === location.origin && fontURL.pathname === '/api/file/raw') {
        const fontAbort = new AbortController(), stopFonts = () => fontAbort.abort();
        abort.signal.addEventListener('abort', stopFonts, { once: true });
        const timer = setTimeout(stopFonts, 5000);
        try {
            fontURL.pathname = '/api/file/pdf-preview';
            fontURL.searchParams.set('format', 'fonts');
            let response;
            for (let attempt = 0; attempt < 4; attempt++) {
                response = await fetch(fontURL, { signal: fontAbort.signal });
                if (response.status !== 429 || attempt === 3)
                    break;
                await response.body?.cancel();
                await new Promise((resolve) => setTimeout(resolve, 500));
                if (cancelled)
                    return;
            }
            if (!response.ok)
                throw new Error('font inspection unavailable');
            const bytes = await window.AidePreviewSafety.readBytes(response, 64 * 1024);
            const info = JSON.parse(new TextDecoder().decode(bytes));
            preferOriginalFonts = info.preferOriginalFonts === true;
        }
        catch (e) {
            if (!cancelled)
                fontLookupFailed = true;
        }
        finally {
            clearTimeout(timer);
            abort.signal.removeEventListener('abort', stopFonts);
        }
        if (cancelled)
            return;
    }
    pageTotal.textContent = '/ ' + numPages;
    pageInput.value = '1';
    async function getPage(n) { if (!pageList[n])
        pageList[n] = await pdfDoc.getPage(n); return pageList[n]; }
    const fitWidthScale = () => { const cw = Math.max(1, scroll.clientWidth - 24); return baseWidth ? Math.min(3, cw / baseWidth) : 1; };
    // Bound geometry before CSS layout or native canvas allocation. Image decoding has its own guard.
    function pdfPageMetrics(page, requestedScale, pixelRatio) {
        const maxSide = 8192, maxPixels = 16 * 1024 * 1024;
        const valid = (vp) => vp && Number.isFinite(vp.width) && vp.width > 0 && Number.isFinite(vp.height) && vp.height > 0 &&
            Array.isArray(vp.transform) && vp.transform.length === 6 && vp.transform.every(Number.isFinite);
        const base = page.getViewport({ scale: 1 });
        if (!valid(base) || !Number.isFinite(requestedScale) || requestedScale <= 0)
            throw new Error('invalid PDF page geometry');
        const displayScale = Math.min(requestedScale, maxSide / base.width, maxSide / base.height);
        const viewport = page.getViewport({ scale: displayScale });
        if (!valid(viewport) || viewport.width > maxSide + 1e-6 || viewport.height > maxSide + 1e-6)
            throw new Error('invalid PDF page geometry');
        const desiredRatio = Number.isFinite(pixelRatio) && pixelRatio > 0 ? pixelRatio : 1;
        let outputScale = Math.min(desiredRatio, maxSide / viewport.width, maxSide / viewport.height);
        const area = (viewport.width * outputScale) * (viewport.height * outputScale);
        if (area > maxPixels)
            outputScale *= Math.sqrt(maxPixels / area);
        const width = Math.max(1, Math.min(maxSide, Math.floor(viewport.width * outputScale)));
        const height = Math.max(1, Math.min(maxSide, Math.floor(viewport.height * outputScale)));
        if (width * height > maxPixels)
            throw new Error('invalid PDF canvas geometry');
        return { viewport, width, height, cssWidth: Math.max(1, Math.floor(viewport.width)), cssHeight: Math.max(1, Math.floor(viewport.height)),
            outputScale, baseWidth: base.width, limited: displayScale < requestedScale * (1 - 1e-9) || outputScale < desiredRatio * (1 - 1e-9) };
    }
    // 4) 逐页占位 + IntersectionObserver 懒渲染
    try {
        const first = await getPage(1);
        if (cancelled)
            return;
        baseWidth = pdfPageMetrics(first, 1, 1).baseWidth;
    }
    catch (e) {
        if (!cancelled) {
            teardown();
            fail(t('PDF 页面尺寸无效，无法预览；请下载原文件查看。'));
        }
        return;
    }
    scale = fitWidthScale();
    for (let i = 1; i <= numPages; i++) {
        const holder = el('div', 'pdf-page');
        holder.append(el('canvas', 'pdf-canvas'));
        scroll.append(holder);
        holders[i] = { el: holder, canvas: holder.firstChild, page: i, renderedScale: 0, visible: false, renderTask: null };
    }
    await layoutPages();
    if (cancelled)
        return;
    io = new IntersectionObserver((entries) => {
        for (const en of entries) {
            const h = holders.find((x) => x && x.el === en.target);
            if (h)
                h.visible = en.isIntersecting;
        }
        renderVisible();
    }, { root: scroll, rootMargin: '400px 0px', threshold: 0 });
    holders.forEach((h) => io.observe(h.el));
    setMeta(numPages + ' ' + t('页'));
    // 取消某 holder 上在途的渲染任务（与新渲染/拆构竞态安全：用身份判断避免误清新任务）
    function cancelHolderRender(h) {
        h?.compatAbort?.abort();
        if (h && h.renderTask) {
            try {
                h.renderTask.cancel();
            }
            catch (e) { }
            h.renderTask = null;
        }
    }
    async function layoutPages() {
        const gen = ++renderGeneration, requestedScale = scale;
        let limited = false;
        for (const h of holders)
            cancelHolderRender(h);
        try {
            for (let i = 1; i <= numPages; i++) {
                if (cancelled || gen !== renderGeneration)
                    return;
                const p = await getPage(i);
                if (cancelled || gen !== renderGeneration)
                    return;
                const metrics = pdfPageMetrics(p, requestedScale, dpr), h = holders[i];
                h.metrics = metrics;
                h.el.style.width = metrics.cssWidth + 'px';
                h.el.style.height = metrics.cssHeight + 'px';
                h.renderedScale = 0;
                limited ||= metrics.limited;
            }
        }
        catch (e) {
            if (!cancelled && gen === renderGeneration)
                failPage(t('PDF 页面尺寸无效，无法预览；请下载原文件查看。'));
            return;
        }
        sizeLimited = limited;
        setMeta(numPages + ' ' + t('页'));
        renderVisible();
    }
    function blankCanvas(canvas) {
        const probe = document.createElement('canvas');
        probe.width = probe.height = 256;
        const ctx = probe.getContext('2d', { willReadFrequently: true });
        ctx.drawImage(canvas, 0, 0, 256, 256);
        const pixels = ctx.getImageData(0, 0, 256, 256).data;
        for (let i = 0; i < pixels.length; i += 4) {
            if (pixels[i + 3] > 8 && Math.min(pixels[i], pixels[i + 1], pixels[i + 2]) < 245)
                return false;
        }
        return true;
    }
    async function compatibilityPage(h, gen) {
        // Only the same authorized raw-file source may supply a raster page.
        const url = new URL(rawUrl, location.href);
        if (url.origin !== location.origin || url.pathname !== (previewOptions ? '/api/office/preview' : '/api/file/raw'))
            throw new Error('compatibility unavailable');
        url.pathname = previewOptions ? '/api/office/preview' : '/api/file/pdf-preview';
        if (previewOptions)
            url.searchParams.set('format', 'page');
        url.searchParams.set('page', String(h.page));
        url.searchParams.set('size', String(Math.max(256, Math.min(4096, Math.ceil(Math.max(h.metrics.width, h.metrics.height))))));
        const controller = new AbortController();
        h.compatAbort = controller;
        const stop = () => controller.abort();
        abort.signal.addEventListener('abort', stop, { once: true });
        const timer = setTimeout(stop, 25000);
        let objectUrl;
        try {
            let response;
            for (let attempt = 0; attempt < 4; attempt++) {
                response = await fetch(url, { signal: controller.signal });
                if (response.status !== 429 || attempt === 3)
                    break;
                await response.body?.cancel();
                await new Promise((resolve, reject) => {
                    const stop = () => { clearTimeout(timer); reject(new DOMException('Aborted', 'AbortError')); };
                    const timer = setTimeout(() => { controller.signal.removeEventListener('abort', stop); resolve(); }, 500);
                    if (controller.signal.aborted)
                        stop();
                    else
                        controller.signal.addEventListener('abort', stop, { once: true });
                });
            }
            if (!response.ok)
                throw new Error('compatibility HTTP ' + response.status);
            // Stream with an output cap, including responses without Content-Length.
            const reader = response.body.getReader(), chunks = [];
            let bytes = 0;
            while (true) {
                const next = await reader.read();
                if (next.done)
                    break;
                bytes += next.value.byteLength;
                if (bytes > 16 * 1024 * 1024) {
                    await reader.cancel();
                    throw new Error('compatibility output limit');
                }
                chunks.push(next.value);
            }
            if (cancelled || gen !== renderGeneration || controller.signal.aborted)
                return;
            objectUrl = URL.createObjectURL(new Blob(chunks, { type: 'image/png' }));
            const image = new Image();
            image.src = objectUrl;
            await image.decode();
            if (cancelled || gen !== renderGeneration || controller.signal.aborted)
                return;
            if (image.naturalWidth > 4096 || image.naturalHeight > 4096)
                throw new Error('compatibility dimensions');
            const ctx = h.canvas.getContext('2d');
            ctx.clearRect(0, 0, h.canvas.width, h.canvas.height);
            ctx.drawImage(image, 0, 0, h.canvas.width, h.canvas.height);
            h.el.dataset.compatibility = 'true';
            compatibilityUsed = true;
            if (preferOriginalFonts) {
                h.el.dataset.fontMode = 'original';
                originalFontsUsed = true;
            }
            setMeta(numPages + ' ' + t('页'));
        }
        finally {
            clearTimeout(timer);
            abort.signal.removeEventListener('abort', stop);
            if (objectUrl)
                URL.revokeObjectURL(objectUrl);
            if (h.compatAbort === controller)
                h.compatAbort = null;
        }
    }
    // Keep synchronous allocation/render errors inside the same lifecycle as asynchronous rendering.
    async function renderPage(h, gen) {
        if (gen !== renderGeneration || cancelled)
            return;
        let task = null, timer = 0;
        const renderScale = scale;
        try {
            const p = await getPage(h.page);
            if (gen !== renderGeneration || cancelled || h.renderedScale === scale)
                return;
            cancelHolderRender(h);
            const metrics = h.metrics, c = h.canvas;
            // Reset both dimensions first: the previous height must not multiply a new width.
            c.width = c.height = 0;
            c.width = metrics.width;
            c.height = metrics.height;
            c.style.width = metrics.cssWidth + 'px';
            c.style.height = metrics.cssHeight + 'px';
            if (preferOriginalFonts) {
                h.renderedScale = renderScale;
                try {
                    await compatibilityPage(h, gen);
                    return;
                }
                catch (e) {
                    if (cancelled || gen !== renderGeneration)
                        return;
                    preferOriginalFonts = false;
                    fontLookupFailed = true;
                }
            }
            const context = c.getContext('2d');
            if (!context)
                throw new Error('canvas unavailable');
            const ratio = metrics.outputScale;
            task = p.render({ canvasContext: context, viewport: metrics.viewport, transform: [ratio, 0, 0, ratio, 0, 0] });
            h.renderTask = task;
            h.renderedScale = renderScale;
            const timeout = new Promise((_, rej) => {
                timer = setTimeout(() => { try {
                    task.cancel();
                }
                catch (e) { } rej(new Error('render-timeout')); }, 20000);
            });
            try {
                await Promise.race([task.promise, timeout]);
            }
            catch (e) {
                if (cancelled || gen !== renderGeneration || e?.name === 'RenderingCancelledException')
                    throw e;
                clearTimeout(timer);
                await compatibilityPage(h, gen);
                return;
            }
            clearTimeout(timer);
            if (!cancelled && gen === renderGeneration && blankCanvas(c) && (await p.getOperatorList()).fnArray.length)
                await compatibilityPage(h, gen);
        }
        catch (e) {
            if (cancelled || gen !== renderGeneration)
                return;
            if ((e && e.name === 'RenderingCancelledException') || (e && e.message === 'render-timeout')) {
                if (h.renderTask === task && h.renderedScale === renderScale)
                    h.renderedScale = 0;
            }
            else {
                failPage(t('PDF 页面渲染失败，请下载原文件查看。'));
            }
        }
        finally {
            clearTimeout(timer);
            if (h.renderTask === task)
                h.renderTask = null;
        }
    }
    async function renderVisible() {
        const gen = renderGeneration;
        for (let i = 1; i <= numPages; i++) {
            if (gen !== renderGeneration || cancelled)
                return; // 代次过期/已拆构：立即退出，不再渲染旧比例
            const h = holders[i];
            if (!h.visible || h.renderedScale === scale)
                continue;
            await renderPage(h, gen);
        }
    }
    let scrollTimer = 0, _gotoLock = false, gotoGeneration = 0;
    scroll.onscroll = () => { if (_gotoLock)
        return; clearTimeout(scrollTimer); scrollTimer = setTimeout(updateCurrentPage, 120); };
    function updateCurrentPage() {
        const top = scroll.scrollTop;
        let best = 1, dist = Infinity;
        for (let i = 1; i <= numPages; i++) {
            const d = Math.abs(holders[i].el.offsetTop - top);
            if (d < dist) {
                dist = d;
                best = i;
            }
        }
        pageInput.value = best;
        if (sheetSelect)
            sheetSelect.value = String(best);
    }
    async function gotoPage(i) {
        const request = ++gotoGeneration;
        i = Math.max(1, Math.min(numPages, i | 0));
        if (sheetSelect) {
            try {
                const page = await getPage(i);
                if (cancelled || request !== gotoGeneration)
                    return;
                baseWidth = pdfPageMetrics(page, 1, 1).baseWidth;
                scale = fitWidthScale();
                await layoutPages();
            }
            catch (e) {
                if (!cancelled)
                    failPage(t('PDF 页面尺寸无效，无法预览；请下载原文件查看。'));
                return;
            }
        }
        if (cancelled || request !== gotoGeneration)
            return;
        _gotoLock = true;
        clearTimeout(scrollTimer);
        scroll.scrollTop = holders[i].el.offsetTop;
        pageInput.value = i;
        if (sheetSelect)
            sheetSelect.value = String(i);
        setTimeout(() => { _gotoLock = false; }, 200);
    }
    if (sheetSelect)
        sheetSelect.onchange = () => gotoPage(Number(sheetSelect.value));
    btnPrev.onclick = () => gotoPage((parseInt(pageInput.value, 10) || 1) - 1);
    btnNext.onclick = () => gotoPage((parseInt(pageInput.value, 10) || 1) + 1);
    pageInput.onchange = () => gotoPage(parseInt(pageInput.value, 10) || 1);
    btnZoomIn.onclick = () => { scale = Math.min(3, scale * 1.2); layoutPages(); };
    btnZoomOut.onclick = () => { scale = Math.max(Math.min(0.4, fitWidthScale() / 16), scale / 1.2); layoutPages(); };
    btnFit.onclick = () => { scale = fitWidthScale(); layoutPages(); };
}
/* ── DXF 矢量渲染器：dxf-parser + SVG 离线渲染 ── */
function isDwgPath(path) { return /\.dwg$/i.test(effectiveFileTypePath(path)); }
function isDxfPath(path) { return /\.dxf$/i.test(effectiveFileTypePath(path)); }
function isCadDrawingPath(path) { return isDxfPath(path) || isDwgPath(path); }
function isPresentationPath(path) { return /\.(pptx?|odp)$/i.test(effectiveFileTypePath(path)); }
function isDocxPath(path) { return /\.(docx?|odt)$/i.test(effectiveFileTypePath(path)); }
/* XLSX 查看和单元格修改走服务端 openpyxl：仅传可见页，保留原工作簿。 */
function csvColumnLabel(index) {
    let label = '';
    for (let n = index + 1; n > 0; n = Math.floor((n - 1) / 26))
        label = String.fromCharCode(65 + (n - 1) % 26) + label;
    return label;
}
function setupDelimitedPreview(host, editor, filePath) {
    host.replaceChildren();
    if (editor.value.length > 2 * 1024 * 1024) {
        host.append(el('p', 'muted', t('文件较大，请切换原文编辑，避免表格渲染阻塞页面。')));
        return;
    }
    let data;
    try {
        data = AideDelimitedText.parse(editor.value, /\.tsv$/i.test(effectiveFileTypePath(filePath)) ? '\t' : undefined);
    }
    catch (error) {
        host.append(el('p', 'muted', t(error.message)));
        return;
    }
    const wrap = el('div', 'xlsx-viewer csv-viewer');
    const columns = data.rows.reduce((max, row) => Math.max(max, row.length), 0);
    const hint = el('p', 'muted', t('{0} 行 · {1} 列', data.rows.length, columns));
    wrap.append(hint);
    if (data.rows.length > 500 || columns > 100)
        wrap.append(el('p', 'muted', t('表格只显示前 500 行、100 列；保存保留全部数据，完整内容可切换原文编辑。')));
    const grid = el('div', 'xlsx-grid'), table = el('table', 'xlsx-table csv-table'), head = el('thead'), header = el('tr');
    header.append(el('th', '', '#'));
    for (let c = 0; c < Math.min(columns, 100); c++)
        header.append(el('th', '', csvColumnLabel(c)));
    head.append(header);
    table.append(head);
    const body = el('tbody');
    data.rows.slice(0, 500).forEach((values, r) => {
        const row = el('tr');
        row.append(el('th', '', String(r + 1)));
        for (let c = 0; c < Math.min(columns, 100); c++) {
            const cell = el('td');
            if (editor.readOnly)
                cell.textContent = values[c] ?? '';
            else {
                const input = el('textarea', 'csv-cell');
                input.value = values[c] ?? '';
                input.rows = Math.min(6, input.value.split('\n').length);
                input.setAttribute('aria-label', t('第 {0} 行，第 {1} 列', r + 1, c + 1));
                input.oninput = () => { while (values.length <= c)
                    values.push(''); values[c] = input.value; editor.value = AideDelimitedText.stringify(data); editor.dispatchEvent(new Event('input', { bubbles: true })); };
                cell.append(input);
            }
            row.append(cell);
        }
        body.append(row);
    });
    table.append(body);
    grid.append(table);
    wrap.append(grid);
    host.append(wrap);
}
function setupDocxPreview(container, filePath, root, source, viewerSpec) {
    return setupOfficeNativePreview(container, filePath, root, source, viewerSpec);
}
function setupOfficePreview(container, filePath, root, source, viewerSpec) {
    return setupOfficeNativePreview(container, filePath, root, source, viewerSpec);
}
function setupXlsxPreview(container, filePath, root, source, viewerSpec) {
    return setupOfficeNativePreview(container, filePath, root, source, viewerSpec);
}
async function setupOfficeNativePreview(container, filePath, root, source, viewerSpec) {
    const typePath = viewerSpec?.format || effectiveFileTypePath(filePath);
    const workbook = /\.xlsx$/i.test(typePath);
    const word = /\.docx$/i.test(typePath);
    const hasSecondaryMode = workbook || word;
    container.replaceChildren();
    const wrap = el('div', 'office-viewer'), bar = el('div', 'office-view-modes');
    const layout = el('button', 'quiet quiet-sm', t('版式预览')), cells = el('button', 'quiet quiet-sm', word ? t('正文与批注') : t('单元格'));
    const pageHost = el('div', 'office-page-host'), cellHost = el('div', 'office-cell-host hidden');
    if (hasSecondaryMode) {
        bar.append(layout, cells);
        wrap.append(bar);
    }
    wrap.append(pageHost, cellHost);
    container.append(wrap);
    let disposed = false, generation = 0, gridStarted = false, layoutDirty = true, controller = null;
    const stopPages = () => { controller?.abort(); teardownViewer(pageHost); pageHost.replaceChildren(); };
    bindViewerTeardown(container, () => { disposed = true; generation++; stopPages(); teardownViewer(cellHost); });
    function layoutFailure(message, requestGeneration) {
        if (disposed || requestGeneration !== generation)
            return;
        layoutDirty = true;
        stopPages();
        const retry = el('button', 'quiet quiet-sm', t('重试'));
        retry.onclick = showLayout;
        pageHost.append(el('p', 'office-preview-error', message), retry);
    }
    async function showLayout() {
        pageHost.classList.remove('hidden');
        cellHost.classList.add('hidden');
        layout.setAttribute('aria-pressed', 'true');
        cells.setAttribute('aria-pressed', 'false');
        if (!layoutDirty && pageHost.childNodes.length)
            return;
        stopPages();
        layoutDirty = false;
        const gen = ++generation;
        controller = new AbortController();
        pageHost.append(el('p', 'muted', t('正在生成预览…')));
        const url = new URL(fileRawUrl(filePath, root, source, viewerSpec), location.href);
        url.pathname = '/api/office/preview';
        url.searchParams.set('format', 'meta');
        if (viewerSpec?.format)
            url.searchParams.set('officeFormat', viewerSpec.format);
        const token = url.searchParams.get('access_token');
        url.searchParams.delete('access_token');
        const httpHeaders = token ? { Authorization: 'Bearer ' + token } : undefined;
        try {
            const response = await fetch(url, { signal: controller.signal, headers: httpHeaders });
            if (!response.ok) {
                let message = 'HTTP ' + response.status;
                try {
                    message = (await response.json()).error || message;
                }
                catch { }
                throw Error(message);
            }
            const bytes = await window.AidePreviewSafety.readBytes(response, 64 * 1024), meta = JSON.parse(new TextDecoder().decode(bytes));
            if (disposed || gen !== generation)
                return;
            const version = response.headers.get('X-Aide-Office-Version');
            if (version)
                url.searchParams.set('version', version);
            url.searchParams.set('format', 'pdf');
            await setupPdfPreview(pageHost, filePath, root, source, viewerSpec, {
                rawUrl: url.href, sheets: meta.sheets, office: true, httpHeaders,
                onFailure: (message) => layoutFailure(message, gen),
            });
        }
        catch (error) {
            if (disposed || gen !== generation || error.name === 'AbortError')
                return;
            layoutFailure(error.message, gen);
        }
    }
    layout.onclick = showLayout;
    cells.onclick = () => {
        generation++;
        stopPages();
        layoutDirty = true;
        pageHost.classList.add('hidden');
        cellHost.classList.remove('hidden');
        layout.setAttribute('aria-pressed', 'false');
        cells.setAttribute('aria-pressed', 'true');
        if (!gridStarted) {
            gridStarted = true;
            if (word)
                setupDocxNativePreview(cellHost, filePath, root, source, viewerSpec);
            else
                setupXlsxGrid(cellHost, filePath, root, source, viewerSpec, () => { layoutDirty = true; });
        }
    };
    await showLayout();
}
async function setupXlsxGrid(container, filePath, root, source, viewerSpec, onSave) {
    container.replaceChildren();
    const wrap = el('div', 'xlsx-viewer');
    const toolbar = el('div', 'xlsx-toolbar');
    const sheetSelect = document.createElement('select');
    sheetSelect.setAttribute('aria-label', t('工作表'));
    const previous = el('button', 'quiet quiet-sm', '←');
    const next = el('button', 'quiet quiet-sm', '→');
    const previousCol = el('button', 'quiet quiet-sm', '⇤');
    previousCol.title = t('前 26 列');
    const nextCol = el('button', 'quiet quiet-sm', '⇥');
    nextCol.title = t('后 26 列');
    const position = el('span', 'xlsx-position', '');
    const save = el('button', 'primary primary-sm', t('保存文件'));
    const grid = el('div', 'xlsx-grid');
    toolbar.append(sheetSelect, previous, next, previousCol, nextCol, position, save);
    wrap.append(toolbar, grid);
    container.append(wrap);
    let disposed = false, requestGeneration = 0;
    const controller = new AbortController();
    bindViewerTeardown(container, () => { disposed = true; requestGeneration++; controller.abort(); });
    let current = null, startRow = 1, startCol = 1, changes = new Map(), saveHash = '';
    async function load(sheet) {
        const gen = ++requestGeneration;
        try {
            const query = new URLSearchParams({ path: filePath, root: root || 'workspace', row: String(startRow), col: String(startCol) });
            if (source)
                query.set('source', source);
            const knowledgeReadOnly = addKnowledgeViewerIdentity(query, viewerSpec);
            if (knowledgeReadOnly) {
                query.set('root', root || 'workspace');
                if (viewerSpec.format === '.xlsx')
                    query.set('knowledgeFormat', '.xlsx');
            }
            if (sheet)
                query.set('sheet', sheet);
            const result = await api('/office/xlsx?' + query.toString(), { signal: controller.signal });
            if (disposed || gen !== requestGeneration)
                return;
            current = result;
            if (!saveHash)
                saveHash = current.hash;
            if (!sheetSelect.options.length)
                current.sheets.forEach((name) => { const opt = document.createElement('option'); opt.value = name; opt.textContent = name; sheetSelect.append(opt); });
            sheetSelect.value = current.sheet;
            position.textContent = `${startRow}–${Math.min(startRow + 99, current.maxRow)} / ${current.maxRow} · ${startCol}–${Math.min(startCol + 25, current.maxCol)} / ${current.maxCol}`;
            const readOnly = viewerSpec?.readOnly === true || knowledgeReadOnly || !!current.readOnly || isBackupPath(filePath);
            if (knowledgeReadOnly)
                current.readOnly = true;
            save.disabled = readOnly || !changes.size;
            save.classList.toggle('hidden', readOnly);
            previous.disabled = startRow <= 1;
            next.disabled = startRow + 100 > current.maxRow;
            previousCol.disabled = startCol <= 1;
            nextCol.disabled = startCol + 26 > current.maxCol;
            const table = el('table', 'xlsx-table');
            const header = document.createElement('tr');
            header.append(el('th', '', '#'));
            const count = Math.min(26, Math.max(1, current.maxCol - startCol + 1));
            const firstRow = current.rows[0] || [];
            for (let i = 0; i < count; i++)
                header.append(el('th', '', (firstRow[i]?.ref || '').replace(/[0-9]+$/, '')));
            table.append(header);
            for (const row of current.rows) {
                const tr = document.createElement('tr');
                const rowNum = row.length ? Number((row[0].ref.match(/[0-9]+$/) || [])[0]) : 0;
                tr.append(el('th', '', String(rowNum)));
                for (const cell of row) {
                    const td = document.createElement('td');
                    const input = document.createElement('textarea');
                    input.rows = 1;
                    const key = current.sheet + '!' + cell.ref;
                    input.value = changes.has(key) ? changes.get(key).display : String(cell.value ?? '');
                    input.title = cell.ref;
                    input.setAttribute('aria-label', cell.ref);
                    input.readOnly = readOnly;
                    input.rows = Math.min(12, Math.max(1, input.value.split('\n').length));
                    input.addEventListener('input', () => {
                        input.rows = Math.min(12, Math.max(1, input.value.split('\n').length));
                        changes.set(key, { sheet: current.sheet, ref: cell.ref, display: input.value });
                        save.disabled = false;
                    });
                    td.append(input);
                    tr.append(td);
                }
                table.append(tr);
            }
            grid.replaceChildren(table);
        }
        catch (err) {
            if (!disposed && gen === requestGeneration)
                grid.textContent = err.message || String(err);
        }
    }
    sheetSelect.onchange = () => { startRow = 1; startCol = 1; load(sheetSelect.value); };
    previous.onclick = () => { startRow = Math.max(1, startRow - 100); load(sheetSelect.value); };
    next.onclick = () => { startRow += 100; load(sheetSelect.value); };
    previousCol.onclick = () => { startCol = Math.max(1, startCol - 26); load(sheetSelect.value); };
    nextCol.onclick = () => { startCol += 26; load(sheetSelect.value); };
    save.onclick = async () => {
        if (!current || current.readOnly || isBackupPath(filePath) || !changes.size)
            return;
        const parsed = [...changes.values()].map((c) => {
            const s = c.display;
            const value = s === '' ? null : (/^-?(?:0|[1-9]\d*)(?:\.\d+)?$/.test(s) && Number.isFinite(Number(s)) ? Number(s) : s);
            return { sheet: c.sheet, ref: c.ref, value };
        });
        try {
            save.disabled = true;
            const result = await api('/office/xlsx', { method: 'PUT', body: JSON.stringify({ path: filePath, source, hash: saveHash, workspaceId: current.workspaceId, changes: parsed }) });
            saveHash = result.hash;
            changes = new Map();
            onSave?.();
            toast(t('✓ 已保存'));
            await load(sheetSelect.value);
        }
        catch (err) {
            toast(err.message || String(err));
            save.disabled = false;
        }
    };
    await load('');
}
function isDocPath(path) { return /\.doc$/i.test(effectiveFileTypePath(path)); }
function codeLang(path) {
    var basename = String(path || '').split(/[\\/]/).pop().toLowerCase();
    if (basename === 'cmakelists.txt' || /\.cmake(?:\.|$)/i.test(basename))
        return 'cmake';
    var ext = AideFileTypes.extension(path);
    var map = {
        // Python
        py: 'python', pyw: 'python', py3: 'python', pyx: 'python',
        // Go
        go: 'go',
        // JavaScript / TypeScript
        js: 'javascript', mjs: 'javascript', cjs: 'javascript', jsx: 'javascript',
        ts: 'typescript', tsx: 'typescript',
        // JSON
        json: 'json', jsonc: 'json',
        // Shell
        sh: 'bash', bash: 'bash', zsh: 'bash', fish: 'bash',
        // YAML / TOML / INI
        yaml: 'yaml', yml: 'yaml', toml: 'ini', ini: 'ini', cfg: 'ini', conf: 'ini',
        // SQL
        sql: 'sql', pgsql: 'sql', mysql: 'sql',
        // Markdown
        md: 'markdown', mkd: 'markdown', markdown: 'markdown',
        // C / C++
        c: 'c', h: 'c', cc: 'cpp', cpp: 'cpp', cxx: 'cpp', hpp: 'cpp', hh: 'cpp',
        // Java
        java: 'java',
        // Kotlin
        kt: 'kotlin', kts: 'kotlin',
        // Swift
        swift: 'swift',
        // Rust
        rs: 'rust',
        // Ruby
        rb: 'ruby', erb: 'ruby',
        // PHP
        php: 'php', phtml: 'php',
        // C#
        cs: 'csharp',
        // Scala
        scala: 'scala', sc: 'scala',
        // Lua
        lua: 'lua',
        // Dart
        dart: 'dart',
        // R
        r: 'r', R: 'r',
        // MATLAB
        m: 'matlab',
        // Haskell
        hs: 'haskell',
        // Clojure
        clj: 'clojure', cljs: 'clojurescript',
        // Elixir
        ex: 'elixir', exs: 'elixir',
        // Erlang
        erl: 'erlang', hrl: 'erlang',
        // F#
        fs: 'fsharp',
        // Groovy
        groovy: 'groovy', gvy: 'groovy',
        // Perl
        pl: 'perl', pm: 'perl',
        // Vue
        vue: 'xml',
        // HTML / XML
        html: 'xml', htm: 'xml', xml: 'xml', urdf: 'xml', svg: 'xml',
        // CSS / SCSS / Less
        css: 'css', scss: 'scss', less: 'less',
        // GraphQL
        gql: 'graphql', graphql: 'graphql',
        // Protocol Buffers
        proto: 'protobuf',
        // Dockerfile
        dockerfile: 'dockerfile',
        // Makefile
        makefile: 'makefile', mk: 'makefile',
        // Vim script
        vim: 'vim',
        // Nginx
        nginx: 'nginx',
        // Apache
        htaccess: 'apache',
    };
    return map[ext] || '';
}
function fileRenderEnabled(key) { return window.aideUI?.get(key) !== false; }
function setupCodeHighlight(textarea, lang) { window.AideTextEditor?.mount(textarea, lang); }
function teardownCodeHighlight(textarea) { window.AideTextEditor?.dispose(textarea); }
let _dxfParserPromise = null;
function ensureDxfParser() {
    if (_dxfParserPromise)
        return _dxfParserPromise;
    _dxfParserPromise = ensureVendorScript('/vendor/dxf-parser/dxf-parser.js', () => typeof DxfParser !== 'undefined');
    return _dxfParserPromise;
}
const DXF_SVG_NS = 'http://www.w3.org/2000/svg';
function dxfSvgEl(tag, attrs) {
    const e = document.createElementNS(DXF_SVG_NS, tag);
    if (attrs)
        for (const k in attrs)
            e.setAttribute(k, attrs[k]);
    return e;
}
function bindDxfViewport(svg, canvas, fitVb, btnZoomIn, btnZoomOut, btnFit) {
    let s = 1, cxv = fitVb.x + fitVb.w / 2, cyv = fitVb.y + fitVb.h / 2;
    const applyVb = () => {
        const w = fitVb.w / s, h = fitVb.h / s;
        svg.setAttribute('viewBox', (cxv - w / 2) + ' ' + (cyv - h / 2) + ' ' + w + ' ' + h);
    };
    const fit = () => { s = 1; cxv = fitVb.x + fitVb.w / 2; cyv = fitVb.y + fitVb.h / 2; applyVb(); };
    fit();
    btnZoomOut.disabled = btnZoomIn.disabled = btnFit.disabled = false;
    btnZoomIn.onclick = () => { s = Math.min(200, s * 1.3); applyVb(); };
    btnZoomOut.onclick = () => { s = Math.max(0.05, s / 1.3); applyVb(); };
    btnFit.onclick = fit;
    canvas.onwheel = (e) => { e.preventDefault(); const f = e.deltaY < 0 ? 1.15 : 1 / 1.15; s = Math.max(0.05, Math.min(200, s * f)); applyVb(); };
    let dragging = false, lastX = 0, lastY = 0;
    canvas.onpointerdown = (e) => { if (canvas.dataset?.cadTool && canvas.dataset.cadTool !== 'pan' && e.button === 0 && !e.altKey)
        return; if (e.button !== undefined && e.button !== 0 && e.button !== 1)
        return; e.preventDefault?.(); dragging = true; lastX = e.clientX; lastY = e.clientY; canvas.classList.add('grabbing'); };
    const onDxfMove = (e) => {
        if (!dragging)
            return;
        const dx = e.clientX - lastX, dy = e.clientY - lastY;
        lastX = e.clientX;
        lastY = e.clientY;
        const vbW = fitVb.w / s, vbH = fitVb.h / s;
        const cw = canvas.clientWidth || 1, ch = canvas.clientHeight || 1;
        cxv -= dx * vbW / cw;
        cyv -= dy * vbH / ch;
        applyVb();
    };
    const onDxfUp = () => { dragging = false; canvas.classList.remove('grabbing'); };
    window.addEventListener('pointermove', onDxfMove);
    window.addEventListener('pointerup', onDxfUp);
    canvas.classList.add('grab');
    return () => {
        window.removeEventListener('pointermove', onDxfMove);
        window.removeEventListener('pointerup', onDxfUp);
    };
}
// ACI colorIndex → CSS 颜色；7(白/黑 auto) 与 byLayer 回退到主题变量
function dxfEntityColor(ent, layers) {
    const ci = ent.colorIndex;
    if (ci != null && ci !== 0 && ci !== 256 && ci !== 7 && ent.color != null) {
        return '#' + (ent.color >>> 0).toString(16).padStart(6, '0');
    }
    if (ci === 7)
        return 'var(--dxf-fg)'; // auto 色：随主题明暗
    if (ent.layer && layers && layers[ent.layer] && layers[ent.layer].color != null) {
        const lc = layers[ent.layer].color;
        return '#' + (lc >>> 0).toString(16).padStart(6, '0');
    }
    return 'var(--dxf-fg)';
}
// 多边形顶点 bulge 弧段 → 插值点序列
function bulgePts(x1, y1, x2, y2, bulge) {
    if (!bulge || Math.abs(bulge) < 1e-9)
        return [[x1, y1], [x2, y2]];
    const dx = x2 - x1, dy = y2 - y1, chord = Math.hypot(dx, dy);
    if (chord < 1e-9)
        return [[x1, y1], [x2, y2]];
    const angle = 4 * Math.atan(Math.abs(bulge));
    const R = chord / (2 * Math.sin(angle / 2));
    const mx = (x1 + x2) / 2, my = (y1 + y2) / 2;
    const ux = -dy / chord, uy = dx / chord; // 弦的单位法向
    const side = bulge > 0 ? 1 : -1;
    const cd = R * Math.cos(angle / 2);
    const cx = mx - ux * cd * side, cy = my - uy * cd * side;
    const steps = Math.max(4, Math.min(48, Math.ceil(angle * 14)));
    const a0 = Math.atan2(y1 - cy, x1 - cx), a1 = Math.atan2(y2 - cy, x2 - cx);
    let da = a1 - a0;
    while (bulge > 0 && da < 0)
        da += 2 * Math.PI;
    while (bulge > 0 && da > 2 * Math.PI)
        da -= 2 * Math.PI;
    while (bulge < 0 && da > 0)
        da -= 2 * Math.PI;
    while (bulge < 0 && da < -2 * Math.PI)
        da += 2 * Math.PI;
    const pts = [];
    for (let i = 0; i <= steps; i++) {
        const a = a0 + da * i / steps;
        pts.push([cx + R * Math.cos(a), cy + R * Math.sin(a)]);
    }
    return pts;
}
async function setupDxfPreview(container, filePath, root, source, viewerSpec) {
    teardownViewer(container);
    let canceled = false;
    const controller = new AbortController();
    let releaseEvents = () => { };
    bindViewerTeardown(container, () => { canceled = true; controller.abort(); releaseEvents(); });
    container.innerHTML = '';
    const dwg = isDwgPath(filePath);
    const originalUrl = fileRawUrl(filePath, root, source, viewerSpec);
    const rawUrl = dwg ? originalUrl.replace('/api/file/raw?', '/api/file/dwg-preview?') + '&format=svg' : originalUrl;
    const viewer = el('div', 'dxf-viewer');
    const toolbar = el('div', 'dxf-toolbar');
    const info = el('span', 'dxf-info', filePath.split('/').pop());
    const meta = el('span', 'dxf-meta', dwg ? t('正在生成 DWG 预览…') : t('加载中…'));
    const btnZoomOut = el('button', 'dxf-ctrl', '－');
    const btnZoomIn = el('button', 'dxf-ctrl', '＋');
    const btnFit = el('button', 'dxf-ctrl', t('适应'));
    const btnClose = el('button', 'dxf-ctrl', '✕');
    btnZoomOut.title = t('缩小');
    btnZoomIn.title = t('放大');
    btnFit.title = t('适应窗口');
    btnClose.title = t('关闭预览');
    btnZoomOut.disabled = btnZoomIn.disabled = btnFit.disabled = true;
    toolbar.append(info, meta, btnZoomOut, btnZoomIn, btnFit, btnClose);
    const canvas = el('div', 'dxf-canvas');
    const download = el('a', 'dxf-download', t('下载原文件'));
    download.href = originalUrl;
    download.download = filePath.split('/').pop();
    toolbar.insertBefore(download, btnClose);
    viewer.append(toolbar);
    viewer.append(canvas);
    container.append(viewer);
    const close = () => {
        const dlg = container.closest('dialog');
        if (dlg)
            dlg.close();
        else if (document.body.classList.contains('file-view-mode'))
            history.back();
    };
    btnClose.onclick = close;
    let text, detailed = null;
    try {
        if (!dwg)
            await ensureDxfParser();
        if (canceled)
            return;
        const r = await fetch(rawUrl, { signal: controller.signal });
        if (!r.ok) {
            const error = await r.json().catch(() => ({}));
            throw new Error(t(error.error || ('HTTP ' + r.status)));
        }
        text = new TextDecoder().decode(await window.AidePreviewSafety.readBytes(r, dwg ? window.AidePreviewSafety.limits.dwgDxfBytes : window.AidePreviewSafety.limits.dxfBytes));
        if (canceled)
            return;
        if (dwg && r.headers.get('Content-Type')?.includes('application/json'))
            detailed = JSON.parse(text);
    }
    catch (e) {
        if (canceled)
            return;
        meta.textContent = t('加载失败');
        canvas.innerHTML = '';
        const error = el('div', 'dxf-error', t(dwg ? 'DWG 预览失败：' : 'DXF 加载失败：') + ' ' + e.message);
        const retry = el('button', 'dxf-ctrl', t('重试'));
        retry.onclick = () => setupDxfPreview(container, filePath, root, source, viewerSpec);
        error.append(document.createElement('br'), retry);
        canvas.append(error);
        return;
    }
    if (detailed) {
        let blobUrl = '';
        try {
            if (typeof detailed.svg !== 'string' || !detailed.svg.startsWith('<svg') || !detailed.svg.endsWith('</svg>') ||
                ![detailed.width, detailed.height].every((v) => Number.isFinite(v) && v > 0 && v <= 1e8) ||
                ![detailed.entities, detailed.skipped].every((v) => Number.isSafeInteger(v) && v >= 0 && v <= 50000))
                throw new Error(t('DWG 详细预览生成失败，请下载原文件用 CAD 核对。'));
            const svg = dxfSvgEl('svg', { class: 'dxf-svg', preserveAspectRatio: 'xMidYMid meet', role: 'img', 'aria-label': filePath.split('/').pop() });
            // An isolated SVG image cannot execute drawing-provided scripts or add DOM.
            const image = dxfSvgEl('image', { x: 0, y: 0, width: detailed.width, height: detailed.height });
            image.onerror = () => {
                if (canceled)
                    return;
                releaseEvents();
                meta.textContent = t('加载失败');
                canvas.replaceChildren(el('div', 'dxf-error', t('DWG 详细预览生成失败，请下载原文件用 CAD 核对。')));
            };
            svg.appendChild(image);
            canvas.appendChild(svg);
            const release = bindDxfViewport(svg, canvas, { x: 0, y: 0, w: detailed.width, h: detailed.height }, btnZoomIn, btnZoomOut, btnFit);
            // Generated SVG remains an isolated image; recolor its monochrome ink
            // when the effective theme/palette changes, preserving ACI color hues.
            const refreshTheme = () => {
                const fg = typeof getComputedStyle === 'function' ? getComputedStyle(canvas).color : '#202020';
                const next = URL.createObjectURL(new Blob([detailed.svg.replace(/#000000\b/gi, fg)], { type: 'image/svg+xml' }));
                image.setAttribute('href', next);
                if (blobUrl)
                    URL.revokeObjectURL(blobUrl);
                blobUrl = next;
            };
            refreshTheme();
            const themeObserver = typeof MutationObserver === 'function' ? new MutationObserver(refreshTheme) : null;
            themeObserver?.observe(document.documentElement, { attributes: true, attributeFilter: ['data-theme', 'data-palette'] });
            const releaseMeasure = window.AideCADMeasure && detailed.modelToSvg ? window.AideCADMeasure.mount({ svg, canvas, toolbar, modelToSvg: detailed.modelToSvg, units: detailed.units, snapPoints: detailed.snapPoints, t }) : () => { };
            releaseEvents = () => { release(); releaseMeasure(); themeObserver?.disconnect(); URL.revokeObjectURL(blobUrl); };
            meta.textContent = detailed.entities + ' ' + t('个实体') + (detailed.skipped ? ' · ' + t('未恢复 {0} 处内容', detailed.skipped) : '') + (detailed.degraded ? ' · ' + t('{0} 处仅显示轮廓', detailed.degraded) : '') + (detailed.warnings ? ' · ' + t('{0} 条绘制提示', detailed.warnings) : '');
            if (detailed.fontInfo) {
                meta.textContent += ' · ' + t('字体匹配 {0} / 替代 {1}', (detailed.fontInfo.originalFaces || 0) + (detailed.fontInfo.originalBigFonts || 0), (detailed.fontInfo.substitutedFaces || 0) + (detailed.fontInfo.substitutedBigFonts || 0));
                if (detailed.fontInfo.missingGlyphs)
                    meta.textContent += ' · ' + t('缺少 {0} 个字形', detailed.fontInfo.missingGlyphs);
            }
            meta.title = Object.entries(detailed.skippedTypes || {}).map(([type, count]) => type + ': ' + count).concat(Object.entries(detailed.degradedTypes || {}).map(([type, count]) => type + ': ' + t('{0} 处仅显示轮廓', count))).concat((detailed.fontInfo?.faces || []).map((f) => f.requested + ' → ' + f.family + (f.status === 'exact-file' || f.status === 'same-family' ? '' : ' (' + t('替代字体') + ')') + (f.bigfont ? '; ' + f.bigfont + (f.bigfontStatus === 'exact-file' ? '' : ' (' + t('替代字体') + ')') : ''))).join(', ');
        }
        catch (e) {
            if (blobUrl)
                URL.revokeObjectURL(blobUrl);
            meta.textContent = t('解析失败');
            canvas.replaceChildren(el('div', 'dxf-error', t(e.message)));
        }
        return;
    }
    await ensureDxfParser();
    if (canceled)
        return;
    let doc, budget;
    try {
        window.AidePreviewSafety.checkDxfText(text, dwg);
        doc = new DxfParser().parseSync(text);
        budget = window.AidePreviewSafety.createDxfBudget(doc);
    }
    catch (e) {
        meta.textContent = t('解析失败');
        canvas.innerHTML = '';
        canvas.append(el('div', 'dxf-error', t(dwg ? 'DWG 预览失败：' : 'DXF 解析失败：') + ' ' + t(e.message)));
        return;
    }
    const entities = (doc && doc.entities) || [];
    const blocks = (doc && doc.blocks) || {};
    const layers = (doc && doc.tables && doc.tables.layers) || {};
    if (!entities.length) {
        meta.textContent = t('无实体');
        canvas.innerHTML = '';
        canvas.append(el('div', 'dxf-error', t(dwg ? '该 DWG 没有可显示的二维实体，请下载原文件用 CAD 打开。' : '该 DXF 文件没有可显示的实体')));
        return;
    }
    // 包围盒（DXF Y-up 坐标）
    let unsupported = 0;
    const bb = { minX: Infinity, minY: Infinity, maxX: -Infinity, maxY: -Infinity };
    const grow = (x, y) => { budget.point(); if (!isFinite(x) || !isFinite(y))
        return; if (x < bb.minX)
        bb.minX = x; if (x > bb.maxX)
        bb.maxX = x; if (y < bb.minY)
        bb.minY = y; if (y > bb.maxY)
        bb.maxY = y; };
    const svgEl = (tag, attrs) => { budget.node(); return dxfSvgEl(tag, attrs); };
    const svg = svgEl('svg', { class: 'dxf-svg', preserveAspectRatio: 'xMidYMid meet' });
    const content = svgEl('g', { transform: 'scale(1,-1)' }); // DXF Y-up → SVG Y-down
    svg.appendChild(content);
    canvas.appendChild(svg);
    const snapPoints = [];
    const penWidth = 0.35; // 模型单位下的默认线宽
    function strokeAttrs(ent) {
        return { stroke: dxfEntityColor(ent, layers), 'stroke-width': penWidth, fill: 'none', 'stroke-linecap': 'round', 'stroke-linejoin': 'round' };
    }
    function renderEntity(ent, parent, xform) {
        budget.visit();
        const tx = (xform ? xform.dx : 0), ty = (xform ? xform.dy : 0);
        const sxp = (xform ? xform.sx : 1), syp = (xform ? xform.sy : 1);
        const rot = (xform ? (xform.rotDeg || 0) * Math.PI / 180 : 0);
        const xf = (x, y) => {
            if (!xform)
                return [x, y];
            const rx = x * sxp, ry = y * syp;
            return [tx + rx * Math.cos(rot) - ry * Math.sin(rot), ty + rx * Math.sin(rot) + ry * Math.cos(rot)];
        };
        const snapVertices = ent.type === 'LINE' ? (ent.vertices || []).slice(0, 2) :
            ['POLYLINE', 'LWPOLYLINE'].includes(ent.type) ? (ent.vertices || []) :
                ['CIRCLE', 'ARC'].includes(ent.type) && ent.center ? [ent.center] : [];
        for (const p of snapVertices) {
            if (snapPoints.length >= 25000)
                break;
            const point = xf(p.x, p.y);
            if (point.every((v) => Number.isFinite(v) && Math.abs(v) <= 1e12))
                snapPoints.push(point);
        }
        try {
            switch (ent.type) {
                case 'LINE': {
                    const v = ent.vertices || [];
                    if (v.length >= 2) {
                        const [x1, y1] = xf(v[0].x, v[0].y), [x2, y2] = xf(v[1].x, v[1].y);
                        parent.appendChild(svgEl('line', { ...strokeAttrs(ent), x1, y1, x2, y2 }));
                        grow(x1, y1);
                        grow(x2, y2);
                    }
                    break;
                }
                case 'POINT': {
                    const p = ent.position || {};
                    const [x, y] = xf(p.x || 0, p.y || 0);
                    parent.appendChild(svgEl('circle', { cx: x, cy: y, r: penWidth * 2, fill: dxfEntityColor(ent, layers), stroke: 'none' }));
                    grow(x, y);
                    break;
                }
                case 'CIRCLE': {
                    const c = ent.center || {};
                    const [cx, cy] = xf(c.x || 0, c.y || 0);
                    const r = (ent.radius || 0) * (Math.abs(sxp + syp) / 2 || 1);
                    parent.appendChild(svgEl('circle', { ...strokeAttrs(ent), cx, cy, r }));
                    grow(cx - r, cy - r);
                    grow(cx + r, cy + r);
                    break;
                }
                case 'ARC': {
                    const c = ent.center || {}, r = ent.radius || 0;
                    const a0 = ent.startAngle || 0, a1 = ent.endAngle || 0;
                    const sa = xf(c.x + r * Math.cos(a0), c.y + r * Math.sin(a0));
                    const ea = xf(c.x + r * Math.cos(a1), c.y + r * Math.sin(a1));
                    const large = (ent.angleLength || 0) > Math.PI ? 1 : 0;
                    parent.appendChild(svgEl('path', { ...strokeAttrs(ent), d: 'M ' + sa[0] + ' ' + sa[1] + ' A ' + r + ' ' + r + ' 0 ' + large + ' 0 ' + ea[0] + ' ' + ea[1] }));
                    const steps = 48;
                    for (let i = 0; i <= steps; i++) {
                        const a = a0 + (a1 - a0) * i / steps;
                        const pt = xf(c.x + r * Math.cos(a), c.y + r * Math.sin(a));
                        grow(pt[0], pt[1]);
                    }
                    break;
                }
                case 'ELLIPSE': {
                    const c = ent.center || {}, v = ent.majorAxisEndPoint || {};
                    const vmx = v.x || 0, vmy = v.y || 0;
                    const Ra = Math.hypot(vmx, vmy), Rb = Ra * (ent.axisRatio || 0);
                    const theta = Math.atan2(vmy, vmx);
                    const ux = Math.cos(theta), uy = Math.sin(theta);
                    const wx = -Math.sin(theta), wy = Math.cos(theta);
                    const t0 = ent.startAngle || 0, t1 = ent.endAngle || Math.PI * 2;
                    const steps = 80;
                    let d = '';
                    for (let i = 0; i <= steps; i++) {
                        const t = t0 + (t1 - t0) * i / steps;
                        const lx = Ra * Math.cos(t), ly = Rb * Math.sin(t);
                        const px = c.x + lx * ux + ly * wx, py = c.y + lx * uy + ly * wy;
                        const pt = xf(px, py);
                        d += (i === 0 ? 'M ' : ' L ') + pt[0] + ' ' + pt[1];
                        grow(pt[0], pt[1]);
                    }
                    parent.appendChild(svgEl('path', { ...strokeAttrs(ent), d }));
                    break;
                }
                case 'LWPOLYLINE':
                case 'POLYLINE': {
                    const verts = ent.vertices || [];
                    if (verts.length < 2)
                        break;
                    let d = '', started = false;
                    for (let i = 0; i < verts.length; i++) {
                        const a = verts[i], b = verts[(i + 1) % verts.length];
                        const bulge = a.bulge || 0;
                        const seg = bulgePts(a.x, a.y, b.x, b.y, bulge);
                        for (let j = 0; j < seg.length; j++) {
                            const pt = xf(seg[j][0], seg[j][1]);
                            d += (started ? ' L ' : 'M ') + pt[0] + ' ' + pt[1];
                            started = true;
                            grow(pt[0], pt[1]);
                        }
                        if (!ent.shape && i === verts.length - 1)
                            break;
                    }
                    if (ent.shape)
                        d += ' Z';
                    parent.appendChild(svgEl('path', { ...strokeAttrs(ent), d }));
                    break;
                }
                case 'SPLINE': {
                    const pts = ent.fitPoints && ent.fitPoints.length ? ent.fitPoints : (ent.controlPoints || []);
                    if (pts.length < 2)
                        break;
                    // Some DWG splines decode to finite but astronomically large fit
                    // points. Skip the whole curve before touching SVG or fit bounds.
                    if (pts.some((p) => xf(p.x ?? 0, p.y ?? 0).some((v) => !Number.isFinite(v) || Math.abs(v) > 1e12))) {
                        unsupported++;
                        break;
                    }
                    let d = '';
                    pts.forEach((p, i) => { const pt = xf(p.x || 0, p.y || 0); d += (i ? ' L ' : 'M ') + pt[0] + ' ' + pt[1]; grow(pt[0], pt[1]); });
                    if (ent.closed)
                        d += ' Z';
                    parent.appendChild(svgEl('path', { ...strokeAttrs(ent), d }));
                    break;
                }
                case 'TEXT':
                case 'MTEXT': {
                    const label = String(ent.text || '');
                    budget.text(label);
                    const p = ent.startPoint || ent.position || {};
                    const pt = xf(p.x || 0, p.y || 0);
                    const h = ent.textHeight || ent.height || 1;
                    const rot = ent.rotation || 0;
                    const g = svgEl('g', { transform: 'translate(' + pt[0] + ' ' + pt[1] + ') scale(1,-1)' });
                    const tx2 = svgEl('text', { 'font-size': h, fill: dxfEntityColor(ent, layers), 'text-anchor': 'start', 'dominant-baseline': 'alphabetic', 'font-family': 'var(--dxf-font, sans-serif)', transform: 'rotate(' + rot + ')' });
                    tx2.textContent = label;
                    g.appendChild(tx2);
                    parent.appendChild(g);
                    grow(pt[0] - h, pt[1] - h);
                    grow(pt[0] + h * label.length, pt[1] + h);
                    break;
                }
                case 'INSERT': {
                    const blk = blocks[ent.name];
                    if (!blk || !blk.entities)
                        break;
                    const p = ent.position || {};
                    const pt = xf(p.x || 0, p.y || 0);
                    budget.block(ent.name, () => {
                        const sub = svgEl('g', {});
                        parent.appendChild(sub);
                        blk.entities.forEach((e2) => renderEntity(e2, sub, { dx: pt[0], dy: pt[1], rotDeg: ent.rotation || 0, sx: ent.xScale || 1, sy: ent.yScale || 1 }));
                    });
                    break;
                }
                case 'DIMENSION': {
                    if (ent.block && blocks[ent.block] && blocks[ent.block].entities) {
                        const p = ent.anchorPoint || ent.middleOfText || {};
                        const pt = xf(p.x || 0, p.y || 0);
                        budget.block(ent.block, () => {
                            const sub = svgEl('g', {});
                            parent.appendChild(sub);
                            blocks[ent.block].entities.forEach((e2) => renderEntity(e2, sub, { dx: pt[0], dy: pt[1], rotDeg: 0, sx: 1, sy: 1 }));
                        });
                    }
                    break;
                }
                case 'SOLID': {
                    const pts = ent.points || [];
                    if (pts.length >= 3) {
                        let d = '';
                        pts.slice(0, 4).forEach((p, i) => { const pt = xf(p.x || 0, p.y || 0); d += (i ? ' L ' : 'M ') + pt[0] + ' ' + pt[1]; grow(pt[0], pt[1]); });
                        d += ' Z';
                        parent.appendChild(svgEl('path', { d, fill: dxfEntityColor(ent, layers), stroke: 'none', opacity: '0.6' }));
                    }
                    break;
                }
                default:
                    unsupported++;
                    break;
            }
        }
        catch (e) {
            if (window.AidePreviewSafety.isLimitError(e))
                throw e; /* 单实体格式异常不中断整图 */
        }
    }
    try {
        entities.forEach((ent) => renderEntity(ent, content, null));
    }
    catch (e) {
        meta.textContent = t('解析失败');
        canvas.innerHTML = '';
        canvas.append(el('div', 'dxf-error', t(dwg ? 'DWG 预览失败：' : 'DXF 解析失败：') + ' ' + t(e.message)));
        return;
    }
    if (!isFinite(bb.minX) || !isFinite(bb.minY)) {
        meta.textContent = t('无可显示内容');
        canvas.replaceChildren(el('div', 'dxf-error', t('没有可显示的二维几何，请下载原文件用 CAD 打开。')));
        return;
    }
    if (bb.minX === bb.maxX) {
        bb.minX -= 1;
        bb.maxX += 1;
    }
    if (bb.minY === bb.maxY) {
        bb.minY -= 1;
        bb.maxY += 1;
    }
    const pad = Math.max((bb.maxX - bb.minX), (bb.maxY - bb.minY)) * 0.05 || 1;
    bb.minX -= pad;
    bb.maxX += pad;
    bb.minY -= pad;
    bb.maxY += pad;
    // viewBox：DXF Y-up → SVG Y-down（y 取负）
    const fitVb = { x: bb.minX, y: -bb.maxY, w: bb.maxX - bb.minX, h: bb.maxY - bb.minY };
    const releaseViewport = bindDxfViewport(svg, canvas, fitVb, btnZoomIn, btnZoomOut, btnFit);
    const releaseMeasure = window.AideCADMeasure ? window.AideCADMeasure.mount({ svg, canvas, toolbar, modelToSvg: [1, 0, 0, -1, 0, 0], units: doc.header?.$INSUNITS || 0, snapPoints, t }) : () => { };
    releaseEvents = () => { releaseViewport(); releaseMeasure(); };
    meta.textContent = entities.length + ' ' + t('个实体') + (unsupported ? ' · ' + t('部分实体未显示') : '');
}
/* ── docx-preview 渲染器：保留标题/表格/图片/列表，支持批注 ── */
async function setupDocxNativePreview(container, filePath, root, source, viewerSpec) {
    teardownViewer(container);
    let canceled = false, releaseStyles = () => { };
    bindViewerTeardown(container, () => { canceled = true; releaseStyles(); });
    container.innerHTML = '';
    const loading = el('div', 'docx-loading', t('正在加载 Word 文档…'));
    loading.style.cssText = 'padding:40px;text-align:center;color:var(--text-dim)';
    container.append(loading);
    // .doc 旧格式提示
    if (isDocPath(filePath)) {
        loading.remove();
        container.innerHTML = '<div style="padding:40px;text-align:center;color:var(--warn);">' + t('旧版 .doc 格式不支持在线预览，建议在 Word/WPS 中另存为 .docx 后打开。') + '</div>';
        return;
    }
    const rawUrl = fileRawUrl(filePath, root, source, viewerSpec);
    const knowledgeReadOnly = viewerSpec?.readOnly === true && !!viewerSpec.origin;
    try {
        const libraries = Promise.all([
            ensureVendorScript('/vendor/jszip.min.js?v=67', () => !!window.JSZip),
            ensureVendorScript('/vendor/docx-preview/docx-preview.min.js?v=67', () => !!window.docx?.renderAsync),
        ]);
        const r = await fetch(rawUrl);
        if (!r.ok)
            throw new Error('HTTP ' + r.status);
        const buf = await window.AidePreviewSafety.readBytes(r, window.AidePreviewSafety.limits.docxBytes);
        await libraries;
        if (canceled)
            return;
        await window.AidePreviewSafety.checkDocx(buf, window.JSZip);
        if (canceled)
            return;
        const toolbar = el('div', 'docx-toolbar');
        const info = el('span', 'docx-info', filePath.split('/').pop());
        const btnToggleComments = el('button', 'docx-ctrl', t('批注'));
        btnToggleComments.title = t('切换批注面板');
        btnToggleComments.classList.toggle('hidden', knowledgeReadOnly || isBackupPath(filePath));
        const btnClose = el('button', 'docx-ctrl', '✕');
        toolbar.append(info, btnToggleComments, btnClose);
        const docxBody = el('div', 'docx-body');
        const commentPanel = el('div', 'docx-comment-panel hidden');
        commentPanel.innerHTML = '<div class="dcp-head"><strong>' + t('批注') + '</strong><button class="dcp-close quiet">×</button></div><div class="dcp-list"></div>';
        const wrap = el('div', 'docx-wrap');
        wrap.append(toolbar, docxBody);
        container.append(wrap, commentPanel);
        btnClose.onclick = () => { const dlg = container.closest('dialog'); if (dlg)
            dlg.close();
        else if (document.body.classList.contains('file-view-mode'))
            history.back(); };
        const docxStyles = document.createElement('div');
        await window.docx.renderAsync(buf, docxBody, docxStyles, {
            className: 'docx-rendered',
            inWrapper: true,
            ignoreWidth: false,
            ignoreHeight: false,
            experimental: true,
        });
        if (canceled)
            return;
        releaseStyles = window.AideDocxStyles.apply(docxBody, docxStyles);
        loading.remove();
        // Knowledge views pin source identity and remain read-only. The existing
        // comment editor uses mutable source paths, so keep it in ordinary views.
        if (knowledgeReadOnly)
            return;
        // ── 批注：跨节点 Range 定位 + 高亮 + 联动 ──
        await new Promise((r) => setTimeout(r, 300)); // 等 docx-preview DOM 稳定
        const listEl = commentPanel.querySelector('.dcp-list');
        let comments = [];
        let nativeVersion = null;
        // 文档内容哈希：与服务端 files.go hash() 口径一致（SHA-256(raw bytes) 小写 hex），
        // 用于批注锚点 stale 判定；非安全上下文（无 crypto.subtle）回落旧的占位值，不阻断功能。
        let docHash = btoa(String(buf.byteLength)).slice(0, 16);
        try {
            const dg = await crypto.subtle.digest('SHA-256', buf);
            docHash = [...new Uint8Array(dg)].map((b) => b.toString(16).padStart(2, '0')).join('');
        }
        catch (e) { /* 回落占位值 */ }
        // 在容器内跨节点查找 quote 第 N 次出现，返回 Range
        function findTextRange(container, quote, wantIndex) {
            if (!quote)
                return null;
            // 排除 STYLE/SCRIPT（docx-preview 注入的 <style> 文本含大量被折叠空白，不可作为正文锚点）
            const walker = document.createTreeWalker(container, NodeFilter.SHOW_TEXT, {
                acceptNode(node) {
                    const p = node.parentElement;
                    if (p && (p.tagName === 'STYLE' || p.tagName === 'SCRIPT'))
                        return NodeFilter.FILTER_REJECT;
                    return NodeFilter.FILTER_ACCEPT;
                }
            });
            // 边遍历边构建规范化文本 norm 与偏移 map，二者严格 1:1：
            // 连续空白折叠为一个空格（映射到该空白段首个字符），被折叠的后续空白不产生条目。
            // 这样在 norm 里 indexOf 后用同一下标取 map，Range 不会错位进 CSS 文本。
            let norm = '';
            const map = []; // norm char index → {node, off}
            let prevWS = false;
            while (walker.nextNode()) {
                const node = walker.currentNode;
                const t = node.textContent;
                for (let i = 0; i < t.length; i++) {
                    const ch = t[i];
                    if (/\s/.test(ch)) {
                        if (prevWS)
                            continue;
                        prevWS = true;
                        map.push({ node, off: i });
                        norm += ' ';
                    }
                    else {
                        prevWS = false;
                        map.push({ node, off: i });
                        norm += ch;
                    }
                }
            }
            const normQuote = quote.trim().replace(/\s+/g, ' ');
            let found = 0, pos = 0;
            while (true) {
                const idx = norm.indexOf(normQuote, pos);
                if (idx < 0)
                    break;
                if (found === wantIndex) {
                    const startMap = map[idx], endMap = map[idx + normQuote.length - 1];
                    if (startMap && endMap) {
                        const range = document.createRange();
                        range.setStart(startMap.node, startMap.off);
                        range.setEnd(endMap.node, endMap.off + 1);
                        return range;
                    }
                }
                found++;
                pos = idx + 1;
            }
            return null;
        }
        function clearHighlights() {
            docxBody.querySelectorAll('.comment-anchor-hl').forEach((el) => {
                const parent = el.parentNode;
                parent.replaceChild(document.createTextNode(el.textContent), el);
                parent.normalize();
            });
        }
        function highlightComment(c) {
            clearHighlights();
            const range = findTextRange(docxBody, c.anchorQuote, c.anchorIndex || 0);
            if (!range) {
                c.stale = true;
                return;
            }
            c.stale = false;
            try {
                const hl = document.createElement('mark');
                hl.className = 'comment-anchor-hl';
                range.surroundContents(hl);
            }
            catch (e) {
                // surroundContents fails when range spans multiple nodes; extract/insert
                try {
                    const frag = range.extractContents();
                    const hl = document.createElement('mark');
                    hl.className = 'comment-anchor-hl';
                    hl.appendChild(frag);
                    range.insertNode(hl);
                }
                catch (e2) { }
            }
        }
        async function loadComments() {
            try {
                const query = new URLSearchParams({ path: filePath });
                if (source)
                    query.set('source', source);
                nativeVersion = await api('/office/docx/comments?' + query.toString());
                comments = (nativeVersion.comments || []).map((c) => ({ ...c, native: true, stale: !c.anchorValid }));
            }
            catch (e) {
                nativeVersion = null;
                comments = [];
                toast(t('DOCX 批注加载失败：') + e.message);
            }
            try {
                // Older sidecar notes are retained and labelled; they are not in the download.
                const legacy = await api('/comments?path=' + encodeURIComponent(filePath));
                comments.push(...(legacy.comments || []).map((c) => ({ ...c, native: false })));
            }
            catch (e) { /* native comments remain available */ }
            renderComments();
            // 高亮所有批注锚点
            comments.forEach((c) => { if (c.status !== 'resolved')
                highlightComment(c); });
        }
        function renderComments() {
            listEl.innerHTML = '';
            if (!comments.length) {
                listEl.innerHTML = '<p class="muted" style="padding:12px">' + t('暂无批注') + '</p>';
                return;
            }
            const written = new Set(comments.filter((c) => c.native).map((c) => JSON.stringify([c.text, c.anchorQuote])));
            comments.forEach((c) => {
                const card = el('div', 'comment-card' + (c.status === 'resolved' ? ' resolved' : '') + (c.stale ? ' stale' : ''));
                card.innerHTML = '<div class="cc-text"></div><div class="cc-meta"></div><div class="cc-actions"></div>';
                card.querySelector('.cc-text').textContent = c.text;
                const alreadyWritten = written.has(JSON.stringify([c.text, c.anchorQuote]));
                card.querySelector('.cc-meta').textContent = (c.author ? c.author : '') + (c.native ? ' · DOCX' : ' · ' + t(alreadyWritten ? '旧批注：已写入文档' : '旧批注：未写入文件')) + (c.stale ? ' · ' + t('锚点可能失效') : '');
                if (!isBackupPath(filePath) && !c.native && !alreadyWritten && c.status !== 'resolved' && nativeVersion && !nativeVersion.readOnly) {
                    const migrate = el('button', 'docx-ctrl', t('写入 DOCX'));
                    migrate.onclick = async (event) => {
                        event.stopPropagation();
                        try {
                            const saved = await api('/office/docx/comments', { method: 'POST', body: JSON.stringify({ path: filePath, source, hash: nativeVersion.hash, workspaceId: nativeVersion.workspaceId, quote: c.anchorQuote, anchorIndex: c.anchorIndex || 0, text: c.text, author: c.author || 'aide' }) });
                            nativeVersion.hash = saved.hash;
                            toast(t('批注已写入 DOCX'));
                            await loadComments();
                        }
                        catch (e) {
                            toast(t('写入 DOCX 失败：') + e.message);
                        }
                    };
                    card.querySelector('.cc-actions').append(migrate);
                }
                // 点击批注 → 滚动到高亮
                card.style.cursor = 'pointer';
                card.onclick = () => {
                    highlightComment(c);
                    const hl = docxBody.querySelector('.comment-anchor-hl');
                    if (hl)
                        hl.scrollIntoView({ behavior: window.aideUI?.scrollBehavior?.() ?? 'instant', block: 'center' });
                };
                listEl.append(card);
            });
        }
        btnToggleComments.onclick = () => {
            commentPanel.classList.toggle('hidden');
            if (!commentPanel.classList.contains('hidden'))
                loadComments();
        };
        commentPanel.querySelector('.dcp-close').onclick = () => commentPanel.classList.add('hidden');
        // 文本选中 → 添加批注
        docxBody.addEventListener('mouseup', async () => {
            if (isBackupPath(filePath))
                return;
            const sel = window.getSelection();
            const text = sel.toString().trim();
            if (!text || text.length < 2)
                return;
            if (text.length > 4000) {
                toast(t('选中文本过长，请缩小范围'));
                return;
            }
            if (nativeVersion && nativeVersion.readOnly) {
                toast(t('该引用为只读，无法写入批注'));
                return;
            }
            const quote = text;
            // 计算 anchorIndex：选中片段是 quote 在规范化全文中的第几次出现（0 起始）。
            // 用覆盖 docxBody 起点到选区起点(anchorNode,anchorOffset) 的 Range 取前缀文本并做与
            // findTextRange 一致的空白规范化，统计 normQuote 在该前缀中的出现次数；选区起点处的
            // 本次出现不计入前缀，天然得到正确 0-based 序号（修复原 anchorIndex 自赋值 no-op 恒为 0）。
            const normQuote = quote.replace(/\s+/g, ' ');
            let anchorIndex = 0;
            try {
                const preRange = document.createRange();
                preRange.setStart(docxBody, 0);
                preRange.setEnd(sel.anchorNode, sel.anchorOffset);
                const prefix = preRange.toString().replace(/\s+/g, ' ');
                let pos = 0;
                while (true) {
                    const idx = prefix.indexOf(normQuote, pos);
                    if (idx < 0)
                        break;
                    anchorIndex++;
                    pos = idx + 1;
                }
            }
            catch (e) {
                anchorIndex = 0;
            }
            const comment = prompt(t('添加批注：') + quote.slice(0, 40) + '…', '');
            if (!comment) {
                sel.removeAllRanges();
                return;
            }
            try {
                if (!nativeVersion)
                    throw new Error(t('批注尚未加载'));
                const saved = await api('/office/docx/comments', { method: 'POST', body: JSON.stringify({ path: filePath, source, hash: nativeVersion.hash || docHash, workspaceId: nativeVersion.workspaceId, quote, anchorIndex, text: comment }) });
                nativeVersion.hash = saved.hash;
                toast(t('批注已添加'));
                await loadComments();
                // 高亮刚加的
                const last = comments[comments.length - 1];
                if (last)
                    highlightComment(last);
            }
            catch (e) {
                toast(e.message);
            }
            sel.removeAllRanges();
        });
        await loadComments();
    }
    catch (e) {
        loading.remove();
        container.innerHTML = '<div style="padding:40px;text-align:center;color:var(--warn);">' + t('Word 文档加载失败：') + escapeHtml(e.message) + '</div>';
    }
}
window.AideMarkdownCode?.install({ t, onError: () => toast(t('复制失败')) });
/* fixCjkEmphasis：修复 CommonMark 强调 flanking 规则在中文场景的痛点。
   当加粗/斜体内容以全角标点（如 ）。！？】》）结尾、闭合标记 ** / * 后又直接跟
   字母或汉字时，marked 会依据 flanking 规则判定该标记“不能闭合”，导致星号裸露
   （如「**安全（safe）**与」渲染成字面 **）。这里把阻碍闭合的前导标点临时替换成
   私用区占位符（非标点非空白），marked 即可正确配对；解析后再把占位符还原为原
   标点——最终文本不留任何占位/零宽字符。围栏代码块与行内代码不处理。 */
function fixCjkEmphasis(src) {
    const map = new Map();
    let ph = 0xE000;
    const take = (ch) => {
        for (const [k, v] of map)
            if (v === ch)
                return k;
        const k = String.fromCodePoint(ph++);
        map.set(k, ch);
        return k;
    };
    const lines = String(src || '').split('\n');
    let fence = null;
    for (let i = 0; i < lines.length; i++) {
        const line = lines[i];
        const fm = line.match(/^\s{0,3}(```|~~~)/);
        if (fm) {
            if (fence === null)
                fence = fm[1][0];
            else
                fence = null;
            continue;
        }
        if (fence !== null)
            continue;
        const segs = line.split('`');
        for (let j = 0; j < segs.length; j += 2) {
            segs[j] = segs[j].replace(/([^\P{P}*_])(\*\*|__|\*|_)(?=[\p{L}\p{N}])/gu, (m, p, d) => take(p) + d);
        }
        lines[i] = segs.join('`');
    }
    const text = lines.join('\n');
    const restore = (html) => { for (const [k, v] of map)
        html = html.split(k).join(v); return html; };
    return { text, restore };
}
function resolveMarkdownImagePath(basePath, imagePath) {
    const pathPart = String(imagePath).split(/[?#]/, 1)[0];
    let decoded = pathPart;
    try {
        decoded = decodeURIComponent(pathPart);
    }
    catch (_) { }
    const baseDir = String(basePath).includes('/') ? String(basePath).slice(0, String(basePath).lastIndexOf('/')) : '';
    const joined = decoded.startsWith('/') ? decoded : baseDir + '/' + decoded;
    const parts = [];
    for (const segment of joined.split('/')) {
        if (!segment || segment === '.')
            continue;
        if (segment === '..') {
            parts.pop();
            continue;
        }
        parts.push(segment);
    }
    return parts.join('/');
}
async function uploadMarkdownAsset(path, blob, spec) {
    const query = new URLSearchParams({ path });
    if (spec.source)
        query.set('source', spec.source);
    else if (spec.wsId)
        query.set('workspaceId', spec.wsId);
    const response = await fetch('/api/file/upload?' + query, { method: 'POST', headers: { Authorization: 'Bearer ' + state.token, 'Content-Type': blob.type || 'application/octet-stream' }, body: blob });
    const result = await response.json();
    if (!response.ok)
        throw new Error(result.error || t('请求失败'));
    return result;
}
function setupMarkdownMedia(editor, spec, currentSpec, edit) {
    window.AideMarkdownMedia?.dispose(editor);
    if (fileRenderEnabled('fileMarkdownMedia'))
        window.AideMarkdownMedia?.mount(editor, { spec, currentSpec, edit, t, error: toast, upload: uploadMarkdownAsset });
}
const MARKDOWN_LIVE_PREVIEW_LIMIT = 512 * 1024;
const markdownReviewVersions = new WeakMap();
function rememberMarkdownReviewVersion(spec, content, hash) {
    if (spec && isMarkdownPath(spec.path) && typeof content === 'string' && hash) {
        markdownReviewVersions.set(spec, { text: content.replace(/\r\n?/g, '\n'), hash });
    }
}
function deferLargeMarkdownPreview(host, text, render) {
    window.AideMarkdownOutline?.dispose(host);
    window.AideMarkdownReader?.dispose(host);
    host.classList.add('md-preview-deferred');
    host._markdownDeferredRender = render;
    const panel = el('section', 'md-preview-deferred-card');
    const title = el('strong', '', t('大型文档已暂停实时预览'));
    const detail = el('p', 'muted', t('文档约 {0} KiB。编辑保持响应；需要预览时可手动生成。', Math.ceil(text.length / 1024)));
    const button = el('button', 'primary primary-sm md-preview-deferred-load', t('生成预览'));
    button.type = 'button';
    panel.append(title, detail, button);
    host.replaceChildren(panel);
}
document.addEventListener('click', (event) => {
    const button = event.target.closest?.('.md-preview-deferred-load');
    if (!button)
        return;
    const host = button.closest('.md-preview-deferred'), render = host?._markdownDeferredRender;
    if (typeof render === 'function')
        render();
});
function setupMarkdownPreview(host, text, path, spec, allowLarge = false) {
    text = String(text || '');
    if (text.length > MARKDOWN_LIVE_PREVIEW_LIMIT && !allowLarge) {
        deferLargeMarkdownPreview(host, text, () => setupMarkdownPreview(host, text, path, spec, true));
        return;
    }
    window.AideMarkdownReader?.dispose(host);
    host.classList.remove('md-preview-deferred');
    host._markdownDeferredRender = null;
    host.innerHTML = renderMarkdown(text, false, path, spec);
    host._markdownSourceAnchors = text.length <= MARKDOWN_LIVE_PREVIEW_LIMIT ? markdownSourceAnchors(text, host) : [];
    const captured = { ...spec };
    host.querySelectorAll('a[href^="#"]').forEach((link) => {
        link.addEventListener('click', (event) => {
            event.preventDefault();
            let id;
            try {
                id = decodeURIComponent(link.getAttribute('href').slice(1));
            }
            catch {
                return;
            }
            const target = [...host.querySelectorAll('[id]')].find((node) => node.id === id);
            if (target)
                host.scrollTo({ top: target.getBoundingClientRect().top - host.getBoundingClientRect().top + host.scrollTop, behavior: window.aideUI?.scrollBehavior?.() ?? 'instant' });
        });
    });
    host.querySelectorAll('a[data-internal-link]').forEach((link) => {
        const href = link.dataset.internalLink;
        if (!href || /^(?:[a-z][a-z0-9+.-]*:|\/\/|#)/i.test(href))
            return;
        const resolved = resolveMarkdownImagePath(path, href);
        const target = { ...captured, path: resolved };
        delete target.format;
        link.href = location.pathname + '#file=' + encodeURIComponent(JSON.stringify(target));
        link.target = '_blank';
        link.rel = 'noopener';
    });
    host.querySelectorAll('img').forEach((img) => {
        const parsed = new URL(img.src, location.href), relative = parsed.searchParams.get('path');
        if (parsed.origin !== location.origin || parsed.pathname !== '/api/file/raw' || !relative || !/\.drawio\.svg$/i.test(relative))
            return;
        const editor = host.id === 'editor-preview' ? $('editor') : $('file-view-editor');
        if (editor.readOnly)
            return;
        const edit = async () => {
            const query = new URLSearchParams({ path: relative });
            if (captured.source)
                query.set('source', captured.source);
            else
                query.set('root', captured.root || 'workspace');
            const original = await api('/file?' + query);
            const svg = await window.AideMarkdownMedia.diagram(original.content, t);
            const content = await svg.text();
            await api('/file', { method: 'PUT', body: JSON.stringify({ path: relative, content, hash: original.hash, source: captured.source || '', workspaceId: original.workspaceId || captured.wsId || '' }) });
            captured.resourceRevision = invalidateMarkdownResources(spec);
            img.src = fileRawUrl(relative, captured.root, captured.source, captured);
            toast(t('draw.io 已保存'));
        };
        const wrap = el('figure', 'md-diagram');
        img.replaceWith(wrap);
        wrap.append(img);
        const button = el('button', 'quiet quiet-sm', t('编辑 draw.io 图'));
        button.type = 'button';
        let busy = false;
        const open = async () => { if (busy)
            return; busy = true; button.disabled = true; try {
            await edit();
        }
        catch (e) {
            toast(e.message);
        }
        finally {
            busy = false;
            button.disabled = false;
        } };
        button.onclick = open;
        img.ondblclick = open;
        wrap.append(button);
    });
    if (fileRenderEnabled('fileMarkdownOutline'))
        window.AideMarkdownOutline?.mount(host, { title: t('标题目录') });
    const inline = host.id === 'editor-preview';
    const scope = recoveryScope(), token = state.token;
    const review = spec && !spec.origin && isMarkdownPath(path) ? {
        spec, workspaceId: inline ? spec.wsId : fileView.wsId, api, t,
        version: () => {
            const saved = markdownReviewVersions.get(spec);
            return saved?.text === text ? saved.hash : '';
        },
        current: () => spec === (inline ? state.file : fileView.spec) && scope === recoveryScope() &&
            token === state.token && !lockScreen.locked && !$('login-dialog').open
    } : null;
    window.AideMarkdownReader?.mount(host, {
        zoom: t('缩放'), zoomOut: t('缩小'), zoomIn: t('放大'),
        actualSize: t('原始大小'), zoomImage: t('放大图片'),
        imagePreview: t('图片预览'), closePreview: t('关闭预览')
    }, review);
}
function decorateGeneratedMedia(body, viewerSpec) {
    const shown = new Set();
    body.querySelectorAll('a[href]').forEach((link) => {
        const path = link.getAttribute('href') || '';
        const match = path.match(/^generated\/(speech|video)\/qwen-[a-f0-9]+\.(mp3|wav|mp4)$/i);
        if (!match || (match[1] === 'video') !== (match[2] === 'mp4'))
            return;
        const url = fileRawUrl(path, viewerSpec?.root || 'workspace', viewerSpec?.source || '', viewerSpec);
        link.removeAttribute('data-internal-link');
        link.href = url;
        link.download = path.split('/').pop();
        if (shown.has(path))
            return;
        shown.add(path);
        const media = document.createElement(match[1] === 'video' ? 'video' : 'audio');
        media.className = 'generated-media';
        media.controls = true;
        media.preload = 'metadata';
        media.src = url;
        link.parentNode.insertBefore(media, link);
    });
}
// Recover a failed initial Markdown script without retaining a plain-text card forever.
const markdownRecovery = { pending: null, failed: false };
function markdownRendererReady() { return typeof window.marked?.parse === 'function'; }
function refreshRecoveredMarkdown() {
    clearStableMarkdownCache();
    state.liveStable = {};
    if (lockScreen.locked || !state.token)
        return;
    renderSession();
    // Read current editor values, never a captured file/session snapshot or a saved draft.
    for (const [editorId, previewId, panelId, spec] of [
        ['editor', 'editor-preview', 'editor-dialog', state.file],
        ['file-view-editor', 'file-view-preview', 'file-view', fileView.spec]
    ]) {
        const host = $(previewId), panel = $(panelId), editor = $(editorId);
        if (!spec || !host || !editor || !panel || host.classList.contains('hidden') ||
            (panelId === 'editor-dialog' ? !panel.open : panel.classList.contains('hidden')) ||
            !host.querySelector('.md-render-unavailable'))
            continue;
        const scroll = host.scrollTop;
        setupMarkdownPreview(host, editor.value, spec.path, spec);
        host.scrollTop = scroll;
    }
}
function updateMarkdownRecoveryHints() {
    document.querySelectorAll('.md-render-unavailable').forEach((host) => {
        const button = host.querySelector('.md-render-retry'), status = host.querySelector('.md-render-status');
        if (button)
            button.disabled = !!markdownRecovery.pending;
        if (status)
            status.textContent = t(markdownRecovery.pending ? '正在恢复排版…' : '暂以纯文本显示');
    });
}
function requestMarkdownRecovery(force = false) {
    if (markdownRendererReady())
        return Promise.resolve(true);
    if (markdownRecovery.pending)
        return markdownRecovery.pending;
    if (markdownRecovery.failed && !force)
        return Promise.resolve(false);
    // Queue the load after the current render; synchronous callers still receive readable text.
    const pending = Promise.resolve().then(() => ensureVendorScript('/vendor/marked.min.js?v=68', markdownRendererReady))
        .then(() => { markdownRecovery.failed = false; refreshRecoveredMarkdown(); return true; })
        .catch(() => { markdownRecovery.failed = true; return false; })
        .finally(() => { if (markdownRecovery.pending === pending)
        markdownRecovery.pending = null; updateMarkdownRecoveryHints(); });
    markdownRecovery.pending = pending;
    updateMarkdownRecoveryHints();
    return pending;
}
document.addEventListener('click', (event) => {
    const button = event.target.closest?.('.md-render-retry');
    if (!button || lockScreen.locked || !state.token)
        return;
    event.preventDefault();
    event.stopPropagation();
    if (markdownRendererReady()) {
        refreshRecoveredMarkdown();
        return;
    }
    requestMarkdownRecovery(true);
});
function renderMarkdown(src, live, basePath, viewerSpec) {
    if (window.marked && typeof window.marked.parse === 'function') {
        const fixed = fixCjkEmphasis(String(src || ''));
        const html = fixed.restore(window.marked.parse(fixed.text, { gfm: true, breaks: false }));
        const body = sanitizeHtml(html);
        // mermaid 流程图：把 ```mermaid 代码块替换成 <div class="mermaid"> 供后续渲染
        body.querySelectorAll('pre > code.language-mermaid').forEach((codeEl) => {
            const pre = codeEl.parentElement;
            const div = el('div', 'mermaid', codeEl.textContent);
            pre.replaceWith(div);
        });
        window.AideMarkdownCode?.decorate(body, { live, t });
        // 标记相对路径链接（事件委托在 timeline 上统一处理）
        body.querySelectorAll('a[href]').forEach((a) => {
            const href = a.getAttribute('href') || '';
            if (/^(https?:|mailto:|#|data:)/.test(href))
                return;
            a.dataset.internalLink = href;
        });
        decorateGeneratedMedia(body, viewerSpec);
        // 相对路径图片：改写为 /api/file/raw 原始字节端点（img 无法带 Authorization 头，用 access_token 查询参数）
        if (basePath || body.querySelector('img[src^="generated/images/"]')) {
            body.querySelectorAll('img[src]').forEach((img) => {
                const orig = img.getAttribute('src') || '';
                if (/^(https?:|data:|blob:|\/\/)/.test(orig))
                    return;
                if (orig.startsWith('generated/images/'))
                    img.classList.add('generated-image');
                const resolved = basePath ? resolveMarkdownImagePath(basePath, orig) : orig;
                img.src = fileRawUrl(resolved, viewerSpec?.root || 'workspace', viewerSpec?.source || '', viewerSpec);
                img.onerror = () => { img.style.opacity = '0.4'; img.title = t('图片加载失败: {0}', orig); };
            });
        }
        return body.innerHTML;
    }
    requestMarkdownRecovery();
    const status = t(markdownRecovery.pending ? '正在恢复排版…' : '暂以纯文本显示');
    return '<div class="md-render-unavailable"><p class="muted"><span class="md-render-status" role="status">' + escapeHtml(status) + '</span> <button type="button" class="quiet quiet-sm md-render-retry"' + (markdownRecovery.pending ? ' disabled' : '') + '>' + escapeHtml(t('重新排版')) + '</button></p><div class="md-code-copy-wrap"><pre>' + escapeHtml(String(src || '')) + '</pre></div></div>';
}
/* ── 单文件视图（新标签页）：路径 + 可编辑内容（保存带哈希校验）+ md 渲染预览 ── */
const fileView = { spec: null, hash: '' };
function setFileViewMode(mode, allowLargePreview = false) {
    window.AideMarkdownOutline?.dispose($('file-view-preview'));
    window.AideMarkdownReader?.dispose($('file-view-preview'));
    const preview = mode === 'preview';
    const split = !preview && (isMarkdownPath(fileView.spec?.path) || ['.md', '.markdown'].includes(fileView.spec?.format)) && window.aideUI?.get('fileMarkdownEditing') !== 'text';
    $('file-view').classList.toggle('md-split', split);
    $('file-view-scroll-lock').classList.toggle('hidden', !split);
    if (!split && splitScrollLock.fileView)
        setSplitScrollLock('fileView', false);
    else if (split)
        setSplitScrollLock('fileView', splitScrollLock.fileView);
    $('file-view').dataset.editMode = mode;
    $('file-view-editor').classList.toggle('hidden', preview);
    if ($('file-view-editor').parentNode.classList.contains('code-wrapper'))
        $('file-view-editor').parentNode.classList.toggle('hidden', preview);
    $('file-view-preview').classList.toggle('hidden', !preview && !split);
    $('fv-edit').classList.toggle('active', !preview);
    $('fv-preview').classList.toggle('active', preview);
    const urdf = isUrdfPath(fileView.spec?.path || '') || fileView.spec?.format === '.urdf';
    if (urdf)
        teardownViewer($('file-view-preview'));
    if (preview || split) {
        if (urdf)
            setupUrdfPreview($('file-view-preview'), fileView.spec.path, fileView.spec.root, fileView.spec.source || '', fileView.spec, $('file-view-editor').value);
        else if (isDelimitedPath(fileView.spec?.path || '') || ['.csv', '.tsv'].includes(fileView.spec?.format))
            setupDelimitedPreview($('file-view-preview'), $('file-view-editor'), isDelimitedPath(fileView.spec.path) ? fileView.spec.path : 'resource' + fileView.spec.format);
        else
            setupMarkdownPreview($('file-view-preview'), $('file-view-editor').value, fileView.spec?.path || '', fileView.spec, allowLargePreview);
        $('file-view-preview').scrollTop = 0;
        if (split && splitScrollLock.fileView)
            syncSplitScroll($('file-view-editor'), $('file-view-preview'), 'fileView');
    }
    if (!preview)
        fileViewAutoSave?.restoreView();
}
function fileViewRouteCurrent(spec, token, scope, epoch) {
    return fileView.spec === spec && state.token === token && recoveryScope() === scope && chatRecoveryEpoch === epoch && !lockScreen.locked;
}
async function openFileViewMode(forceNative = false) {
    let spec = null;
    spec = window.AideFileRoute?.read();
    if (!spec)
        return;
    const mapReturn = window.AideFileRoute?.returnToMap?.(), back = $('file-view-back');
    if (back) {
        const label = mapReturn ? '返回星图' : '← 返回工作台';
        back.href = mapReturn || '/';
        back.setAttribute('title', t(label));
        back.setAttribute('aria-label', t(label));
        back.setAttribute('data-i18n-title', label);
        back.setAttribute('data-i18n-aria-label', label);
    }
    window.AideFileRoute?.pin(spec);
    document.body.classList.add('file-view-mode');
    $('file-view').classList.remove('hidden');
    fileView.spec = spec;
    fileView.wsId = '';
    const openToken = state.token, openScope = recoveryScope(), openEpoch = chatRecoveryEpoch;
    if (!forceNative && globalThis.AidePluginFilePreview) {
        const current = () => fileViewRouteCurrent(spec, openToken, openScope, openEpoch);
        if (await globalThis.AidePluginFilePreview.open(spec, { ...pluginWorkbenchServices(), current, native: () => openFileViewMode(true) }))
            return;
        if (!current())
            return;
    }
    const fileName = String(spec.path).split(/[\\/]/).filter(Boolean).pop() || String(spec.path);
    document.title = fileName + ' · aide';
    $('file-view-path').textContent = (spec.source ? 'sources/' + spec.source : spec.root) + ' · ' + spec.path;
    if (/\.pp$/i.test(spec.path))
        await openProjectFileWorkbench(spec.path, spec.root, spec.source || '', () => fileViewRouteCurrent(spec, openToken, openScope, openEpoch));
    // Single URL resources retain their virtual path; the graph carries a bounded
    // format hint for choosing an existing viewer. Requests still use spec.path.
    const format = String(spec.format || '').toLowerCase();
    const viewerFormats = ['.pdf', '.doc', '.docx', '.xls', '.xlsx', '.odt', '.ods', '.odp', '.ppt', '.pptx', '.csv', '.tsv', '.md', '.markdown', '.txt', '.html', '.xml', '.png', '.jpg', '.jpeg', '.gif', '.webp', '.svg', '.bmp', '.ico', '.stl', '.step', '.stp', '.urdf', '.dxf', '.dwg', '.zip', '.drawio'];
    const typePath = spec.readOnly === true && spec.source && viewerFormats.includes(format) ? 'resource' + format : spec.path;
    const md = isMarkdownPath(typePath);
    $('file-view-export-pdf').classList.toggle('hidden', !md);
    $('file-view').classList.remove('md-split');
    const isDrawio = /\.drawio$/i.test(effectiveFileTypePath(typePath));
    const isImg = isImagePath(typePath);
    const isStl = isStlPath(typePath);
    const isStep = isStepPath(typePath);
    const isUrdf = isUrdfPath(typePath);
    const isPresentation = isPresentationPath(typePath);
    const isPdf = isPdfPath(typePath) || isPresentation;
    const isDxf = isCadDrawingPath(typePath);
    const isDocx = isDocxPath(typePath);
    const isXlsx = isXlsxPath(typePath);
    const isZip = isZipPath(typePath);
    // 只有二进制/画布查看器需要占满剩余空间并自行处理滚动；Markdown
    // 预览必须保留外层滚动容器，避免被沉浸式查看器样式锁死。
    $('file-view-preview').classList.toggle('file-view-immersive', isUrdf || isImg || isStl || isStep || isPdf || isDxf || isDocx || isXlsx || isDrawio);
    // 图片 / STL / PDF / DXF 走独立 raw 查看器，跳过只支持文本、会拒绝二进制的 /api/file
    let data;
    if (isImg || isStl || isStep || isPdf || isDxf || isDocx || isXlsx || isZip) {
        data = { content: '', hash: '', workspaceId: '', wsId: '' };
    }
    else {
        const query = new URLSearchParams({ path: spec.path });
        if (spec.source)
            query.set('source', spec.source);
        else
            query.set('root', spec.root || 'workspace');
        addKnowledgeViewerIdentity(query, spec);
        data = await api('/file?' + query.toString());
    }
    if (!fileViewRouteCurrent(spec, openToken, openScope, openEpoch))
        return;
    const visualPreview = isUrdf || isZip || isStl || isStep || isPdf || isDxf || isDocx || isXlsx || isImg || isDrawio;
    const locationRequested = !visualPreview && Number.isInteger(spec.line) && spec.line > 0;
    const locationMatches = !locationRequested || await window.AideFileRoute.matchesSourceLocation(spec, data);
    if (!fileViewRouteCurrent(spec, openToken, openScope, openEpoch))
        return;
    fileView.hash = data.hash;
    fileView.wsId = data.workspaceId || data.wsId || '';
    rememberMarkdownReviewVersion(spec, data.content, data.hash);
    $('file-view-mode-switch').classList.toggle('hidden', !md && !isUrdf && !isDelimitedPath(typePath));
    const readOnly = spec.readOnly === true || isBackupPath(spec.path) || (spec.root !== 'workspace' && !(spec.source && state.sources.find((x) => x.id === spec.source)?.rw === true));
    $('file-view-editor').value = data.content;
    $('file-view-editor').readOnly = readOnly;
    // #64: code syntax highlighting
    teardownCodeHighlight($('file-view-editor'));
    teardownViewer($('file-view-preview')); // file-view 页签切文件前回收上一个查看器
    var _fvcl = codeLang(typePath);
    setupCodeHighlight($('file-view-editor'), _fvcl);
    if ($('file-view-editor').parentNode.classList.contains('code-wrapper'))
        $('file-view-editor').parentNode.classList.toggle('hidden', visualPreview);
    // 图片 / STL / PDF 只读查看器禁用保存；drawio 可保存
    $("file-view-save").classList.toggle("hidden", isImg || isStl || isStep || isPdf || isDxf || isDocx || isXlsx || isZip);
    $("file-view-save").disabled = readOnly;
    $("file-view-ro-badge").classList.toggle("hidden", !(readOnly || isImg || isStl || isStep || isPdf || isPresentation || isDxf || isDocx || (isXlsx && !/\.xlsx$/i.test(typePath)) || isZip));
    if (isZip) {
        $('file-view-editor').classList.add('hidden');
        $('file-view-preview').classList.remove('hidden');
        setupZipPreview($('file-view-preview'), spec.path, spec.root, spec.source || '', spec);
    }
    else if (isUrdf) {
        setFileViewMode('preview');
    }
    else if (isStl) {
        $('file-view-editor').classList.add('hidden');
        $('file-view-preview').classList.remove('hidden');
        setupStlPreview($('file-view-preview'), spec.path, spec.root, spec.source || '', spec);
    }
    else if (isStep) {
        $('file-view-editor').classList.add('hidden');
        $('file-view-preview').classList.remove('hidden');
        setupStepPreview($('file-view-preview'), spec.path, spec.root, spec.source || '', spec);
    }
    else if (isPdf) {
        $('file-view-editor').classList.add('hidden');
        $('file-view-preview').classList.remove('hidden');
        (isPresentation ? setupOfficePreview : setupPdfPreview)($('file-view-preview'), spec.path, spec.root, spec.source || '', spec);
    }
    else if (isDxf) {
        $('file-view-editor').classList.add('hidden');
        $('file-view-preview').classList.remove('hidden');
        setupDxfPreview($('file-view-preview'), spec.path, spec.root, spec.source || '', spec);
    }
    else if (isDocx) {
        $('file-view-editor').classList.add('hidden');
        $('file-view-preview').classList.remove('hidden');
        setupDocxPreview($('file-view-preview'), spec.path, spec.root, spec.source || '', spec);
    }
    else if (isXlsx) {
        $('file-view-editor').classList.add('hidden');
        $('file-view-preview').classList.remove('hidden');
        setupXlsxPreview($('file-view-preview'), spec.path, spec.root, spec.source || '', spec);
    }
    else if (isImg) {
        $('file-view-editor').classList.add('hidden');
        $('file-view-preview').classList.remove('hidden');
        setupImagePreview($('file-view-preview'), spec.path, spec.root, spec.source || '', spec);
    }
    else if (isDrawio) {
        $('file-view-editor').classList.add('hidden');
        $('file-view-preview').classList.remove('hidden');
        setupDrawioFrame($('file-view-preview'), data.content, spec.readOnly === true && spec.origin ? null : (xml) => {
            $('file-view-editor').value = xml;
            $('file-view-save').click();
            toast(t('draw.io 已保存'));
        }, '_fileViewDrawioHandler');
    }
    else {
        setFileViewMode((md && fileRenderEnabled('fileMarkdownPreview')) || (isDelimitedPath(typePath) && fileRenderEnabled('fileCsvPreview')) ? 'preview' : 'edit');
    }
    if (locationRequested && !locationMatches)
        toast(spec.codeHash || spec.indexedTextHash ? t('源码已变更，请刷新星图后重新定位。') : t('位置证据缺失，请刷新星图后重新定位。'));
    if (!visualPreview && locationRequested && locationMatches) {
        setFileViewMode('edit');
        const editor = $('file-view-editor'), lines = editor.value.split('\n');
        const line = Math.min(spec.line, lines.length), end = Math.min(Number.isInteger(spec.endLine) ? Math.max(line, spec.endLine) : line, lines.length, line + 200);
        const start = lines.slice(0, line - 1).reduce((n, s) => n + s.length + 1, 0), finish = lines.slice(0, end).join('\n').length;
        editor.focus();
        editor.setSelectionRange(start, finish);
        editor.scrollTop = Math.max(0, (line - 3) * (parseFloat(getComputedStyle(editor).lineHeight) || 20));
        editor.dispatchEvent(new Event('scroll'));
        $('file-view-path').textContent += ' · L' + line + '–L' + end;
    }
    setupMarkdownMedia($('file-view-editor'), { ...spec, wsId: fileView.wsId }, () => ({ ...fileView.spec, wsId: fileView.wsId }), () => setFileViewMode('edit'));
    $('file-view-content').replaceChildren();
    fileViewAutoSave.activate();
    fileViewHistory.refresh();
}
let filePresentationPrefs = '';
window.aideUI?.subscribe(() => {
    const next = ['fileMarkdownOutline', 'fileMarkdownMedia'].map(fileRenderEnabled).join(':') + ':' + window.aideUI?.get('fileMarkdownEditing');
    if (filePresentationPrefs === next)
        return;
    const previous = filePresentationPrefs;
    filePresentationPrefs = next;
    if (!previous)
        return;
    for (const [editorId, previewId, spec, currentSpec, edit] of [
        ['editor', 'editor-preview', state.file, () => ({ ...state.file }), () => setEditorMode('edit')],
        ['file-view-editor', 'file-view-preview', fileView.spec, () => ({ ...fileView.spec, wsId: fileView.wsId }), () => setFileViewMode('edit')]
    ]) {
        if (!spec || !(isMarkdownPath(spec.path) || ['.md', '.markdown'].includes(spec.format)))
            continue;
        const panel = $(editorId === 'editor' ? 'editor-dialog' : 'file-view');
        if (panel.dataset.editMode === 'edit')
            edit();
        setupMarkdownMedia($(editorId), { ...spec, wsId: editorId === 'file-view-editor' ? fileView.wsId : spec.wsId }, currentSpec, edit);
        const host = $(previewId), scroll = host.scrollTop;
        if (!host.classList.contains('hidden')) {
            window.AideMarkdownOutline?.dispose(host);
            setupMarkdownPreview(host, $(editorId).value, spec.path, spec);
            host.scrollTop = scroll;
        }
    }
});
filePresentationPrefs = ['fileMarkdownOutline', 'fileMarkdownMedia'].map(fileRenderEnabled).join(':') + ':' + window.aideUI?.get('fileMarkdownEditing');
function bindMarkdownLivePreview(editorId, previewId, panelId, getSpec) {
    let timer = 0;
    const visible = (spec) => !!spec && (isMarkdownPath(spec.path) || ['.md', '.markdown'].includes(spec.format)) &&
        !lockScreen.locked && !$(previewId).classList.contains('hidden') &&
        (panelId === 'editor-dialog' ? $(panelId).open : !$(panelId).classList.contains('hidden'));
    const refresh = () => {
        clearTimeout(timer);
        const spec = getSpec();
        if (!visible(spec))
            return;
        const editor = $(editorId), host = $(previewId), text = editor.value;
        if (text.length > MARKDOWN_LIVE_PREVIEW_LIMIT) {
            const render = () => {
                const current = getSpec();
                if (current === spec && visible(current))
                    setupMarkdownPreview(host, editor.value, current.path, current, true);
            };
            if (!host.classList.contains('md-preview-deferred'))
                deferLargeMarkdownPreview(host, text, render);
            else
                host._markdownDeferredRender = render;
            return;
        }
        timer = setTimeout(() => {
            if (getSpec() !== spec || !visible(spec))
                return;
            const scroll = host.scrollTop;
            window.AideMarkdownOutline?.dispose(host);
            setupMarkdownPreview(host, $(editorId).value, spec.path, spec);
            host.scrollTop = scroll;
            syncSplitScroll($(editorId), host, editorId === 'editor' ? 'editor' : 'fileView');
        }, 250);
    };
    $(editorId).addEventListener('input', (event) => { if (!event.isComposing)
        refresh(); });
    $(editorId).addEventListener('compositionend', refresh);
}
for (const [editorId, previewId, panelId, getSpec] of [['editor', 'editor-preview', 'editor-dialog', () => state.file], ['file-view-editor', 'file-view-preview', 'file-view', () => fileView.spec]]) {
    bindMarkdownLivePreview(editorId, previewId, panelId, getSpec);
    const exportButton = $(editorId === 'editor' ? 'editor-export-pdf' : 'file-view-export-pdf');
    window.AideMarkdownExport.bind({ button: exportButton, t, error: (e) => toast(e.message), options: () => {
            const spec = getSpec();
            if (!spec)
                return null;
            const scope = recoveryScope(), token = state.token;
            const appearanceKey = JSON.stringify([scope, spec.root || 'workspace', spec.source || '', spec.path, spec.origin || '', spec.knowledgeWorkspace || '']);
            return { title: spec.path, appearanceKey, markdown: $(editorId).value, renderMarkdown: (markdown) => renderMarkdown(markdown, false, spec.path, spec), valid: () => getSpec() === spec && (panelId === 'editor-dialog' ? $(panelId).open : !$(panelId).classList.contains('hidden')) && !lockScreen.locked && !!token && token === state.token && scope === recoveryScope(),
                load: ensureVendorScript, resolve: (ref) => resolveMarkdownImagePath(spec.path, ref), fetchResource: (path, signal) => fetch(fileRawUrl(path, spec.root, spec.source, spec), { signal }),
                renderDiagrams: (host) => window.AideMarkdownDiagrams.render(host, { load: ensureVendorScript, dark: false, errorText: t('流程图渲染失败'), strict: true })
            };
        } });
    exportButton.title = t('导出当前内容；包含未保存的修改');
    if (panelId === 'editor-dialog')
        $(panelId).addEventListener('close', () => window.AideMarkdownExport.close());
}
$('fv-edit').onclick = () => setFileViewMode('edit');
$('fv-preview').onclick = () => setFileViewMode('preview', true);
function isDrawioPathForSave(path) { return /\.drawio$/i.test(path || ''); }
const editorHistory = window.AideMarkdownHistory.bind({ button: $('editor-history'), editor: $('editor'), getContext: () => state.file, api, t, error: (e) => toast(e.message), isDirty: () => editorAutoSave.dirty() || editorAutoSave.busy(), onRestored: (result) => { invalidateMarkdownResources(state.file, result.journal); state.file.hash = result.hash; state.file.content = result.content; rememberMarkdownReviewVersion(state.file, result.content, result.hash); $('editor').value = result.content; $('editor').dispatchEvent(new Event('input')); editorAutoSave.activate(); loadFiles().catch(() => { }); toast(t('✓ 历史版本已恢复')); } });
const fileViewHistory = window.AideMarkdownHistory.bind({ button: $('file-view-history'), editor: $('file-view-editor'), getContext: () => ({ ...fileView.spec, wsId: fileView.wsId }), api, t, error: (e) => toast(e.message), isDirty: () => fileViewAutoSave.dirty() || fileViewAutoSave.busy(), onRestored: (result) => { invalidateMarkdownResources(fileView.spec, result.journal); fileView.hash = result.hash; rememberMarkdownReviewVersion(fileView.spec, result.content, result.hash); $('file-view-editor').value = result.content; $('file-view-editor').dispatchEvent(new Event('input')); fileViewAutoSave.activate(); toast(t('✓ 历史版本已恢复')); } });
function bindFileAutoSave(editorId, buttonId, manualId, getContext, onSaved) {
    return window.AideFileAutoSave.bind({ editor: $(editorId), button: $(buttonId), manual: $(manualId), getContext, t, error: toast,
        blocked: () => lockScreen.locked || !state.token || $('login-dialog').open,
        viewVisible: () => $(editorId).getClientRects().length > 0,
        readLatest: async (spec) => { const q = new URLSearchParams({ path: spec.path, root: spec.root || 'workspace' }); if (spec.source)
            q.set('source', spec.source); if (spec.wsId)
            q.set('workspaceId', spec.wsId); return api('/file?' + q); },
        onConflict: (latest) => { if (editorId === 'editor')
            state.file.hash = latest.hash;
        else
            fileView.hash = latest.hash; },
        save: async (spec, content) => { const body = { path: spec.path, content, hash: spec.hash }; if (spec.source)
            body.source = spec.source; if (spec.wsId)
            body.workspaceId = spec.wsId; return api('/file', { method: 'PUT', body: JSON.stringify(body) }); }, onSaved });
}
const editorAutoSave = bindFileAutoSave('editor', 'editor-autosave', 'save-file', () => ({ ...state.file, recoveryScope: recoveryScope(), autoEligible: !isDrawioPathForSave(state.file?.path) }), (spec, content, result, manual) => {
    state.file.hash = result.hash;
    state.file.content = content;
    state.file.fresh = false;
    $('attach-file').disabled = false;
    rememberMarkdownReviewVersion(state.file, content, result.hash);
    if (manual && result.historySaved !== false)
        toast(t('✓ 已保存'));
    loadFiles().catch(() => { });
});
const fileViewAutoSave = bindFileAutoSave('file-view-editor', 'file-view-autosave', 'file-view-save', () => ({ ...fileView.spec, hash: fileView.hash, wsId: fileView.wsId, recoveryScope: recoveryScope(), autoEligible: !isDrawioPathForSave(fileView.spec?.path) }), (spec, content, result, manual) => {
    fileView.hash = result.hash;
    rememberMarkdownReviewVersion(fileView.spec, content, result.hash);
    if (manual && result.historySaved !== false)
        toast(t('✓ 已保存'));
});
// Anchor navigation must not replace the standalone file locator.
window.addEventListener('hashchange', () => {
    if (fileView.spec && !new URLSearchParams(location.hash.slice(1)).has('file'))
        window.AideFileRoute?.pin(fileView.spec);
});
/* ── 会话轨迹（DSH TrajectoryView 风格：turn-aware 事件时间线） ── */
function trajectoryEvent(dot, title, bodyNode, kind) {
    const ev = el('div', 'traj-event ' + (kind || ''));
    const head = el('div', 'traj-event-head');
    head.append(el('span', 'traj-dot', dot), el('strong', '', title));
    ev.append(head);
    if (bodyNode)
        ev.append(bodyNode);
    return ev;
}
let trajView = "review"; // review | history | calls | outcome（一级）
let trajOutcomeRun = null;
let trajectoryGeneration = 0;
const trajectoryJournalCache = new Map();
let trajectoryViewAnimation = null;
function syncTrajectorySelection(seg) {
    if (!seg || !seg.offsetWidth)
        return;
    const active = seg.querySelector('.traj-seg-btn.active');
    if (!active)
        return;
    if (!seg.classList.contains('traj-animated'))
        seg.classList.add('traj-no-motion');
    seg.style.setProperty('--traj-selection-x', active.offsetLeft + 'px');
    seg.style.setProperty('--traj-selection-width', active.offsetWidth + 'px');
    seg.classList.add('traj-animated');
    if (seg.classList.contains('traj-no-motion'))
        requestAnimationFrame(() => seg.classList.remove('traj-no-motion'));
}
function animateTrajectorySwitch(direction) {
    trajectoryViewAnimation?.cancel();
    trajectoryViewAnimation = null;
    const host = $('trajectory-content');
    if (!host?.animate || !host.isConnected || document.hidden || !window.aideUI?.allowsMotion?.())
        return;
    const animation = host.animate([
        { opacity: .65, transform: `translate3d(${direction * 4}px,0,0)` },
        { opacity: 1, transform: 'translate3d(0,0,0)' }
    ], { duration: 150, easing: 'cubic-bezier(.2,.75,.24,1)' });
    trajectoryViewAnimation = animation;
    animation.onfinish = animation.oncancel = () => { if (trajectoryViewAnimation === animation)
        trajectoryViewAnimation = null; };
}
function settleTrajectoryMotion() {
    if (document.hidden || !window.aideUI?.allowsMotion?.())
        trajectoryViewAnimation?.cancel();
}
window.addEventListener('aide:motion', settleTrajectoryMotion);
document.addEventListener('visibilitychange', settleTrajectoryMotion);
function renderTrajectory() {
    const host = $('trajectory-content');
    ++trajectoryGeneration;
    window.AideTaskOutcome?.close();
    host.replaceChildren();
    $('trajectory-export').classList.toggle('hidden', trajView === 'outcome');
    $('compact-button').classList.toggle('hidden', trajView !== 'history' && trajView !== 'review');
    const session = state.session;
    if (trajView === 'review' && session) {
        const generation = trajectoryGeneration;
        const mountReview = (journals) => window.AideSessionReview.mount(host, session, { t, journals, loadOlder: action(async () => {
                state.historyLimit = Math.min(2000, state.historyLimit + SESSION_HISTORY_PAGE);
                await selectSession(session.id);
                if (state.session?.id === session.id && trajView === 'review')
                    renderTrajectory();
            }) });
        const journals = {};
        const missing = [];
        for (const run of session.runs || []) {
            if (!run?.id || !run.executionSequence)
                continue;
            const key = [session.id, run.id, run.executionSequence].join(':');
            if (trajectoryJournalCache.has(key))
                journals[run.id] = trajectoryJournalCache.get(key);
            else
                missing.push({ run, key });
        }
        mountReview(journals);
        if (missing.length)
            (async () => {
                for (const { run, key } of missing) {
                    const events = [];
                    let after = 0, warning = '';
                    try {
                        for (let page = 0; page < 20; page++) {
                            const result = await api('/sessions/' + encodeURIComponent(session.id) + '/runs/' +
                                encodeURIComponent(run.id) + '/journal?limit=1000&after=' + after);
                            events.push(...(result.events || []));
                            warning = result.warning || '';
                            if (!result.hasMore || result.next === after)
                                break;
                            after = result.next;
                        }
                    }
                    catch (_) {
                        warning = t('执行日志暂时无法载入');
                    }
                    const journal = { events, warning };
                    journals[run.id] = journal;
                    trajectoryJournalCache.set(key, journal);
                }
                if (generation === trajectoryGeneration && state.session?.id === session.id && trajView === 'review')
                    mountReview(journals);
            })();
        return;
    }
    if (trajView === 'outcome' && session && session.kind !== 'assistant') {
        renderTrajectoryOutcome(host, session);
        return;
    }
    if (!session || (session.kind === 'assistant' ? !session.messages?.length : !session.runs?.length)) {
        host.append(el('p', 'muted', t("当前会话还没有任务。发送任务后，这里会按事件时间线记录完整轨迹。")));
        return;
    }
    if (trajView === 'outcome') {
        renderTrajectoryOutcome(host, session);
        return;
    }
    if (trajView === 'calls') {
        if (session.kind === 'assistant')
            host.append(el('p', 'muted', t('小秘会话记录的是对话历史，没有工作台工具调用记录。')));
        else
            renderCallsAnalysis(host, session);
        return;
    }
    const md = el('div', 'traj-md-view md-body');
    md.innerHTML = renderMarkdown(buildTrajectoryMarkdown(session)); // 原始记录固定使用 Markdown，减少顶部操作。
    host.append(md);
}
function renderTrajectoryOutcome(host, session) {
    if (session.kind === 'assistant') {
        host.append(el('p', 'muted', t('小秘会话记录的是对话历史，没有工作台任务成果。')));
        return;
    }
    const runs = [...(session.runs || [])].reverse();
    const selected = runs.find((r) => r.id === trajOutcomeRun?.runId && session.id === trajOutcomeRun?.sessionId);
    const bar = el('div', 'traj-outcome-picker');
    const label = el('label', '', t('展示范围'));
    label.htmlFor = 'traj-outcome-run';
    const select = el('select', '');
    select.id = 'traj-outcome-run';
    const overview = el('option', '', t('当前会话总览'));
    overview.value = '';
    overview.selected = !selected;
    select.append(overview);
    runs.forEach((run, index) => {
        const option = el('option', '', '#' + ((session.runsTotal ?? runs.length) - index) + ' · ' + (run.prompt || t('未命名任务')).slice(0, 70));
        option.value = run.id;
        option.selected = run.id === selected?.id;
        select.append(option);
    });
    select.onchange = () => { trajOutcomeRun = { sessionId: session.id, runId: select.value }; renderTrajectory(); };
    bar.append(label, select);
    const content = el('div', 'outcome-content traj-outcome-content');
    host.append(bar, content);
    if (!selected) {
        window.AideSessionPlan?.sessionOverview(content, { session, t, renderMarkdown, api, workspaceId: state.config?.workspaceId, revision: sessionRevision,
            blocked: () => lockScreen.locked || !state.token || $('login-dialog').open || state.session?.id !== session.id || trajView !== 'outcome' || !host.isConnected || !$('trajectory-sheet').classList.contains('open'),
            onSession: (next) => { if (state.session?.id !== session.id || trajView !== 'outcome')
                return; state.session = next; state.sessionJSON = sessionRevision(next); renderTrajectory(); },
            selectRun: (id) => { trajOutcomeRun = { sessionId: session.id, runId: id }; renderTrajectory(); }, launchTask: (item) => launchPlanTask(session, item), loadOlder: action(async () => { if (state.session?.id !== session.id)
                return; state.historyLimit = Math.min(2000, state.historyLimit + SESSION_HISTORY_PAGE); await selectSession(session.id); if (state.session?.id === session.id)
                renderTrajectory(); }) });
        return;
    }
    window.AideTaskOutcome?.mount(content, { sessionId: session.id, runId: selected.id, api, t, error: toast, renderMarkdown,
        blocked: () => lockScreen.locked || !state.token || $('login-dialog').open || state.session?.id !== session.id || trajView !== 'outcome' || !$('trajectory-sheet').classList.contains('open') });
}
async function launchPlanTask(session, item) {
    if (!item || !item.id)
        return;
    const prompt = String(item.detail || '').trim() || item.title;
    try {
        await api(`/sessions/${session.id}/runs`, { method: 'POST', body: JSON.stringify({ prompt, mode: 'chat', planTaskId: item.id }) });
        toast(t('已交给 aide：{0}', item.title));
        await selectSession(session.id);
        if (state.session?.id === session.id)
            renderTrajectory();
    }
    catch (e) {
        toast(e.message || t('启动失败'));
    }
}
function buildTrajectoryMarkdown(s) {
    const subs = (state.sessions || []).filter((x) => x.parentId === s.id);
    let md = "# " + (s.title || t("未命名会话")) + "\n\n";
    md += t("> 导出时间：{0} · 会话 ID：{1}\n\n---\n\n", new Date().toLocaleString(), s.id);
    if (s.kind === 'assistant') {
        for (const m of (s.messages || []))
            md += `## ${m.role === 'user' ? t('用户') : t('小秘')}\n\n${m.content || ''}\n\n---\n\n`;
        return md;
    }
    for (const r of (s.runs || [])) {
        md += t("## 任务 · {0}\n\n", r.created || "");
        md += t("**用户：** {0}\n\n", r.prompt || "");
        if (r.usage?.total)
            md += t("**Token 消耗：** {0}{1}\n\n", r.usage.total, r.usage.estimated ? t("（估）") : "");
        if (r.steps)
            for (const st of r.steps)
                md += "- " + st.name + " · " + st.status + (st.content ? "\n  > " + String(st.content).slice(0, 500) : "") + "\n";
        if (r.toolUses)
            for (const tu of r.toolUses) {
                md += t("**工具 {0}：**\n```\n", tu.tool) + String(tu.preview || tu.result || "") + "\n```\n\n";
            }
        if (r.error)
            md += t("**错误：** {0}\n\n", r.error);
        md += "\n---\n\n";
    }
    for (const sub of subs) {
        md += t("## 子会话：{0}\n\n", sub.title || sub.id);
        for (const r of (sub.runs || [])) {
            md += "### " + (r.created || "") + "\n\n";
            md += t("**用户：** {0}\n\n", r.prompt || "");
            if (r.toolUses)
                for (const tu of r.toolUses)
                    md += "- " + tu.tool + ": " + String(tu.preview || tu.result || "").slice(0, 200) + "\n";
            md += "\n";
        }
        md += "---\n\n";
    }
    return md;
}
let callFilter = { tool: '', agent: 'all', type: 'all', time: 'all' };
const CALL_TYPES = {
    file: ['list_files', 'read_file', 'write_file', 'create_diagram'],
    shell: ['run_shell'],
    search: ['search_text', 'semantic_search', 'web_search'],
    memory: ['read_memory', 'write_memory', 'project_knowledge', 'task_acceptance', 'change_impact', 'workflow_inputs'],
    subagent: ['spawn_subagent'],
};
function callTypeOf(tool) {
    for (const [t, tools] of Object.entries(CALL_TYPES)) {
        if (tools.includes(tool))
            return t;
    }
    return 'other';
}
function renderCallsAnalysis(host, session) {
    const requestGeneration = trajectoryGeneration;
    host.replaceChildren();
    host.append(el('p', 'muted', t('加载调用记录…')));
    (async () => {
        try {
            const resp = await api('/sessions/' + session.id + '/tool-calls?who=all');
            const calls = (resp.calls || []).map((c) => ({
                agent: c.who === 'sub' ? 'sub' : 'main',
                agentName: c.who === 'sub' ? (t('子 Agent · #{0}', c.childNumber || '?') + (c.childTitle ? ' ' + c.childTitle : '')) : t('主 Agent'),
                time: c.time,
                tool: c.tool,
                args: c.args,
                result: c.result,
                ok: c.ok
            }));
            if (state.session?.id !== session.id || trajView !== 'calls' || !host.isConnected || lockScreen.locked || requestGeneration !== trajectoryGeneration)
                return;
            renderCallsTable(host, calls, resp.stats);
        }
        catch (e) {
            if (requestGeneration !== trajectoryGeneration || state.session?.id !== session.id || trajView !== 'calls' || lockScreen.locked)
                return;
            host.replaceChildren();
            host.append(el('p', 'muted', t('加载失败：{0}', e.message)));
        }
    })();
}
function renderCallsTable(host, calls, stats) {
    host.replaceChildren();
    const toolNames = [...new Set(calls.map((c) => c.tool))].sort();
    const bar = el('div', 'call-filter-bar');
    bar.append(el('span', 'muted', t('筛选：')));
    const mkSel = (opts, val, onChange) => {
        const sel = el('select', 'call-filter-select');
        opts.forEach(([v, l]) => { const o = el('option', '', l); o.value = v; if (v === val)
            o.selected = true; sel.append(o); });
        sel.onchange = onChange;
        return sel;
    };
    bar.append(mkSel([['', t('全部工具')], ...toolNames.map((n) => [n, n])], callFilter.tool, () => { callFilter.tool = bar.children[1].value; renderCallsTable(host, calls); }));
    bar.append(mkSel([['all', t('全部类型')], ['file', t('文件')], ['shell', t('命令')], ['search', t('搜索')], ['memory', t('记忆')], ['subagent', t('子Agent')], ['other', t('其他')]], callFilter.type, () => { callFilter.type = bar.children[2].value; renderCallsTable(host, calls); }));
    bar.append(mkSel([['all', t('全部时间')], ['1h', t('1小时')], ['24h', t('24小时')], ['7d', t('7天')]], callFilter.time, () => { callFilter.time = bar.children[3].value; renderCallsTable(host, calls); }));
    bar.append(mkSel([['all', t('全部')], ['main', t('主Agent')], ['sub', t('子Agent')]], callFilter.agent, () => { callFilter.agent = bar.children[4].value; renderCallsTable(host, calls); }));
    host.append(bar);
    const now = Date.now();
    const tms = { '1h': 3600000, '24h': 86400000, '7d': 604800000 };
    const filtered = calls.filter((c) => {
        if (callFilter.tool && c.tool !== callFilter.tool)
            return false;
        if (callFilter.agent !== 'all' && c.agent !== callFilter.agent)
            return false;
        if (callFilter.type !== 'all' && callTypeOf(c.tool) !== callFilter.type)
            return false;
        if (callFilter.time !== 'all' && c.time && now - new Date(c.time).getTime() > tms[callFilter.time])
            return false;
        return true;
    });
    // 统计：优先用后端 stats，否则本地计算
    const mainN = stats ? stats.mainCount : filtered.filter((c) => c.agent === 'main').length;
    const subN = stats ? stats.childCount : filtered.filter((c) => c.agent === 'sub').length;
    const failN = stats ? stats.failCount : filtered.filter((c) => c.ok === false || /失败|error|拒绝|fail/i.test(String(c.result || ''))).length;
    host.append(el('div', 'call-summary', t('共 {0} 次 · 主 {1} 子 {2} 失败 {3}', filtered.length, mainN, subN, failN)));
    if (!filtered.length) {
        host.append(el('p', 'muted', t("没有匹配的调用记录")));
        return;
    }
    const table = el('table', 'call-table');
    const headRow = el('tr', '');
    headRow.append(el('th', '', t("时间")), el('th', '', t("谁")), el('th', '', t("工具")), el('th', '', t("类型")), el('th', '', t("状态")), el('th', '', t("结果")));
    const thead = el('thead', '');
    thead.append(headRow);
    table.append(thead);
    const tbody = el('tbody', '');
    const typeLbl = { file: t('文件'), shell: t('命令'), search: t('搜索'), memory: t('记忆'), subagent: t('子Agent'), other: t('其他') };
    for (const c of filtered) {
        const fail = /失败|error|拒绝|fail/i.test(String(c.result || ''));
        const tr = el('tr', c.agent === 'sub' ? 'call-sub' : '');
        tr.append(el('td', 'call-time', (c.time || '').slice(11, 19)), el('td', '', c.agentName || (c.agent === 'sub' ? t("子 Agent") : t("主 Agent"))), el('td', 'call-tool', c.tool), el('td', '', typeLbl[callTypeOf(c.tool)] || callTypeOf(c.tool)), el('td', fail ? 'call-fail' : 'call-ok', fail ? '✖' : '✓'), el('td', 'call-result', String(c.result || '').slice(0, 120)));
        tbody.append(tr);
    }
    table.append(tbody);
    host.append(table);
}
function openTrajectory() {
    closeSettingsSheet();
    closeWorkspaceSheet();
    ensureTrajectoryTabs();
    $('trajectory-sheet').classList.add('open');
    $('trajectory-toggle').setAttribute('aria-expanded', 'true');
    renderTrajectory();
    $('settings-backdrop').classList.add('open');
    requestAnimationFrame(() => {
        syncTrajectorySelection(document.querySelector('.traj-main-seg'));
    });
}
function openRunOutcome(runId, sessionId) {
    if (state.session?.id !== sessionId || !state.session.runs?.some((run) => run.id === runId))
        return false;
    trajView = 'outcome';
    trajOutcomeRun = { sessionId, runId };
    document.querySelectorAll('.traj-main-seg .traj-seg-btn').forEach((button) => {
        const selected = button.dataset.view === 'outcome';
        button.classList.toggle('active', selected);
        button.setAttribute('aria-pressed', String(selected));
    });
    openTrajectory();
    return true;
}
function closeTrajectory() {
    ++trajectoryGeneration;
    trajectoryViewAnimation?.cancel();
    trajectoryViewAnimation = null;
    window.AideTaskOutcome?.close();
    $('trajectory-sheet').classList.remove('open');
    $('trajectory-toggle').setAttribute('aria-expanded', 'false');
    $('settings-backdrop').classList.remove('open');
}
$('trajectory-toggle').onclick = () => { if ($('trajectory-sheet').classList.contains('open'))
    closeTrajectory();
else
    openTrajectory(); };
$('trajectory-sheet-close').onclick = closeTrajectory;
$('trajectory-export').onclick = action(() => {
    if (!state.session)
        return toast(t("没有可导出的会话"));
    const s = state.session;
    if (s.kind === 'assistant' && !s.messages?.length)
        return toast(t('小秘历史当前不可用，请先解锁会话'));
    const ts = new Date().toISOString().slice(0, 19).replace(/[:T]/g, '-');
    const base = (s.title || "session").slice(0, 30).replace(/[\/:*?"<>|]/g, "_");
    const blob = new Blob([buildTrajectoryMarkdown(s)], { type: "text/markdown;charset=utf-8" });
    const a = document.createElement("a");
    a.href = URL.createObjectURL(blob);
    a.download = base + "_" + ts + ".md";
    a.click();
    URL.revokeObjectURL(a.href);
    toast(t("已导出会话为 Markdown"));
});
// 轨迹一级视图：运行轨迹 / 工具调用 / 任务与规划 / 原始记录；原始记录固定 Markdown。
function ensureTrajectoryTabs() {
    const mainSeg = document.querySelector('.traj-main-seg');
    if (mainSeg && !mainSeg.dataset.bound) {
        mainSeg.dataset.bound = '1';
        if (window.ResizeObserver)
            new ResizeObserver(() => syncTrajectorySelection(mainSeg)).observe(mainSeg);
        mainSeg.querySelectorAll('.traj-seg-btn').forEach((btn) => {
            btn.onclick = () => {
                if (trajView === btn.dataset.view)
                    return;
                const buttons = [...mainSeg.querySelectorAll('.traj-seg-btn')];
                const oldIndex = buttons.findIndex((b) => b.classList.contains('active'));
                mainSeg.querySelectorAll('.traj-seg-btn').forEach((b) => { b.classList.toggle('active', b === btn); b.setAttribute('aria-pressed', String(b === btn)); });
                trajView = btn.dataset.view;
                syncTrajectorySelection(mainSeg);
                renderTrajectory();
                animateTrajectorySwitch(Math.sign(buttons.indexOf(btn) - oldIndex) || 1);
            };
        });
    }
}
/* ── 全局搜索（FR-92）：⌘K 聚焦，防抖检索会话缓存 ── */
let searchTimer = null;
let searchSeq = 0;
let searchResultsWanted = false;
function closeGlobalSearch() {
    clearTimeout(searchTimer);
    searchTimer = null;
    searchResultsWanted = false;
    ++searchSeq; // Invalidate even a request already in flight.
    leaveUISurface($('search-results'), () => $('search-results').classList.add('hidden'));
}
function searchMayShow(seq, query) {
    // Do not replace a keyboard-focused result row: that would remove its focus
    // and could reopen the panel after its focusout close intent.
    const focused = document.activeElement === $('global-search');
    return searchResultsWanted && seq === searchSeq && query === $('global-search').value.trim() && focused;
}
function renderGlobalSearchResults(data, mySeq, q, pendingBody) {
    if (!searchMayShow(mySeq, q))
        return;
    const host = $('search-results');
    window.aideExperience?.reopen(host);
    host.replaceChildren();
    const results = data.results || [];
    if (!results.length && !pendingBody)
        host.append(el('p', 'muted', t("没有匹配的聊天")));
    results.forEach((res) => {
        const row = el('button', 'search-result', '');
        row.type = 'button';
        const badge = res.archived ? el('span', 'archived-badge', t('已归档')) : null;
        row.append(el('strong', '', (res.number > 0 ? '#' + res.number + ' ' : '') + res.title));
        if (badge)
            row.append(badge);
        row.append(el('span', '', res.snippet || res.title));
        row.onclick = action(async () => {
            closeGlobalSearch();
            $('global-search').value = '';
            if (res.archived) {
                await api(`/sessions/${res.sessionId}`, { method: 'PATCH', body: JSON.stringify({ archived: false }) });
                await loadSessions();
            }
            await selectSession(res.sessionId);
        });
        host.append(row);
    });
    if (pendingBody)
        host.append(el('p', 'muted search-pending', t('加载中…')));
    host.classList.remove('hidden');
}
function scheduleGlobalSearch() {
    clearTimeout(searchTimer);
    const q = $('global-search').value.trim();
    if (!q) {
        closeGlobalSearch();
        return;
    }
    searchResultsWanted = true;
    const mySeq = ++searchSeq; // New input invalidates the previous response before debounce.
    const host = $('search-results');
    window.aideExperience?.reopen(host);
    host.replaceChildren(el('p', 'muted', t('加载中…')));
    host.classList.remove('hidden');
    searchTimer = setTimeout(action(async () => {
        searchTimer = null;
        if (!searchMayShow(mySeq, q))
            return;
        try {
            const metadata = await api('/search?meta=1&q=' + encodeURIComponent(q));
            renderGlobalSearchResults(metadata, mySeq, q, true);
            const data = await api('/search?q=' + encodeURIComponent(q));
            renderGlobalSearchResults(data, mySeq, q, false);
        }
        catch (error) {
            if (searchMayShow(mySeq, q)) {
                if (!host.querySelector('.search-result'))
                    closeGlobalSearch();
                else
                    host.querySelector('.search-pending')?.remove();
            }
            throw error;
        }
    }), 300);
}
$('global-search').addEventListener('input', scheduleGlobalSearch);
// 聚焦即展开搜索面板：空输入时给出提示，消除「可输入但无反应」的假可点观感。
function showGlobalSearch() {
    if ($('global-search').value.trim()) {
        scheduleGlobalSearch();
        return;
    }
    clearTimeout(searchTimer);
    searchTimer = null;
    searchResultsWanted = true;
    ++searchSeq;
    const host = $('search-results');
    window.aideExperience?.reopen(host);
    host.replaceChildren(el('p', 'muted', t("输入关键字搜索聊天记录")));
    host.classList.remove('hidden');
}
function handleGlobalSearchKeydown(event) {
    if (event.isComposing)
        return;
    const host = $('search-results');
    if (host.classList.contains('hidden'))
        return;
    const rows = [...host.querySelectorAll('.search-result')];
    if (!rows.length)
        return;
    const input = $('global-search');
    const current = rows.indexOf(document.activeElement);
    if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
        event.preventDefault();
        const delta = event.key === 'ArrowDown' ? 1 : -1;
        const next = current < 0 ? (delta > 0 ? 0 : rows.length - 1) : (current + delta + rows.length) % rows.length;
        rows[next].focus();
        return;
    }
    if (event.key === 'Enter' && document.activeElement === input) {
        event.preventDefault();
        rows[0].click();
    }
}
$('global-search').addEventListener('focus', showGlobalSearch);
$('global-search').closest('.global-search').addEventListener('keydown', handleGlobalSearchKeydown);
$('global-search').closest('.global-search').addEventListener('focusout', (event) => {
    if (!event.currentTarget.contains(event.relatedTarget))
        closeGlobalSearch();
});
document.addEventListener('keydown', (event) => {
    if (event.key === 'Escape')
        closeGlobalSearch();
});
document.addEventListener('click', (event) => {
    if (!event.target.closest('.global-search'))
        closeGlobalSearch();
    // md 相对路径链接：在 aide 内部打开
    const link = event.target.closest('a[data-internal-link]');
    if (link) {
        event.preventDefault();
        const href = link.dataset.internalLink;
        const path = href.replace(/^\.\//, '').split('#')[0];
        if (path)
            openFile(path).catch(() => toast(t("打不开文件: {0}", path)));
        return;
    }
});
/* ── 手动压缩（FR-93） ── */
function refreshCompactInfo() {
    const btn = $('compact-button');
    if (!btn)
        return;
    btn.classList.toggle('has-compacted', (state.session?.compactedMessages || 0) > 0);
}
$('context-toggle').onclick = () => {
    if (lockScreen.locked || !$('context-usage-dialog'))
        return;
    $('context-usage-dialog').showModal();
    paintContextUsage(state.contextMeter);
};
window.LockCluster?.on('effective', (locked) => { if (locked)
    $('context-usage-dialog').close(); });
$('context-compaction-action').onclick = () => {
    if (!$('context-compaction-action').disabled)
        $('compact-button').click();
};
$('compact-button').onclick = action(async () => {
    if (!state.session) {
        toast(t("请先选择会话"));
        return;
    }
    const sessionId = state.session.id;
    const scope = contextMeterScope();
    if (sessionCompactionVisualState(sessionId) === 'compacting' || (state.pendingSessionId && state.pendingSessionId !== sessionId))
        return;
    showContextCompaction({ phase: 'started', folded: 0, text: t('正在分析可压缩的早期消息'), sessionId: sessionId });
    const stopCompactionWatch = ensureContextCompactionWatch(sessionId);
    try {
        const res = await api('/sessions/' + sessionId + '/compact', { method: 'POST', body: '{}' });
        if (res.folded)
            showContextCompaction({ phase: 'completed', folded: res.folded, beforeTokens: res.beforeTokens, afterTokens: res.afterTokens, sessionId });
        else
            showContextCompaction({ phase: 'completed', folded: 0, text: t('历史未超阈值，无需压缩'), sessionId });
    }
    catch (error) {
        showContextCompaction({ phase: 'failed', text: error?.message || t('压缩失败，原会话内容已保留'), sessionId });
        return;
    }
    finally {
        await stopCompactionWatch();
    }
    const stillSelected = () => !lockScreen.locked && contextMeterScope() === scope && !contextMeterTransitioning();
    if (!stillSelected())
        return;
    const updated = await getSessionWindow(sessionId);
    if (!stillSelected())
        return;
    const changed = adoptSessionIfChanged(updated);
    refreshCompactInfo();
    // A manual action can finish while the dialog is open on a session with no runs.
    // Refresh the saved receipt and latest request details independently of timeline rendering.
    paintContextUsage(null);
    await refreshContextPreview();
    if (changed && stillSelected())
        renderSession();
});
$('context-ring-retry').onclick = () => $('context-compaction-retry').click();
$('context-compaction-retry').onclick = () => {
    if (!$('context-compaction-retry').disabled)
        $('compact-button').click();
};
async function initialize() {
    window.AideStartupProgress?.begin();
    syncPanelButtons();
    await refreshConfig();
    window.AideStartupProgress?.advance(1);
    if (state.config?.hasPassword && window.LockCluster) {
        showJoiningVeil();
        await LockCluster.onReady();
        if (LockCluster.effectiveLocked())
            applyLockVisual();
        else
            releaseLockVisual();
    }
    if (window.syncVirtualAvatarSettings)
        await window.syncVirtualAvatarSettings();
    window.AideStartupProgress?.advance(2);
    if (window.AideFileRoute?.read()) {
        await Promise.all([loadWorkspaceConfig(), loadSourcesList()]);
        window.AideStartupProgress?.advance(3);
        if (!fileView.spec)
            await openFileViewMode();
        return;
    }
    if (window.AidePluginWorkbenchTabs?.read()) {
        await Promise.all([loadProfiles(), loadWorkspaceConfig(), loadSourcesList()]);
        window.AideStartupProgress?.advance(3);
        setupGlobalEvents();
        return;
    }
    await Promise.all([loadSessions(), loadProfiles(), loadWorkspaceConfig(), loadSourcesList()]);
    window.AideStartupProgress?.advance(3);
    const recovered = window.AideContinuity ? await AideContinuity.readTab(recoveryScope(), 'scene', 'workbench').catch(() => null) : null;
    if (recovered) {
        state.fileDirs = recovered.fileDirs || {};
        if (recovered.root === 'workspace' || recovered.root === 'context' && state.sources.some((s) => s.id === recovered.source && s.enabled)) {
            state.root = recovered.root;
            state.source = recovered.source || '';
            state.dir = recovered.dir || '.';
            document.querySelectorAll('[data-root]').forEach((b) => b.classList.toggle('active', b.dataset.root === state.root));
            renderSourceChips();
        }
    }
    await loadInitialFilePanel();
    if (recovered?.session) {
        try {
            await selectSession(recovered.session);
        }
        catch (e) {
            toast(t('上次会话暂不可用'));
        }
    }
    else if (window.AideContinuity) {
        const draft = await AideContinuity.readTab(recoveryScope(), 'chat', '').catch(() => null);
        if (draft) {
            restoreComposerPrompt(draft.text || '');
            state.attachments = draft.attachments || [];
            renderAttachments();
            restoreChatSelection(draft);
        }
    }
    recoveryReady = true;
    if (recovered?.openFile?.path && (recovered.openFile.root === 'workspace' || recovered.openFile.root === 'context' && state.sources.some((s) => s.id === recovered.openFile.source && s.enabled))) {
        state.root = recovered.openFile.root;
        state.source = recovered.openFile.source || '';
        document.querySelectorAll('[data-root]').forEach((b) => b.classList.toggle('active', b.dataset.root === state.root));
        renderSourceChips();
        await openFile(recovered.openFile.path).catch((e) => toast(t('上次打开的文件暂不可用：{0}', e.message)));
    }
    refreshChatDraftChoices();
    setupGlobalEvents(); // #60
}
async function finishStartup() {
    resetIdleTimer();
    await openRoutedPluginWorkbench();
    window.AideStartupProgress?.finish();
}
initialize()
    .then(finishStartup)
    .catch((error) => {
    if (error.status !== 401 && !$('login-dialog').open) {
        window.AideStartupProgress?.fail();
        return;
    }
    window.AideStartupProgress?.finish();
    if (!$('login-dialog').open)
        $('login-dialog').showModal();
    $('login-error').textContent = state.token ? error.message : '';
});
/* Compact-window navigation. Keeps session navigation reachable on iPhone/iPad. */
function closeSidebarNavigation() {
    document.body.classList.remove('sidebar-open');
    $('sidebar-scrim').hidden = true;
    $('sidebar-toggle').setAttribute('aria-expanded', 'false');
    $('sidebar-toggle').setAttribute('aria-label', t("展开会话导航"));
}
$('sidebar-toggle').onclick = () => {
    const open = !document.body.classList.contains('sidebar-open');
    document.body.classList.toggle('sidebar-open', open);
    $('sidebar-scrim').hidden = !open;
    $('sidebar-toggle').setAttribute('aria-expanded', String(open));
    $('sidebar-toggle').setAttribute('aria-label', open ? t("收起会话导航") : t("展开会话导航"));
    if (open)
        $('new-session').focus();
};
$('sidebar-scrim').onclick = () => { closeSidebarNavigation(); $('sidebar-toggle').focus(); };
$('sessions').addEventListener('click', (event) => { if (event.target.closest('button'))
    closeSidebarNavigation(); });
$('new-session').addEventListener('click', closeSidebarNavigation);
window.addEventListener('resize', () => { if (innerWidth > 700)
    closeSidebarNavigation(); });
// Utility windows are modal for keyboard users as well as pointer users.
document.addEventListener('keydown', (event) => {
    if (document.querySelector('dialog[open]'))
        return;
    const sheet = document.querySelector('.settings-sheet.open');
    const sidebar = document.body.classList.contains('sidebar-open') ? $('sidebar') : null;
    if (event.key === 'Escape' && sidebar && !sheet) {
        closeSidebarNavigation();
        $('sidebar-toggle').focus();
        return;
    }
    if (event.key !== 'Tab' || !(sheet || sidebar))
        return;
    const controls = [...(sheet || sidebar).querySelectorAll('button, input, select, textarea, a[href], [tabindex="0"]')]
        .filter((node) => !node.disabled && node.tabIndex >= 0 && node.getClientRects().length);
    if (!controls.length)
        return;
    const first = controls[0], last = controls[controls.length - 1];
    if (event.shiftKey && (document.activeElement === first || !(sheet || sidebar).contains(document.activeElement))) {
        event.preventDefault();
        last.focus();
    }
    else if (!event.shiftKey && (document.activeElement === last || !(sheet || sidebar).contains(document.activeElement))) {
        event.preventDefault();
        first.focus();
    }
});
window.AideSessionModelSelection?.install({ state, api, t, changed: () => {
        refreshStrategyUI();
        if (typeof resetContextMeter === 'function')
            resetContextMeter();
        if (typeof scheduleContextPreview === 'function')
            scheduleContextPreview();
        estimateContext();
    } });
window.AideParallelChat?.install({ select: $('chat-parallelism'), mode: () => state.mode, assistant: () => state.session?.kind === 'assistant', t });
window.addEventListener('aide:language', () => {
    if (state.panel === 'plugins')
        renderPluginList();
    window.AideParallelChat?.sync();
    clearStableMarkdownCache();
    const languageFocused = document.activeElement?.hasAttribute('data-language-button');
    if (settingsPanel.schema)
        renderSettingsSheet();
    if (languageFocused && $('settings-sheet').classList.contains('open'))
        $('settings-content').querySelector('[data-language-button][aria-pressed="true"]')?.focus();
    if (state.config)
        action(refreshConfig)();
    renderSession();
    renderAttachments();
    renderTrajectory();
    renderSourceChips();
    // Preserve an active inline rename while refreshing owned file-list labels.
    if (!$('files').querySelector('.file-rename'))
        renderFileEntries();
    refreshStrategyUI();
    refreshCompactInfo();
    estimateContext();
    renderWorkspaceSummary();
    updateSendEnabled();
    scheduleMermaid();
    if (fileView.spec)
        $('file-view-ro-badge').classList.toggle('hidden', !$('file-view-editor').readOnly);
    if (!$('strategy-menu').classList.contains('hidden'))
        openStrategyMenu();
    if (state.contextPreview)
        renderContextPreview(state.contextPreview);
});
let mermaidTimer = 0;
function scheduleMermaid() { clearTimeout(mermaidTimer); mermaidTimer = setTimeout(renderMermaid, 80); }
async function renderMermaid() {
    await window.AideMarkdownDiagrams.render(document, { load: ensureVendorScript, errorText: t('流程图渲染失败') });
}
new MutationObserver(scheduleMermaid).observe(document.documentElement, { attributes: true, attributeFilter: ['data-theme', 'data-palette'] });
const originalMarkdownRender = renderMarkdown;
const stableMarkdownCache = new Map();
let stableMarkdownCacheBytes = 0;
let stableMarkdownRenderer = null;
const STABLE_MARKDOWN_CACHE_MAX_BYTES = 2 * 1024 * 1024;
function clearStableMarkdownCache() { stableMarkdownCache.clear(); stableMarkdownCacheBytes = 0; }
// @ts-expect-error -- intentional runtime wrapper around the global Markdown function.
renderMarkdown = function (src, live, basePath, viewerSpec) {
    const text = String(src || '');
    const renderer = window.marked?.parse;
    if (stableMarkdownRenderer !== renderer) {
        clearStableMarkdownCache();
        stableMarkdownRenderer = renderer;
    }
    const cacheable = typeof renderer === 'function' && !live && !basePath && !viewerSpec && text.length <= 256 * 1024;
    let html, cached = cacheable ? stableMarkdownCache.get(text) : null;
    if (cached) {
        stableMarkdownCache.delete(text);
        stableMarkdownCache.set(text, cached);
        html = cached.html;
    }
    else {
        html = originalMarkdownRender(text, live, basePath, viewerSpec);
        if (cacheable) {
            const bytes = (text.length + html.length) * 2;
            if (bytes <= STABLE_MARKDOWN_CACHE_MAX_BYTES) {
                while (stableMarkdownCache.size && stableMarkdownCacheBytes + bytes > STABLE_MARKDOWN_CACHE_MAX_BYTES) {
                    const [oldText, old] = stableMarkdownCache.entries().next().value;
                    stableMarkdownCache.delete(oldText);
                    stableMarkdownCacheBytes -= old.bytes;
                }
                stableMarkdownCache.set(text, { html, bytes });
                stableMarkdownCacheBytes += bytes;
            }
        }
    }
    if (/```mermaid|class="mermaid"/.test(text))
        scheduleMermaid();
    return html;
};
/* ── 语音小秘（Web Speech API 实时断句 + AI 甄别 + 直接发送）──────────
   边说边断：按句末标点/停顿自动成句 → 后端甄别 → 判定为指令的句子直接
   发送到当前会话（与手动提交同一 run 入口，兼容排队/工作流模式）；
   背景声自动忽略；与他人闲聊自动退下。语音框记录「已发送/已忽略」。 */
const voice = {
    recognition: null, listening: false, starting: false, startToken: 0, standby: false, awaitingReply: false, halted: false,
    buffer: '', interim: '', baseStatus: '', timer: null, sending: false, queue: [], log: [], micStream: null,
    queuedOverride: null // #41：小秘 analyze 判定的本次发送排队/插队（一次性，onsubmit 消费后清零）
};
voice.name = voiceAssistantDisplayName;
voice.supported = ('SpeechRecognition' in window) || ('webkitSpeechRecognition' in window);
try {
    if ('speechSynthesis' in window) {
        window.speechSynthesis.getVoices();
        window.speechSynthesis.onvoiceschanged = () => window.speechSynthesis.getVoices();
    }
}
catch (_) { }
function voiceSetStatus(mode, text) {
    window.aideAvatarSignal?.('listening', mode === 'listening');
    window.aideAvatarSignal?.('waiting', mode === 'requesting');
    const box = $('voice-status');
    box.classList.remove('listening', 'ignored', 'standby', 'requesting');
    if (mode)
        box.classList.add(mode);
    voice.baseStatus = text;
    // 镜像 mode 到面板根：供左侧 8px 状态圆点按模式着色（仅视觉，不改行为）
    const panel = $('voice-panel');
    panel.classList.remove('listening', 'ignored', 'standby', 'requesting');
    if (mode)
        panel.classList.add(mode);
    voiceRenderStatus();
}
// 状态文字单行内联：正在识别的 interim 以“… ”前缀显示于此，否则恢复基础状态；超长由 CSS ellipsis 截断
function voiceRenderStatus() {
    $('voice-status-text').textContent = voice.interim ? '… ' + voice.interim : (voice.baseStatus || '');
    const pending = voice.queue.length + (voice.sending ? 1 : 0);
    $('voice-queue-status').textContent = pending ? t('待处理') + ' ' + pending : '';
    $('voice-queue-status').classList.toggle('hidden', !pending);
}
function voiceRenderLog() {
    const host = $('voice-text');
    host.replaceChildren();
    for (const item of voice.log) {
        const line = el('div', 'voice-log-line ' + (item.type === 'reply' ? 'is-reply' : item.type === 'sent' ? 'is-sent' : item.type === 'ignored' ? 'is-ignored' : 'is-standby'));
        const label = item.type === 'reply' ? t('小秘回复') : item.type === 'sent' ? t('已发送') : item.type === 'ignored' ? t('已忽略') : item.type === 'ask' ? t('追问') : t('已退下');
        const tag = el('span', 'voice-log-tag', label);
        const chips = el('span', 'voice-log-chips');
        if (item.type === 'sent' && item.mode === 'insert')
            chips.append(el('span', 'voice-log-mode is-insert', t('插队')));
        else if (item.type === 'sent' && item.mode === 'queue')
            chips.append(el('span', 'voice-log-mode is-queue', t('排队')));
        const right = el('span', 'voice-log-text');
        if (item.text)
            right.append(el('span', '', item.text));
        if (item.reason)
            right.append(el('small', 'voice-log-reason', item.reason));
        line.append(tag, chips, right);
        host.append(line);
    }
    if (voice.interim)
        host.append(el('div', 'voice-log-interim', '… ' + voice.interim));
    host.scrollTop = host.scrollHeight;
    voiceRenderStatus();
}
function voiceLog(type, text, reason, mode) {
    voice.log.push({ type, text, reason, mode });
    if (voice.log.length > 40)
        voice.log.shift();
    voiceRenderLog();
}
// 从未处理 buffer 中按句末标点切出完整句子，残句留在 buffer
function voiceExtractSentences() {
    const re = /[^。！？!?；;\n]+[。！？!?；;\n]+/g;
    const out = [];
    let m;
    while ((m = re.exec(voice.buffer)) !== null)
        out.push(m[0]);
    if (out.length)
        voice.buffer = voice.buffer.slice(out.join('').length);
    return out.map((x) => x.trim()).filter(Boolean);
}
// 停顿成句：1.1s 无新结果且残句足够长，按完整一句话处理
function voiceArmPauseFlush() {
    clearTimeout(voice.timer);
    voice.timer = setTimeout(() => {
        const rest = voice.buffer.trim();
        voice.buffer = '';
        if (rest.length >= 6) {
            voice.queue.push(rest);
            voiceDrainQueue();
        }
    }, 1100);
}
// 与手动提交同一 run 入口，尊重排队模式/工作流模式
async function voiceSend(text, queued) {
    if (!state.config?.configured)
        throw new Error(t('请先配置模型'));
    const autoReview = composerAutoReview();
    let target = state.session, created = null;
    const voiceSelection = sessionModelPreferences(target);
    const selectionSave = window.AideSessionModelSelection?.flush(target);
    if (selectionSave)
        await selectionSave;
    if (!target) {
        created = await api('/sessions', { method: 'POST', body: JSON.stringify({ title: t('新会话') }) });
        if (!state.session)
            state.session = created;
        target = created;
        await window.AideSessionModelSelection?.applyDraft(created, voiceSelection);
    }
    const strategy = voiceSelection.strategy;
    // #41：小秘 analyze 判定的 mode 优先；未给出时回退手动排队开关
    const q = (queued != null) ? queued : state.queueMode;
    const submitted = await api(`/sessions/${target.id}/runs`, { method: 'POST', body: JSON.stringify({ prompt: text, autoReview, modelSelection: voiceSelection, mode: state.mode, attachments: [], strategy, profile: strategy === 'auto' ? '' : voiceSelection.profile, queued: q, workflowPhase: state.workflowPhase || '', avatarFeedback: !!window.aideAvatarEnabled?.() }) });
    if (state.session?.id === target.id) {
        await selectSession(target.id);
        reconcileAvatarRun(submitted.id || submitted.runId);
    }
}
// 提取主会话近期对话（供小秘对话/讲解感知 aide 内容）
function buildAideContextText() {
    const s = state.session;
    if (!s)
        return '';
    const out = [];
    let len = 0;
    for (const m of (s.messages || [])) {
        const c = String(m.content || '').trim();
        if (!c)
            continue;
        const line = m.role === 'user' ? '用户：' + c : m.role === 'assistant' ? 'aide：' + c : '';
        if (!line)
            continue;
        out.push(line);
        len += line.length;
        if (len > 2600)
            break;
    }
    return out.slice(-10).join('\n').slice(-2600);
}
async function voiceFilterOne(sentence) {
    let result = { action: 'ignore', text: sentence, reason: '' };
    try {
        result = await api('/voice-filter', { method: 'POST', body: JSON.stringify({ text: sentence, context: buildAideContextText(), avatarFeedback: !!window.aideAvatarEnabled?.() }) });
    }
    catch (_) {
        result = { action: 'ignore', text: sentence, reason: t('甄别失败') };
    }
    if (result.avatarCue)
        window.aideAvatarCue?.(result.avatarCue);
    if (result.action === 'locked') {
        voiceLog('ignored', sentence, result.reason);
        if (voice.recognition) {
            try {
                voice.recognition.onend = null;
                voice.recognition.stop();
            }
            catch (_) { }
        }
        $('voice-panel').classList.add('hidden');
        toast(result.reason || t('小秘已锁定，请在小秘会话中解锁'));
        return;
    }
    if (result.action === 'send') {
        if (voice.halted)
            return; // 已硬停止：不发送、不触发新 run
        const text = (result.text || sentence).trim();
        // #41：小秘自行判断 queue/insert。insert→queued=false（插话打断当前 run）；queue/缺省→queued=true（排队）
        const queued = (result.mode !== 'insert');
        voice.awaitingReply = true; // 标记本次由小秘语音发起，run 完成后据开关朗读回复
        try {
            if (state.config && state.config.voiceReplyEnabled) {
                voice.queuedOverride = queued; // 打字机路径经表单 onsubmit 消费
                await typeIntoPrompt(text);
                $('task-form').requestSubmit();
            }
            else {
                await voiceSend(text, queued);
            }
            voiceLog('sent', text, result.reason, result.mode);
        }
        catch (e) {
            voiceLog('ignored', text + '（' + e.message + '）');
        }
    }
    else if (result.action === 'ask') {
        voiceLog('ask', result.ask || result.text, result.reason);
        voiceSetStatus('standby', (result.ask || t('请补充说明你想做什么')));
        // 保持聆听，用户口头补充后进入下一轮分析，不发送
    }
    else if (result.action === 'standby') {
        voice.standby = true;
        voiceLog('standby', result.reason || t('和他人闲聊，已退下'));
        if (voice.recognition) {
            try {
                voice.recognition.onend = null;
                voice.recognition.stop();
            }
            catch (_) { }
        }
        // 退下即收起面板，仅短暂 toast 提示
        $('voice-panel').classList.add('hidden');
        toast(result.reason || t('小秘已退下，点麦克风可重新唤起'));
    }
    else if (result.reply) {
        voiceLog('reply', result.reply, result.reason);
        if (state.config && state.config.voiceReplyEnabled)
            speakReply(result.reply);
    }
    else {
        voiceLog('ignored', sentence, result.reason);
    }
}
async function voiceDrainQueue() {
    if (voice.sending)
        return;
    voice.sending = true;
    voiceRenderStatus();
    try {
        while (voice.queue.length && !voice.standby && !voice.halted) {
            const sentence = voice.queue.shift();
            voiceRenderStatus();
            await voiceFilterOne(sentence);
        }
    }
    finally {
        voice.sending = false;
        voiceRenderStatus();
    }
}
/* ── 双向语音：小蜜朗读。优先后端 edge-tts 神经音（TTSPlayer），失败/超时自动降级浏览器 Web Speech ── */
function ttsCancel() {
    window.aideAvatarSignal?.('speaking', false);
    try {
        if ('speechSynthesis' in window)
            window.speechSynthesis.cancel();
    }
    catch (_) { }
    ttsPlayer.halt();
}
function pickVoiceForGender(gender) {
    if (!('speechSynthesis' in window))
        return null;
    const voices = window.speechSynthesis.getVoices() || [];
    if (!voices.length)
        return null;
    const zh = voices.filter((x) => /zh|cmn|chinese|mandarin/i.test((x.lang || '') + ' ' + (x.name || '')));
    const pool = zh.length ? zh : voices;
    const femaleKw = ['xiaoxiao', 'xiaoyi', 'xiaomei', 'huihui', 'yaoyao', 'tingting', 'mei-jia', 'sinji', 'female', '女'];
    const maleKw = ['yunxi', 'yunjian', 'yunyang', 'yunxia', 'kangkang', 'male', '男'];
    const kws = gender === 'male' ? maleKw : femaleKw;
    const isQuality = (v) => /neural|online|google|natural|云|网络/i.test(v.name || '');
    // 质量优先：神经网络/在线/Google 音色远比本地老式合成自然
    let v = pool.find((x) => isQuality(x) && kws.some((k) => (x.name || '').toLowerCase().includes(k)));
    if (!v)
        v = pool.find((x) => kws.some((k) => (x.name || '').toLowerCase().includes(k)));
    if (!v)
        v = pool.find((x) => isQuality(x));
    if (!v)
        v = zh[0];
    return v || pool[0] || null;
}
// 韵律分句：按标点切成短段（同时规避 Chrome 长 utterance ~15s 卡死）
function ttsSegments(text) {
    const flat = text.replace(/[#*`>\[\]]/g, ' ').replace(/\s+/g, ' ').trim();
    const out = [];
    const re = /[^，。！？；：、,.!?;:…]+[，。！？；：、,.!?;:…]?/g;
    let m;
    while ((m = re.exec(flat))) {
        const t = m[0].trim();
        if (t)
            out.push(t.slice(0, 120));
    }
    return out.slice(0, 40);
}
/* TTSPlayer：逐句 fetch /api/tts/synthesize → Audio 队列顺序播放；可中断/暂停/继续 */
const ttsPlayer = {
    cancelled: false, paused: false, generation: 0,
    _ctrl: null, _audio: null, _wake: null, _element: null, _finish: null, _unlocked: false,
    halt() {
        window.aideAvatarSignal?.('speaking', false);
        this.generation++;
        this.cancelled = true;
        this.paused = false;
        if (this._ctrl) {
            try {
                this._ctrl.abort();
            }
            catch (_) { }
            this._ctrl = null;
        }
        if (this._audio) {
            try {
                this._audio.pause();
            }
            catch (_) { }
            this._audio = null;
        }
        this._finish?.();
        ttsPlaybackStatus('idle');
        if (this._wake) {
            const w = this._wake;
            this._wake = null;
            w();
        }
    },
    setPaused(p) {
        this.paused = p;
        if (p)
            window.aideAvatarSignal?.('speaking', false);
        if (p) {
            if (this._audio)
                try {
                    this._audio.pause();
                }
                catch (_) { }
        }
        else {
            if (this._audio)
                this._audio.play().catch(() => { });
            if (this._wake) {
                const w = this._wake;
                this._wake = null;
                w();
            }
        }
    },
};
// Safari grants autoplay per element. Prime this SAME element in the user's
// gesture, before awaiting microphone permission, the model or cloud synthesis.
function ttsAudioElement() {
    if (!ttsPlayer._element) {
        const a = new Audio();
        a.id = 'tts-audio';
        a.hidden = true;
        a.preload = 'auto';
        document.body.append(a);
        ttsPlayer._element = a;
    }
    return ttsPlayer._element;
}
function ttsUnlockAudio() {
    if (ttsPlayer._unlocked || ttsPlayer._audio || ttsPlayer._unlocking)
        return;
    ttsPlayer._unlocking = true;
    const a = ttsAudioElement();
    const wav = new Uint8Array(44 + 1600), view = new DataView(wav.buffer);
    const tag = (at, value) => { for (let i = 0; i < value.length; i++)
        wav[at + i] = value.charCodeAt(i); };
    tag(0, 'RIFF');
    view.setUint32(4, wav.length - 8, true);
    tag(8, 'WAVE');
    tag(12, 'fmt ');
    view.setUint32(16, 16, true);
    view.setUint16(20, 1, true);
    view.setUint16(22, 1, true);
    view.setUint32(24, 8000, true);
    view.setUint32(28, 16000, true);
    view.setUint16(32, 2, true);
    view.setUint16(34, 16, true);
    tag(36, 'data');
    view.setUint32(40, 1600, true);
    const url = URL.createObjectURL(new Blob([wav], { type: 'audio/wav' }));
    a.src = url;
    const clean = () => { ttsPlayer._unlocking = false; if (a.src === url) {
        a.pause();
        a.removeAttribute('src');
    } URL.revokeObjectURL(url); };
    a.play().then(() => { ttsPlayer._unlocked = true; clean(); }, clean);
}
function ttsPlaybackStatus(phase, detail = '', retry = null) {
    state.ttsPlaybackPhase = phase;
    document.getElementById('tts-playback-notice')?.remove();
    // Normal playback has no permanent toolbar. Only a browser-blocked play
    // needs a user gesture; preserve its existing audio instead of synthesizing again.
    if (phase !== 'blocked' || !retry)
        return;
    const notice = el('div', 'toast');
    notice.id = 'tts-playback-notice';
    notice.setAttribute('role', 'alert');
    const button = el('button', 'quiet', t('点击播放语音'));
    button.type = 'button';
    button.onclick = retry;
    notice.append(el('span', '', detail || t('浏览器等待播放授权')), button);
    (document.querySelector('dialog[open]:not(#lock-screen)') || document.body).append(notice);
}
function effectiveVoiceProvider() { return state.config?.voiceBinding?.provider || state.config?.ttsProvider || 'auto'; }
function ttsWantsEdge(overrideProvider) {
    const p = overrideProvider != null ? overrideProvider : effectiveVoiceProvider();
    if (p === 'webspeech')
        return false;
    if (p === 'auto') {
        const cfg = state.config || {};
        // 自动模式在已知离线模型与后端神经音均不可用时，直接使用浏览器语音，避免等待必然失败的请求。
        if (!cfg.sherpaAvailable && cfg.edgeAvailable === false && !cfg.azureConfigured)
            return false;
    }
    return true; // 后端合成失败或浏览器音频无法播放时，ttsSpeak 会降级 Web Speech。
}
async function ttsEdgeSynthOne(seg, overrideVoice, overrideProvider) {
    const ctrl = new AbortController();
    ttsPlayer._ctrl = ctrl;
    // 客户端 20s 硬超时：后端 sherpa 冷启动/edge 挂起时主动 abort，避免 fetch 永不返回卡死播放队列。
    const provider = overrideProvider || effectiveVoiceProvider();
    const timer = setTimeout(() => { try {
        ctrl.abort();
    }
    catch (_) { } }, ['qwen', 'openai', 'mimo'].includes(provider) ? 80000 : 20000);
    const voice = state.config?.ttsModelRef ? (state.config.voiceBinding?.voice || '') : overrideVoice != null ? overrideVoice : (provider === 'openai' ? (state.config?.openaiTTSVoice || '') : ((state.config && state.config.ttsVoice) || ''));
    try {
        const res = await fetch('/api/tts/synthesize', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json', 'Authorization': 'Bearer ' + state.token },
            body: JSON.stringify({ text: seg, voice, provider, gender: '' }),
            signal: ctrl.signal,
        });
        if (!res.ok) {
            let detail = '';
            try {
                detail = (await res.json()).error || '';
            }
            catch (_) { }
            throw new Error(detail || 'TTS HTTP ' + res.status);
        }
        const blob = await res.blob();
        if (!blob.size)
            throw new Error(t('语音服务返回空音频'));
        return URL.createObjectURL(blob);
    }
    finally {
        clearTimeout(timer);
        if (ttsPlayer._ctrl === ctrl)
            ttsPlayer._ctrl = null;
    }
}
function ttsPlayOne(url, provider) {
    return new Promise((resolve, reject) => {
        const a = ttsAudioElement();
        a.src = url;
        a.playbackRate = 1;
        if (['qwen', 'openai'].includes(provider || state.config?.ttsProvider)) {
            a.playbackRate = window.aideAssistantCall?.active() ? 1 : (Number(state.config?.ttsRate) || 1);
            a.preservesPitch = true;
        }
        ttsPlayer._audio = a;
        let done = false;
        const generation = ttsPlayer.generation;
        let timer = 0;
        let blocked = false, starting = false, startedAt = Date.now();
        const cleanup = () => {
            window.aideAvatarSignal?.('speaking', false);
            if (ttsPlayer._audio === a)
                ttsPlayer._audio = null;
            if (ttsPlayer._finish === finish)
                ttsPlayer._finish = null;
            if (timer)
                clearInterval(timer);
            a.onplaying = a.onpause = a.onended = a.onerror = null;
            a.pause();
            a.removeAttribute('src');
            URL.revokeObjectURL(url);
        };
        const finish = () => { if (done)
            return; done = true; cleanup(); resolve(); };
        const fail = (error) => { if (done)
            return; done = true; cleanup(); reject(error || new Error(t('合成音频无法播放'))); };
        ttsPlayer._finish = finish;
        const play = () => {
            if (done || starting || ttsPlayer.cancelled || generation !== ttsPlayer.generation)
                return;
            starting = true;
            blocked = false;
            startedAt = Date.now();
            a.play().then(() => { starting = false; ttsPlayer._unlocked = true; }, (error) => {
                starting = false;
                if (done)
                    return;
                if (error.name === 'NotAllowedError') {
                    blocked = true;
                    ttsPlaybackStatus('blocked', t('浏览器等待播放授权'), play);
                }
                else
                    fail(error);
            });
        };
        a.onplaying = () => { ttsPlaybackStatus('playing'); window.aideAvatarSignal?.('speaking', true); };
        a.onpause = () => window.aideAvatarSignal?.('speaking', false);
        a.onended = finish;
        a.onerror = () => fail(new Error(t('合成音频解码或播放失败')));
        timer = setInterval(() => {
            if (done) {
                clearInterval(timer);
                return;
            }
            if (ttsPlayer.cancelled || generation !== ttsPlayer.generation) {
                a.pause();
                clearInterval(timer);
                finish();
                return;
            }
            if (ttsPlayer.paused) {
                if (!a.paused)
                    a.pause();
            }
            else if (!blocked && a.paused && !a.ended)
                play();
            if (!blocked && !ttsPlayer.paused && a.currentTime === 0 && Date.now() - startedAt > 15000)
                fail(new Error(t('音频未能开始播放，请检查浏览器声音设置')));
        }, 150);
        play();
    });
}
// 朗读入口：awaitMode=true 返回 Promise（导览讲解），否则即发即忘（对话回复）。
// colloquial=true 时先经后端 LLM 口语化改写。任何 edge 失败都降级浏览器 Web Speech。
let _lastDegradeToastAt = 0;
function notifyDegraded() {
    // 降级到浏览器机械音时显著提示（5s 内只弹一次，避免每句刷屏）
    const now = Date.now();
    if (now - _lastDegradeToastAt < 5000)
        return;
    _lastDegradeToastAt = now;
    toast(t('神经音暂不可用，当前为浏览器机械音（联网恢复后自动切回）'));
}
function qwenTTSSegments(text) {
    const flat = String(text).replace(/[#*`>\[\]]/g, ' ').replace(/\s+/g, ' ').trim();
    const chars = Array.from(flat), out = [];
    for (let i = 0; i < chars.length; i += 280)
        out.push(chars.slice(i, i + 280).join(''));
    return out;
}
function showTTSError(message) {
    state.ttsLastError = message;
    const node = document.querySelector('[data-tts-error]');
    if (node)
        node.textContent = message;
    ttsPlaybackStatus('error', message);
    toast(message);
}
async function ttsSpeak(text, { awaitMode = false, colloquial = false, voice = null, provider = null } = {}) {
    const generation = ttsPlayer.generation;
    const cancelled = () => ttsPlayer.cancelled || generation !== ttsPlayer.generation;
    ttsPlayer.cancelled = false;
    ttsPlayer.paused = false;
    if (!text)
        return;
    if (state.config?.ttsModelRef && state.config?.voiceBinding?.error) {
        showTTSError(state.config.voiceBinding.error);
        return;
    }
    if (!ttsWantsEdge(provider)) {
        return awaitMode ? webSpeakAwait(text) : webSpeakReply(text);
    }
    let spoken = text;
    if (colloquial) {
        try {
            const mode = (state.config && state.config.voiceReplyVerbosity) || 'brief';
            const r = await api('/tts/colloquialize', { method: 'POST', body: JSON.stringify({ text, mode }) });
            if (r && r.spoken)
                spoken = r.spoken;
        }
        catch (_) {
            spoken = text;
        }
    }
    const selected = provider || effectiveVoiceProvider();
    const segs = ['qwen', 'openai'].includes(selected) ? qwenTTSSegments(spoken) : ttsSegments(spoken);
    if (!segs.length || cancelled())
        return;
    let index = 0;
    try {
        for (; index < segs.length; index++) {
            if (cancelled())
                return;
            if (awaitMode && narration.active && narration.paused)
                await new Promise((res) => { ttsPlayer._wake = res; });
            if (cancelled())
                return;
            ttsPlaybackStatus('synthesizing');
            const url = await ttsEdgeSynthOne(segs[index], voice, selected);
            if (cancelled()) {
                URL.revokeObjectURL(url);
                return;
            }
            await ttsPlayOne(url, selected);
        }
        state.ttsLastError = '';
        if (!cancelled())
            ttsPlaybackStatus('complete');
    }
    catch (error) {
        if (cancelled())
            return; // A user's interruption must never start another voice.
        const fallback = !['qwen', 'openai', 'mimo'].includes(selected) || state.config?.ttsBrowserFallback === true;
        const reason = error.name === 'AbortError' ? t('语音合成超时') : String(error.message || t('语音播放失败'));
        showTTSError(reason + ' · ' + t(fallback ? '已切换浏览器语音' : '已保留文字，未切换机械声'));
        if (!fallback)
            return;
        const remaining = segs.slice(index).join('');
        if (awaitMode)
            return webSpeakAwait(remaining);
        return webSpeakReply(remaining);
    }
}
/* ── 浏览器 Web Speech 兜底（macOS 常回落 Ting-Ting 机械音，仅作降级） ── */
function webSpeakReply(text) {
    if (!text || !('speechSynthesis' in window))
        return;
    const segs = ttsSegments(text);
    if (!segs.length)
        return;
    const synth = window.speechSynthesis;
    synth.cancel();
    const voice = pickVoiceForGender(null);
    const isMale = false;
    const basePitch = isMale ? 0.99 : 1.1;
    const baseRate = 1.04;
    let i = 0;
    let stopped = false; // ttsCancel()/锁屏/停止按钮 → 终止整条朗读链
    function next() {
        if (stopped || i >= segs.length)
            return;
        const seg = segs[i];
        const u = new SpeechSynthesisUtterance(seg);
        u.onstart = u.onresume = () => window.aideAvatarSignal?.('speaking', true);
        u.onpause = () => window.aideAvatarSignal?.('speaking', false);
        u.lang = 'zh-CN';
        if (voice)
            u.voice = voice;
        const ask = /[?？]\s*$/.test(seg);
        const exclaim = /[!！]\s*$/.test(seg);
        const clause = /[，,、；;：:]\s*$/.test(seg);
        u.pitch = ask ? basePitch + 0.14 : exclaim ? basePitch + 0.06 : basePitch;
        u.rate = exclaim ? baseRate + 0.07 : ask ? baseRate - 0.04 : baseRate;
        u.volume = 1;
        u.onend = () => { window.aideAvatarSignal?.('speaking', false); if (stopped)
            return; const pause = ask ? 200 : clause ? 95 : 175; i++; setTimeout(next, pause); };
        u.onerror = (ev) => {
            window.aideAvatarSignal?.('speaking', false);
            // canceled/interrupted/aborted 是主动取消，必须停链，不再排队下一句
            const kind = ev && ev.error;
            if (kind === 'canceled' || kind === 'interrupted' || kind === 'aborted') {
                stopped = true;
                return;
            }
            i++;
            next();
        };
        synth.speak(u);
    }
    next();
}
// 对话回复入口（调用点零改动）：先口语化改写，再 edge 神经音，失败降级 Web Speech。
function speakReply(text) {
    if (!state.config || !state.config.voiceReplyEnabled)
        return;
    ttsSpeak(text, { awaitMode: false, colloquial: true });
}
async function typeIntoPrompt(text) {
    const prompt = $('prompt');
    prompt.value = '';
    prompt.focus();
    for (let i = 1; i <= text.length; i++) {
        prompt.value = text.slice(0, i);
        prompt.scrollTop = prompt.scrollHeight;
        await new Promise((r) => setTimeout(r, 22));
    }
}
// 小秘持续会话：语音直接进入助理工具循环，保留手工输入草稿。
const xiaomiDictation = { get active() { return !!window.aideAssistantLive?.snapshot().enabled; }, get starting() { return window.aideAssistantLive?.snapshot().phase === 'requesting'; } };
function stopXiaomiDictation() { window.aideAssistantLive?.setMicrophone(false); }
async function startXiaomiDictation() { ttsUnlockAudio(); if (!window.aideAssistantLive)
    initAssistantLive(); await window.aideAssistantLive?.start(true); }
function initAssistantLive() {
    if (!window.AideAssistantLive || window.aideAssistantLive)
        return;
    const work = el('details', 'assistant-work-summary');
    work.id = 'assistant-work-summary';
    const workTitle = el('summary', '', t('工作统筹'));
    const workItems = el('div', 'assistant-work-items');
    work.append(workTitle, workItems);
    document.querySelector('.composer-wrap')?.prepend(work);
    const approvals = el('section', 'assistant-work-summary assistant-approval-notice');
    approvals.hidden = true;
    work.before(approvals);
    const approvalTitle = el('strong', '');
    const approvalLinks = el('div', 'assistant-approval-links');
    approvals.append(approvalTitle, approvalLinks);
    let pendingApprovals = [], approvalScope = '';
    const approvalVisibility = () => { approvals.hidden = approvalScope !== recoveryScope() || !pendingApprovals.length || !valid() || state.session?.kind !== 'assistant'; };
    const valid = () => !!assistantEntrySession?.id && !lockScreen.locked && $('lock-screen').hidden && !$('login-dialog').open;
    const names = { off: '等待身份验证', requesting: '正在连接语音', listening: '持续聆听中', thinking: '正在统筹处理', speaking: '正在汇报', watching: '工作统筹中', paused: '等待连接恢复', recovering: '连接恢复中，工作记录已保留' };
    const paintWork = (events) => {
        approvalScope = recoveryScope();
        pendingApprovals = events.filter((item) => item.kind === 'approval');
        approvalVisibility();
        approvalTitle.textContent = t('{0} 项待人工审批', pendingApprovals.length);
        approvalLinks.replaceChildren();
        for (const event of pendingApprovals.slice(0, 5)) {
            const link = el('button', 'quiet', t('会话 #{0}', event.sessionNumber));
            link.type = 'button';
            link.onclick = action(() => selectSession(event.sessionId));
            approvalLinks.append(link);
        }
        if (pendingApprovals.length > 5) {
            const more = el('button', 'quiet', t('查看全部'));
            more.type = 'button';
            more.onclick = () => { work.open = true; };
            approvalLinks.append(more);
        }
        workItems.replaceChildren();
        const items = events.filter((item) => item.kind !== 'approval').sort((a, b) => (b.priority || 0) - (a.priority || 0));
        const urgent = items.filter((item) => item.priority >= 3).length;
        workTitle.textContent = t('工作统筹') + ' · ' + (items.length ? t('{0} 项跟进', items.length) : t('暂无待跟进工作')) + (urgent ? ' · ' + t('{0} 项待处理', urgent) : '');
        if (!items.length)
            workItems.append(el('small', '', t('交办工作后自动跟进，空闲时可以直接和我聊天。')));
        for (const event of [...pendingApprovals, ...items.slice(0, 8)]) {
            const row = el('div', 'assistant-work-item');
            const label = event.sessionId ? el('button', 'quiet', event.text) : el('span', '', event.text);
            if (event.sessionId) {
                label.type = 'button';
                label.onclick = action(() => selectSession(event.sessionId));
            }
            row.append(label);
            if (event.delivery?.state === 'delivered')
                row.append(el('small', '', t('已核验交付') + ' · ' + event.delivery.artifacts.join(' · ')));
            if (event.blocker)
                row.append(el('small', 'assistant-work-blocker', t('阻塞') + '：' + event.blocker));
            if (event.nextAction)
                row.append(el('small', '', t('下一步') + '：' + t(event.nextAction)));
            if (event.detail)
                row.append(el('small', '', event.detail));
            workItems.append(row);
        }
    };
    const paint = () => {
        approvalVisibility();
        let value = (window.aideAssistantCall?.active() ? window.aideAssistantRealtime?.snapshot() : window.aideAssistantLive?.snapshot()) || { enabled: false, phase: 'off' };
        window.aideAssistantCall?.paint(value);
        void window.aideAssistantMemory?.sync();
        value = (window.aideAssistantCall?.active() ? window.aideAssistantRealtime?.snapshot() : window.aideAssistantLive?.snapshot()) || value;
        work.hidden = state.session?.kind !== 'assistant';
        if (state.session?.kind !== 'assistant' && !value.enabled) {
            $('voice-btn').setAttribute('aria-label', t('语音输入'));
            return;
        }
        if (value.enabled && value.microphone && state.session?.kind === 'assistant') {
            if (value.phase !== 'listening')
                voice.interim = '';
            $('voice-panel').classList.toggle('hidden', !!window.aideAssistantCall?.active());
            $('voice-title').textContent = voice.name();
            voiceSetStatus(value.phase === 'listening' ? 'listening' : 'standby', t(names[value.phase] || '工作统筹中'));
        }
        else {
            $('voice-panel').classList.add('hidden');
        }
        if (assistantEntrySession)
            $('assistant-entry')?.querySelector('.assistant-entry-dot')?.classList.toggle('live', value.enabled && !value.paused);
        $('voice-btn').classList.toggle('recording', value.enabled && value.microphone && !value.paused);
        $('voice-btn').setAttribute('aria-label', t(value.enabled && value.microphone ? '结束持续语音' : '开始持续语音'));
    };
    let initiativeQuiet = false;
    window.aideAssistantLive = window.AideAssistantLive.create({ valid, state: paint,
        loadSeen: () => { try {
            return JSON.parse(sessionStorage.getItem('assistant-work-seen:' + assistantEntrySession.id) || '[]');
        }
        catch (_) {
            return [];
        } },
        saveSeen: (ids) => { try {
            sessionStorage.setItem('assistant-work-seen:' + assistantEntrySession.id, JSON.stringify(ids));
        }
        catch (_) { } },
        openMicrophone: async () => {
            const Ctor = window.SpeechRecognition || window.webkitSpeechRecognition;
            if (!Ctor)
                throw new Error(t('当前浏览器不支持语音识别'));
            const recognition = new Ctor();
            recognition.lang = document.documentElement.lang.startsWith('en') ? 'en-US' : 'zh-CN';
            recognition.continuous = true;
            recognition.interimResults = true;
            const device = state.config?.voiceInputDevice;
            let stream = null;
            if (navigator.mediaDevices?.getUserMedia)
                stream = await navigator.mediaDevices.getUserMedia({ audio: { ...(device ? { deviceId: { exact: device } } : {}), echoCancellation: true, noiseSuppression: true, autoGainControl: true } });
            return { recognition, stream };
        },
        send: (text, signal) => api(`/sessions/${state.session.id}/assistant-message`, { method: 'POST', signal, body: JSON.stringify({ text, inputSource: window.aideAssistantCall?.active() ? 'call' : 'voice', avatarFeedback: !!window.aideAvatarEnabled?.() }) }),
        reply: async (result, text) => { voiceLog('sent', text); if (result.avatarCue)
            window.aideAvatarCue?.(result.avatarCue); if (result.reply)
            voiceLog('reply', result.reply); const id = state.session?.id; if (id)
            await selectSession(id); },
        watch: async () => {
            const id = assistantEntrySession.id, scope = recoveryScope();
            const result = await api(`/sessions/${id}/assistant-watch`);
            initiativeQuiet = !!result.proactiveQuiet;
            if (state.session?.kind === 'assistant')
                await refreshAssistantResults();
            return scope === recoveryScope() && id === assistantEntrySession?.id ? (result.events || []) : [];
        },
        canInitiate: () => !initiativeQuiet && state.session?.kind === 'assistant' && document.visibilityState !== 'hidden' && !window.aideAssistantCall?.active() && !$('prompt').value.trim() && !narration.active && !ttsPlayer._audio && !ttsPlayer._ctrl && !window.speechSynthesis?.speaking && !$('login-dialog').open,
        initiative: (signal) => api(`/sessions/${assistantEntrySession.id}/assistant-initiative`, { method: 'POST', signal, body: '{}' }),
        proactiveReply: async (text) => { voiceLog('reply', text, t('主动交流')); const id = state.session?.id; if (id)
            await selectSession(id); },
        work: paintWork,
        approvals: (events) => toast(events.length === 1 ? t('会话 #{0} 需要人工审批', events[0].sessionNumber) : t('{0} 项待人工审批', events.length)),
        announceEvents: () => !initiativeQuiet && !window.aideAssistantCall?.active(),
        deferRecognitionEnd: () => !!window.aideAssistantCall?.active(),
        turnDelay: (text, interim) => {
            if (!window.aideAssistantCall?.active())
                return 1100;
            if (/(?:我比较|我觉得|就是|因为|但是|然后|之后|之前|如果|假如|所以|一个|一种|想要)[，,\s]*$/.test(text))
                return 1800;
            return interim ? 1200 : 650;
        },
        events: (events) => { for (const event of events)
            if (event.kind !== 'task')
                voiceLog('reply', event.text, t('主动跟进')); },
        speak: (text) => !window.aideAssistantCall?.active() && state.config?.voiceReplyEnabled && document.visibilityState !== 'hidden' ? ttsSpeak(stripMarkdownForSpeech(text), { awaitMode: true, colloquial: false }) : Promise.resolve(),
        interrupted: () => { voiceLog('standby', t('已打断，正在听你说')); },
        cancelSpeech: ttsCancel, error: (message) => { if (message)
            toast(t(message)); },
        transcript: (final, interim) => { voice.interim = final + interim; voiceRenderStatus(); }
    });
    for (const type of ['keydown', 'pointerdown'])
        document.addEventListener(type, () => window.aideAssistantLive?.activity(), { passive: true });
    window.aideAssistantLiveSync = () => { if (!valid())
        return; const value = window.aideAssistantLive.snapshot(); if (!value.enabled)
        void window.aideAssistantLive.start(false);
    else if (value.paused)
        window.aideAssistantLive.resume(); paint(); };
    if (window.AideAssistantRealtime) {
        window.aideAssistantRealtime = window.AideAssistantRealtime.create({
            valid: () => valid() && state.session?.kind === 'assistant' && document.visibilityState !== 'hidden',
            session: () => assistantEntrySession.id, token: () => state.token, device: () => state.config?.voiceInputDevice,
            preflight: () => api(`/sessions/${assistantEntrySession.id}/assistant-call`),
            voip: () => api('/voip/settings'),
            state: paint, beforeStart: () => { ttsCancel(); window.aideAssistantLive.stop(); },
            ready: () => { window.aideAssistantLive.start(false); },
            approval: (value) => window.aideAssistantCall?.approval?.(value),
            transcript: (role, text) => { voice.interim = text; voiceRenderStatus(); window.aideAssistantCall?.caption?.(text); },
            turn: () => { const id = state.session?.id; if (id)
                void selectSession(id); }, error: (message) => toast(t(message))
        });
    }
    if (window.AideAssistantCall) {
        window.aideAssistantCall = window.AideAssistantCall.create({
            translate: t, valid: () => valid() && state.session?.kind === 'assistant',
            supported: () => !!(navigator.mediaDevices?.getUserMedia && (window.AudioContext || window.webkitAudioContext) && window.AudioWorkletNode && window.WebSocket),
            live: () => window.aideAssistantRealtime, unlockAudio: ttsUnlockAudio, cancelSpeech: ttsCancel, error: toast
        });
        work.before(window.aideAssistantCall.element);
        window.aideAssistantCall.element.classList.add('composer-call-panel');
        document.querySelector('.input-actions')?.prepend(window.aideAssistantCall.entry);
    }
    if (window.AideAssistantMemory) {
        window.aideAssistantMemory = window.AideAssistantMemory.create({ translate: t, valid: () => valid() && state.session?.kind === 'assistant', session: () => assistantEntrySession?.id, engine: () => state.config?.assistantEngine || '', api: (id, data) => api(`/sessions/${id}/assistant-memory`, { method: 'POST', body: JSON.stringify(data) }) });
        work.before(window.aideAssistantMemory.element);
        document.querySelector('.input-actions')?.prepend(window.aideAssistantMemory.entry);
    }
    window.aideAssistantLiveUI = paint;
    paintWork([]);
    paint();
    window.addEventListener('pagehide', () => { window.aideAssistantCall?.end(); window.aideAssistantLive.stop(); });
    document.addEventListener('visibilitychange', () => { if (document.visibilityState === 'hidden') {
        window.aideAssistantCall?.end();
        window.aideAssistantLive.setMicrophone(false);
        ttsCancel();
    }
    else
        window.aideAssistantLiveSync(); });
}
if (window.AideAssistantLive)
    initAssistantLive();
async function voiceStart() {
    if (voice.starting || voice.listening)
        return;
    const Ctor = window.SpeechRecognition || window.webkitSpeechRecognition;
    voice.starting = true;
    const startToken = ++voice.startToken;
    voice.listening = false;
    voice.standby = false;
    voice.halted = false;
    voice.buffer = '';
    voice.interim = '';
    voice.queue = [];
    voice.log = [];
    $('voice-title').textContent = voice.name();
    $('voice-panel').classList.remove('hidden');
    voiceRenderLog();
    voiceSetStatus('requesting', t('正在请求麦克风…'));
    $('voice-btn').classList.remove('recording');
    if (!voice.supported || !Ctor) {
        voice.starting = false;
        const message = t('当前浏览器不支持语音识别，请用 Chrome/Edge，并通过 HTTPS 或 localhost 访问');
        voiceSetStatus('standby', message);
        toast(message);
        return;
    }
    try {
        const micReady = await voiceOpenMicStream(startToken);
        if (!micReady || !voice.starting || startToken !== voice.startToken)
            return;
    }
    catch (_) {
        voice.starting = false;
        voiceSetStatus('standby', t('无法访问麦克风，请检查权限后重试'));
        toast(t('无法访问麦克风，请检查权限后重试'));
        return;
    }
    const rec = new Ctor();
    rec.lang = 'zh-CN';
    rec.continuous = true;
    rec.interimResults = true;
    voice.recognition = rec;
    ttsCancel();
    rec.onstart = () => {
        if (startToken !== voice.startToken || voice.recognition !== rec)
            return;
        voice.starting = false;
        voice.listening = true;
        $('voice-btn').classList.add('recording');
        voiceSetStatus('listening', t('聆听中…说完一句会自动发送'));
    };
    rec.onresult = (e) => {
        if (startToken !== voice.startToken)
            return;
        let interim = '';
        for (let i = e.resultIndex; i < e.results.length; i++) {
            const r = e.results[i];
            if (r.isFinal)
                voice.buffer += r[0].transcript;
            else
                interim += r[0].transcript;
        }
        voice.interim = interim;
        voice.queue.push(...voiceExtractSentences());
        voiceRenderLog();
        voiceDrainQueue();
        voiceArmPauseFlush();
    };
    rec.onerror = (e) => {
        if (startToken !== voice.startToken)
            return;
        voice.starting = false;
        voice.listening = false;
        voiceReleaseMicStream();
        $('voice-btn').classList.remove('recording');
        const denied = e.error === 'not-allowed' || e.error === 'service-not-allowed';
        const message = denied ? t('麦克风权限被拒绝，请在浏览器地址栏允许麦克风访问后重试') : t('语音识别暂不可用，请检查麦克风后重试');
        voiceSetStatus('standby', message);
        toast(message);
    };
    rec.onend = () => {
        if (startToken !== voice.startToken)
            return;
        // 不自动重启监听：说完一句后停止，需要用户手动点麦克风再次开始
        voice.listening = false;
        voiceReleaseMicStream();
        $('voice-btn').classList.remove('recording');
        voiceSetStatus('standby', t('聆听结束，点击麦克风再次开始'));
    };
    try {
        const audioTrack = voice.micStream?.getAudioTracks?.()[0];
        if (audioTrack) {
            try {
                rec.start(audioTrack);
            }
            catch (_) {
                voiceReleaseMicStream();
                toast(t('当前浏览器不支持所选麦克风，将使用系统默认'));
                rec.start();
            }
        }
        else
            rec.start();
    }
    catch (_) {
        voice.starting = false;
        voice.listening = false;
        voiceReleaseMicStream();
        $('voice-btn').classList.remove('recording');
        const message = t('无法启动语音识别，请检查麦克风后重试');
        voiceSetStatus('standby', message);
        toast(message);
    }
}
function voiceStopAndFlush() {
    clearTimeout(voice.timer);
    voice.starting = false;
    voice.startToken++;
    voiceReleaseMicStream();
    voice.listening = false;
    if (voice.recognition) {
        try {
            voice.recognition.onend = null;
            voice.recognition.stop();
        }
        catch (_) { }
    }
    $('voice-btn').classList.remove('recording');
    voice.interim = '';
    const rest = voice.buffer.trim();
    voice.buffer = '';
    if (rest.length >= 2) {
        voice.queue.push(rest);
        voiceDrainQueue();
    }
    // 停止即收起：自动隐藏小秘面板（剩余句子仍会异步发送），下次点麦克风重新唤起
    $('voice-panel').classList.add('hidden');
}
// 硬停止：取消一切——停朗读、清空队列/缓冲、不再发送、不触发新 run。绑定面板"停止"按钮。
function voiceHardStop() {
    clearTimeout(voice.timer);
    voice.starting = false;
    voice.startToken++;
    voiceReleaseMicStream();
    ttsCancel(); // 立即停神经音 + 浏览器机械音朗读
    voice.halted = true;
    voice.queue = [];
    voice.buffer = '';
    voice.interim = '';
    voice.awaitingReply = false;
    if (voice.recognition) {
        try {
            voice.recognition.onend = null;
            voice.recognition.abort();
        }
        catch (_) { }
    }
    voice.listening = false;
    voice.standby = false;
    $('voice-btn').classList.remove('recording');
    $('voice-panel').classList.add('hidden');
}
function voiceClose() {
    clearTimeout(voice.timer);
    voice.starting = false;
    voice.startToken++;
    voiceReleaseMicStream();
    ttsCancel();
    voice.listening = false;
    voice.standby = false;
    if (voice.recognition) {
        try {
            voice.recognition.onend = null;
            voice.recognition.abort();
        }
        catch (_) { }
    }
    $('voice-btn').classList.remove('recording');
    $('voice-panel').classList.add('hidden');
}
// 选定麦克风：获取 exact deviceId 的音频流；支持 start(audioTrack) 的浏览器会将所选轨道传给识别器。
async function voiceOpenMicStream(startToken) {
    voiceReleaseMicStream();
    const dev = state.config && state.config.voiceInputDevice;
    if (!dev || !navigator.mediaDevices || !navigator.mediaDevices.getUserMedia)
        return true;
    try {
        const stream = await navigator.mediaDevices.getUserMedia({ audio: { deviceId: { exact: dev } } });
        if (startToken !== voice.startToken || !voice.starting) {
            try {
                stream.getTracks().forEach((tk) => tk.stop());
            }
            catch (_) { }
            return false;
        }
        voice.micStream = stream;
    }
    catch (_) {
        voice.micStream = null;
        toast(t('无法使用所选麦克风，将使用系统默认'));
    }
    return true;
}
function voiceReleaseMicStream() {
    if (voice.micStream) {
        try {
            voice.micStream.getTracks().forEach((tk) => tk.stop());
        }
        catch (_) { }
        voice.micStream = null;
    }
}
$('voice-btn').onclick = action(() => {
    if (state.session?.kind === 'assistant') {
        if (window.aideAssistantCall?.active()) {
            window.aideAssistantCall.end();
            return;
        }
        window.aideAssistantLive?.snapshot().microphone ? stopXiaomiDictation() : startXiaomiDictation();
        return;
    }
    // 主会话和小秘会话统一进入小秘语音：实时断句、AI 甄别并直接发送。
    (voice.listening || voice.starting) ? voiceStopAndFlush() : voiceStart();
});
$('voice-stop').onclick = action(() => {
    if (state.session?.kind === 'assistant') {
        stopXiaomiDictation();
        ttsCancel();
    }
    else
        voiceHardStop();
});
// ===== 小秘语音导览：朗读 AI 输出并自动滚动跟随；讲方案时先打开产物文件再讲解 =====
const narration = { active: false, steps: [], index: 0, paused: false, cancelled: false, jump: 0 };
function narrSleep(ms) { return new Promise((r) => setTimeout(r, ms)); }
function stripMarkdownForSpeech(src) {
    let s = String(src || '');
    s = s.replace(/```mermaid[\s\S]*?```/gi, t('，流程图如下，'));
    s = s.replace(/```[a-zA-Z]*[\s\S]*?```/g, t('，相关代码见屏幕，'));
    s = s.replace(/!\[[^\]]*\]\([^)]*\)/g, '');
    s = s.replace(/\[([^\]]+)\]\([^)]*\)/g, '$1');
    s = s.replace(/^\s{0,3}#{1,6}\s*/gm, '');
    s = s.replace(/^\s*> ?/gm, '');
    s = s.replace(/[*_~|`]/g, '');
    s = s.replace(/^\s*[-+]\s+/gm, '');
    s = s.replace(/<\/?[a-zA-Z][^>]*>/g, '');
    s = s.replace(/[ \t]+\n/g, '\n').replace(/\n{2,}/g, '。').replace(/\n/g, '，');
    return s.replace(/，{2,}/g, '，').replace(/。{2,}/g, '。').replace(/\s+/g, ' ');
}
function toolPathOf(tu) {
    try {
        const a = JSON.parse(tu.args || '{}');
        return { path: a.path, source: a.source, root: a.root };
    }
    catch (_) {
        return { path: '' };
    }
}
function buildNarrationSteps(scopeRunId) {
    const s = state.session;
    const steps = [];
    if (!s)
        return steps;
    for (const run of (s.runs || [])) {
        if (scopeRunId && run.id !== scopeRunId)
            continue;
        let md = '';
        for (const st of (run.steps || []))
            if (st.content)
                md += st.content + '\n';
        const text = stripMarkdownForSpeech(md).trim();
        const opened = new Set();
        for (const tu of (run.toolUses || [])) {
            if (/create_diagram|write_file/.test(tu.tool || '')) {
                const p = toolPathOf(tu);
                if (p.path && !opened.has(p.path)) {
                    opened.add(p.path);
                    steps.push({ kind: 'openFile', path: p.path, source: p.source || '', root: p.root || 'workspace' });
                }
            }
        }
        if (text)
            steps.push({ kind: 'speak', runId: run.id, text: text.slice(0, 4000) });
    }
    return steps;
}
function narrationGate() {
    return new Promise((res) => {
        (function chk() {
            if (narration.cancelled)
                return res();
            if (!narration.paused)
                return res();
            setTimeout(chk, 180);
        })();
    });
}
// 浏览器 Web Speech 导览讲解兜底（await 版）
function webSpeakAwait(text) {
    const generation = ttsPlayer.generation;
    return new Promise((resolve) => {
        let timer;
        const res = () => { clearInterval(timer); resolve(); };
        timer = setInterval(() => { if (ttsPlayer.cancelled || generation !== ttsPlayer.generation)
            res(); }, 80);
        if (!('speechSynthesis' in window)) {
            narrSleep(500).then(res);
            return;
        }
        const segs = ttsSegments(text);
        if (!segs.length)
            return res();
        const synth = window.speechSynthesis;
        synth.cancel();
        const vc = pickVoiceForGender(null);
        const isMale = false;
        const basePitch = isMale ? 0.99 : 1.1, baseRate = 1.04;
        let i = 0;
        function step() {
            if (ttsPlayer.cancelled || generation !== ttsPlayer.generation || (narration.active && narration.cancelled)) {
                try {
                    synth.cancel();
                }
                catch (_) { }
                return res();
            }
            if (i >= segs.length)
                return res();
            const seg = segs[i];
            const u = new SpeechSynthesisUtterance(seg);
            u.onstart = u.onresume = () => window.aideAvatarSignal?.('speaking', true);
            u.onpause = () => window.aideAvatarSignal?.('speaking', false);
            u.lang = 'zh-CN';
            if (vc)
                u.voice = vc;
            const ask = /[?？]\s*$/.test(seg), ex = /[!！]\s*$/.test(seg), clause = /[，,、；;：:]\s*$/.test(seg);
            u.pitch = ask ? basePitch + 0.14 : ex ? basePitch + 0.06 : basePitch;
            u.rate = ex ? baseRate + 0.07 : ask ? baseRate - 0.04 : baseRate;
            u.onend = () => { window.aideAvatarSignal?.('speaking', false); const pause = ask ? 200 : clause ? 95 : 175; i++; setTimeout(next, pause); };
            u.onerror = () => { window.aideAvatarSignal?.('speaking', false); i++; next(); };
            synth.speak(u);
        }
        function next() {
            if (ttsPlayer.cancelled || generation !== ttsPlayer.generation || (narration.active && narration.cancelled)) {
                try {
                    synth.cancel();
                }
                catch (_) { }
                return res();
            }
            if (narration.active && narration.paused) {
                try {
                    synth.pause();
                }
                catch (_) { }
                (function w() {
                    if (ttsPlayer.cancelled || generation !== ttsPlayer.generation || (narration.active && narration.cancelled)) {
                        try {
                            synth.cancel();
                        }
                        catch (_) { }
                        return res();
                    }
                    if (narration.active && narration.paused)
                        return setTimeout(w, 180);
                    try {
                        synth.resume();
                    }
                    catch (_) { }
                    step();
                })();
                return;
            }
            step();
        }
        next();
    });
}
// 导览讲解入口（调用点零改动）：edge 神经音，文本已由 voice-narrate 口语化，不再改写；失败降级 Web Speech。
function speakAwait(text) {
    return ttsSpeak(text, { awaitMode: true, colloquial: false });
}
async function focusRunInChat(runId) {
    if ($('editor-dialog').open) {
        try {
            $('editor-dialog').close();
        }
        catch (_) { }
        await narrSleep(260);
    }
    document.querySelectorAll('.narration-highlight').forEach((x) => x.classList.remove('narration-highlight'));
    const art = document.querySelector('article.run[data-run="' + CSS.escape(runId) + '"]');
    if (art) {
        art.classList.add('narration-highlight');
        art.scrollIntoView({ behavior: window.aideUI?.scrollBehavior?.() ?? 'instant', block: 'center' });
        await narrSleep(480);
    }
    else {
        $('conversation').scrollTo({ top: $('conversation').scrollHeight, behavior: window.aideUI?.scrollBehavior?.() ?? 'instant' });
    }
}
async function doOpenForNarration(st) {
    state.root = st.root || 'workspace';
    state.source = st.source || '';
    try {
        await openFile(st.path);
    }
    catch (e) {
        toast(t('打开文件失败：') + st.path);
    }
    await narrSleep(650);
}
function updateNarrationBar() {
    $('narr-progress').textContent = (narration.index + 1) + ' / ' + narration.steps.length;
    $('narr-play').textContent = narration.paused ? '▶' : '❚❚';
}
function showNarrationBar() { $('narration-bar').classList.remove('hidden'); }
function hideNarrationBar() { $('narration-bar').classList.add('hidden'); }
async function startNarration(scopeRunId) {
    if (narration.active) {
        narration.cancelled = true;
        ttsCancel();
        await narrSleep(120);
    }
    let steps = buildNarrationSteps(scopeRunId);
    if (!steps.length) {
        toast(t('当前会话暂无可讲解的内容'));
        return false;
    }
    let speaks = null;
    try {
        const r = await api('/voice-narrate', { method: 'POST', body: JSON.stringify({ steps: steps.map((st) => ({ kind: st.kind, path: st.path || '', text: st.text || '' })) }) });
        speaks = r.speaks;
    }
    catch (_) {
        speaks = null;
    }
    steps = steps.map((st, i) => ({ ...st, speak: (speaks && speaks[i]) ? speaks[i] : (st.text || (t('我们先来看：') + (st.path || ''))) }));
    narration.active = true;
    Object.assign(narration, { steps, index: 0, paused: false, cancelled: false, jump: 0, userStopped: false });
    $('voice-panel').classList.remove('hidden');
    showNarrationBar();
    updateNarrationBar();
    runLoop(0);
    return true;
}
async function runLoop(from) {
    let i = from;
    while (i < narration.steps.length) {
        narration.index = i;
        updateNarrationBar();
        await narrationGate();
        if (narration.cancelled)
            break;
        const st = narration.steps[i];
        if (st.kind === 'openFile') {
            await doOpenForNarration(st);
            await narrationGate();
            if (narration.cancelled)
                break;
            if (st.speak)
                await speakAwait(st.speak);
            await narrSleep(200);
        }
        else {
            await focusRunInChat(st.runId);
            await narrationGate();
            if (narration.cancelled)
                break;
            await speakAwait(st.speak);
        }
        if (narration.cancelled)
            break;
        if (narration.jump) {
            i = narration.jump;
            narration.jump = 0;
            continue;
        }
        i++;
    }
    endNarration(!narration.userStopped); // 自然播完保持讲解模式；用户停止则取消
}
function endNarration(keepMode) {
    narration.active = false;
    narration.paused = false;
    narration.jump = 0;
    ttsCancel();
    document.querySelectorAll('.narration-highlight').forEach((x) => x.classList.remove('narration-highlight'));
    if ($('editor-dialog').open) {
        try {
            $('editor-dialog').close();
        }
        catch (_) { }
    }
    hideNarrationBar();
    if (!keepMode)
        setNarrateModeUI(false);
    if (!voice.listening && !narrateModeOn())
        $('voice-panel').classList.add('hidden');
}
function narrationJump(d) {
    if (!narration.active)
        return;
    const t = Math.max(0, Math.min(narration.steps.length - 1, narration.index + d));
    narration.paused = false;
    narration.jump = t;
    try {
        window.speechSynthesis.resume();
    }
    catch (_) { }
    ttsCancel();
}
$('voice-narrate').onclick = action(toggleNarrateMode);
$('narr-play').onclick = action(() => {
    if (!narration.active)
        return;
    narration.paused = !narration.paused;
    try {
        narration.paused ? window.speechSynthesis.pause() : window.speechSynthesis.resume();
    }
    catch (_) { }
    ttsPlayer.setPaused(narration.paused);
    updateNarrationBar();
});
$('narr-prev').onclick = action(() => narrationJump(-1));
$('narr-next').onclick = action(() => narrationJump(1));
$('narr-stop').onclick = action(() => {
    narration.cancelled = true;
    narration.userStopped = true;
    narration.paused = false;
    narration.jump = 0;
    try {
        window.speechSynthesis.resume();
    }
    catch (_) { }
    ttsCancel();
});
// ===== 讲解模式（勾选）：勾选后小秘主动滚动/开文件并口语讲解，输出完成自动朗读 =====
function narrateModeOn() { return $('voice-narrate').classList.contains('active'); }
function setNarrateModeUI(on) {
    const b = $('voice-narrate');
    b.classList.toggle('active', on);
    b.setAttribute('aria-pressed', on ? 'true' : 'false');
    // 手动“讲解”是当前页面内的临时模式，不写入跨会话持久设置。
}
async function toggleNarrateMode() {
    if (narrateModeOn()) {
        narration.cancelled = true;
        narration.userStopped = true;
        ttsCancel();
    }
    else {
        setNarrateModeUI(true);
        const ok = await startNarration();
        if (!ok)
            setNarrateModeUI(false);
    }
}
// 输出完成后自动讲解（无障碍自动朗读 或 讲解模式开启）；取消的会话不讲
function maybeAutoNarrate(runId) {
    const want = state.config?.accessibilityAutoRead || narrateModeOn();
    if (!want || !runId)
        return;
    setTimeout(action(async () => {
        if (state.session?.runs?.find((r) => r.id === runId)?.status === 'cancelled')
            return;
        startNarration(runId);
    }), 650);
}
try {
    localStorage.removeItem('aide.narrateMode');
}
catch (_) { } // 清除旧版遗留的跨会话讲解状态。
// ===== 主聊天消息「朗读」：显式点击触发，平直机械音（区别于小秘的灵动韵律 TTS）=====
const mech = { speaking: false, btn: null };
function mechanicalParts(text) {
    const flat = String(text || '').replace(/```[\s\S]*?```/g, t('，代码，')).replace(/[#*`>_~|]/g, '');
    const out = [];
    const re = /[^。！？.!?\n]+[。！？.!?\n]?/g;
    let m;
    while ((m = re.exec(flat))) {
        const x = m[0].trim();
        if (x)
            out.push(x.slice(0, 200));
    }
    return out.slice(0, 60);
}
function resetMechButtons() { document.querySelectorAll('.msg-btn-mech').forEach((b) => setMessageActionIcon(b, 'read', t('朗读'))); }
function toggleMechanicalRead(btn, text) {
    if (mech.speaking && mech.btn === btn) {
        ttsCancel();
        mech.speaking = false;
        setMessageActionIcon(btn, 'read', t('朗读'));
        return;
    }
    if (!('speechSynthesis' in window)) {
        toast(t('当前浏览器不支持语音合成'));
        return;
    }
    resetMechButtons();
    ttsPlayer.halt(); // 只停神经音播放器，避免与机械朗读互相打断
    if ('speechSynthesis' in window)
        window.speechSynthesis.cancel();
    const parts = mechanicalParts(text);
    if (!parts.length) {
        toast(t('没有可朗读的文本'));
        return;
    }
    mech.btn = btn;
    mech.speaking = true;
    setMessageActionIcon(btn, 'stop', t('停止'));
    let i = 0;
    let stopped = false;
    function next() {
        if (stopped)
            return;
        if (i >= parts.length) {
            mech.speaking = false;
            setMessageActionIcon(btn, 'read', t('朗读'));
            mech.btn = null;
            return;
        }
        const u = new SpeechSynthesisUtterance(parts[i]);
        u.onstart = u.onresume = () => window.aideAvatarSignal?.('speaking', true);
        u.onpause = () => window.aideAvatarSignal?.('speaking', false);
        u.lang = 'zh-CN';
        u.rate = 1;
        u.pitch = 1;
        u.volume = 1; // 固定参数、无停顿无语气 → 机械
        u.onend = () => { window.aideAvatarSignal?.('speaking', false); if (stopped)
            return; i++; next(); };
        u.onerror = (ev) => { window.aideAvatarSignal?.('speaking', false); const kind = ev && ev.error; if (kind === 'canceled' || kind === 'interrupted' || kind === 'aborted') {
            stopped = true;
            return;
        } i++; next(); };
        window.speechSynthesis.speak(u);
    }
    // speechSynthesis.cancel() 是异步的，立即 speak 首句会被吞掉，延迟 120ms 再开读
    setTimeout(next, 120);
}
// Capture edits before a settings section is detached. Serialize writes across
// controls so partial settings requests and their config reads cannot overtake.
let settingsWriteQueue = Promise.resolve();
const settingsAutosaves = new Set();
function settingsAutosave(wrap, read, { write, rollback, accepted, delay = 350 } = {}) {
    const status = el('small', 'settings-save-status');
    status.setAttribute('role', 'status');
    status.setAttribute('aria-live', 'polite');
    const retry = el('button', 'quiet', t('重试'));
    retry.type = 'button';
    retry.hidden = true;
    wrap.append(status, retry);
    let timer = 0, pending = null, failedValue = null, revision = 0, lastError = null, running = Promise.resolve();
    const send = () => {
        clearTimeout(timer);
        timer = 0;
        if (!pending)
            return running;
        const value = pending, version = revision;
        pending = null;
        lastError = null;
        status.textContent = t('正在保存…');
        retry.hidden = true;
        const job = settingsWriteQueue.catch(() => { }).then(async () => {
            if (write)
                await write(value);
            else {
                await api('/settings', { method: 'PUT', body: JSON.stringify(value) });
                Object.assign(state.config, value);
                await refreshConfig().catch(() => { });
            }
        });
        settingsWriteQueue = job.catch(() => { });
        running = job.then(() => { if (version === revision) {
            status.textContent = t('已保存');
            lastError = null;
            failedValue = null;
            retry.hidden = true;
            accepted?.();
        } }).catch((error) => {
            if (version === revision) {
                lastError = error;
                failedValue = value;
                status.textContent = t('保存失败：{0}', error.message || t('连接失败'));
                retry.hidden = false;
                rollback?.();
                if (!wrap.isConnected)
                    toast(status.textContent);
            }
            throw error;
        });
        // Event handlers do not leave an unhandled rejection. flush still rejects.
        running.catch(() => { });
        return running;
    };
    const controller = {
        change(immediate = true) { pending = structuredClone(read()); revision++; lastError = null; retry.hidden = true; status.textContent = t('等待保存…'); clearTimeout(timer); if (immediate)
            void send();
        else
            timer = setTimeout(send, delay); },
        async flush() { await send(); if (lastError)
            throw lastError; },
    };
    retry.onclick = () => { if (failedValue) {
        pending = structuredClone(failedValue);
        revision++;
        void send();
    }
    else
        controller.change(); };
    settingsAutosaves.add(controller);
    // A detached form can finish its already captured write; it cannot read a
    // later form's fields or refresh that form from an obsolete DOM snapshot.
    const cleanup = () => { if (!wrap.isConnected) {
        clearTimeout(timer);
        void send().catch(() => { });
        settingsAutosaves.delete(controller);
    } };
    controller.cleanup = cleanup;
    return controller;
}
async function flushSettingsAutosaves() { await Promise.all([...settingsAutosaves].map((save) => save.flush())); }
// 设置面板：语音助理名称输入
function renderVoiceNameControl() {
    const wrap = el('div', 'settings-control');
    const head = el('div', 'control-label');
    head.append(el('span', '', t('助理名称')));
    const input = el('input');
    input.type = 'text';
    input.maxLength = 12;
    input.placeholder = '小秘';
    input.value = voiceAssistantDisplayName();
    const row = el('div', 'voice-name-row');
    row.append(input);
    wrap.append(head, row, el('small', '', t('名称显示在侧栏和助理会话中，默认为「小秘」。')));
    const autosave = settingsAutosave(wrap, () => ({ voiceAssistantName: input.value.trim() || '小秘' }));
    input.oninput = () => autosave.change(false);
    input.onchange = () => autosave.change();
    input.onkeydown = (e) => { if (e.key === 'Enter') {
        e.preventDefault();
        void autosave.flush().catch(() => { });
    } };
    return wrap;
}
function renderXiaomiModelControl() {
    const wrap = el('div', 'settings-control');
    wrap.append(el('div', 'control-label', t('助理模型')));
    const source = el('select');
    source.setAttribute('aria-label', t('助理模型'));
    source.disabled = true;
    const add = (value, label) => { const o = el('option', '', label); o.value = value; source.append(o); };
    const models = (state.config?.models || []).filter((model) => model.supportsAssistant !== false);
    add('inherit', t('跟随工作台当前模型'));
    for (const m of models)
        add('model:' + m.id, [m.name || m.id, modelProviderName(m.providerId)].filter(Boolean).join(' · '));
    wrap.append(source, el('small', 'muted', t('使用模型设置中已配置的厂商与密钥，不影响工作台当前模型。')));
    const fallback = el('small', 'muted', '');
    wrap.append(fallback);
    const save = settingsAutosave(wrap, () => ({ source: source.value.startsWith('model:') ? 'configured' : source.value, model: source.value.startsWith('model:') ? source.value.slice(6) : '' }), { write: async (payload) => {
            state.xiaomiModelSettings = await api('/xiaomi/model', { method: 'PUT', body: JSON.stringify(payload) });
            fallback.textContent = '';
            refreshStrategyUI();
        } });
    api('/xiaomi/model').then((cfg) => {
        state.xiaomiModelSettings = cfg;
        refreshStrategyUI();
        if (cfg.source === 'custom')
            add('custom', t('原有独立模型') + ' · ' + cfg.model);
        if (cfg.source === 'configured' && !models.some((m) => m.id === cfg.model)) {
            add('model:' + cfg.model, t('已不可用：{0}', cfg.model));
            source.lastElementChild.disabled = true;
        }
        if (cfg.fallbackModel)
            fallback.textContent = t('原助理模型无法调用工具，当前使用 {0}。', cfg.fallbackModel);
        source.value = cfg.fallbackModel ? 'inherit' : cfg.source === 'configured' ? 'model:' + cfg.model : cfg.source || 'inherit';
        source.disabled = false;
    }).catch((e) => toast(e.message));
    source.onchange = () => { if (source.value !== 'custom')
        save.change(); };
    return wrap;
}
controlRenderers['xiaomi-model'] = renderXiaomiModelControl;
function renderAssistantApprovalControl() {
    const wrap = el('div', 'settings-control');
    const row = el('label', 'voice-reply-row');
    const checkbox = el('input');
    checkbox.type = 'checkbox';
    checkbox.checked = !!state.config?.assistantAutoReview;
    row.append(checkbox, el('span', '', t('允许助理代审交办任务')));
    wrap.append(el('div', 'control-label', t('助理审批')), row, el('small', '', t('作用于助理交办的任务及其子任务，复用独立审批器判断具体命令和新文件提案并记录原因。无法确认授权、现有文件覆盖或受保护操作交由用户决定；不会代答业务澄清、指纹验证或消息邀请。关闭后遵循工作台原有审批模式。')));
    const autosave = settingsAutosave(wrap, () => ({ assistantAutoReview: checkbox.checked }), { rollback: () => { checkbox.checked = !!state.config?.assistantAutoReview; } });
    checkbox.onchange = () => autosave.change();
    return wrap;
}
controlRenderers['assistant-approval'] = renderAssistantApprovalControl;
// voice-history 控制项已移除：小秘对话入口从设置面板删除
function renderVoiceReplyControl() {
    const wrap = el('div', 'settings-control');
    const head = el('div', 'control-label');
    head.append(el('span', '', t('语音回复')));
    const row = el('div', 'voice-reply-row voice-reply-options');
    const toggle = el('input');
    toggle.type = 'checkbox';
    toggle.checked = !!(state.config && state.config.voiceReplyEnabled);
    const verb = el('select');
    const vb = el('option', '', t('简要概括（默认）'));
    vb.value = 'brief';
    const vf = el('option', '', t('完整朗读'));
    vf.value = 'full';
    verb.append(vb, vf);
    verb.value = (state.config && state.config.voiceReplyVerbosity) || 'brief';
    row.append(toggle, el('span', '', t('语音回复')), verb);
    wrap.append(head, row, el('small', '', t('模型回复按所选语音模型与音色朗读。简要概括抓结论和数字，完整朗读不删减。')));
    const autosave = settingsAutosave(wrap, () => ({ voiceReplyEnabled: toggle.checked, voiceReplyVerbosity: verb.value }));
    toggle.onchange = verb.onchange = () => autosave.change();
    return wrap;
}
controlRenderers['voice-reply'] = renderVoiceReplyControl;
// 设置 → 小秘发送调度（#41）：默认排队/插队 + 插队敏感度（冷却窗口）
function renderVoiceDispatchControl() {
    const wrap = el('div', 'settings-control');
    const head = el('div', 'control-label');
    head.append(el('span', '', t('发送调度')));
    const cfg = state.config || {};
    const row = el('div', 'voice-reply-row voice-dispatch-row');
    row.append(el('span', '', t('默认发送模式')));
    const mode = el('select');
    [['queue', t('排队（默认）')], ['insert', t('插队')]].forEach(([v, label]) => {
        const o = el('option', '', label);
        o.value = v;
        mode.append(o);
    });
    mode.value = cfg.voiceDefaultSendMode || 'queue';
    row.append(mode);
    row.append(el('span', '', t('插队敏感度')));
    const sens = el('select');
    [['conservative', t('保守（默认）')], ['normal', t('适中')], ['aggressive', t('激进')]].forEach(([v, label]) => {
        const o = el('option', '', label);
        o.value = v;
        sens.append(o);
    });
    sens.value = cfg.voiceInsertSensitivity || 'conservative';
    row.append(sens);
    wrap.append(head, row, el('small', '', t('小秘把识别意图发给 aide 时自行判断排队还是插队：紧急/中止类立即插队，新任务/不紧急排队。保守=5秒内不重复插队，中止指令不受限。')));
    const autosave = settingsAutosave(wrap, () => ({ voiceDefaultSendMode: mode.value, voiceInsertSensitivity: sens.value }));
    mode.onchange = sens.onchange = () => autosave.change();
    return wrap;
}
controlRenderers['voice-dispatch'] = renderVoiceDispatchControl;
// Both voice features use the active key of one saved model connection.
function renderSIPPhoneGuide() {
    const wrap = el('section', 'settings-control voip-control');
    const header = el('header', 'voip-header');
    header.append(el('h4', '', t('拿起话机，选择要拨的号码')));
    const dial = el('dl', 'voip-dial-rules');
    for (const [number, purpose] of [['1000', '本机助理'], ['8 位成员编号', '消息 → 联系人 → 对方的通话编号']]) {
        dial.append(el('dt', '', t(number)), el('dd', '', t(purpose)));
    }
    header.append(dial);
    const manual = el('a', '', t('下载逐步对接指南（中文）'));
    manual.href = '/motorola-voip-guide.md';
    manual.download = 'Motorola-IP9910-2W-Aide.md';
    header.append(manual);
    wrap.append(header);
    const guide = el('section', 'voip-section');
    guide.append(el('h4', '', t('在话机上设置 SIP1')));
    const status = el('p', 'muted', t('正在读取电话网关状态…'));
    status.setAttribute('role', 'status');
    const refresh = el('button', 'quiet', t('刷新网关状态'));
    refresh.type = 'button';
    const table = el('dl', 'voip-dial-rules');
    const values = {};
    for (const [key, label] of [['server', '服务器 · 电脑局域网 IP'], ['port', '服务器端口 · UDP'], ['account', '话机账号'], ['phone', '允许接入的话机'], ['phonePort', '话机本地 SIP 端口']]) {
        const value = el('dd');
        values[key] = value;
        table.append(el('dt', '', t(label)), value);
    }
    const diagnostics = el('p', 'muted');
    guide.append(status, refresh, table, diagnostics);
    wrap.append(guide);
    let liveGateway = null;
    const callback = el('input');
    callback.type = 'checkbox';
    callback.disabled = true;
    const callbackRow = el('label', 'voice-reply-row');
    callbackRow.append(callback, el('span', '', t('任务完成后回拨原话机')));
    const callbackStatus = el('p', 'muted');
    callbackStatus.setAttribute('role', 'status');
    const callbackPanel = el('section', 'voip-section');
    callbackPanel.append(callbackRow, el('small', 'muted', t('仅本次电话新交办的任务，挂断且实际完成后才回拨；未接听不自动重拨。保持 Aide 运行、工作区及小绵解锁。')), callbackStatus);
    const steps = el('ol');
    for (const text of [
        '准备：电脑与话机接入同一局域网，启用本机 SIP 网关；在语音助理中选择可用的通话模型和音色。',
        '话机：打开 SIP1，填写上表服务器、端口与话机账号，传输协议选择 UDP。本地单话机网关的鉴权账号与密码留空，模型密钥只配置在 Aide 中。',
        '音频与拨号：优先使用 G.711U（PCMU），也可用 G.711A（PCMA）；音频包长 20 毫秒、DTMF 选择 RFC2833。手动接听，按听感调整音量。',
        '通话：保持 Aide 运行并解锁小绵，话机拨助理分机后按 # 或拨号键；接通后自然说话，挂回听筒结束。'
    ])
        steps.append(el('li', '', t(text)));
    const details = el('details'), summary = el('summary', '', t('未注册、拨不通或没有声音'));
    details.append(summary);
    for (const text of [
        '未注册：先刷新网关状态，核对电脑局域网地址、话机地址、5060 端口和 UDP；电脑换网后重新核对服务器地址。',
        '拨不通：检查网关是否运行、小绵是否解锁、通话模型是否可用；已有通话时先挂断。',
        '没有声音：检查话机静音、听筒或免提音量以及 G.711 编码；双向 RTP 需要局域网可达。',
        '日常使用与工作台语音通话共用助理设置及权限；查询审批不会批准任务，提交决定仍需明确确认。'
    ])
        details.append(el('p', '', t(text)));
    guide.append(steps, details);
    const takeover = el('details', 'settings-advanced');
    const takeoverBody = el('div', 'settings-advanced-body');
    takeover.append(el('summary', '', t('从工作台呼叫话机')), takeoverBody);
    takeover.addEventListener('toggle', () => { if (takeover.open && !takeoverBody.childElementCount)
        takeoverBody.append(window.AideVoIP.settings(api, t, () => liveGateway)); });
    wrap.append(takeover, callbackPanel);
    async function load() {
        refresh.disabled = true;
        callback.disabled = true;
        liveGateway = null;
        try {
            const info = await api('/assistant-sip/status');
            liveGateway = info.running ? info : null;
            callback.checked = info.callbacksEnabled === true;
            callback.disabled = false;
            const labels = { queued: '等待挂断或任务完成', claimed: '准备回拨', dialing: '正在拨号', connected: '正在汇报', reported: '已发送语音汇报', unanswered: '未接听', failed: '回拨未完成', canceled: '已取消回拨', expired: '回拨已过期' };
            callbackStatus.textContent = t('待回拨：{0}', Number(info.callbackPending) || 0) + (info.callbackLastStatus ? ' · #' + Number(info.callbackLastSession) + ' · ' + t(labels[info.callbackLastStatus] || '回拨未完成') : '');
            status.textContent = t(info.running ? (info.mode === 'normal' ? '电话网关运行中 · 普通通话' : '电话网关运行中 · 只读连接') : '电话网关未运行：请先在本机启用网关，再按本指南设置话机。');
            for (const key of Object.keys(values))
                values[key].textContent = info.running ? String(info[key] || (key === 'phonePort' ? 5060 : '—')) : '—';
            diagnostics.textContent = info.running ? [
                info.lastRegisterAt ? t('最近收到话机注册请求：{0}', new Date(info.lastRegisterAt).toLocaleTimeString()) : t('本轮监听尚未收到匹配账号的注册请求'),
                t(info.memberDialAvailable ? '成员语音组件已就绪' : '成员语音组件未就绪，请查看对接指南')
            ].join(' · ') : t('首次接入请从指南中的电脑端准备开始。');
        }
        catch (_) {
            status.textContent = t('无法读取电话网关状态，请检查本地服务连接。');
            for (const v of Object.values(values))
                v.textContent = '—';
            callbackStatus.textContent = '';
            diagnostics.textContent = '';
        }
        finally {
            refresh.disabled = false;
        }
    }
    callback.onchange = async () => {
        callback.disabled = true;
        try {
            await api('/assistant-sip/callback-settings', { method: 'POST', body: JSON.stringify({ enabled: callback.checked }) });
            await load();
        }
        catch (error) {
            callback.checked = !callback.checked;
            callbackStatus.textContent = String(error.message || t('回拨设置保存失败'));
            callback.disabled = false;
        }
    };
    refresh.onclick = () => void load();
    void load();
    return wrap;
}
controlRenderers['sip-phone-guide'] = renderSIPPhoneGuide;
controlRenderers['open-voip'] = () => {
    const button = el('button', 'quiet', t('打开 VoIP 话机设置'));
    button.type = 'button';
    button.onclick = () => { settingsPanel.active = 'voip-phone'; settingsPanel.activeChild = ''; renderSettingsSheet(); $('settings-content').scrollTop = 0; };
    return button;
};
function renderTTSEngineControl() {
    const wrap = el('div', 'settings-control tts-engine-control');
    let cfg = state.config || {};
    const field = (label, input) => {
        const row = el('label', 'voice-reply-row');
        input.setAttribute('aria-label', t(label));
        row.append(el('span', '', t(label)), input);
        wrap.append(row);
        return row;
    };
    const fill = (select, choices, value, placeholder) => {
        select.replaceChildren();
        if (placeholder) {
            const option = el('option', '', t(placeholder));
            option.value = '';
            option.disabled = true;
            select.append(option);
        }
        for (const choice of choices) {
            const option = el('option', '', choice.name || choice.id);
            option.value = choice.id;
            select.append(option);
        }
        select.value = choices.some((choice) => choice.id === value) ? value : (placeholder ? '' : choices[0]?.id || '');
        select.disabled = choices.length === 0;
    };
    const provider = el('select'), model = el('select'), call = el('select');
    field('模型提供商', provider);
    field('朗读模型', model);
    field('通话模型', call);
    const status = el('small', 'muted');
    status.setAttribute('role', 'status');
    wrap.append(status);
    const voice = el('select'), callVoice = el('select');
    const voiceRow = field('音色', voice);
    field('通话音色', callVoice);
    const role = el('textarea');
    role.rows = 3;
    role.maxLength = 1000;
    role.value = cfg.ttsRoleStyle || '';
    role.placeholder = t('例如：温和、清晰、亲切的中文女声，语速稍慢。');
    const roleRow = field('音色角色描述', role);
    const rate = el('input');
    rate.type = 'range';
    rate.min = '.8';
    rate.max = '1.3';
    rate.step = '.05';
    rate.value = cfg.ttsRate || 1;
    const rateValue = el('output', '', Number(rate.value).toFixed(2) + 'x');
    field('语速', rate).append(rateValue);
    const expressive = el('input');
    expressive.type = 'range';
    expressive.min = '0';
    expressive.max = '1';
    expressive.step = '.1';
    expressive.value = cfg.ttsExpressiveness ?? .5;
    field('表现力', expressive);
    const fallback = el('input');
    fallback.type = 'checkbox';
    fallback.checked = cfg.ttsBrowserFallback === true;
    field('失败时使用浏览器语音', fallback);
    const reload = el('button', 'quiet', t('重新检索模型'));
    const preview = el('button', 'quiet', t('试听'));
    reload.type = preview.type = 'button';
    const configured = () => (cfg.modelProviders || []).filter((p) => {
        if (p.keys?.some((key) => key.id === p.activeKeyId && key.hasKey))
            return true;
        try {
            const host = new URL(p.baseURL).hostname;
            return ['localhost', 'host.docker.internal', '[::1]'].includes(host) || /^127\./.test(host) && /^127(\.\d+){3}$/.test(host);
        }
        catch (_) {
            return false;
        }
    });
    const legacyRead = cfg.ttsModelRef || (cfg.ttsProvider === 'openai' ? cfg.openaiTTSModel : cfg.ttsModel);
    const legacyRef = cfg.ttsModelRef || cfg.assistantCallModelRef || legacyRead;
    const legacyProvider = (cfg.ttsProvider === 'mimo' && cfg.ttsModelProviderId) ||
        (cfg.models || []).find((model) => model.id === legacyRef)?.providerId;
    let providerID = cfg.voiceModelProviderId ?? (legacyProvider || (configured().length === 1 ? configured()[0].id : ''));
    let desiredRead = cfg.ttsModelRef ? 'model:' + cfg.ttsModelRef : 'engine:' + (cfg.ttsProvider || 'auto');
    if (cfg.voiceModelProviderId == null && legacyRead && ['mimo', 'openai', 'qwen'].includes(cfg.ttsProvider)) {
        desiredRead = 'model:' + legacyRead;
    }
    let desiredCall = cfg.assistantCallModelRef || '';
    let selectionEdited = false;
    let models = [];
    let signature = null;
    let request = null;
    let loading = false;
    let previewing = false;
    const ids = (values) => values.map((id) => ({ id }));
    const readVoices = new Map();
    const callVoices = new Map();
    const openAIVoices = ids(['marin', 'cedar', 'alloy', 'ash', 'ballad', 'coral', 'echo', 'sage', 'shimmer', 'verse']);
    const selectedReadModel = () => models.find((m) => 'model:' + m.id === model.value);
    const readKind = () => selectedReadModel()?.voiceAPI || model.value.slice(7);
    const currentProvider = () => configured().find((p) => p.id === providerID);
    function paintVoices() {
        const selected = selectedReadModel(), kind = readKind(), id = selected?.id || '';
        const design = kind === 'mimo-tts' && id === 'mimo-v2.5-tts-voicedesign';
        let choices = [];
        let savedVoice = '';
        if (kind.startsWith('openai-')) {
            choices = ['tts-1', 'tts-1-hd'].includes(id) ? ids(['alloy', 'echo', 'fable', 'onyx', 'nova', 'shimmer']) : openAIVoices;
            savedVoice = cfg.openaiTTSVoice;
        }
        else if (kind === 'qwen-tts') {
            if (id.startsWith('qwen-audio-3.1-'))
                choices = ids(['longanhuan_v3.1']);
            else if (id.startsWith('qwen-audio-3.0-'))
                choices = ids(['longanhuan_v3.6']);
            else
                choices = cfg.qwenTTSCatalog?.voices || ids(['Cherry']);
            savedVoice = cfg.ttsVoice;
        }
        else if (kind === 'mimo-tts') {
            choices = cfg.mimoVoices || ids(['mimo_default']);
            savedVoice = cfg.ttsVoice;
        }
        else if (kind === 'sherpa' || kind === 'edge') {
            choices = [{ id: '', name: t('默认音色') }, ...(kind === 'sherpa' ? cfg.sherpaVoices || [] : cfg.ttsVoices || [])];
            savedVoice = cfg.ttsVoice;
        }
        fill(voice, choices, readVoices.get(model.value) ?? savedVoice);
        const callModel = models.find((m) => m.id === call.value && m.call);
        const voices = callModel?.voiceAPI === 'openai-realtime' ? openAIVoices : callModel ? ids(['Tina']) : [];
        fill(callVoice, voices, callVoices.get(call.value) || (call.value === cfg.assistantCallModelRef ? cfg.assistantCallVoice : ''));
        roleRow.classList.toggle('hidden', kind !== 'mimo-tts');
        voiceRow.classList.toggle('hidden', design || !choices.length);
        rate.disabled = expressive.disabled = !model.value || kind === 'mimo-tts' || kind === 'webspeech';
        preview.disabled = !model.value || previewing;
    }
    function paintModels() {
        const local = [];
        if (cfg.sherpaAvailable)
            local.push({ id: 'engine:sherpa', name: t('本地离线') });
        if (window.speechSynthesis && window.SpeechSynthesisUtterance) {
            local.push({ id: 'engine:webspeech', name: t('浏览器合成') });
        }
        if (cfg.edgeAvailable)
            local.push({ id: 'engine:edge', name: t('edge-tts 联网') });
        const remote = models.filter((m) => m.read).map((m) => ({ id: 'model:' + m.id, name: m.name || m.id }));
        fill(model, [...local, ...remote], desiredRead, loading ? '正在检索朗读模型…' : '请选择朗读模型');
        const calls = models.filter((m) => m.call);
        fill(call, [{ id: '', name: t(calls.length ? '不使用实时通话' : loading ? '正在检索通话模型…' : '暂无可用通话模型') }, ...calls], desiredCall);
        call.disabled = calls.length === 0;
        paintVoices();
    }
    async function discover(force = false) {
        const choices = configured();
        fill(provider, [{ id: '', name: t('仅使用本机语音') }, ...choices], providerID);
        const connection = currentProvider();
        reload.hidden = !connection;
        const relevantModels = (cfg.models || []).filter((m) => m.providerId === providerID).map((m) => [m.id, m.name, m.voiceAPI]);
        const version = connection ? JSON.stringify([connection.id, connection.baseURL, connection.activeKeyId, relevantModels]) : '';
        if (!force && signature === version) {
            paintModels();
            return;
        }
        request?.abort();
        request = null;
        signature = version;
        models = [];
        loading = !!connection;
        paintModels();
        if (!connection) {
            status.textContent = t(choices.length ? '选择提供商后会自动检索语音模型。' : '在模型设置保存提供商与密钥后，即可检索语音模型。');
            return;
        }
        status.textContent = t('正在检索此提供商的语音模型…');
        const pending = new AbortController();
        request = pending;
        try {
            const result = await api('/tts/models', { method: 'POST', body: JSON.stringify({ providerId: connection.id }), signal: pending.signal });
            if (request !== pending)
                return;
            models = result.models || [];
            status.textContent = models.length ? '' : t('此提供商的目录没有可用语音模型。');
        }
        catch (error) {
            if (request !== pending)
                return;
            status.textContent = error.message || t('无法读取模型目录');
        }
        finally {
            if (request === pending) {
                request = null;
                loading = false;
                paintModels();
            }
        }
    }
    function read() {
        const patch = { ttsRate: Number(rate.value), ttsExpressiveness: Number(expressive.value), ttsBrowserFallback: fallback.checked };
        if (!selectionEdited) {
            if (desiredRead === model.value && voice.value) {
                patch[readKind().startsWith('openai-') ? 'openaiTTSVoice' : 'ttsVoice'] = voice.value;
            }
            if (desiredCall === call.value && call.value)
                patch.assistantCallVoice = callVoice.value;
            if (selectedReadModel()?.voiceAPI === 'mimo-tts')
                patch.ttsRoleStyle = role.value;
            return patch;
        }
        patch.voiceModelProviderId = providerID;
        patch.ttsModelKeyId = '';
        patch.ttsModelRef = desiredRead.startsWith('model:') ? desiredRead.slice(6) : '';
        patch.assistantCallModelRef = desiredCall;
        patch.ttsProvider = desiredRead.startsWith('engine:') ? desiredRead.slice(7) : 'auto';
        if (desiredRead === model.value && model.value) {
            patch[readKind().startsWith('openai-') ? 'openaiTTSVoice' : 'ttsVoice'] = voice.value;
            patch.ttsRoleStyle = role.value;
        }
        if (desiredCall === call.value)
            patch.assistantCallVoice = callVoice.value;
        return patch;
    }
    let savedCall = [cfg.voiceModelProviderId, cfg.assistantCallModelRef || '', cfg.assistantCallVoice || ''];
    const autosave = settingsAutosave(wrap, read, { write: async (patch) => {
            await api('/settings', { method: 'PUT', body: JSON.stringify(patch) });
            await refreshConfig();
            const nextCall = [state.config.voiceModelProviderId, state.config.assistantCallModelRef || '', state.config.assistantCallVoice || ''];
            if (nextCall.some((value, idx) => value !== savedCall[idx]) && window.aideAssistantCall?.active()) {
                window.aideAssistantCall.end();
                toast(t('语音通话配置已更改，请重新拨通'));
            }
            savedCall = nextCall;
        } });
    provider.onchange = () => {
        providerID = provider.value;
        selectionEdited = true;
        if (desiredRead.startsWith('model:') || !model.value)
            desiredRead = '';
        desiredCall = '';
        void discover();
        autosave.change();
    };
    model.onchange = () => {
        desiredRead = model.value;
        if (cfg.voiceModelProviderId == null)
            desiredCall = call.value;
        selectionEdited = true;
        paintVoices();
        autosave.change();
    };
    call.onchange = () => {
        desiredCall = call.value;
        if (!model.value)
            desiredRead = '';
        selectionEdited = true;
        paintVoices();
        autosave.change();
    };
    voice.onchange = () => { readVoices.set(model.value, voice.value); autosave.change(); };
    callVoice.onchange = () => { callVoices.set(call.value, callVoice.value); autosave.change(); };
    role.onchange = fallback.onchange = () => autosave.change();
    rate.oninput = () => { rateValue.textContent = Number(rate.value).toFixed(2) + 'x'; autosave.change(false); };
    expressive.oninput = () => autosave.change(false);
    rate.onchange = expressive.onchange = () => autosave.change();
    reload.onclick = () => void discover(true);
    preview.onclick = action(async () => {
        ttsUnlockAudio();
        if (!model.value)
            return;
        if (!selectionEdited && cfg.voiceModelProviderId == null)
            model.onchange();
        previewing = true;
        preview.disabled = true;
        try {
            await autosave.flush();
            ttsCancel();
            await ttsSpeak('你好，我是小秘，这是试听效果。', { awaitMode: true, colloquial: false });
        }
        finally {
            previewing = false;
            preview.disabled = !model.value;
        }
    });
    const failure = el('small', '', state.ttsLastError || '');
    failure.dataset.ttsError = '';
    failure.setAttribute('role', 'status');
    wrap.append(reload, preview, failure);
    void discover();
    settingsPanel.refreshers.push({
        apply: () => void discover(),
        onConfig(next, force) {
            cfg = next;
            if (!providerID && cfg.voiceModelProviderId == null && configured().length === 1)
                providerID = configured()[0].id;
            void discover(force);
        },
        unsub() {
            request?.abort();
            request = null;
        },
    });
    return wrap;
}
function renderCloneProviderControl() {
    const wrap = el('div', 'settings-control'), cfg = state.config || {};
    wrap.append(el('div', 'control-label', t('克隆服务')));
    // ── 克隆服务配置 ──
    const baseRow = el('div', 'voice-reply-row');
    baseRow.append(el('span', '', t('服务地址')));
    const baseURL = el('input');
    baseURL.type = 'text';
    baseURL.placeholder = 'http://127.0.0.1:9880';
    baseURL.value = cfg.cloneBaseURL || '';
    baseURL.style.flex = '1';
    baseRow.append(baseURL);
    const beRow = el('div', 'voice-reply-row');
    beRow.append(el('span', '', t('后端')));
    const be = el('select');
    [['openai', 'OpenAI 兼容'], ['gpt-sovits', 'GPT-SoVITS'], ['indextts2', 'IndexTTS2'], ['cosyvoice2', 'CosyVoice2'], ['openvoice', 'OpenVoice v2']]
        .forEach(([v, l]) => { const o = el('option', '', l); o.value = v; be.append(o); });
    be.value = cfg.cloneBackend || 'openai';
    beRow.append(be);
    const keyRow = el('div', 'voice-reply-row');
    keyRow.append(el('span', '', t('API Key')));
    const apiKey = el('input');
    apiKey.type = 'password';
    apiKey.placeholder = cfg.hasCloneKey ? t('已设置（留空不改动）') : t('可选');
    apiKey.style.flex = '1';
    keyRow.append(apiKey);
    wrap.append(baseRow, beRow, keyRow);
    const cloneSave = settingsAutosave(wrap, () => ({ cloneTTSBaseURL: baseURL.value.trim(), cloneTTSBackend: be.value, cloneTTSAPIKey: apiKey.value }), {
        write: async (payload) => { await api('/settings', { method: 'PUT', body: JSON.stringify(payload) }); if (apiKey.value === payload.cloneTTSAPIKey)
            apiKey.value = ''; await refreshConfig(); }
    });
    baseURL.oninput = apiKey.oninput = () => cloneSave.change(false);
    baseURL.onchange = apiKey.onchange = be.onchange = () => cloneSave.change();
    return wrap;
}
controlRenderers['tts-engine'] = renderTTSEngineControl;
controlRenderers.voip = () => window.AideVoIP.settings(api, t);
// 设置 → 个性化音色（#36）：克隆服务配置 + 录音样本 + 创建音色 + 性格推断
function renderVoiceCloneControl() {
    const wrap = el('div', 'settings-control');
    const head = el('div', 'control-label');
    head.append(el('span', '', t('个性化音色')));
    wrap.append(head);
    const cfg = state.config || {};
    wrap.append(el('small', 'muted', t('克隆服务地址与密钥在模型设置中管理。')));
    if (cfg.cloneConfigured) {
        wrap.append(el('small', '', t('已绑定音色') + ': ' + (cfg.cloneVoiceID || t('未创建'))));
    }
    else {
        wrap.append(el('small', '', t('未配置克隆服务：样本仍可加密录制，但需配置服务后才能创建音色。')));
    }
    // ── 合规告知与同意 ──
    const consentRow = el('div', 'voice-reply-row');
    const consent = el('input');
    consent.type = 'checkbox';
    consentRow.append(consent, el('span', '', t('本人或已获被录制者同意录制（GDPR Art.9 生物特征）')));
    wrap.append(consentRow);
    wrap.append(el('small', '', t('样本在本机用 AES-256-GCM 加密存储，不上传第三方云；删除样本即无残留。真实效果需自托管克隆模型。')));
    // ── 引导朗读文本 ──
    const guide = el('small', '', t('请朗读以下文本（30 秒-3 分钟，覆盖常见音素与韵律）：'));
    const guideText = el('div', '', t('今天天气不错，我们一起去公园散步吧。我喜欢清晨的咖啡和安静的街道，工作时专注、生活中温和。'));
    guideText.style.cssText = 'background:#f5f5f5;padding:8px;border-radius:6px;margin:6px 0;';
    wrap.append(guide, guideText);
    // ── 录音 ──
    let stopRecording = null;
    const recBtn = el('button', 'quiet', t('开始录音'));
    recBtn.type = 'button';
    const stopBtn = el('button', 'quiet', t('停止并上传'));
    stopBtn.type = 'button';
    stopBtn.disabled = true;
    recBtn.onclick = action(async () => {
        if (!consent.checked) {
            toast(t('请先勾选同意'));
            return;
        }
        try {
            const stream = await navigator.mediaDevices.getUserMedia({ audio: true });
            const mediaRec = new MediaRecorder(stream), chunks = [];
            let stoppedAt = null;
            mediaRec.ondataavailable = (e) => { if (e.data.size)
                chunks.push(e.data); };
            mediaRec.onstop = async () => {
                stream.getTracks().forEach((t) => t.stop());
                const durationSec = Math.max(1, Math.round(((stoppedAt ?? performance.now()) - startedAt) / 1000));
                const blob = new Blob(chunks, { type: mediaRec.mimeType || 'audio/webm' });
                await uploadSample(blob, durationSec);
                recBtn.disabled = false;
                stopBtn.disabled = true;
                loadSamples();
            };
            const startedAt = performance.now();
            mediaRec.start();
            stopRecording = () => {
                if (mediaRec.state !== 'inactive') {
                    stoppedAt = performance.now();
                    mediaRec.stop();
                }
            };
            recBtn.disabled = true;
            stopBtn.disabled = false;
        }
        catch (e) {
            toast(t('无法访问麦克风：') + e.message);
        }
    });
    stopBtn.onclick = () => { stopRecording?.(); };
    wrap.append(recBtn, stopBtn);
    async function uploadSample(blob, durationSec) {
        try {
            const res = await fetch('/api/voice-sample/upload?consented=1&durationSec=' + encodeURIComponent(durationSec), {
                method: 'POST', headers: { Authorization: 'Bearer ' + (state.token || '') }, body: blob
            });
            if (!res.ok) {
                const e = await res.json().catch(() => ({}));
                toast(t('上传失败：') + (e.error || res.status));
                return;
            }
            toast(t('样本已加密保存'));
        }
        catch (e) {
            toast(t('上传失败：') + e.message);
        }
    }
    // ── 样本列表 ──
    const listEl = el('div', 'voice-history-list');
    async function loadSamples() {
        listEl.innerHTML = '';
        try {
            const res = await api('/voice-samples');
            (res.samples || []).forEach((s) => {
                const row = el('div', 'voice-history-item');
                row.append(el('span', '', new Date(s.createdAt).toLocaleString() + ' · ' + (s.durationSec || '?') + 's · ' + Math.round(s.bytes / 1024) + 'KB'));
                const play = el('button', 'quiet', t('试听'));
                play.type = 'button';
                play.onclick = () => { const a = new Audio('/api/voice-sample/' + s.id + '/audio'); a.play(); };
                const del = el('button', 'quiet', t('删除'));
                del.type = 'button';
                del.onclick = action(async () => { await api('/voice-sample/' + s.id, { method: 'DELETE' }); loadSamples(); });
                row.append(play, del);
                listEl.append(row);
            });
        }
        catch (e) { }
    }
    wrap.append(listEl);
    // ── 创建音色 ──
    const createBtn = el('button', 'primary', t('用所选样本创建音色'));
    createBtn.type = 'button';
    createBtn.onclick = action(async () => {
        try {
            const res = await api('/voice-samples');
            const ids = (res.samples || []).map((s) => s.id);
            if (!ids.length) {
                toast(t('请先录制样本'));
                return;
            }
            const out = await api('/voice-clone/create', { method: 'POST', body: JSON.stringify({ sampleIds: ids }) });
            toast(t('音色已创建：') + out.voiceID);
            await refreshConfig();
        }
        catch (e) {
            toast(t('创建失败：') + e.message);
        }
    });
    wrap.append(createBtn);
    // ── 性格推断 ──
    const inferBtn = el('button', 'quiet', t('从声音推断性格'));
    inferBtn.type = 'button';
    const personaBox = el('div', '', '');
    personaBox.style.cssText = 'margin-top:8px;';
    inferBtn.onclick = action(async () => {
        try {
            const res = await api('/voice-samples');
            const ids = (res.samples || []).map((s) => s.id);
            if (!ids.length) {
                toast(t('请先录制样本'));
                return;
            }
            const out = await api('/voice-personality/infer', { method: 'POST', body: JSON.stringify({ sampleIds: ids }) });
            personaBox.innerHTML = '';
            if (out.error)
                toast(t('推断失败：') + out.error);
            const p = out.profile || {};
            personaBox.append(el('small', '', (p.summary || '') + '（' + t('AI 推断仅供参考') + '）'));
            const ta = el('textarea');
            ta.rows = 6;
            ta.style.width = '100%';
            ta.value = out.promptDraft || '';
            const adopt = el('button', 'primary', t('采纳为小秘性格'));
            adopt.type = 'button';
            adopt.onclick = action(async () => {
                await api('/voice-personality/adopt', { method: 'POST', body: JSON.stringify({ prompt: ta.value }) });
                toast(t('已采纳小秘性格'));
            });
            personaBox.append(ta, adopt);
        }
        catch (e) {
            toast(t('推断失败：') + e.message);
        }
    });
    wrap.append(inferBtn, personaBox);
    loadSamples();
    return wrap;
}
controlRenderers['voice-clone'] = renderVoiceCloneControl;
// 设置 → 无障碍：输出完成后由小秘自动朗读讲解
function renderAccessibilityControl() {
    const wrap = el('div', 'settings-control');
    const head = el('div', 'control-label');
    head.append(el('span', '', t('无障碍')));
    const row = el('div', 'voice-reply-row');
    const toggle = el('input');
    toggle.type = 'checkbox';
    toggle.checked = !!(state.config && state.config.accessibilityAutoRead);
    let busy = false;
    // 勾选/取消即自动保存，无需再点保存按钮
    toggle.onchange = action(async () => {
        if (busy)
            return;
        busy = true;
        try {
            await api('/settings', { method: 'PUT', body: JSON.stringify({ accessibilityAutoRead: toggle.checked, activeModel: state.config ? state.config.activeModel : '' }) });
            await refreshConfig();
            toast(toggle.checked ? t('已开启：输出完成后自动朗读') : t('已关闭自动朗读'));
        }
        finally {
            busy = false;
        }
    });
    row.append(toggle, el('span', '', t('输出完成后自动朗读')));
    const portRow = el('div', 'accessibility-port-row');
    const portLabel = el('label', '', t('绑定端口'));
    const port = el('input');
    port.type = 'number';
    port.min = '1';
    port.max = '65535';
    port.step = '1';
    // The saved host-port may be stale when the launcher selected a fallback port
    // because the configured/default port was already occupied. Show this tab's
    // actual listener so saving the same value is a no-op and changing it is clear.
    port.value = String(currentHostPort());
    portLabel.append(port);
    const savePort = el('button', 'primary', t('保存端口'));
    savePort.type = 'button';
    let portSwitching = false;
    savePort.onclick = action(async () => {
        if (portSwitching)
            return;
        const value = Number(port.value);
        if (!Number.isInteger(value) || value < 1 || value > 65535) {
            toast(t('请输入 1 到 65535 之间的端口'));
            return;
        }
        if (value === Number(location.port || (location.protocol === 'https:' ? 443 : 80))) {
            toast(t('当前已使用此端口'));
            return;
        }
        portSwitching = true;
        savePort.disabled = true;
        try {
            await api('/settings', { method: 'PUT', body: JSON.stringify({ accessibilityHostPort: value, activeModel: state.config?.activeModel || '' }) });
            toast(t('端口已保存，正在切换到新地址'));
            const destination = new URL(location.href);
            destination.port = String(value);
            destination.pathname = '/';
            destination.search = '';
            destination.hash = state.token ? new URLSearchParams({ token: state.token }).toString() : '';
            for (let attempt = 0; attempt < 60; attempt++) {
                const controller = new AbortController();
                const timeout = setTimeout(() => controller.abort(), 1200);
                try {
                    // no-cors allows a same-host health probe across localhost ports; the
                    // opaque response is enough to know the new listener is accepting requests.
                    await fetch(new URL('/healthz', destination.origin), { mode: 'no-cors', cache: 'no-store', signal: controller.signal });
                    clearTimeout(timeout);
                    location.replace(destination.href);
                    return;
                }
                catch {
                    clearTimeout(timeout);
                    await new Promise((resolve) => setTimeout(resolve, 1000));
                }
            }
            toast(t('新端口尚未就绪，请确认端口未被占用后刷新页面'));
        }
        finally {
            portSwitching = false;
            savePort.disabled = false;
        }
    });
    portRow.append(portLabel, savePort);
    const resizeRow = el('div', 'accessibility-reset-row');
    const resetWidths = el('button', 'quiet', t('重置侧边栏宽度'));
    resetWidths.type = 'button';
    resetWidths.onclick = () => { resetSidebarWidths(); toast(t('两侧边栏宽度已恢复默认')); };
    resizeRow.append(resetWidths);
    wrap.append(head, row, el('small', '', t('勾选即自动保存。开启后：每次模型输出完成，由小秘自动滚动、打开相关文件并口头讲解本次输出；aide 主会话本身不发声。')), portRow, el('small', '', t('修改后会自动重启离线启动包服务；设置保存在数据卷中。')), resizeRow, el('small', '', t('恢复左侧工作区栏和右侧文件/插件栏的默认宽度。')));
    return wrap;
}
controlRenderers['accessibility-read'] = renderAccessibilityControl;
// 设置：外部 AI 机器可读诊断接口（/api/debug）——默认关、只读、独立令牌、审计脱敏
function renderDebugAccessControl() {
    const wrap = el('div', 'settings-control');
    const head = el('div', 'control-label');
    head.append(el('span', '', t('允许外部 AI 接入调试')));
    const row = el('div', 'voice-reply-row');
    const toggle = el('input');
    toggle.type = 'checkbox';
    toggle.checked = !!(state.config && state.config.debugAccessEnabled);
    let busy = false;
    toggle.onchange = action(async () => {
        if (busy)
            return;
        busy = true;
        try {
            await api('/settings', { method: 'PUT', body: JSON.stringify({ debugAccessEnabled: toggle.checked, activeModel: state.config ? state.config.activeModel : '' }) });
            await refreshConfig();
            toast(toggle.checked ? t('已开启外部 AI 调试') : t('已关闭外部 AI 调试'));
            renderBody();
        }
        finally {
            busy = false;
        }
    });
    row.append(toggle, el('span', '', t('只读诊断')));
    const warn = el('div', 'dbg-warn', t('高危开关：开启后，持有调试令牌的外部程序可只读查看会话、错误、用量与 Provider 连通性。默认关闭；关闭时本接口整体不可达，并立即清空已发令牌。'));
    const body = el('div');
    async function renderBody() {
        body.replaceChildren();
        const enabled = !!(state.config && state.config.debugAccessEnabled);
        if (!enabled) {
            body.append(el('small', '', t('当前已关闭')));
            return;
        }
        // ── 令牌子卡片 ──
        const tokCard = el('div', 'dbg-card');
        tokCard.append(el('div', 'dbg-card-head', t('调试令牌')));
        const tokRow = el('div', 'dbg-row');
        const hasTok = !!(state.config && state.config.hasDebugToken);
        tokRow.append(el('span', '', hasTok ? t('状态：已生成') : t('状态：未生成')));
        const genBtn = el('button', 'quiet', hasTok ? t('重新生成') : t('生成调试令牌'));
        genBtn.type = 'button';
        const revBtn = el('button', 'quiet', t('立即吊销'));
        revBtn.type = 'button';
        revBtn.style.display = hasTok ? '' : 'none';
        tokRow.append(genBtn, revBtn);
        tokCard.append(tokRow);
        const tokenBox = el('div');
        tokCard.append(tokenBox);
        body.append(tokCard);
        genBtn.onclick = action(async () => {
            const r = await api('/debug/admin/token', { method: 'POST', body: '{}' });
            tokenBox.replaceChildren();
            tokenBox.append(el('small', '', t('明文令牌仅此一次显示，请立即复制保存：')));
            const code = el('div', 'dbg-token', r.token);
            const copy = el('button', 'quiet', t('复制'));
            copy.type = 'button';
            copy.onclick = () => { navigator.clipboard && navigator.clipboard.writeText(r.token); toast(t('已复制')); };
            tokenBox.append(code, copy, el('small', '', t('有效期至 {0}', r.expiresAt)));
            await refreshConfig();
        });
        revBtn.onclick = action(async () => {
            await api('/debug/admin/revoke', { method: 'POST', body: '{}' });
            await refreshConfig();
            toast(t('已吊销调试令牌'));
            renderBody();
        });
        // ── 来源白名单子卡片 ──
        const wlCard = el('div', 'dbg-card');
        wlCard.append(el('div', 'dbg-card-head', t('来源白名单')));
        const wlRow = el('div', 'dbg-row');
        const wl = el('input');
        wl.type = 'text';
        wl.placeholder = t('来源白名单（可选，逗号分隔）');
        wl.value = (state.config && state.config.debugAllowOrigins || []).join(', ');
        const wlSave = el('button', 'quiet', t('保存'));
        wlSave.type = 'button';
        wlSave.onclick = action(async () => {
            const origins = wl.value.split(',').map((s) => s.trim()).filter(Boolean);
            await api('/settings', { method: 'PUT', body: JSON.stringify({ debugAllowOrigins: origins, activeModel: state.config ? state.config.activeModel : '' }) });
            await refreshConfig();
            toast(t('已保存来源白名单'));
        });
        wlRow.append(wl, wlSave);
        wlCard.append(wlRow, el('small', '', t('仅校验浏览器 Origin；纯 curl 请求不带 Origin，不受此限制。留空表示不限制来源。')));
        body.append(wlCard);
        // ── 接入审计子卡片（表格化 + 筛选 + 下载）──
        const audCard = el('div', 'dbg-card');
        audCard.append(el('div', 'dbg-card-head', t('接入审计')));
        const bar = el('div', 'dbg-filterbar');
        const seg = el('div', 'dbg-seg');
        const filterDefs = [['all', t('全部')], ['external', t('仅外部')], ['failed', t('仅失败')]];
        let filter = 'all';
        const kw = el('input');
        kw.type = 'text';
        kw.placeholder = t('路径关键字');
        const loadBtn = el('button', 'quiet', t('刷新'));
        loadBtn.type = 'button';
        const dlBtn = el('button', 'quiet', t('下载审计日志'));
        dlBtn.type = 'button';
        bar.append(seg, kw, loadBtn, dlBtn);
        const tableBox = el('div', 'dbg-table');
        audCard.append(bar, tableBox);
        body.append(audCard);
        let rows = [];
        const segBtns = filterDefs.map(([v, label]) => {
            const b = el('button', 'quiet', label);
            b.type = 'button';
            b.onclick = () => { filter = v; syncSeg(); renderTable(); };
            return b;
        });
        seg.append(...segBtns);
        function syncSeg() { segBtns.forEach((b, i) => b.classList.toggle('active', filterDefs[i][0] === filter)); }
        function resultTag(result) {
            const tag = el('span', 'dbg-tag', result);
            if (/^200/.test(result))
                tag.classList.add('ok');
            else if (/^40[13]/.test(result))
                tag.classList.add('bad');
            else
                tag.classList.add('warn');
            return tag;
        }
        function renderTable() {
            tableBox.replaceChildren();
            const kwv = kw.value.trim().toLowerCase();
            const shown = rows.filter((e) => {
                if (filter === 'external' && e.owner)
                    return false;
                if (filter === 'failed' && /^200/.test(e.result))
                    return false;
                if (kwv && !(e.path || '').toLowerCase().includes(kwv))
                    return false;
                return true;
            });
            if (!shown.length) {
                tableBox.append(el('small', '', t('暂无审计记录')));
                return;
            }
            const table = el('table');
            const thead = el('thead');
            const trh = el('tr');
            ['时间', '来源', '方法', '路径', '结果'].forEach((h) => trh.append(el('th', '', t(h))));
            thead.append(trh);
            table.append(thead);
            const tbody = el('tbody');
            shown.slice().reverse().forEach((e) => {
                const tr = el('tr');
                const src = e.owner ? t('owner') : (t('令牌') + ' ' + (e.tokenFp || '?'));
                tr.append(el('td', '', (e.time || '').replace('T', ' ').replace(/\.\d+Z?$/, '')), el('td', '', src + (e.ip ? ' · ' + e.ip : '')), el('td', '', e.method || ''), el('td', '', e.path || ''));
                const td = el('td');
                td.append(resultTag(e.result));
                tr.append(td);
                tbody.append(tr);
            });
            table.append(tbody);
            tableBox.append(table);
        }
        kw.oninput = () => renderTable();
        loadBtn.onclick = action(async () => { rows = await api('/debug/audit', {}); renderTable(); });
        dlBtn.onclick = action(async () => {
            const res = await fetch('/api/debug/audit/export?format=jsonl', { headers: { 'Authorization': 'Bearer ' + state.token } });
            if (!res.ok)
                throw new Error(t('下载失败'));
            const blob = await res.blob();
            const url = URL.createObjectURL(blob);
            const a = document.createElement('a');
            a.href = url;
            a.download = 'debug-audit.jsonl';
            a.click();
            setTimeout(() => URL.revokeObjectURL(url), 5000);
            toast(t('已下载审计日志'));
        });
        rows = await api('/debug/audit', {});
        syncSeg();
        renderTable();
    }
    renderBody();
    wrap.append(head, row, warn, body);
    return wrap;
}
controlRenderers['debug-access'] = renderDebugAccessControl;
function renderLocalMCPControl() {
    const wrap = el('div', 'settings-control dbg-wrap');
    const name = t('允许本机 Codex 通过 MCP 调用插件');
    const warning = t('警告：持有短期令牌的受信本机客户端可以调用你选定的工具，并接收结果。不要共享令牌或公开端口；关闭后立即撤销。默认只读，不开放终端或远程访问。');
    const head = el('div', 'control-label');
    head.append(el('span', '', name));
    const label = el('label', 'dbg-row');
    const toggle = document.createElement('input');
    toggle.type = 'checkbox';
    toggle.disabled = true;
    label.append(toggle, el('span', '', name));
    const warn = el('p', 'dbg-warn', warning);
    const status = el('p', 'section-desc');
    status.setAttribute('role', 'status');
    const body = el('div', 'dbg-card');
    const tokenBox = el('div', 'dbg-row');
    tokenBox.hidden = true;
    const tokenField = document.createElement('input');
    tokenField.type = 'password';
    tokenField.readOnly = true;
    tokenField.autocomplete = 'off';
    tokenField.setAttribute('aria-label', t('本机 MCP 临时令牌'));
    const copyToken = el('button', 'quiet', t('复制临时令牌'));
    copyToken.type = 'button';
    const tokenExpiry = el('small', '');
    tokenBox.append(tokenField, copyToken, tokenExpiry);
    const permissions = document.createElement('select');
    permissions.setAttribute('aria-label', t('MCP 访问权限'));
    for (const [value, labelText] of [['read-only', t('只读')], ['read-write', t('读写（写入须审批）')]]) {
        const option = document.createElement('option');
        option.value = value;
        option.textContent = labelText;
        permissions.append(option);
    }
    const modeLabel = el('label', 'dbg-row');
    modeLabel.append(el('span', '', t('MCP 访问权限')), permissions);
    const writeWarning = t('开启读写后，选定的工具可以提交本地工作区笔记提案和任务草稿，仍需在 Aide 中人工处理。切换权限会立即吊销旧令牌。');
    const options = el('fieldset', 'dbg-card');
    options.append(el('legend', '', t('为新令牌选择工具')));
    const workspaceScope = el('p', 'section-desc', t('文件读取范围：当前工作区内允许访问的文件，无需填写路径。'));
    const draftKey = () => { const w = typeof state === 'undefined' ? '' : state.config?.workspaceId; return w ? 'aide:local-mcp:draft:v1:' + w : ''; };
    const draftWorkspace = draftKey();
    const readDraft = () => {
        if (!draftWorkspace)
            return null;
        try {
            return JSON.parse(localStorage.getItem(draftWorkspace) || 'null');
        }
        catch {
            return null;
        }
    };
    const draft = readDraft();
    const saveDraft = () => {
        if (!draftWorkspace || draftWorkspace !== draftKey())
            return;
        try {
            localStorage.setItem(draftWorkspace, JSON.stringify({ tools: [...selected], connection: mode.value }));
        }
        catch { /* Optional local UI convenience only. */ }
    };
    const generate = el('button', 'quiet', t('生成临时令牌'));
    generate.type = 'button';
    const revoke = el('button', 'quiet', t('立即吊销'));
    revoke.type = 'button';
    const buttonRow = el('div', 'dbg-row');
    buttonRow.append(generate, revoke);
    const config = el('pre', 'dbg-token');
    const copyConfig = el('button', 'quiet', t('复制 Codex 配置（不含令牌）'));
    copyConfig.type = 'button';
    const mode = document.createElement('select');
    mode.setAttribute('aria-label', t('Codex MCP 连接方式'));
    for (const [value, labelText] of [['direct', t('直接连接本机 Aide')], ['docker', t('Docker Desktop 本机适配器')]]) {
        const option = document.createElement('option');
        option.value = value;
        option.textContent = labelText;
        mode.append(option);
    }
    const formatConfig = () => mode.value === 'docker'
        ? '[mcp_servers.aide_local]\ncommand = "python"\nargs = ["ABSOLUTE_PATH_TO_AIDE_MCP_DOCKER_PY", "FULL_LOCAL_AIDE_CONTAINER_ID"]\nenv_vars = ["AIDE_MCP_TOKEN"]'
        : '[mcp_servers.aide_local]\nurl = ' + JSON.stringify(location.origin + '/mcp') + '\nbearer_token_env_var = "AIDE_MCP_TOKEN"';
    const syncConfig = () => { config.textContent = formatConfig(); };
    if (draft?.connection === 'docker')
        mode.value = 'docker';
    syncConfig();
    mode.onchange = () => { syncConfig(); saveDraft(); };
    body.append(modeLabel, options, workspaceScope, buttonRow, tokenBox, mode, config, copyConfig, el('small', '', t('令牌只显示一次，有效期为 30 分钟。请仅通过 Codex 本地进程的 AIDE_MCP_TOKEN 环境变量提供。连接必须验证本机 TLS 证书；Docker 桥需要本机 Docker 执行权限和明确选定的容器。')));
    body.hidden = true;
    let current = null, busy = false, generation = 0;
    let selected = new Set(Array.isArray(draft?.tools) ? draft.tools.filter((x) => typeof x === 'string') : []);
    let hasDraft = !!draft;
    const audit = document.createElement('details');
    audit.className = 'dbg-card';
    const auditLabel = el('summary', '', t('MCP 访问审计'));
    const auditDescription = el('p', 'section-desc', t('仅保留最近 200 条授权操作及已验证令牌的工具调用。不记录令牌、任务正文或文件内容。'));
    const auditRefresh = el('button', 'quiet', t('刷新 MCP 审计'));
    auditRefresh.type = 'button';
    const auditStatus = el('p', 'section-desc');
    auditStatus.setAttribute('role', 'status');
    const auditEvents = el('ol', 'mcp-audit-events');
    async function loadAudit() {
        auditRefresh.disabled = true;
        auditStatus.textContent = t('正在读取 MCP 审计');
        try {
            const result = await api('/local-mcp/audit');
            const rows = [];
            for (const row of [...result.events].reverse()) {
                const item = el('li', '');
                const outcome = row.outcome === 'ok' ? t('成功') : row.outcome === 'not_saved' ? t('未保存') : row.outcome === 'error' ? t('执行失败') : t('已拒绝');
                item.append(el('time', '', new Date(row.at).toLocaleString()), el('span', '', [row.tool || row.action, row.operation, outcome].filter(Boolean).join(' · ')));
                if (row.path)
                    item.append(el('code', '', row.path));
                rows.push(item);
            }
            auditEvents.replaceChildren(...rows);
            auditStatus.textContent = result.saveFailed ? t('MCP 审计日志未能持久保存') : rows.length ? '' : t('暂无 MCP 访问记录');
        }
        catch {
            auditStatus.textContent = t('无法读取 MCP 审计日志');
        }
        finally {
            auditRefresh.disabled = false;
        }
    }
    audit.addEventListener('toggle', () => { if (audit.open)
        void loadAudit(); });
    auditRefresh.onclick = () => { void loadAudit(); };
    audit.append(auditLabel, auditDescription, auditRefresh, auditStatus, auditEvents);
    let tokenTimer = 0;
    function forgetToken() {
        clearTimeout(tokenTimer);
        tokenField.value = '';
        tokenExpiry.textContent = '';
        tokenBox.hidden = true;
    }
    function show() {
        toggle.checked = current?.enabled === true;
        toggle.disabled = busy || !current;
        body.hidden = !current?.enabled;
        workspaceScope.hidden = !selected.has('aide_read_workspace_file');
        generate.disabled = busy || selected.size === 0;
        revoke.disabled = busy || !current?.expiresAt;
        options.disabled = busy;
        permissions.disabled = busy || !current?.enabled;
        permissions.value = current?.mode ?? 'read-only';
        status.textContent = current?.enabled ? (current.expiresAt ? t('本机 MCP 已开启 · 令牌有效期至 {0}', new Date(current.expiresAt).toLocaleString()) : t('本机 MCP 已开启，当前没有有效令牌')) : t('本机 MCP 当前已关闭');
    }
    async function load() {
        const attempt = ++generation;
        const result = await api('/local-mcp');
        if (attempt !== generation)
            return;
        current = result;
        const allowed = new Set(result.availableTools);
        selected = new Set((hasDraft ? [...selected] : [...selected, ...result.authorizedTools]).filter(x => allowed.has(x)));
        options.replaceChildren(el('legend', '', t('为新令牌选择工具')));
        for (const [id, description] of [['get_current_datetime', t('当前日期与时间')], ['get_week_number', t('ISO 周数')], ['aide_read_workspace_file', t('读取工作区文件')], ['aide_propose_workspace_task', t('提交本地工作区任务草稿')], ['aide_propose_workspace_note', t('提交本地工作区笔记提案')]]) {
            if (!allowed.has(id))
                continue;
            const bit = document.createElement('input');
            bit.type = 'checkbox';
            bit.checked = selected.has(id);
            bit.onchange = () => { if (bit.checked)
                selected.add(id);
            else
                selected.delete(id); hasDraft = true; saveDraft(); show(); };
            const item = el('label', 'dbg-row');
            item.append(bit, el('span', '', description));
            options.append(item);
        }
        if (!allowed.size)
            options.append(el('small', '', t('没有可授权的工具。请核对访问权限、工作区模式及插件启用状态。')));
        if (!result.expiresAt)
            forgetToken();
        show();
    }
    async function mutate(req) {
        if (busy || !current)
            return;
        busy = true;
        show();
        forgetToken();
        try {
            const result = await api('/local-mcp', { method: 'POST', body: JSON.stringify(req) });
            await load();
            if (audit.open)
                void loadAudit();
            if (req.action === 'token' && current?.enabled && result.token && wrap.isConnected) {
                tokenField.value = result.token;
                tokenExpiry.textContent = t('有效期至 {0}', new Date(result.expiresAt).toLocaleString());
                tokenBox.hidden = false;
                tokenTimer = window.setTimeout(forgetToken, 120000);
            }
        }
        catch (error) {
            toast(error?.message || t('无法读取本机 MCP 设置'));
            try {
                await load();
            }
            catch { /* Keep prior confirmed state. */ }
        }
        finally {
            busy = false;
            show();
        }
    }
    toggle.onchange = () => {
        const next = toggle.checked;
        toggle.checked = current?.enabled === true;
        if (next && !window.confirm(warning))
            return;
        void mutate({ action: next ? 'enable' : 'disable', consent: next });
    };
    permissions.onchange = () => {
        const next = permissions.value;
        permissions.value = current?.mode ?? 'read-only';
        if (next === 'read-write' && !window.confirm(writeWarning))
            return;
        void mutate({ action: 'set_mode', mode: next, consent: next === 'read-write' });
    };
    generate.onclick = () => {
        if (draftWorkspace !== draftKey()) {
            toast(t('工作区已切换，请重新打开设置'));
            return;
        }
        const read = selected.has('aide_read_workspace_file');
        const workspaceId = state.config?.workspaceId || '';
        if (read && !workspaceId) {
            toast(t('工作区已切换，请重新打开设置'));
            return;
        }
        if (read && !window.confirm(t('此令牌可读取当前工作区内允许访问的文件，包括之后新增的文件。继续生成？')))
            return;
        void mutate({ action: 'token', tools: [...selected], ...(read ? { readDirs: ['.'], consent: true, workspaceId } : {}) });
    };
    revoke.onclick = () => { void mutate({ action: 'revoke' }); };
    copyToken.onclick = action(async () => {
        if (tokenField.value) {
            await navigator.clipboard.writeText(tokenField.value);
            forgetToken();
            toast(t('已复制'));
        }
    });
    copyConfig.onclick = action(async () => { await navigator.clipboard.writeText(formatConfig()); toast(t('已复制')); });
    wrap.append(head, label, warn, status, body, el('small', 'section-desc', t('开关和权限模式会保存；重启后旧令牌失效，需重新生成。')), audit);
    void load().catch(() => { status.textContent = t('无法读取本机 MCP 设置'); });
    return wrap;
}
controlRenderers['local-mcp'] = renderLocalMCPControl;
// 设置：小秘麦克风输入源选择
function renderVoiceInputSourceControl() {
    const wrap = el('div', 'settings-control');
    const head = el('div', 'control-label');
    head.append(el('span', '', t('麦克风输入源')));
    const row = el('div', 'voice-input-row');
    const sel = el('select', 'voice-input-select');
    const refresh = el('button', 'quiet', t('授权并刷新设备'));
    refresh.type = 'button';
    row.append(sel, refresh);
    const note = el('small', '', t('默认用系统麦克风。浏览器支持 SpeechRecognition.start(audioTrack) 时使用所选设备；不支持时回退系统默认。'));
    wrap.append(head, row, note);
    async function populate(requestPermission = false) {
        sel.replaceChildren();
        const def = el('option');
        def.value = '';
        def.textContent = t('系统默认');
        sel.append(def);
        try {
            let mics = (await navigator.mediaDevices.enumerateDevices()).filter((d) => d.kind === 'audioinput');
            if (requestPermission && !mics.some((d) => d.label)) {
                try {
                    const st = await navigator.mediaDevices.getUserMedia({ audio: true });
                    st.getTracks().forEach((tk) => tk.stop());
                    mics = (await navigator.mediaDevices.enumerateDevices()).filter((d) => d.kind === 'audioinput');
                }
                catch (_) { }
            }
            mics.forEach((d, i) => { const o = el('option'); o.value = d.deviceId; o.textContent = d.label || (t('麦克风') + (i + 1)); sel.append(o); });
        }
        catch (_) { }
        sel.value = (state.config && state.config.voiceInputDevice) || '';
    }
    sel.onchange = action(async () => {
        await api('/settings', { method: 'PUT', body: JSON.stringify({ voiceInputDevice: sel.value, activeModel: state.config ? state.config.activeModel : '' }) });
        await refreshConfig();
        toast(sel.value ? t('已选择麦克风，下次语音生效') : t('已切回系统默认麦克风'));
    });
    refresh.onclick = action(() => populate(true));
    populate();
    return wrap;
}
controlRenderers['voice-input-source'] = renderVoiceInputSourceControl;
controlRenderers['voice-name'] = renderVoiceNameControl;
// 设置面板：人格切换（aide 工作 / 小秘 生活）
function renderPersonaSwitchControl() {
    const wrap = el('div', 'settings-control');
    const head = el('div', 'control-label');
    head.append(el('span', '', t('活动人格')));
    const list = el('div', 'persona-switch-list');
    const personas = (state.config && state.config.personas) || [];
    const activeId = (state.config && state.config.activePersona) || 'aide';
    const cards = [];
    for (const p of personas) {
        const card = el('button', 'persona-card' + (p.id === activeId ? ' active' : ''));
        card.type = 'button';
        const nm = el('strong', '', p.name);
        const sub = el('small', '', p.role === 'life' ? t('生活向 · 私人秘书') : t('工作向 · 开发助手'));
        card.append(nm, sub);
        card.onclick = action(async () => {
            await api('/personas/active', { method: 'POST', body: JSON.stringify({ id: p.id }) });
            await refreshConfig();
            cards.forEach((c) => c.classList.toggle('active', c.dataset.pid === p.id));
            const greet = p.role === 'life'
                ? t('已切到 {0}，有什么生活上的事想聊聊、记下或提醒吗？', p.name)
                : t('已切回 {0}，专注工作。', p.name);
            toast(greet);
            speakReply(greet);
        });
        card.dataset.pid = p.id;
        cards.push(card);
        list.append(card);
    }
    if (!personas.length)
        list.append(el('p', 'muted', t('加载中…')));
    wrap.append(head, list, el('small', '', t('主会话默认 aide 工作人格；语音听写与锁屏解锁后自动进入小秘生活人格。')));
    return wrap;
}
controlRenderers['persona-switch'] = renderPersonaSwitchControl;
// 设置：可演化性格系统（aide 基本聊天 / 小秘语音页），开关 + 提示词 + 保存/重置/演化
function renderPersonalityControl(control) {
    const pid = control.persona || 'aide';
    const voice = pid === 'xiaomi';
    const wrap = el('div', 'settings-control personality-panel');
    const head = el('div', 'control-label');
    head.append(el('span', '', t(control.label || (pid === 'xiaomi' ? '助理性格系统' : 'aide 性格系统'))));
    const top = el('div', 'personality-top');
    const toggle = el('label', 'switch');
    const cb = el('input');
    cb.type = 'checkbox';
    toggle.append(cb, el('span', 'switch-slider'));
    const stateLbl = el('span', 'personality-state', t('已关闭'));
    top.append(toggle, stateLbl);
    const ta = el('textarea', 'personality-prompt');
    ta.rows = 8;
    ta.placeholder = t('性格提示词：定义语气、风格与做事方式…');
    const btns = el('div', 'personality-btns');
    const mk = (cls, txt) => { const b = el('button', cls, txt); b.type = 'button'; return b; };
    const resetBtn = mk('quiet', t('重置默认'));
    const evolveBtn = mk('quiet', t('立即优化'));
    btns.append(resetBtn, evolveBtn);
    const meta = el('div', 'personality-meta');
    wrap.append(head, top, ta, btns, meta);
    if (voice) {
        wrap.append(el('small', 'muted', t('助理性格不会随交互自动改写。立即优化只把当前提示词发送给已配置的工作区模型，保留原设定，不读取聊天、语音记录或声音样本。')));
    }
    else {
        wrap.append(el('small', 'muted', t('aide 不再随聊天或上下文压缩自动改写性格。立即优化只将当前提示词交给已配置的模型，保留原有设定，只补充具体工作习惯，不读取会话历史。')));
    }
    const renderMeta = (p) => {
        meta.replaceChildren();
        const count = p.promptChars ?? Array.from(p.prompt || '').length;
        meta.append(el('span', '', t('已优化 {0} 次 · {1} / {2} 字符', p.evolutions ?? 0, count, p.maxPromptChars ?? 4000)));
        if (p.updatedAt)
            meta.append(el('span', '', ' · ' + new Date(p.updatedAt).toLocaleString()));
    };
    const apply = (p) => {
        cb.checked = !!p.enabled;
        ta.value = p.prompt || '';
        stateLbl.textContent = p.enabled ? t('已启用') : t('已关闭');
        renderMeta(p);
    };
    const setControlsDisabled = (disabled) => { cb.disabled = ta.disabled = resetBtn.disabled = evolveBtn.disabled = disabled; };
    setControlsDisabled(true);
    api('/personality?id=' + pid).then((p) => { apply(p); setControlsDisabled(false); }).catch((e) => toast(e.message || String(e)));
    const personalitySave = settingsAutosave(wrap, () => ({ id: pid, enabled: cb.checked, prompt: ta.value }), { write: async (payload) => {
            const p = await api('/personality', { method: 'PUT', body: JSON.stringify(payload) });
            stateLbl.textContent = p.enabled ? t('已启用') : t('已关闭');
            renderMeta(p);
        } });
    cb.onchange = () => personalitySave.change();
    ta.oninput = () => personalitySave.change(false);
    ta.onchange = () => personalitySave.change();
    resetBtn.onclick = action(async () => {
        if (!confirm(t('确定重置为默认性格？自定义与演化结果会被清除。')))
            return;
        await personalitySave.flush();
        const p = await api('/personality/reset', { method: 'POST', body: JSON.stringify({ id: pid }) });
        apply({ ...p, estTokens: Math.ceil((p.prompt || '').length / 4), evolutions: 0 });
        toast(t('已重置'));
    });
    evolveBtn.onclick = action(async () => {
        setControlsDisabled(true);
        const orig = evolveBtn.textContent;
        evolveBtn.textContent = t('优化中…');
        try {
            await personalitySave.flush();
            const p = await api('/personality/evolve', { method: 'POST', body: JSON.stringify({ id: pid }) });
            apply({ ...p, estTokens: Math.ceil((p.prompt || '').length / 4) });
            toast(t('已保留原性格并补充工作习惯'));
        }
        catch (e) {
            toast(e.message || String(e));
        }
        finally {
            setControlsDisabled(false);
            evolveBtn.textContent = orig;
        }
    });
    return wrap;
}
controlRenderers['personality'] = renderPersonalityControl;
/* ── 账户锁屏：空闲糊化遮罩（纯视觉层，不停止后端任务；小秘暂停听写/朗读） ── */
// @ts-expect-error -- app.ts and the standalone lock page intentionally own separate classic-script globals.
const lockScreen = { resume: null, resumeTimer: null, timer: null, locked: false, wasVoiceListening: false, lastActivity: Date.now(), unlocking: false };
function lockTimeoutActive() {
    return !!(state.config && state.config.hasPassword && (state.config.lockTimeoutSec || 0) > 0);
}
// 空闲定时器只在 master 持有；slave 的活动经 ping 续 master 的表。
// @ts-expect-error -- same classic-script global name is used by the independent lock page.
function resetIdleTimer(activity = false, activityAt = Date.now()) {
    if (activity && !lockScreen.locked) {
        const at = Number.isFinite(activityAt) ? Math.min(Date.now(), activityAt) : Date.now();
        lockScreen.lastActivity = Math.max(lockScreen.lastActivity, at);
    }
    clearTimeout(lockScreen.timer);
    lockScreen.timer = null;
    if (typeof LockCluster !== 'undefined' && !LockCluster.isMaster())
        return;
    if (lockScreen.locked)
        return;
    if (!lockTimeoutActive())
        return;
    const remaining = Math.max(0, state.config.lockTimeoutSec * 1000 - (Date.now() - lockScreen.lastActivity));
    const timer = setTimeout(() => {
        // Input, configuration or leadership may have changed after this callback
        // was queued. Only the current timer may enforce the current idle deadline.
        if (lockScreen.timer !== timer)
            return;
        lockScreen.timer = null;
        if (lockScreen.locked || !lockTimeoutActive())
            return;
        if (typeof LockCluster !== 'undefined' && !LockCluster.isMaster())
            return;
        if (Date.now() - lockScreen.lastActivity < state.config.lockTimeoutSec * 1000)
            resetIdleTimer();
        else
            lockScreenNow();
    }, remaining);
    lockScreen.timer = timer;
}
function refreshLockStatus() {
    const host = $('lock-status');
    if (!host)
        return;
    let running = null;
    for (const rid in state.runPhase) {
        const ph = state.runPhase[rid];
        if (ph && !ph.done) {
            running = ph;
            break;
        }
    }
    host.textContent = running
        ? t('运行中 · {0} · {1}', phaseLabel(running), formatElapsed(running.startedAt))
        : t('空闲 · 后台任务不受锁屏影响');
    refreshLockAvatar(host.textContent, !!running);
}
function refreshLockAvatar(status, running) {
    const companion = $('lock-companion');
    if (!companion)
        return;
    companion.dataset.motion = running ? 'working' : 'idle';
    companion.dataset.status = status;
}
// Locking suspends reconciliation reads, not the backend task or its delta buffer.
function suspendLockedReads() {
    window.AideMarkdownReview?.suspend($('editor-preview'));
    window.AideMarkdownReview?.suspend($('file-view-preview'));
    lockScreen.resume = { scope: recoveryScope(), token: state.token, file: state.file, fileSpec: fileView.spec };
    if (state.pendingSessionId) {
        ++sessionSeq.value;
        state.pendingSessionId = '';
    }
    clearTimeout(state.poll);
    state.poll = null;
    clearTimeout(refreshSoonTimer);
    titleSyncTimers.forEach(clearTimeout);
    titleSyncTimers = [];
    clearTimeout(lockScreen.resumeTimer);
    lockScreen.resumeTimer = null;
}
function resumeUnlockedViews(snapshot) {
    if (!snapshot || snapshot.scope !== recoveryScope() || snapshot.token !== state.token || lockScreen.locked)
        return;
    // Reinstall the URDF viewer with a fresh lock generation, retaining textarea drafts.
    if (snapshot.file === state.file && state.file && isUrdfPath(state.file.path) && $('editor-dialog').open && !$('editor-preview').classList.contains('hidden'))
        setupUrdfPreview($('editor-preview'), state.file.path, state.file.root, state.file.source || '', state.file, $('editor').value);
    if (snapshot.fileSpec === fileView.spec && fileView.spec && (isUrdfPath(fileView.spec.path) || fileView.spec.format === '.urdf') && !$('file-view').classList.contains('hidden') && !$('file-view-preview').classList.contains('hidden'))
        setupUrdfPreview($('file-view-preview'), fileView.spec.path, fileView.spec.root, fileView.spec.source || '', fileView.spec, $('file-view-editor').value);
}
async function reconcileAfterUnlock(snapshot, attempt = 0) {
    if (!snapshot || snapshot.scope !== recoveryScope() || snapshot.token !== state.token || lockScreen.locked)
        return;
    const id = state.session?.id, sequence = sessionSeq.value, epoch = chatRecoveryEpoch;
    const current = () => !lockScreen.locked && snapshot.scope === recoveryScope() && snapshot.token === state.token && epoch === chatRecoveryEpoch && sequence === sessionSeq.value && id === state.session?.id && !state.pendingSessionId;
    if (!id)
        return;
    try {
        const session = await getSessionWindow(id);
        if (!current())
            return;
        for (const run of session.runs || [])
            if (!['running', 'awaiting_clarification'].includes(run.status))
                for (const key of ['live', 'liveStable', 'liveRound', 'liveTool', 'liveReasoning', 'runPhase'])
                    delete state[key]?.[run.id];
        for (const run of session.runs || [])
            if (['running', 'awaiting_clarification'].includes(run.status) && state.runPhase[run.id]) {
                state.runPhase[run.id].done = false;
                state.runPhase[run.id].status = run.status;
            }
        adoptSessionIfChanged(session);
        renderSession();
        state.streamRetryAt = 0;
        schedulePoll();
        paintSessionSelection(id, false);
        scheduleContextPreview();
    }
    catch (error) {
        if (!current())
            return;
        schedulePoll();
        if (attempt < 2)
            lockScreen.resumeTimer = setTimeout(() => { lockScreen.resumeTimer = null; if (current())
                reconcileAfterUnlock(snapshot, attempt + 1); }, 1500 * (attempt + 1));
    }
}
function resumeUnlockedState() {
    const snapshot = lockScreen.resume;
    lockScreen.resume = null;
    if (!snapshot || snapshot.scope !== recoveryScope() || snapshot.token !== state.token)
        return;
    resumeUnlockedViews(snapshot);
    editorAutoSave.resume();
    fileViewAutoSave.resume();
    void reconcileAfterUnlock(snapshot);
}
function showLockModal(joining) {
    const veil = $('lock-screen');
    veil.classList.toggle('joining', joining);
    veil.hidden = false;
    if (!veil.open)
        veil.showModal();
}
$('lock-screen').addEventListener('cancel', (event) => event.preventDefault());
// An asynchronous file preview or reminder can open a modal after the lock.
// Keep the authentication surface last in the top layer and retain the pending dialogs.
new MutationObserver(records => {
    const veil = $('lock-screen');
    if (!veil.open)
        return;
    const login = $('login-dialog');
    const loginClosed = !login.open && records.some(({ target }) => target === login);
    if (loginClosed || records.some(({ target }) => target instanceof HTMLDialogElement && target !== veil && target !== login && target.open)) {
        const guard = login.open ? login : veil;
        guard.close();
        guard.showModal();
    }
}).observe(document.body, { subtree: true, attributes: true, attributeFilter: ['open'] });
/* 视觉层：把 effectiveLocked=true 落到本地遮罩 + 小秘退下（幂等，可重复调用）。 */
function applyLockVisual() {
    window.AidePluginMarket?.close?.();
    if (!state.config || !state.config.hasPassword)
        return;
    if (lockScreen.locked) {
        showLockModal(false);
        refreshLockStatus();
        return;
    }
    cancelPendingRecoveryWrites();
    lockScreen.locked = true;
    suspendLockedReads();
    clearAssistantGate();
    syncVoiceAssistantDisplayName();
    clearTimeout(lockScreen.timer);
    lockScreen.timer = null;
    // 小秘退下：停止听写 + 取消朗读（解锁后按原状态恢复）
    lockScreen.wasVoiceListening = !!voice.listening;
    if (voice.listening)
        voiceClose();
    window.aideAssistantLive?.stop();
    ttsCancel();
    showLockModal(false);
    $('lock-password').value = '';
    $('lock-error').textContent = '';
    refreshLockStatus();
    setTimeout(() => { try {
        $('lock-password').focus();
    }
    catch (_) { } }, 60);
    updateTouchIdButton();
}
/* 视觉层：把 effectiveLocked=false 落到本地（仅藏遮罩；欢迎语/麦克风恢复只在输密码的 tab）。 */
function releaseLockVisual() {
    const wasLocked = lockScreen.locked;
    if (lockScreen.locked)
        lockScreen.lastActivity = Date.now();
    lockScreen.locked = false;
    const veil = $('lock-screen');
    if (veil.open)
        veil.close();
    veil.hidden = true;
    veil.classList.remove('joining');
    if (!lockScreen.unlocking)
        lockScreen.wasVoiceListening = false;
    if (wasLocked) {
        resumeUnlockedState();
        void openRoutedPluginWorkbench();
    }
}
/* 加入窗口期中性面纱：不露内容、不抢密码框。 */
function showJoiningVeil() {
    showLockModal(true);
    $('lock-error').textContent = '';
    $('lock-status').textContent = t('正在确认安全状态…');
}
/* 升锁入口：立即遮盖，串行持久化并通知其他页面。 */
function lockScreenNow() {
    if (!state.config || !state.config.hasPassword)
        return;
    cancelPendingRecoveryWrites();
    clearAssistantGate(); // #30：锁屏后小秘会话需重新验证密码
    if (typeof LockCluster !== 'undefined')
        LockCluster.requestLock('manual').catch((e) => { $('lock-error').textContent = e.message; });
    else
        applyLockVisual();
}
/* dismissAfterUnlock：密码与触控 ID 解锁共用的唯一收尾出口——保证两路径行为逐字节一致。 */
async function dismissAfterUnlock(scope, verifiedState) {
    if (window.LockCluster)
        await LockCluster.handleUnlockSuccess(scope, verifiedState);
    // A newer lock may arrive while the awaited receipt is being reconciled.
    // Its visual event wins over this earlier unlock continuation.
    if (window.LockCluster?.effectiveLocked())
        throw new Error(t('锁屏状态已变化，请重新解锁'));
    lockScreen.lastActivity = Date.now();
    window.aideAvatarFeedback?.('notification');
    // 本 tab 本地恢复（欢迎语、麦克风只在解锁的那个 tab，避免多 tab 合唱）
    releaseLockVisual();
    const name = (state.config && state.config.userName) || '';
    const xm = voiceAssistantDisplayName();
    const welcome = name ? t('欢迎回来，{0}，我是{1}。', name, xm) : t('欢迎回来，我是{0}。', xm);
    toast(welcome);
    speakReply(welcome);
    if (lockScreen.wasVoiceListening) {
        lockScreen.wasVoiceListening = false;
        voiceStart();
    }
    resetIdleTimer();
}
async function unlockScreen(pw) {
    const scope = window.LockCluster ? await LockCluster.prepareUnlock() : { global: true, gen: (await api('/lock-state')).gen };
    const verified = await api('/account/verify-password', { method: 'POST', body: JSON.stringify({ password: pw, unlockScreen: scope.global, lockGen: scope.gen }) });
    await dismissAfterUnlock(scope, verified.lockState);
}
/* ── 触控 ID / WebAuthn 解锁 ── */
function b64uToBuf(b64url) {
    const pad = '='.repeat((4 - (b64url.length % 4)) % 4);
    const bin = atob(b64url.replace(/-/g, '+').replace(/_/g, '/') + pad);
    return Uint8Array.from(bin, (c) => c.charCodeAt(0)).buffer;
}
function bufToB64u(buf) {
    const bytes = new Uint8Array(buf);
    let bin = '';
    bytes.forEach((b) => bin += String.fromCharCode(b));
    return btoa(bin).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
}
async function touchIdAvailable() {
    if (!state.config || !state.config.webAuthnReady)
        return { ok: false, reason: 'not-ready' };
    if (location.hostname !== 'localhost')
        return { ok: false, reason: 'use-localhost' };
    if (window.AideNativeBiometrics) {
        try {
            const native = await window.AideNativeBiometrics.status();
            return { ok: native.available === true, native: true, enrolled: Array.isArray(native.credentialIds) && native.credentialIds.length > 0, reason: 'no-touchid' };
        }
        catch {
            return { ok: false, reason: 'unsupported' };
        }
    }
    if (!window.PublicKeyCredential)
        return { ok: false, reason: 'unsupported' };
    try {
        const ok = await PublicKeyCredential.isUserVerifyingPlatformAuthenticatorAvailable();
        return ok ? { ok: true } : { ok: false, reason: 'no-touchid' };
    }
    catch {
        return { ok: false, reason: 'unsupported' };
    }
}
/* 锁屏时根据探测结果显示/隐藏触控 ID 按钮。 */
async function updateTouchIdButton() {
    const btn = $('touchid-unlock-btn');
    const hint = $('touchid-hint');
    if (!btn)
        return;
    if (state.config?.remoteSession) {
        btn.hidden = true;
        if (hint)
            hint.hidden = true;
        return;
    }
    const res = await touchIdAvailable();
    if (window.AideNativeBiometrics?.platform === 'windows')
        btn.textContent = t('Windows Hello 解锁');
    if (!res.ok) {
        btn.hidden = true;
        if (hint) {
            hint.hidden = res.reason !== 'use-localhost';
        }
        return;
    }
    // 平台 authenticator 可用：按是否已注册凭证决定可点 / 置灰
    btn.hidden = false;
    const hasCred = !!(state.config && state.config.hasPlatformCredential) && (!res.native || res.enrolled);
    btn.disabled = !hasCred;
    btn.classList.toggle('disabled', !hasCred);
    btn.setAttribute('aria-disabled', String(!hasCred));
    if (hint) {
        hint.hidden = hasCred;
        hint.textContent = t(res.native ? (window.AideNativeBiometrics?.platform === 'windows' ? '请先用密码解锁，在设置 → 账户中绑定 Windows Hello' : '请先用密码解锁，在设置 → 账户中为 Aide 桌面绑定触控 ID') : '未注册触控 ID，可在设置 → 账号中绑定');
    }
}
function assertionToJSON(a) {
    return {
        id: a.id, rawId: bufToB64u(a.rawId), type: a.type,
        response: {
            clientDataJSON: bufToB64u(a.response.clientDataJSON),
            authenticatorData: bufToB64u(a.response.authenticatorData),
            signature: bufToB64u(a.response.signature),
            userHandle: a.response.userHandle ? bufToB64u(a.response.userHandle) : null,
        },
    };
}
async function requestPlatformAssertion(start) {
    if (window.AideNativeBiometrics)
        return window.AideNativeBiometrics.get(start);
    const assertion = await navigator.credentials.get({ publicKey: {
            challenge: b64uToBuf(start.challenge), rpId: start.rpId,
            allowCredentials: start.allowCredentials.map((c) => ({ type: c.type, id: b64uToBuf(c.id), transports: c.transports })),
            userVerification: start.userVerification || 'preferred', timeout: 120000,
        } });
    return assertion ? assertionToJSON(assertion) : null;
}
async function createPlatformCredential(start) {
    if (window.AideNativeBiometrics)
        return window.AideNativeBiometrics.create(start);
    const cred = await navigator.credentials.create({ publicKey: {
            challenge: b64uToBuf(start.challenge), rp: { id: start.rp.id, name: start.rp.name },
            user: { id: b64uToBuf(start.user.id), name: start.user.name, displayName: start.user.displayName },
            pubKeyCredParams: start.pubKeyCredParams, authenticatorSelection: start.authenticatorSelection,
            excludeCredentials: (start.excludeCredentials || []).map((c) => ({ type: c.type, id: b64uToBuf(c.id), transports: c.transports })),
            timeout: 120000, attestation: start.attestation || 'none',
        } });
    return cred ? { id: cred.id, rawId: bufToB64u(cred.rawId), type: cred.type, response: {
            attestationObject: bufToB64u(cred.response.attestationObject), clientDataJSON: bufToB64u(cred.response.clientDataJSON),
        } } : null;
}
async function unlockByTouchId() {
    const btn = $('touchid-unlock-btn');
    if (lockScreen.unlocking)
        return;
    lockScreen.unlocking = true;
    if (btn)
        btn.disabled = true;
    try {
        const scope = window.LockCluster ? await LockCluster.prepareUnlock() : { global: true, gen: (await api('/lock-state')).gen };
        const start = await api('/webauthn/assertion/start', { method: 'POST', body: '{}' });
        if (!start.allowCredentials || !start.allowCredentials.length) {
            $('lock-error').textContent = t('未注册触控 ID 设备，请先在设置中绑定');
            return;
        }
        const assertion = await requestPlatformAssertion(start);
        if (!assertion) {
            $('lock-error').textContent = '';
            return;
        }
        const finishRes = await fetch('/api/webauthn/assertion/finish?challenge=' + encodeURIComponent(start.challenge) + '&lockGen=' + scope.gen + (scope.global ? '&unlockScreen=1' : ''), {
            method: 'POST',
            headers: { 'Authorization': 'Bearer ' + state.token, 'Content-Type': 'application/json' },
            body: JSON.stringify(assertion),
        });
        if (!finishRes.ok) {
            const err = await finishRes.json().catch(() => ({}));
            throw new Error(t(err.error || '验证失败，请重试'));
        }
        const verified = await finishRes.json();
        await dismissAfterUnlock(scope, verified.lockState);
    }
    catch (e) {
        if (e && e.name === 'NotAllowedError') {
            $('lock-error').textContent = '';
            return;
        }
        $('lock-error').textContent = e.message || t('验证失败，请重试');
    }
    finally {
        lockScreen.unlocking = false;
        if (btn)
            btn.disabled = false;
    }
}
$('lock-form').onsubmit = action(async (e) => {
    e.preventDefault();
    if (lockScreen.unlocking)
        return;
    lockScreen.unlocking = true;
    const button = $('lock-form').querySelector('button[type=submit]');
    if (button)
        button.disabled = true;
    try {
        await unlockScreen($('lock-password').value);
        $('lock-password').value = '';
    }
    catch (err) {
        $('lock-error').textContent = err.message || t('验证失败，请重试');
        try {
            $('lock-password').select();
        }
        catch (_) { }
    }
    finally {
        lockScreen.unlocking = false;
        if (button)
            button.disabled = false;
    }
});
const touchidBtn = $('touchid-unlock-btn');
if (touchidBtn)
    touchidBtn.onclick = action(unlockByTouchId);
// 集群把 effectiveLocked 映射到本地视觉（master 自身、slave 收到 lock/unlock 均走这里）
if (typeof LockCluster !== 'undefined') {
    LockCluster.on('effective', (locked) => { if (locked)
        applyLockVisual();
    else {
        releaseLockVisual();
        resetIdleTimer();
    } });
    LockCluster.on('role', () => resetIdleTimer());
    LockCluster.on('error', (message) => { if (lockScreen.locked)
        $('lock-error').textContent = message; });
    LockCluster.setRemoteActivityHook((at) => resetIdleTimer(true, at)); // master uses the actual last input, including trailing pings
}
// Capture viewer input before pan/zoom/measurement handlers cancel defaults or
// stop bubbling. Wheel zoom need not cause a DOM scroll or a compatibility click.
const lockActivityEvents = ['pointerdown', 'pointermove', 'pointerup', 'wheel', 'mousemove', 'keydown', 'click', 'scroll', 'touchstart'];
lockActivityEvents.forEach((ev) => window.addEventListener(ev, () => {
    // master 自己活动即续表；slave 活动节流发 ping，由 master 续表
    if (lockScreen.locked)
        return;
    window.AideLANAccess?.activity();
    if (typeof LockCluster !== 'undefined')
        LockCluster.noteActivity();
    resetIdleTimer(true);
}, { passive: true, capture: true }));
setInterval(() => { if (lockScreen.locked)
    refreshLockStatus(); }, 1000);
// 设置面板「账户」：用户名 / 锁屏密码 / 锁屏时间 / 立即锁屏
function renderAccountControl() {
    const wrap = el('div', 'settings-control account-control');
    const cfg = state.config || {};
    const hasPw = !!cfg.hasPassword;
    const uRow = el('div', 'account-row');
    uRow.append(el('span', '', t('用户名')));
    const uInput = el('input');
    uInput.type = 'text';
    uInput.maxLength = 24;
    uInput.placeholder = t('可选，用于欢迎语');
    uInput.value = cfg.userName || '';
    uRow.append(uInput);
    const tRow = el('div', 'account-row');
    tRow.append(el('span', '', t('锁屏时间(秒)')));
    const tInput = el('input');
    tInput.type = 'number';
    tInput.min = cfg.remoteAccessEnabled ? 1 : 0;
    tInput.max = 86400;
    tInput.placeholder = '0';
    tInput.value = cfg.lockTimeoutSec || 0;
    tRow.append(tInput);
    const oldRow = el('div', 'account-row');
    oldRow.append(el('span', '', t('原密码')));
    const oldPw = el('input');
    oldPw.type = 'password';
    oldPw.autocomplete = 'off';
    oldPw.placeholder = hasPw ? t('已设置，改密需输入') : t('未设置');
    oldPw.disabled = !hasPw;
    oldRow.append(oldPw);
    const newRow = el('div', 'account-row');
    newRow.append(el('span', '', t('新密码')));
    const newPw = el('input');
    newPw.type = 'password';
    newPw.autocomplete = 'off';
    newPw.placeholder = hasPw ? t('留空不修改') : t('设置后用于解锁');
    newRow.append(newPw);
    const actions = el('div', 'account-actions');
    const save = el('button', 'primary', t('保存'));
    save.type = 'button';
    save.onclick = action(async () => {
        const body = { userName: uInput.value.trim(), lockTimeoutSec: parseInt(tInput.value, 10) || 0, activeModel: cfg.activeModel || '' };
        if (newPw.value) {
            body.newPassword = newPw.value;
            if (hasPw)
                body.oldPassword = oldPw.value;
        }
        await api('/settings', { method: 'PUT', body: JSON.stringify(body) });
        await refreshConfig();
        newPw.value = '';
        oldPw.value = '';
        toast(t('账户设置已保存'));
        window.AideLANAccess?.update(wrap, state.config);
        resetIdleTimer();
    });
    const lockBtn = el('button', 'quiet', t('立即锁屏'));
    lockBtn.type = 'button';
    lockBtn.onclick = action(lockScreenNow);
    actions.append(save, lockBtn);
    wrap.append(uRow, tRow, oldRow, newRow, actions);
    if (window.AideLANAccess)
        wrap.append(window.AideLANAccess.render(cfg, () => { tInput.min = state.config.remoteAccessEnabled ? 1 : 0; tInput.value = state.config.lockTimeoutSec || 0; }));
    // ── 触控 ID / Passkey 管理 ──
    if (cfg.webAuthnReady) {
        const waSection = el('div', 'wa-section');
        waSection.append(el('div', 'control-label', t('触控 ID / Passkey')));
        const waList = el('div', 'wa-cred-list');
        const regBtn = el('button', 'quiet', t(window.AideNativeBiometrics ? (window.AideNativeBiometrics.platform === 'windows' ? '绑定 Windows Hello' : '绑定本机 Touch ID') : '注册新设备'));
        regBtn.type = 'button';
        if (window.AideNativeBiometrics)
            waSection.append(el('p', 'muted', t(window.AideNativeBiometrics?.platform === 'windows' ? 'Aide 桌面需单独绑定 Windows Hello，浏览器的现有凭据会保留。' : 'Aide 桌面需单独绑定一次，Safari 的现有指纹凭据会保留。')));
        async function refreshWaList() {
            waList.replaceChildren();
            try {
                const creds = await api('/webauthn/credentials');
                if (state.config)
                    state.config.hasPlatformCredential = creds.length > 0;
                updateTouchIdButton();
                if (!creds.length)
                    waList.append(el('div', 'wa-cred-meta', t('未注册设备')));
                creds.forEach((c) => {
                    const item = el('div', 'wa-cred-item');
                    const nameEl = el('span', 'wa-cred-name', t(c.name));
                    const meta = el('span', 'wa-cred-meta', new Date((c.createdAt || 0) * 1000).toLocaleDateString());
                    const delBtn = el('button', 'quiet', t('删除'));
                    delBtn.type = 'button';
                    delBtn.onclick = action(async () => {
                        const pw = await passwordPrompt(t('删除设备请输入原密码'));
                        if (!pw)
                            return;
                        await api('/webauthn/credentials/' + encodeURIComponent(c.id), { method: 'DELETE', body: JSON.stringify({ oldPassword: pw }) });
                        toast(t('设备已删除'));
                        refreshWaList();
                    });
                    item.append(nameEl, meta, delBtn);
                    waList.append(item);
                });
            }
            catch (_) { }
        }
        refreshWaList();
        regBtn.onclick = action(async () => {
            if (location.hostname !== 'localhost') {
                toast(t('请用 localhost 打开以使用 Touch ID'));
                return;
            }
            const pw = await passwordPrompt(t(window.AideNativeBiometrics?.platform === 'windows' ? '绑定 Windows Hello 需验证原密码' : '注册触控 ID 需验证原密码'));
            if (!pw)
                return;
            const start = await api('/webauthn/register/start', { method: 'POST', body: JSON.stringify({ oldPassword: pw }) });
            const credJSON = await createPlatformCredential(start);
            if (!credJSON)
                return;
            const finishRes = await fetch('/api/webauthn/register/finish?challenge=' + encodeURIComponent(start.challenge) + (window.AideNativeBiometrics ? '&label=' + encodeURIComponent(window.AideNativeBiometrics?.platform === 'windows' ? 'Aide 桌面 · Windows Hello' : 'Aide 桌面 · Touch ID') : ''), {
                method: 'POST',
                headers: { 'Authorization': 'Bearer ' + state.token, 'Content-Type': 'application/json' },
                body: JSON.stringify(credJSON),
            });
            if (!finishRes.ok) {
                const e = await finishRes.json().catch(() => ({}));
                toast(t(e.error || '注册失败'));
                return;
            }
            toast(t('触控 ID 已绑定'));
            refreshWaList();
        });
        waSection.append(waList, regBtn);
        wrap.append(waSection);
    }
    // Local-only user custody keys. The server returns metadata only; values cannot be read back.
    const custody = el('section', 'wa-section custody-key-section');
    custody.append(el('div', 'control-label', t('代持密钥')));
    custody.append(el('small', 'custody-key-note', t('密钥仅保存在当前 Aide 实例的加密保险库，不会随模型 API 请求、配置备份或导出传输。此页面不会再次显示已保存的密钥。')));
    const custodyStatus = el('div', 'wa-cred-meta', t('正在读取本地保险库…'));
    const custodyList = el('div', 'wa-cred-list');
    const custodyForm = el('div', 'custody-key-form');
    const custodyName = el('input');
    custodyName.type = 'text';
    custodyName.maxLength = 80;
    custodyName.autocomplete = 'off';
    custodyName.placeholder = t('密钥名称');
    const custodySecret = el('input');
    custodySecret.type = 'password';
    custodySecret.autocomplete = 'new-password';
    custodySecret.maxLength = 16384;
    custodySecret.placeholder = t('输入代持密钥');
    const custodyActions = el('div', 'account-actions');
    const custodySave = el('button', 'primary', t('保存代持密钥'));
    custodySave.type = 'button';
    const custodyCancel = el('button', 'quiet', t('取消编辑'));
    custodyCancel.type = 'button';
    custodyCancel.hidden = true;
    custodyActions.append(custodySave, custodyCancel);
    custodyForm.append(custodyName, custodySecret, custodyActions);
    let editingCustodyID = '';
    function resetCustodyForm() {
        editingCustodyID = '';
        custodyName.value = '';
        custodySecret.value = '';
        custodySecret.placeholder = t('输入代持密钥');
        custodySave.textContent = t('保存代持密钥');
        custodyCancel.hidden = true;
    }
    async function refreshCustodyKeys() {
        custodyList.replaceChildren();
        try {
            const data = await api('/account/custody-keys');
            custodyStatus.textContent = data.unlocked ? t('当前 Aide 实例的加密保险库已解锁') : t('保险库已锁定，请先解锁后管理密钥');
            custodySave.disabled = !data.unlocked;
            for (const entry of data.entries || []) {
                const row = el('div', 'wa-cred-item');
                const info = el('div', 'custody-key-info');
                info.append(el('span', 'wa-cred-name', entry.name || t('未命名密钥')));
                info.append(el('span', 'wa-cred-meta', t('已加密保存 · 更新于 {0}', new Date(entry.updatedAt).toLocaleString())));
                const edit = el('button', 'quiet', t('替换密钥'));
                edit.type = 'button';
                edit.disabled = !data.unlocked;
                edit.onclick = () => {
                    editingCustodyID = entry.id;
                    custodyName.value = entry.name || '';
                    custodySecret.value = '';
                    custodySecret.placeholder = t('输入新的密钥值');
                    custodySave.textContent = t('保存替换');
                    custodyCancel.hidden = false;
                    custodySecret.focus();
                };
                const remove = el('button', 'quiet', t('删除'));
                remove.type = 'button';
                remove.disabled = !data.unlocked;
                remove.onclick = action(async () => {
                    if (!confirm(t('删除代持密钥“{0}”？此操作无法撤销。', entry.name)))
                        return;
                    await api('/account/custody-keys/' + encodeURIComponent(entry.id), { method: 'DELETE' });
                    resetCustodyForm();
                    await refreshCustodyKeys();
                    toast(t('代持密钥已删除'));
                });
                row.append(info, edit, remove);
                custodyList.append(row);
            }
            if (!(data.entries || []).length)
                custodyList.append(el('div', 'wa-cred-meta', t('尚无代持密钥')));
        }
        catch (error) {
            custodyStatus.textContent = error.message || t('无法读取当前 Aide 实例保险库状态');
        }
    }
    custodySave.onclick = action(async () => {
        if (!custodyName.value.trim() || !custodySecret.value) {
            toast(t('请填写名称和密钥'));
            return;
        }
        await api('/account/custody-keys', { method: 'PUT', body: JSON.stringify({ id: editingCustodyID, name: custodyName.value, secret: custodySecret.value }) });
        custodySecret.value = '';
        resetCustodyForm();
        await refreshCustodyKeys();
        toast(t('代持密钥已加密保存'));
    });
    custodyCancel.onclick = resetCustodyForm;
    custody.append(custodyStatus, custodyList, custodyForm);
    wrap.append(custody);
    refreshCustodyKeys();
    wrap.append(el('small', '', t('不设密码且锁屏时间为 0 时不锁屏。密码同时作为小秘对话历史的 AES-256-GCM 加密密钥，只存哈希、不明文回显。')));
    return wrap;
}
controlRenderers['account'] = renderAccountControl;
// ===== 配置备份：导出 / 导入引导 =====
function renderBackupControl() {
    const wrap = el('div', 'settings-control backup-control');
    // ---------- 导出 ----------
    const exp = el('div', 'backup-block');
    exp.append(el('div', 'backup-block-title', t('导出配置')));
    exp.append(el('p', 'backup-desc', t('将模型、沙箱、性格、语音、账户等全部配置导出为一个 JSON 备份文件，便于迁移或恢复。')));
    const secBox = el('label', 'backup-check');
    const sec = el('input');
    sec.type = 'checkbox';
    secBox.append(sec, el('span', '', t('包含敏感凭据（API Key、登录密码哈希、性格密文、来源密钥）')));
    exp.append(secBox);
    exp.append(el('p', 'backup-warn', t('注意：API Key 等密钥以加密信封导出、不含明文；仍请妥善保管备份文件，不要分享或上传到公共位置。')));
    const voiceBox = el('label', 'backup-check');
    const vc = el('input');
    vc.type = 'checkbox';
    voiceBox.append(vc, el('span', '', t('包含语音小秘的对话历史')));
    exp.append(voiceBox);
    const expBtn = el('button', 'primary', t('导出配置'));
    exp.append(expBtn);
    expBtn.onclick = action(async () => {
        expBtn.disabled = true;
        try {
            const res = await fetch('/api/config/export', { method: 'POST', headers: { Authorization: 'Bearer ' + state.token, 'Content-Type': 'application/json' }, body: JSON.stringify({ includeSecrets: sec.checked, includeVoiceData: vc.checked }) });
            if (!res.ok) {
                toast(t('导出失败：') + res.status);
                return;
            }
            const blob = await res.blob();
            let fn = 'aide-config.json';
            const m = (res.headers.get('Content-Disposition') || '').match(/filename="?([^"]+)"?/);
            if (m)
                fn = m[1];
            const url = URL.createObjectURL(blob);
            const a = el('a');
            a.href = url;
            a.download = fn;
            document.body.appendChild(a);
            a.click();
            a.remove();
            setTimeout(() => URL.revokeObjectURL(url), 1500);
            toast(t('配置已导出：') + fn);
        }
        finally {
            expBtn.disabled = false;
        }
    });
    // ---------- 导入 ----------
    const imp = el('div', 'backup-block');
    imp.append(el('div', 'backup-block-title', t('导入配置')));
    imp.append(el('p', 'backup-desc', t('选择此前导出的 aide 配置备份文件，确认内容后导入。')));
    const fileInput = el('input');
    fileInput.type = 'file';
    fileInput.accept = '.json,application/json';
    fileInput.style.display = 'none';
    const chooseBtn = el('button', 'quiet', t('选择备份文件'));
    imp.append(chooseBtn, fileInput);
    const info = el('div', 'backup-info hidden');
    const impSecBox = el('label', 'backup-check');
    const impSec = el('input');
    impSec.type = 'checkbox';
    impSecBox.append(impSec, el('span', '', t('导入敏感凭据')));
    const impVoiceBox = el('label', 'backup-check');
    const impVoice = el('input');
    impVoice.type = 'checkbox';
    impVoiceBox.append(impVoice, el('span', '', t('导入小秘对话历史')));
    const impNote = el('p', 'backup-note', t('导入前会自动把当前配置另存为回滚点 settings.json.pre-import。'));
    const pwNote = el('p', 'backup-warn', t('若导入含密码哈希的备份，登录密码将变为备份时的密码，之后需用该密码解锁。'));
    const impBtn = el('button', 'primary', t('确认导入'));
    impBtn.disabled = true;
    info.append(impSecBox, impVoiceBox, impNote, pwNote, impBtn);
    imp.append(info);
    let parsed = null, armTimer = null;
    chooseBtn.onclick = () => fileInput.click();
    fileInput.onchange = () => {
        const f = fileInput.files[0];
        if (!f)
            return;
        const rd = new FileReader();
        rd.onload = () => {
            try {
                parsed = JSON.parse(rd.result);
                if (parsed.format !== 'aide-config-backup') {
                    toast(t('不是有效的 aide 配置备份文件'));
                    parsed = null;
                    return;
                }
                info.classList.remove('hidden');
                info.querySelector('.backup-meta')?.remove();
                const meta = el('div', 'backup-meta');
                meta.append(el('div', '', t('来源版本') + '：' + (parsed.appVersion || '?')));
                meta.append(el('div', '', t('导出时间') + '：' + fmtBackupTime(parsed.exportedAt)));
                const tags = el('div', 'backup-tags');
                if (parsed.includeSecrets)
                    tags.append(el('span', 'backup-tag tag-secret', t('含敏感凭据')));
                if (parsed.includeVoiceData)
                    tags.append(el('span', 'backup-tag tag-voice', t('含小秘历史')));
                if (!tags.children.length)
                    tags.append(el('span', 'backup-tag', t('仅配置')));
                meta.append(tags);
                info.prepend(meta);
                impSec.disabled = !parsed.includeSecrets;
                impSec.checked = !!parsed.includeSecrets;
                impVoice.disabled = !parsed.includeVoiceData;
                impVoice.checked = !!parsed.includeVoiceData;
                impBtn.disabled = false;
            }
            catch (e) {
                toast(t('文件解析失败，请选择有效的 JSON 备份'));
                parsed = null;
            }
        };
        rd.readAsText(f);
    };
    impBtn.onclick = action(async () => {
        if (!impBtn.dataset.armed) {
            impBtn.dataset.armed = '1';
            impBtn.textContent = t('再次点击以确认导入');
            armTimer = setTimeout(() => { delete impBtn.dataset.armed; impBtn.textContent = t('确认导入'); }, 3500);
            return;
        }
        clearTimeout(armTimer);
        impBtn.disabled = true;
        try {
            const res = await api('/config/import', { method: 'POST', body: JSON.stringify({ backup: parsed, importSecrets: impSec.checked, importVoice: impVoice.checked }) });
            await refreshConfig();
            if (res.passwordChanged)
                toast(t('导入完成：登录密码已变更为备份时的密码，请使用该密码解锁'));
            else if (res.migratedKey)
                toast(t('配置导入完成，API Key 已安全迁移至加密保险库'));
            else
                toast(t('配置导入完成'));
            parsed = null;
            fileInput.value = '';
            info.classList.add('hidden');
            delete impBtn.dataset.armed;
            impBtn.textContent = t('确认导入');
        }
        catch (e) {
            toast(t('导入失败：') + (e.message || e));
            impBtn.disabled = false;
        }
    });
    wrap.append(exp, el('div', 'backup-divider'), imp);
    return wrap;
}
controlRenderers['config-backup'] = renderBackupControl;
function fmtBackupTime(iso) { try {
    return new Date(iso).toLocaleString();
}
catch {
    return iso || '';
} }
// ===== 危险操作：恢复出厂设置（#40）=====
// 范围可选、默认只勾"设置项"；强确认（勾选不可恢复 + 输入"重置"）；
// 涉及凭据/小秘历史时要求重输登录密码；执行前自动备份并告知备份路径；
// /workspace、/context 里的用户代码与文件永不删除。
function renderFactoryResetControl() {
    const wrap = el('div', 'settings-control');
    const zone = el('div', 'danger-zone');
    zone.append(el('div', 'backup-block-title', t('恢复出厂设置')));
    zone.append(el('p', 'backup-desc', t('以下操作会改动 aide 的配置与本地数据。/workspace 与 /context 里的你的代码和文件永远不会被删除。')));
    const btn = el('button', 'danger-outline', t('开始重置…'));
    btn.type = 'button';
    zone.append(btn);
    wrap.append(zone);
    btn.onclick = action(() => openFactoryResetDialog());
    return wrap;
}
controlRenderers['factory-reset'] = renderFactoryResetControl;
let frDialog = null;
function openFactoryResetDialog() {
    if (frDialog) {
        frDialog.remove();
        frDialog = null;
    }
    const dlg = el('dialog', 'fr-dialog');
    frDialog = dlg;
    const head = el('div', 'dialog-heading');
    head.append(el('h2', '', t('恢复出厂设置')));
    const closeX = el('button', 'icon-button', '×');
    closeX.type = 'button';
    closeX.onclick = () => dlg.close();
    head.append(closeX);
    dlg.append(head);
    dlg.append(el('p', '', t('选择要重置的范围。默认只重置设置项；更具破坏性的项需要你主动勾选。执行前会自动生成完整备份（含加密密钥与小秘历史）。')));
    // 范围分组复选框
    const groups = [
        { key: 'settings', label: t('设置项'), desc: t('模型 / TTS / 主题 / 权限 / 工具轮数 / 推理强度 / 沙箱 / 工作流 / 无障碍'), checked: true },
        { key: 'sessionsAndMemory', label: t('会话与记忆'), desc: t('全部会话 + aide 核心记忆 + 小秘历史/记忆 + 性格恢复默认'), checked: false },
        { key: 'credentialsAndKeys', label: t('凭据与密钥'), desc: t('登录密码 / API Key / SSH·vault 凭据 / 来源密钥 / 调试令牌 / WebAuthn / KDF salt / access-token'), checked: false },
        { key: 'workspaceConfig', label: t('工作空间配置'), desc: t('工作空间连接配置回到本地默认（不删除任何用户文件）'), checked: false },
    ];
    const boxes = {};
    for (const g of groups) {
        const row = el('label', 'fr-row');
        const cb = el('input');
        cb.type = 'checkbox';
        cb.checked = g.checked;
        boxes[g.key] = cb;
        const txt = el('span');
        txt.append(el('strong', '', g.label));
        txt.append(el('div', 'muted', g.desc));
        row.append(cb, txt);
        dlg.append(row);
    }
    // 强确认：不可恢复勾选
    const ackBox = el('label', 'checkbox');
    const ack = el('input');
    ack.type = 'checkbox';
    ackBox.append(ack, el('span', '', t('我了解此操作不可恢复')));
    dlg.append(ackBox);
    // 输入"重置"二字
    const confirmLabel = el('label', '', t('输入"重置"以确认'));
    const confirmInput = el('input');
    confirmInput.type = 'text';
    confirmInput.autocomplete = 'off';
    const resetConfirmation = t('重置');
    confirmInput.placeholder = resetConfirmation;
    confirmLabel.append(confirmInput);
    dlg.append(confirmLabel);
    // 密码框：涉及凭据/小秘历史且已设密码时显示
    const pwRow = el('label', 'fr-pw-row hidden', t('登录密码（确认本人）'));
    const pwInput = el('input');
    pwInput.type = 'password';
    pwInput.autocomplete = 'off';
    pwRow.append(pwInput);
    dlg.append(pwRow);
    const preserve = el('p', 'backup-warn', t('永不删除：/workspace 与 /context 里的用户代码与文件。备份位于 /data/config/backups/。'));
    dlg.append(preserve);
    const resultNote = el('p', 'fr-result hidden');
    dlg.append(resultNote);
    const actions = el('div', 'editor-footer');
    const cancel = el('button', 'quiet', t('取消'));
    cancel.type = 'button';
    cancel.onclick = () => dlg.close();
    const exec = el('button', 'danger-outline', t('执行重置'));
    exec.type = 'button';
    exec.disabled = true;
    actions.append(cancel, exec);
    dlg.append(actions);
    document.body.append(dlg);
    const needPw = () => (boxes.credentialsAndKeys.checked || boxes.sessionsAndMemory.checked) && state.config?.hasPassword;
    const refresh = () => {
        pwRow.classList.toggle('hidden', !needPw());
        const anyScope = Object.values(boxes).some((b) => b.checked);
        exec.disabled = !(anyScope && ack.checked && confirmInput.value.trim() === resetConfirmation);
    };
    for (const b of Object.values(boxes))
        b.onchange = refresh;
    ack.onchange = refresh;
    confirmInput.oninput = refresh;
    exec.onclick = action(async () => {
        exec.disabled = true;
        exec.textContent = t('正在重置…');
        try {
            const res = await api('/factory-reset', { method: 'POST', body: JSON.stringify({
                    scope: {
                        settings: boxes.settings.checked,
                        sessionsAndMemory: boxes.sessionsAndMemory.checked,
                        credentialsAndKeys: boxes.credentialsAndKeys.checked,
                        workspaceConfig: boxes.workspaceConfig.checked,
                    },
                    confirmText: '重置',
                    password: needPw() ? pwInput.value : '',
                }) });
            resultNote.classList.remove('hidden');
            resultNote.style.color = 'var(--danger)';
            resultNote.textContent = t('重置完成。备份：') + (res.backupPath || '');
            toast(t('恢复出厂设置完成，即将返回登录页'));
            setTimeout(() => window.location.reload(), 1600);
        }
        catch (e) {
            resultNote.classList.remove('hidden');
            resultNote.style.color = 'var(--danger)';
            resultNote.textContent = t('失败：') + (e.message || e);
            exec.disabled = false;
            exec.textContent = t('执行重置');
        }
    });
    if (typeof dlg.showModal === 'function')
        dlg.showModal();
    else
        dlg.setAttribute('open', '');
}
// ===== SQLite 查看器 =====
async function setupSqliteViewer(container, path, root) {
    container.innerHTML = '<div class="sqlite-empty">' + escapeHtml(t('正在加载数据库…')) + '</div>';
    try {
        // 获取表列表
        const tables = await api('/sqlite/tables?root=' + root + '&path=' + encodeURIComponent(path));
        if (!tables.length) {
            container.innerHTML = '<div class="sqlite-empty-center">' + escapeHtml(t('数据库中没有表')) + '</div>';
            return;
        }
        let html = '<div class="sqlite-layout">';
        // 左侧表列表
        html += '<div class="sqlite-table-list">';
        tables.forEach((t, i) => {
            html += `<div class="sqlite-table-item" data-table="${escapeHtml(t.name)}">${escapeHtml(t.name)} <span class="sqlite-table-count">(${t.rows} rows)</span></div>`;
        });
        html += '</div>';
        // 右侧数据区
        html += '<div class="sqlite-data-pane"><div class="sqlite-data-area">' + escapeHtml(t('点击左侧表查看数据')) + '</div></div>';
        html += '</div>';
        container.innerHTML = html;
        // 绑定表点击事件
        container.querySelectorAll('.sqlite-table-item').forEach((item) => {
            item.onclick = async () => {
                container.querySelectorAll('.sqlite-table-item').forEach((x) => x.style.background = '');
                item.style.background = 'var(--surface-hover)';
                const table = item.dataset.table;
                const dataArea = container.querySelector('.sqlite-data-area');
                dataArea.innerHTML = '<div class="sqlite-empty">' + escapeHtml(t('加载中…')) + '</div>';
                try {
                    const data = await api('/sqlite/data?root=' + root + '&path=' + encodeURIComponent(path) + '&table=' + encodeURIComponent(table) + '&limit=100&offset=0');
                    let tableHtml = '<div class="sqlite-meta">' + escapeHtml(t('共 {0} 行，显示前 {1} 行', data.total, data.rows.length)) + '</div>';
                    tableHtml += '<div class="sqlite-table-wrap"><table class="sqlite-table">';
                    tableHtml += '<thead><tr>';
                    data.columns.forEach((col) => {
                        tableHtml += `<th>${escapeHtml(col.name)}<div class="sqlite-col-type">${escapeHtml(col.type)}</div></th>`;
                    });
                    tableHtml += '</tr></thead><tbody>';
                    data.rows.forEach((row) => {
                        tableHtml += '<tr>';
                        data.columns.forEach((col) => {
                            const val = row[col.name];
                            tableHtml += `<td>${val === null ? '<span class="sqlite-null">NULL</span>' : escapeHtml(val)}</td>`;
                        });
                        tableHtml += '</tr>';
                    });
                    tableHtml += '</tbody></table></div>';
                    dataArea.innerHTML = tableHtml;
                }
                catch (e) {
                    dataArea.innerHTML = '<div class="sqlite-error">' + escapeHtml(t('加载失败：')) + ' ' + escapeHtml(e.message || '') + '</div>';
                }
            };
        });
        // 默认点击第一个表
        const firstTable = container.querySelector('.sqlite-table-item');
        if (firstTable)
            firstTable.click();
    }
    catch (e) {
        container.innerHTML = '<div class="sqlite-error">' + escapeHtml(t('加载失败：')) + ' ' + escapeHtml(e.message || '') + '</div>';
    }
}
// Star Map provenance and excerpts travel as prompt context but stay out of the
// editable user text. The synthetic locator must never become a message jump.
function starMapComposerReference(node, hit) {
    const quotes = window.AideSessionQuotes;
    if (!quotes || !['file', 'symbol', 'session'].includes(node.kind))
        return;
    const kind = hit ? 'map-document' : node.kind === 'session' ? 'map-session' : node.kind === 'symbol' ? 'map-symbol' : 'map-file';
    const provenance = node.sourceName ? ' · 来源：' + node.sourceName + (node.sourceType ? '（' + node.sourceType + '）' : '') + (node.source ? ' [' + node.source + ']' : '') : '';
    const reference = (node.kind === 'symbol' ? '[代码 ' + node.id + '] ' + node.path + ':' + node.line + '–' + node.endLine + ' · ' + node.name : node.kind === 'session' ? '[会话 ' + node.id + ' / #' + node.number + '] ' + node.name : '[文件 ' + node.id + '] ' + node.path) + provenance;
    const text = reference + (hit ? '\n[文档片段 ' + hit.id + '] ' + hit.locator + ' · SHA-256 ' + hit.hash + '\n' + hit.text : '')
        + (node.kind === 'session' && node.text ? '\n会话片段（索引摘录）：\n' + Array.from(node.text).slice(0, 1500).join('') : '');
    return { type: 'quote', kind, token: quotes.key('starmap', 'reference', kind, quotes.fingerprint(text)), text };
}
// Each star-map window has a scoped callback channel and an explicit destination.
$('open-starmap').onclick = () => {
    if (lockScreen.locked)
        return;
    const nonce = crypto.randomUUID();
    const originalSession = state.session?.id || '';
    const bridge = new BroadcastChannel('aide-stars-' + nonce);
    const sky = window.open('/starmap.html?channel=' + encodeURIComponent(nonce), '_blank');
    if (!sky) {
        bridge.close();
        toast(t('请允许弹出知识星图窗口'));
        return;
    }
    let inserting = false;
    bridge.onmessage = async (event) => {
        if (event.data?.type === 'sessions') {
            if (lockScreen.locked) {
                bridge.postMessage({ type: 'sessions', error: t('请先解锁工作台') });
                return;
            }
            try {
                const sessions = await api('/sessions');
                if (!lockScreen.locked)
                    bridge.postMessage({ type: 'sessions', sessions, originalSession });
            }
            catch (e) {
                bridge.postMessage({ type: 'sessions', error: e.message });
            }
            return;
        }
        if (event.data?.type !== 'insert')
            return;
        if (lockScreen.locked) {
            bridge.postMessage({ type: 'ack', message: t('请先解锁工作台') });
            return;
        }
        const reply = (message) => bridge.postMessage({ type: 'ack', message });
        if (inserting || state.pendingSessionId) {
            reply(t('会话正在切换或插入，请稍后再试'));
            return;
        }
        const explicitTarget = typeof event.data.session === 'string' && event.data.session.trim();
        const destination = explicitTarget || originalSession;
        if (!explicitTarget && (state.session?.id || '') !== originalSession) {
            reply(t('原会话已切换，请选择目标会话'));
            return;
        }
        const initialSession = state.session?.id || '', initialSequence = sessionSeq.value;
        const unchanged = () => !lockScreen.locked && sessionSeq.value === initialSequence && (state.session?.id || '') === initialSession;
        inserting = true;
        try {
            if (explicitTarget) {
                const sessions = await api('/sessions');
                if (!sessions.some((s) => s.id === destination))
                    throw Error(t('目标会话不存在或已归档'));
            }
            const n = await api('/knowledge-map?id=' + encodeURIComponent(event.data.id) + '&workspace=' + encodeURIComponent(event.data.workspace));
            if (!unchanged())
                throw Error(t('工作台状态已变化，请重新插入'));
            if (event.data.origin && event.data.origin !== n.origin) {
                throw Error(t('引用来源配置已变化，请重新选择星图节点'));
            }
            let documentQuote = null;
            if (event.data.document && n.kind === 'file') {
                const d = event.data.document;
                documentQuote = await api('/knowledge-map/documents/reference', { method: 'POST', body: JSON.stringify({ id: n.id, workspace: event.data.workspace, origin: n.origin || '', locator: d.locator, offset: d.offset, hash: d.hash }) });
            }
            if (!unchanged())
                throw Error(t('工作台状态已变化，请重新插入'));
            if (destination && destination !== initialSession) {
                await selectSession(destination);
                if (lockScreen.locked || state.pendingSessionId || state.session?.id !== destination || sessionSeq.value !== initialSequence + 1)
                    throw Error(t('目标会话已变化，请重新插入'));
            }
            const prompt = $('prompt');
            if (!prompt || prompt.disabled || prompt.readOnly)
                throw Error(t('当前会话无法接收引用'));
            const ref = starMapComposerReference(n, documentQuote);
            if (!ref)
                throw Error(t('请选择文件或会话节点'));
            if (!state.promptQuotes.some((quote) => quote.token === ref.token)) {
                const next = [...state.promptQuotes, ref];
                if (composerByteLength(composerPromptValue(prompt.value, next)) > PROMPT_MAX_BYTES)
                    throw Error(t('引用未添加：任务描述超过长度限制'));
                state.promptQuotes = next;
            }
            if (n.kind === 'file' || n.kind === 'symbol') {
                const att = { root: n.root, path: n.path };
                if (n.source)
                    att.source = n.source;
                const exists = state.attachments.some((a) => a.root === att.root && a.path === att.path && (a.source || '') === (att.source || ''));
                if (!exists)
                    state.attachments.push(att);
            }
            renderAttachments();
            updateSendEnabled();
            $('prompt').focus();
            reply(t('已插入会话草稿，尚未发送') + (state.session?.number ? ' · #' + state.session.number : ''));
        }
        catch (e) {
            reply(e.message);
        }
        finally {
            inserting = false;
        }
    };
    // Stop listening once the independently opened window is closed.
    const timer = setInterval(() => { if (sky.closed) {
        clearInterval(timer);
        bridge.close();
    } }, 2000);
};
document.addEventListener('visibilitychange', () => { if (!document.hidden && state.config)
    refreshApprovalPolicy().catch(() => { }); });
function renderAgentManagementControl() {
    const wrap = el('div', 'settings-control agent-management-settings');
    const description = el('p', 'muted', t('仅控制创建、修改、安装、启停和删除等管理动作。已启用插件的日常调用、引用文件的读取与写入仍遵循现有权限；不会解开引用的可见或可写锁。'));
    wrap.append(description);
    const values = {};
    for (const [role, items] of [['助理', [['assistantPlugins', '管理插件'], ['assistantReferences', '管理引用']]], ['aide', [['aidePlugins', '管理插件'], ['aideReferences', '管理引用']]]]) {
        const group = el('fieldset', 'agent-management-group');
        group.append(el('legend', '', t(role)));
        for (const [key, label] of items) {
            const row = el('label', 'agent-management-option'), input = el('input');
            input.type = 'checkbox';
            input.checked = !!state.config?.agentManagement?.[key];
            input.name = key;
            values[key] = input;
            row.append(input, el('span', '', t(label)));
            group.append(row);
        }
        wrap.append(group);
    }
    wrap.append(el('small', 'muted', t('管理变更先生成提案，由你审阅确认后执行。关闭权限后，尚未执行的提案也会被阻止。')));
    const autosave = settingsAutosave(wrap, () => ({ agentManagement: Object.fromEntries(Object.entries(values).map(([k, v]) => [k, v.checked])) }), {
        rollback: () => { for (const [key, input] of Object.entries(values))
            input.checked = !!state.config?.agentManagement?.[key]; },
        accepted: () => { for (const [key, input] of Object.entries(values))
            input.checked = !!state.config?.agentManagement?.[key]; }
    });
    for (const input of Object.values(values))
        input.onchange = () => autosave.change();
    return wrap;
}
controlRenderers['agent-management'] = renderAgentManagementControl;
controlRenderers['plugin-routing'] = () => window.AidePluginMarket.renderSettings();
controlRenderers['local-mounts'] = () => window.AideLocalMounts.render({ api, t, el, blocked: () => lockScreen.locked });
function setupBrowseMountSelector(root, field) {
    let select = $('ws-browse-mount');
    if (!select) {
        select = el('select');
        select.id = 'ws-browse-mount';
        select.setAttribute('aria-label', t('选择本地目录'));
        $('ws-browse-address').parentElement.before(select);
        select.onchange = action(async () => { const b = wsState.browse; b.root = select.value; b.dir = '.'; await loadBrowseDir(); });
    }
    select.hidden = root === 'workspace' || root === 'remote';
    select.replaceChildren();
    for (const item of [{ id: 'local', name: t('默认本地目录') }, ...(field === 'cache-path' ? [] : state.localMounts || []).map((e) => ({ id: 'mount:' + e.id, name: e.name + ' · ' + t(e.readOnly ? '只读' : '读写') }))]) {
        const o = el('option', '', item.name);
        o.value = item.id;
        select.append(o);
    }
    select.value = root;
}
function renderPWRun(run) {
    const panel = el('section', 'parallel-progress');
    panel.append(el('strong', '', 'PW · ' + run.pw.definition.name));
    for (const n of run.pw.definition.nodes) {
        const info = run.pw.nodes[n.id] || {};
        const row = el('details', 'parallel-part');
        row.style.display = 'block';
        row.append(el('summary', '', n.title + ' · ' + t({ pending: '等待', running: '运行中', waiting: '等待确认', completed: '成功', failed: '失败', skipped: '跳过' }[info.status] || info.status)));
        if (info.output)
            row.append(el('pre', '', info.output));
        if (info.error)
            row.append(el('p', '', info.error));
        if (info.status === 'waiting' && run.status === 'running') {
            row.open = true;
            row.append(el('pre', '', JSON.stringify(info.request || { tool: n.tool, arguments: n.arguments, text: n.text }, null, 2)));
            for (const [label, approved] of [['确认执行', true], ['拒绝', false]]) {
                const b = el('button', 'quiet', t(label));
                b.onclick = action(async () => { await api('/professional-workflow/control', { method: 'POST', body: JSON.stringify({ action: 'approve', sessionId: state.session.id, runId: run.id, nodeId: n.id, approved }) }); await selectSession(state.session.id); });
                row.append(b);
            }
        }
        panel.append(row);
    }
    if (run.status === 'running') {
        const b = el('button', 'quiet', t('停止 PW'));
        b.onclick = action(async () => { await api('/professional-workflow/control', { method: 'POST', body: JSON.stringify({ action: 'cancel', sessionId: state.session.id, runId: run.id }) }); await selectSession(state.session.id); });
        panel.append(b);
    }
    return panel;
}
// User-configurable workbench shortcuts share the same click paths and state guards.
window.AideKeybindings.install({ blocked: () => lockScreen.locked || !state.token, actions: {
        search: () => { $('global-search').focus(); $('global-search').select(); if (!searchResultsWanted)
            showGlobalSearch(); },
        newSession: () => { action(newSession)(); }, settings: () => { void openSettingsSheet(); }, focusPrompt: () => { $('prompt').focus(); },
        ...Object.fromEntries([['files', 'files-toggle'], ['plugins', 'plugins-toggle'], ['trajectory', 'trajectory-toggle'], ['terminal', 'terminal-toggle'], ['stop', 'stop-active-run']].map(([name, id]) => [name, () => { const b = $(id); if (!b || b.hidden || b.disabled || !b.getClientRects().length)
                return false; b.click(); }]))
    } });
function syncKeybindingHints() {
    const bindings = window.AideKeybindings.getAll();
    for (const [selector, id] of [['.search-shortcut', 'search'], ['#new-session kbd', 'newSession']]) {
        const node = document.querySelector(selector);
        if (node) {
            node.textContent = window.AideKeybindings.format(bindings[id]);
            node.hidden = !bindings[id];
        }
    }
    if (!state.submitting && !state.previewOverLimit)
        $('composer-hint').textContent = window.AideKeybindings.hint(t);
}
window.aideUI?.subscribe(syncKeybindingHints);
window.addEventListener('aide:language', syncKeybindingHints);
syncKeybindingHints();
window.AideDesktopCapture.install({ t,
    available: () => !lockScreen.locked && !!state.token && !state.submitting && !state.pendingSessionId && !document.querySelector('dialog[open],.settings-sheet.open,.workspace-sheet.open,.trajectory-sheet.open'),
    scope: () => JSON.stringify([recoveryScope(), state.session?.id || '', sessionSeq.value]),
    attach: queueComposerFiles,
    focus: () => $('prompt').focus(), notify: (message) => toast(message)
});
