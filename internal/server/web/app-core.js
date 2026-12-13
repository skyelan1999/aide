'use strict';
// @ts-expect-error -- independent page scripts share the historical global helper name.
const t = (key, ...args) => window.aideI18n ? window.aideI18n.t(key, ...args) : String(key).replace(/\{(\d+)\}/g, (m, i) => args[i] ?? m);
// @ts-expect-error -- independent page scripts share the historical global DOM helper name.
const $ = (id) => document.getElementById(id);
function updateFavicon() {
    const icon = $('app-favicon');
    if (!icon)
        return;
    const styles = getComputedStyle(document.documentElement);
    const brand = styles.getPropertyValue('--brand').trim() || '#007aff';
    const foreground = styles.getPropertyValue('--on-brand').trim() || '#ffffff';
    const svg = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64"><rect width="64" height="64" rx="15" fill="${brand}"/><text x="32" y="49" text-anchor="middle" font-family="Inter,-apple-system,BlinkMacSystemFont,Segoe UI,sans-serif" font-size="53" font-weight="800" fill="${foreground}">a</text></svg>`;
    icon.href = 'data:image/svg+xml;charset=utf-8,' + encodeURIComponent(svg);
}
updateFavicon();
if (window.aideUI?.subscribe)
    window.aideUI.subscribe(updateFavicon);
// @ts-expect-error -- app state is global to the classic scripts loaded after this file.
const state = { token: localStorage.getItem('aide-token') || '', session: null, sessionJSON: '', historyLimit: 12, historyScroll: false, pendingSessionId: '', submitting: false, mode: 'chat', root: 'workspace', dir: '.', fileDirs: {}, fileEntries: [], fileSelection: new Set(), fileSelectionLocation: '', fileSelectionAnchor: -1, fileSearch: '', fileSearchScope: 'folder', fileSearchMatch: 'fuzzy', commandHistory: [], commandHistoryIndex: 0, commandHistoryDraft: '', attachments: [], promptQuotes: [], file: null, busy: false, poll: null, config: null, xiaomiModelSettings: null, commandAbort: null, profiles: null, modelDraft: null, plugins: [], panel: 'files', sources: [], source: '', stream: null, live: {}, liveStable: {}, liveTool: {}, liveReasoning: {}, runPhase: {}, thinkingOpen: new Set(), streamRetryAt: 0, queueMode: true, approvalPolicy: null, approvalModeBusy: false, autoScroll: true, jumpAnimating: false, contextCompactions: new Map() };
// lean 构建通过 /api/config 的加法式 assetFeatures 声明缺失的可选资产。
const buildFeatures = (() => { try {
    const meta = document.querySelector('meta[name="aide-build-features"]');
    return meta ? String(meta.getAttribute('content') || '').split(',').filter(Boolean) : [];
}
catch (e) {
    return [];
} })();
const assetMissing = (feature) => buildFeatures.includes(feature) || !!(state.config && Array.isArray(state.config.assetFeatures) && state.config.assetFeatures.includes(feature));
// @ts-expect-error -- starmap has an independent page-local timer with the same global name.
let recoveryReady = false, recoveryTimer = 0, recoveryNotice = false, chatRecoveryEpoch = 0;
let workspaceSceneRestoring = false;
const recoveryScope = () => state.config?.workspaceId || '';
const chatDraftKey = (id, scope = recoveryScope()) => JSON.stringify([scope, id]);
function recoveryFailure(error) { if (!recoveryNotice) {
    recoveryNotice = true;
    toast(t('本地草稿保存失败') + ' · ' + error.message);
} }
function cancelPendingRecoveryWrites() { chatRecoveryEpoch++; clearTimeout(recoveryTimer); window.AideContinuity?.abortPendingWrites?.(); window.AidePluginPlans?.closeCheck?.(); }
function persistWorkspaceScene(overrides = {}) {
    if (!recoveryReady || lockScreen.locked || workspaceSceneRestoring)
        return;
    const scope = recoveryScope(), epoch = chatRecoveryEpoch, active = () => epoch === chatRecoveryEpoch && !lockScreen.locked && scope === recoveryScope();
    const scene = { session: state.session?.id || '', root: state.root, source: state.source, dir: state.dir, fileDirs: state.fileDirs,
        openFile: $('editor-dialog')?.open && state.file ? { root: state.file.root, source: state.file.source || '', path: state.file.path } : null, ...overrides };
    return window.AideContinuity?.writeTab(scope, 'scene', 'workbench', scene, { active }).catch(recoveryFailure);
}
function persistChatDraft(strict = false) {
    if (!recoveryReady || lockScreen.locked)
        return;
    const scope = recoveryScope(), id = state.session?.id || '';
    // The immutable snapshot belongs to the captured session even after navigation.
    // Lock/workspace generations still invalidate pending writes.
    const epoch = chatRecoveryEpoch, active = () => epoch === chatRecoveryEpoch && !lockScreen.locked && scope === recoveryScope();
    if (!active())
        return;
    const failed = (e) => { recoveryFailure(e); if (strict === true)
        throw e; };
    const draft = { text: composerPromptValue(), attachments: state.attachments.map((a) => ({ ...a })), start: $('prompt').selectionStart, end: $('prompt').selectionEnd, scroll: $('prompt').scrollTop };
    sessionDrafts.set(chatDraftKey(id), draft);
    return Promise.all([
        window.AideContinuity?.writeTab(scope, 'chat', id, draft, { active }).catch(failed),
        window.AideContinuity?.writeTab(scope, 'scene', 'workbench', { session: id, root: state.root, source: state.source, dir: state.dir, fileDirs: state.fileDirs, openFile: $('editor-dialog')?.open && state.file ? { root: state.file.root, source: state.file.source || '', path: state.file.path } : null }, { active }).catch(failed)
    ]);
}
function restoreChatSelection(draft) { const prompt = $('prompt'); if (!draft)
    return; const start = Math.min(prompt.value.length, Math.max(0, Number(draft.start) || 0)), end = Math.min(prompt.value.length, Math.max(start, Number(draft.end) || start)); prompt.setSelectionRange(start, end); prompt.scrollTop = Math.max(0, Number(draft.scroll) || 0); }
function cacheEmergencyChatDraft() {
    if (!recoveryReady || lockScreen.locked)
        return;
    const scope = recoveryScope(), id = state.session?.id || '';
    if (!scope || !window.AideContinuity?.enabled())
        return;
    const draft = { text: composerPromptValue(), attachments: state.attachments.map((a) => ({ ...a })), start: $('prompt').selectionStart, end: $('prompt').selectionEnd, scroll: $('prompt').scrollTop };
    try {
        window.AideContinuity.cacheTab(scope, 'chat', id, draft, { active: () => !lockScreen.locked && scope === recoveryScope() && id === (state.session?.id || '') });
        sessionDrafts.set(chatDraftKey(id), draft);
    }
    catch (error) {
        recoveryFailure(error);
    }
}
function scheduleChatRecovery(cacheImmediately = true) { if (cacheImmediately)
    cacheEmergencyChatDraft(); clearTimeout(recoveryTimer); recoveryTimer = setTimeout(persistChatDraft, 180); }
let chatRecoverySeq = 0;
const chatContent = (d) => JSON.stringify([d?.text || '', d?.attachments || []]);
function chatDraftIcon(path) {
    const ns = 'http://www.w3.org/2000/svg', svg = document.createElementNS(ns, 'svg'), shape = document.createElementNS(ns, 'path');
    svg.setAttribute('viewBox', '0 0 24 24');
    svg.setAttribute('aria-hidden', 'true');
    shape.setAttribute('d', path);
    svg.append(shape);
    return svg;
}
function chatDraftMenu() {
    const existing = $('chat-recovery');
    if (existing)
        return existing;
    const panel = el('details', 'chat-recovery');
    panel.id = 'chat-recovery';
    $('queue-toggle').before(panel);
    const outside = (event) => { if (panel.open && !panel.contains(event.target))
        panel.open = false; };
    document.addEventListener('pointerdown', outside, true);
    document.addEventListener('focusin', outside, true);
    panel.addEventListener('keydown', event => {
        if (!panel.open || event.key !== 'Escape')
            return;
        event.preventDefault();
        event.stopPropagation();
        panel.open = false;
        panel.querySelector('summary')?.focus();
    });
    return panel;
}
async function refreshChatDraftChoices() {
    const seq = ++chatRecoverySeq, scope = recoveryScope(), id = state.session?.id || '';
    const panel = chatDraftMenu();
    panel.open = false;
    panel.hidden = true;
    panel.replaceChildren();
    if (!window.AideContinuity?.listChatDrafts || lockScreen.locked)
        return;
    const drafts = await AideContinuity.listChatDrafts(scope, id).catch((e) => { recoveryFailure(e); return []; });
    const active = () => seq === chatRecoverySeq && scope === recoveryScope() && id === (state.session?.id || '') && !lockScreen.locked;
    if (!active())
        return;
    const current = () => chatContent({ text: composerPromptValue(), attachments: state.attachments });
    const content = current(), choices = drafts.filter((d) => chatContent(d) !== content);
    if (!choices.length)
        return;
    const summary = el('summary', 'chat-recovery-trigger');
    summary.title = t('其他恢复草稿 · {0}', choices.length);
    summary.setAttribute('aria-label', summary.title);
    summary.append(chatDraftIcon('M3 11a9 9 0 1 1 2.3 7M3 5v6h6M12 7v5l3 2'), el('span', 'chat-recovery-label', t('草稿')), el('span', 'chat-recovery-count', choices.length));
    const body = el('div', 'chat-recovery-body'), head = el('div', 'chat-recovery-head');
    const close = el('button', 'chat-recovery-close');
    close.type = 'button';
    close.title = t('关闭草稿列表');
    close.setAttribute('aria-label', close.title);
    close.append(chatDraftIcon('M6 6l12 12M18 6L6 18'));
    close.onclick = () => { panel.open = false; summary.focus(); };
    head.append(el('strong', '', t('恢复草稿')), close);
    const list = el('ul', 'chat-recovery-list');
    const valid = () => active() && !state.submitting;
    let pending = false;
    async function choose(d, restore) {
        if (pending || !valid())
            return;
        pending = true;
        list.querySelectorAll('button').forEach((button) => { button.disabled = true; });
        try {
            if (!restore) {
                await AideContinuity.dismissChatDraft(scope, id, d);
                return;
            }
            const before = current();
            await persistChatDraft(true);
            if (!valid() || current() !== before)
                return;
            await AideContinuity.adoptChatDraft(scope, id, d);
            if (!valid())
                return;
            if (current() !== before) {
                await persistChatDraft(true);
                return;
            }
            restoreComposerPrompt(d.text || '');
            state.attachments = (d.attachments || []).map((a) => ({ ...a }));
            renderAttachments();
            restoreChatSelection(d);
            await persistChatDraft();
            if (valid()) {
                $('prompt').focus();
                scheduleContextPreview();
            }
        }
        finally {
            if (active())
                await refreshChatDraftChoices();
        }
    }
    const now = new Date(), lang = document.documentElement.lang || 'zh-CN';
    for (const d of choices) {
        const row = el('li', 'chat-recovery-row'), info = el('div', 'chat-recovery-info'), meta = el('div', 'chat-recovery-meta');
        const first = d.attachments?.[0], filename = first?.name || String(first?.path || '').split(/[\\/]/).pop();
        const text = String(d.text || '').slice(0, 300).replace(/\s+/g, ' ').trim() || filename || t('仅附件');
        const preview = el('div', 'chat-recovery-preview', text);
        preview.dir = 'auto';
        preview.title = text;
        const when = new Date(d.updated);
        const time = d.updated && Number.isFinite(when.getTime()) ? when.toLocaleString(lang, {
            year: when.getFullYear() === now.getFullYear() ? undefined : 'numeric', month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit'
        }) : t('较早草稿');
        meta.append(el('span', '', time));
        if (d.attachments?.length) {
            const files = el('span', 'chat-recovery-files');
            files.title = t('附件');
            files.setAttribute('aria-label', t('附件') + ' ' + d.attachments.length);
            files.append(chatDraftIcon('M20 12l-8 8a6 6 0 0 1-8.5-8.5l9-9a4 4 0 0 1 5.7 5.7l-9 9a2 2 0 0 1-2.8-2.8l8-8'), el('span', '', d.attachments.length));
            meta.append(files);
        }
        info.append(preview, meta);
        const dismiss = el('button', 'chat-recovery-dismiss', t('忽略')), restore = el('button', 'chat-recovery-restore', t('恢复'));
        dismiss.type = restore.type = 'button';
        dismiss.title = t('忽略此草稿');
        restore.title = t('恢复到输入区');
        dismiss.setAttribute('aria-label', dismiss.title + ' · ' + text.slice(0, 60));
        restore.setAttribute('aria-label', restore.title + ' · ' + text.slice(0, 60));
        dismiss.onclick = action(() => choose(d, false));
        restore.onclick = action(() => choose(d, true));
        row.append(info, dismiss, restore);
        list.append(row);
    }
    body.append(head, list, el('div', 'chat-recovery-hint', t('会保留当前草稿，恢复后不会自动发送。')));
    panel.append(summary, body);
    panel.hidden = false;
}
function voiceAssistantDisplayName() { return String(state.config?.voiceAssistantName || '小秘').trim() || '小秘'; }
function currentHostPort() { return Number(location.port || (location.protocol === 'https:' ? 443 : 80)); }
const fragment = new URLSearchParams(location.hash.slice(1));
state.liveRound = {}; // Keep per-run streaming rounds initialized on the first session.
// 文件面板的上传/搜索控件保持为脚本生成，避免与嵌入式页面模板的单行结构耦合。
// 它们在后续的事件绑定和首次 loadFiles 前已经存在。
(() => {
    const tools = document.querySelector('.file-tools');
    if (!tools)
        return;
    tools.insertAdjacentHTML('afterend', '<div class="file-filter"><div class="file-search-box"><input id="file-search" type="search" autocomplete="off" placeholder="搜索文件" aria-label="搜索文件" data-i18n-placeholder="搜索文件" data-i18n-aria-label="搜索文件"><button type="button" id="file-search-scope" aria-pressed="false" title="包含子文件夹" aria-label="包含子文件夹" data-i18n-title="包含子文件夹" data-i18n-aria-label="包含子文件夹">↳</button><button type="button" id="file-search-match" aria-pressed="false" title="精确匹配" aria-label="精确匹配" data-i18n-title="精确匹配" data-i18n-aria-label="精确匹配">＝</button></div></div>');
    const list = $('files');
    list.tabIndex = 0;
    list.setAttribute('aria-label', t('文件列表'));
    list.dataset.i18nAriaLabel = '文件列表';
})();
// 纯前端「忽略此提案」集合（无后端拒绝端点）：仅在内存折叠卡片，不写盘、不影响会话
const ignoredProposals = new Set();
if (fragment.has('token')) {
    state.token = fragment.get('token');
    localStorage.setItem('aide-token', state.token);
    fragment.delete('token');
    history.replaceState(history.state, '', location.pathname + location.search + (fragment.toString() ? '#' + fragment.toString() : ''));
}
