'use strict';
// @ts-expect-error -- app and starmap are independent classic-script pages.
const $ = (id) => document.getElementById(id), canvas = $('sky'), ctx = canvas.getContext('2d');
const logbook = $('limits'), logbookToggle = $('logbook-toggle');
const stellarLogbook = window.AideStellarLogbook.create();
const knowledgeTimeline = window.AideKnowledgeTimeline.create({ request: (path, options) => api(path, options) });
addEventListener('pointerdown', (e) => { if (logbook.open && !logbook.contains(e.target))
    logbook.open = false; });
addEventListener('keydown', (e) => { if (e.key === 'Escape' && logbook.open) {
    e.preventDefault();
    e.stopImmediatePropagation();
    logbook.open = false;
    logbookToggle.focus();
} }, true);
const params = new URLSearchParams(location.search), channelName = params.get('channel');
const backdropMode = window.parent !== window && location.search === '?backdrop=1';
const backdropTrail = backdropMode ? document.createElement('canvas') : null;
if (backdropTrail) {
    document.documentElement.setAttribute('data-starmap-backdrop', '');
    backdropTrail.id = 'backdrop-trail';
    backdropTrail.setAttribute('aria-hidden', 'true');
    document.body.append(backdropTrail);
}
const channel = !backdropMode && channelName && /^[a-zA-Z0-9-]{10,100}$/.test(channelName) ? new BroadcastChannel('aide-stars-' + channelName) : null;
let token = localStorage.getItem('aide-token') || '', graph = { nodes: [], edges: [], sources: [], warnings: [] }, selected = null, region = '', results = [], yaw = 0, pitch = .1, zoom = 1, drag = null, projection = [], width = 0, height = 0, pixelRatio = 0, loading = false;
const motionMedia = matchMedia('(prefers-reduced-motion: reduce)');
const motionReduced = () => document.documentElement.dataset.motion === 'reduced' || (!backdropMode && document.documentElement.dataset.motionProfile === 'minimal') || motionMedia.matches;
const infrared = window.AideInfrared.create({ button: $('infrared'), note: $('infrared-note'), redraw: () => redraw(), motionEnabled: () => motionEnabled(), onChange: (enabled) => { scheduleSkyRecovery(); say(enabled ? uiTextStarmap('红外伪彩视觉模拟已开启 · 非真实观测数据') : uiTextStarmap('已恢复可见光星图配色')); } });
let codeView = params.get('code') === '1', edgeMode = 'all', focusCode = false, focusCache = null, focusKey = '', graphGeneration = 0, layoutGeneration = 0, loadAbort = null, aiAbort = null;
let documentAbort = null, documentGeneration = 0, documentBatch = null;
function resetDocumentBatch() { documentBatch = null; $('document-progress').hidden = true; $('document-next').hidden = true; }
// Data revisions and rendering lifetimes are separate: polling never reloads the page.
let liveCursor = '', liveTimer = 0, liveAbort = null, liveEpoch = 0, liveFailures = 0, liveAnimationUntil = 0, cacheIdentity = null, cacheWriteTimer = 0;
let liveReconcile = false, liveWireNodes = new Map(), liveStableScenes = new Map(), liveGhosts = [];
let pathAbort = null, pathGeneration = 0, pathResult = null;
function evidenceConfidenceLabel(value) { return ({ type_binding: uiTextStarmap('快照类型绑定'), name_candidate: uiTextStarmap('静态名称候选'), dom_selector_candidate: uiTextStarmap('DOM选择器候选'), source_binding: uiTextStarmap('词法绑定'), source_template: uiTextStarmap('静态URL模板'), http_route_candidate: uiTextStarmap('方法与路径候选'), source_declaration: uiTextStarmap('源声明'), source_path: uiTextStarmap('路径匹配'), explicit_reference: uiTextStarmap('显式引用') })[value] || ''; }
function clearEvidencePath(message = uiTextStarmap('路径基于当前索引，不等于运行轨迹。'), clearInputs = false) {
    pathGeneration++;
    pathAbort?.abort();
    pathAbort = null;
    pathResult = null;
    $('path-run').disabled = false;
    $('path-steps').replaceChildren();
    $('path-status').textContent = message;
    if (clearInputs) {
        $('path-from').value = '';
        $('path-to').value = '';
    }
    redraw();
}
function pathSourceLink(n, line) {
    if (!n?.path || n.kind === 'directory')
        return null;
    const spec = { root: n.root, path: n.path, origin: n.origin || '', readOnly: true, knowledgeWorkspace: graph.workspace };
    if (n.source)
        spec.source = n.source;
    if (n.format)
        spec.format = n.format;
    if (line || n.line) {
        spec.line = line || n.line;
        spec.endLine = line || n.endLine;
        spec.codeHash = n.contentHash;
    }
    if ((line || n.line) && !n.contentHash && n.indexedTextHash) {
        spec.indexedTextHash = n.indexedTextHash;
        spec.indexedTextBytes = n.indexedTextBytes;
    }
    return '/#file=' + encodeURIComponent(JSON.stringify(spec));
}
function renderEvidencePath(result) {
    $('path-steps').replaceChildren();
    $('path-status').textContent = result.found ? uiTextStarmap("{0} 步 · 当前索引证据路径{1}", result.page?.total ?? result.steps.length, result.truncated ? uiTextStarmap(' · 索引仍有缺口') : '') : uiTextStarmap("当前索引及规则下未找到路径{0}{1}。不代表没有真实联系。", result.limited ? uiTextStarmap(' · 搜索未能遍历完整索引') : '', result.truncated ? uiTextStarmap(' · 索引不完整') : '');
    const labels = { call_typed: uiTextStarmap('快照类型绑定'), call_candidate: uiTextStarmap('静态名称候选'), dom_event: uiTextStarmap('按钮事件候选'), event_callback: uiTextStarmap('事件回调绑定'), http_request: uiTextStarmap('HTTP请求声明'), http_route: uiTextStarmap('HTTP路由候选'), route_handler: uiTextStarmap('路由处理函数候选'), defines: uiTextStarmap('源码声明'), imports: uiTextStarmap('导入路径'), mention: uiTextStarmap('文本提及'), attachment: uiTextStarmap('会话附件'), contains: uiTextStarmap('目录归属') };
    const byID = new Map(result.nodes.map((node) => [node.id, node]));
    for (const [i, n] of result.nodes.entries()) {
        const row = document.createElement('li'), button = document.createElement('button');
        button.type = 'button';
        button.className = 'code-relation';
        button.textContent = n.name + ' · ' + n.id;
        button.onclick = () => { const current = nodeByID.get(n.id); if (current)
            select(current); };
        row.append(button);
        const link = pathSourceLink(n);
        if (link) {
            const a = document.createElement('a');
            a.dataset.filePreview = '';
            a.href = link;
            a.target = '_blank';
            a.rel = 'noopener';
            a.textContent = uiTextStarmap('打开原文件 ↗');
            row.append(a);
        }
        const step = result.steps[i];
        if (step) {
            const e = step.edge, p = document.createElement('p');
            p.textContent = `${step.reversed ? uiTextStarmap('逆向探索 ←') : uiTextStarmap('沿关系 →')} ${labels[e.kind] || e.kind}${e.confidence && evidenceConfidenceLabel(e.confidence) !== labels[e.kind] ? ' · ' + (evidenceConfidenceLabel(e.confidence) || uiTextStarmap('静态证据')) : ''}${e.line ? ' · L' + e.line + (e.column ? ':' + e.column : '') : ''}` + (e.evidence ? ' · ' + e.evidence : uiTextStarmap(' · 此关系未提供源位置证据'));
            row.append(p);
            const origin = byID.get(e.from), href = e.line && pathSourceLink(origin, e.line);
            if (href) {
                const a = document.createElement('a');
                a.dataset.filePreview = '';
                a.href = href;
                a.target = '_blank';
                a.rel = 'noopener';
                a.textContent = uiTextStarmap('查看关系源位置 ↗');
                row.append(a);
            }
        }
        $('path-steps').append(row);
    }
    if (result.page && (result.page.offset > 0 || result.page.nextOffset != null)) {
        const paging = document.createElement('li');
        const add = (label, offset) => {
            const button = document.createElement('button');
            button.type = 'button';
            button.textContent = uiTextStarmap(label);
            button.onclick = () => void queryEvidencePath(offset);
            paging.append(button);
        };
        if (result.page.offset > 0)
            add('上一段路径', Math.max(0, result.page.offset - 64));
        if (result.page.nextOffset != null)
            add('下一段路径', result.page.nextOffset);
        $('path-steps').append(paging);
    }
}
async function queryEvidencePath(offset = 0) {
    if (locked || loading || !liveCursor)
        return;
    clearEvidencePath(uiTextStarmap('正在寻找当前索引中的证据路径…'));
    const gen = pathGeneration, revision = liveCursor, workspace = graph.workspace, mode = codeView, controller = new AbortController();
    pathAbort = controller;
    $('path-run').disabled = true;
    const timeout = setTimeout(() => controller.abort(), 6000);
    try {
        const result = await api('/paths', { method: 'POST', signal: controller.signal, body: JSON.stringify({ workspace, revision, code: mode, offset, limit: 64, from: $('path-from').value.trim(), to: $('path-to').value.trim(), undirected: $('path-undirected').checked, includeStructure: $('path-structure').checked }) });
        if (locked || gen !== pathGeneration || revision !== liveCursor || workspace !== graph.workspace || mode !== codeView)
            return;
        if (result.revision !== revision || result.workspace !== workspace)
            throw Error(uiTextStarmap('路径版本不一致，请重新查询。'));
        pathResult = result;
        renderEvidencePath(result);
        redraw();
    }
    catch (e) {
        if (gen === pathGeneration && !locked)
            $('path-status').textContent = e.name === 'AbortError' ? uiTextStarmap('查询已取消或超时，请重试。') : e.message;
    }
    finally {
        clearTimeout(timeout);
        if (gen === pathGeneration) {
            pathAbort = null;
            $('path-run').disabled = false;
        }
    }
}
$('path-form').onsubmit = (e) => { e.preventDefault(); queryEvidencePath(); };
for (const side of ['from', 'to'])
    $('path-set-' + side).onclick = () => { if (!selected) {
        $('path-status').textContent = uiTextStarmap('先搜索或点击一个节点。');
        return;
    } clearEvidencePath(); $('path-' + side).value = selected.id; $('path-explorer').open = true; };
$('path-clear').onclick = () => clearEvidencePath(undefined, true);
for (const id of ['path-from', 'path-to', 'path-undirected', 'path-structure'])
    $(id).addEventListener('input', () => clearEvidencePath());
function drawEvidencePath() {
    if (!pathResult?.found || locked)
        return;
    const visible = cosmicEnabled ? new Map(cosmicStars.map((s) => [s.n.id, s.p])) : new Map(renderNodes.map((n) => [n.id, n.projected]));
    ctx.save();
    ctx.strokeStyle = mapPalette.star;
    ctx.lineWidth = 1.5;
    ctx.globalAlpha = .8;
    for (const step of pathResult.steps) {
        const a = visible.get(step.edge.from), b = visible.get(step.edge.to);
        if (!a?.onScreen || !b?.onScreen)
            continue;
        ctx.setLineDash(['call_candidate', 'mention', 'dom_event', 'event_callback', 'http_request', 'http_route', 'route_handler'].includes(step.edge.kind) ? [3, 6] : []);
        ctx.beginPath();
        ctx.moveTo(a.x, a.y);
        ctx.lineTo(b.x, b.y);
        ctx.stroke();
    }
    ctx.setLineDash([]);
    for (const n of pathResult.nodes) {
        const p = visible.get(n.id);
        if (!p?.onScreen)
            continue;
        ctx.beginPath();
        ctx.arc(p.x, p.y, 10, 0, Math.PI * 2);
        ctx.stroke();
    }
    ctx.restore();
}
// Store navigation metadata only: no document excerpts, model answers or tokens.
// @ts-expect-error -- app and starmap own independent recovery timers.
let recoveryTimer = 0, recoveryLoading = false, recoveryScopeLoaded = '', pendingRecoveredView = null, recoveryInput = 0, recoveryWarning = false, recoveryAttempt = null;
function persistSkyView(active = () => !locked) {
    if (backdropMode)
        return;
    clearTimeout(recoveryTimer);
    if (locked || loading || recoveryLoading || !graph.workspace || !window.AideContinuity?.enabled())
        return;
    const scope = 'knowledge:' + graph.workspace;
    const destination = cameraTween?.to || { yaw, pitch, zoom };
    const value = { version: 1, codeView, region, query: $('search').value, retrievalMode: $('retrieval-mode').value, edgeMode, callDepth, focusCode,
        camera: { yaw: destination.yaw, pitch: destination.pitch, zoom: wheelZoom?.target ?? destination.zoom }, motionPhase: { skyTime, driftTime },
        scroll: { search: document.querySelector('.search-panel').scrollTop, detail: $('detail').scrollTop, detailText: $('detail-text').scrollTop },
        path: cosmicScene ? cosmicPath(cosmicScene.group).map((g) => g.key) : [], selected: selected ? { id: selected.id, origin: selected.origin || '' } : null, animate, infrared: infrared.enabled };
    AideContinuity.writeTab(scope, 'scene', 'starmap', value, { active: () => active() && !locked && scope === 'knowledge:' + graph.workspace }).catch((e) => { if (!recoveryWarning && !locked) {
        recoveryWarning = true;
        say(uiTextStarmap('星图恢复记录保存失败 · ') + e.message);
    } });
}
function scheduleSkyRecovery() { if (locked)
    return; clearTimeout(recoveryTimer); recoveryTimer = setTimeout(persistSkyView, 850); }
function defaultSkyView() {
    return { version: 1, codeView: params.get('code') === '1', region: '', query: '', retrievalMode: 'nodes', edgeMode: 'all', callDepth: 'all', focusCode: false, camera: { yaw: 0, pitch: .1, zoom: 1 }, motionPhase: { skyTime: 0, driftTime: 0 }, scroll: { search: 0, detail: 0 }, path: [], selected: null, animate: true, infrared: false };
}
function restoreSkyView(value) {
    if (!value || value.version !== 1 || locked)
        return;
    region = typeof value.region === 'string' && currentSources().some((s) => s.region === value.region) ? value.region : '';
    const selectOption = (id, value) => { const input = $(id); if ([...input.options].some((o) => o.value === value))
        input.value = value; return input.value; };
    edgeMode = selectOption('edge-mode', value.edgeMode);
    callDepth = selectOption('call-depth', value.callDepth);
    selectOption('retrieval-mode', value.retrievalMode);
    $('search').value = typeof value.query === 'string' ? value.query.slice(0, 2000) : '';
    focusCode = false;
    search();
    const node = value.selected && nodeByID.get(value.selected.id);
    if (node && (node.origin || '') === (value.selected.origin || '') && (!region || node.region === region)) {
        select(node, false);
        focusCode = !!value.focusCode;
    }
    $('focus-code').setAttribute('aria-pressed', String(focusCode));
    invalidateView();
    refreshView();
    ensureCosmicView();
    const key = Array.isArray(value.path) ? [...value.path].reverse().find((k) => typeof k === 'string' && cosmos?.find(k)) : null;
    if (key)
        enterCosmic(key, false, true);
    interruptCamera();
    const finite = (v, fallback, min, max) => Number.isFinite(v) ? clamp(v, min, max) : fallback;
    yaw = finite(value.camera?.yaw, 0, -2.5, 2.5);
    pitch = finite(value.camera?.pitch, .1, -1, 1);
    zoom = finite(value.camera?.zoom, 1, .5, 2.8);
    skyTime = finite(value.motionPhase?.skyTime, 0, 0, 604800000);
    driftTime = finite(value.motionPhase?.driftTime, 0, 0, 604800000);
    skyFloat.x = Math.sin(driftTime / 22000) * .038;
    skyFloat.y = Math.sin(driftTime / 29000) * .024;
    if (typeof value.animate === 'boolean')
        animate = value.animate;
    if (typeof value.infrared === 'boolean')
        infrared.set(value.infrared, false);
    document.querySelector('.search-panel').scrollTop = finite(value.scroll?.search, 0, 0, 1000000);
    $('detail').scrollTop = finite(value.scroll?.detail, 0, 0, 1000000);
    $('detail-text').scrollTop = finite(value.scroll?.detailText, 0, 0, 1000000);
    syncMotion();
    syncCodeView();
    syncGraphChrome();
    syncCosmicNav();
    redraw();
    say(uiTextStarmap('已恢复上次星图视角与筛选；未自动执行检索或 AI。'));
}
addEventListener('scroll', () => { if (!locked && !loading)
    scheduleSkyRecovery(); }, { capture: true, passive: true });
for (const event of ['pointerup', 'pointercancel', 'wheel', 'click', 'input', 'change', 'keydown'])
    addEventListener(event, () => { if (!locked) {
        recoveryInput++;
        if (loading)
            pendingRecoveredView = null;
        scheduleSkyRecovery();
    } }, { passive: true });
const nodeFields = ['id', 'name', 'kind', 'region', 'path', 'root', 'source', 'sourceName', 'sourceType', 'origin', 'format', 'session', 'number', 'text', 'readState', 'size', 'modified', 'language', 'symbolKind', 'line', 'endLine', 'parentFile', 'signature', 'contentHash'];
let sourceCatalog = [], sourceByRegion = new Map();
// Keep source identity and grouping fields conservative; body observation changes
// refresh data/citations without reconstructing unchanged spatial relationships.
const nodeLayoutFields = nodeFields.filter((field) => !['text', 'readState', 'size', 'modified', 'contentHash'].includes(field));
const sourceTypes = { session: '会话', local: '本地目录', ssh: 'SSH 工作区', skill: 'Skill', link: 'HTTP 链接', mcp: 'MCP 工具目录', sftp: 'SSH / SFTP', 'workspace-sftp': '工作区 SSH / SFTP', ftp: 'FTP', ftps: 'FTPS', smb: 'SMB' };
const sourceStates = { ready: '已索引', partial: '部分索引', unavailable: '暂不可用', disabled: '已停用', catalog: '仅工具目录' };
const sourceTypeLabel = (type) => uiTextStarmap(sourceTypes[type] || type || '未报告类型');
const sourceStateLabel = (state) => uiTextStarmap(sourceStates[state] || '未报告状态');
function fallbackSourceName(r) { return r === 'sessions' ? uiTextStarmap('会话') : r === 'workspace' ? uiTextStarmap('工作区') : r === 'context' ? uiTextStarmap('引用目录') : graph.nodes.find((n) => n.region === r && n.path === '.')?.name || uiTextStarmap('引用'); }
function currentSources() {
    // Older servers do not publish a catalog. Derive its visible regions only in
    // that case; a reported empty or unavailable source remains an independent chip.
    if (Array.isArray(graph.sources))
        return graph.sources.filter((s) => s && typeof s.region === 'string' && s.region).map((s) => ({ ...s, name: (window.aideI18n?.sourceName(s) || s.name) || fallbackSourceName(s.region), nodeCount: Math.max(0, Number(s.nodeCount) || 0) }));
    const byRegion = new Map();
    for (const n of graph.nodes) {
        if (!n.region)
            continue;
        let s = byRegion.get(n.region);
        if (!s) {
            s = { id: n.source || n.region, name: n.sourceName || fallbackSourceName(n.region), type: n.sourceType || (n.region === 'sessions' ? 'session' : ''), region: n.region, state: 'ready', nodeCount: 0 };
            byRegion.set(n.region, s);
        }
        s.nodeCount++;
    }
    return [...byRegion.values()];
}
function sourceCoverageState(source) {
    const c = source.coverage;
    if (source.state !== 'ready' && source.state !== 'partial')
        return sourceStateLabel(source.state);
    if (!c)
        return sourceStateLabel(source.state);
    if (c.refreshProgress)
        return uiTextStarmap('更新扫描中 · 保留上次完整星图');
    if (c.discoveryBlocked && !c.materialPending)
        return uiTextStarmap('范围受限');
    if (c.readErrors > 0)
        return c.progressive && (c.pending > 0 || c.materialPending > 0) ? uiTextStarmap('分批扫描中 · 正文读取异常') : uiTextStarmap('部分正文不可读');
    if (c.materialPending > 0)
        return uiTextStarmap('正文与目录分批复核中');
    if (c.reasons?.length)
        return uiTextStarmap('范围受限');
    if (c.progressive && c.pending > 0)
        return uiTextStarmap('分批扫描中');
    return source.state === 'partial' ? uiTextStarmap('部分索引') : uiTextStarmap('限定范围已扫描');
}
function sourceCoverageLabel(source) {
    const c = source.coverage;
    if (!c)
        return '';
    const reasons = { files: uiTextStarmap('文件预算'), directories: uiTextStarmap('目录预算'), depth: uiTextStarmap('目录深度'), time: uiTextStarmap('扫描时限'), directory_entries: uiTextStarmap('单目录条目预算'), read_error: uiTextStarmap('读取失败'), material_pending: uiTextStarmap('正文与目录等待复核'), 'file-read-error': uiTextStarmap('部分文件正文读取失败'), catalog_limit: uiTextStarmap('索引目录容量上限'), scope_missing: uiTextStarmap('配置范围不存在') };
    const progress = c.refreshProgress ? uiTextStarmap("更新扫描第 {0} 轮，已发现 {1} 个文件 / {2} 个目录，待扫描 {3} 个目录任务；当前展示上次完整星图", c.cycle || 1, c.refreshFiles || 0, c.refreshDirectories || 0, c.pending || 0) : (c.progressive ? uiTextStarmap("累计索引 {0} 个文件 / {1} 个目录；单批预算 {2} 文件 / {3} 目录 / {4} 层；第 {5} 轮；待扫描 {6} 个目录任务；容量上限 {7} 条", c.files, c.directories, c.fileBudget, c.directoryBudget, c.depthBudget, c.cycle || 1, c.pending || 0, c.catalogLimit || 0) : uiTextStarmap("已扫描 {0} 个文件 / {1} 个目录；预算 {2} 文件 / {3} 目录 / {4} 层", c.files, c.directories, c.fileBudget, c.directoryBudget, c.depthBudget));
    const limits = c.reasons?.length ? uiTextStarmap('；受限：') + c.reasons.map((r) => reasons[r] || r).join('、') : '';
    const status = c.refreshProgress ? '' : c.progressive ? ((c.pending && !c.discoveryBlocked || c.materialPending) ? uiTextStarmap('；分批扫描与复核中，保留上一轮已知节点') : c.reasons?.length ? uiTextStarmap('；本轮队列已结束，仍有未覆盖范围') : uiTextStarmap('；本轮限定范围扫描完成')) : c.reasons?.length ? '' : uiTextStarmap('；限定目录范围内扫描完成');
    return progress + (c.materialPending > 0 ? uiTextStarmap("；{0} 个条目等待复核", c.materialPending) : '') + (c.readPending > 0 ? uiTextStarmap("；{0} 个文件等待内容复核", c.readPending) : '') + (c.readErrors > 0 ? uiTextStarmap("；{0} 个文件正文暂不可读", c.readErrors) : '') + (c.scopePaths?.length ? uiTextStarmap('；索引范围：') + c.scopePaths.join('、') : '') + uiTextStarmap("；文本仅前 {0} KiB；全库总数未统计", c.textBytesPerFile / 1024) + limits + status;
}
// Translate server-owned index notes, not source names, file paths or document text.
function sourceIndexMessage(message) {
    if (typeof message !== 'string' || window.aideI18n?.language() !== 'en')
        return message;
    const exact = uiTextStarmap(message.trim());
    if (exact !== message.trim())
        return exact;
    return message.trim().replace(/(?=部分旧摘要\/消息)/g, '；').split(/；/).map(part => {
        const note = part.trim();
        const pending = /^(\d+) 个条目等待分批复核，未复核区域保留上次观察$/.exec(note);
        if (pending)
            return uiTextStarmap('{0} 个条目等待分批复核，未复核区域保留上次观察', pending[1]);
        const unreadable = /^(\d+) 个文件正文暂不可读取，已继续索引其他文件$/.exec(note);
        if (unreadable)
            return uiTextStarmap('{0} 个文件正文暂不可读取，已继续索引其他文件', unreadable[1]);
        return uiTextStarmap(note);
    }).filter(Boolean).join('; ');
}
function nodeSource(n) { const s = sourceByRegion.get(n.region); return { id: s?.id || n.source || n.region, name: s?.name || n.sourceName || fallbackSourceName(n.region), type: s?.type || n.sourceType || (n.region === 'sessions' ? 'session' : ''), state: s?.state || '', message: s?.message || '' }; }
function nodeSourceLabel(n) { const s = nodeSource(n); return [s.name, s.type ? sourceTypeLabel(s.type) : '', n.format].filter(Boolean).join(' · '); }
function syncNodeSourceChrome() {
    const outlineMatch = selected?.outline?.entries?.length && !selected.documentCitation ? nodeOutlineMatch(selected, searchQuery.split(/\s+/).filter(Boolean)) : null;
    const preview = selected && pathSourceLink(selected, outlineMatch?.line);
    $('node-open').hidden = !preview || !selected?.origin;
    $('node-open').href = preview || '#';
    if (selected) {
        const s = nodeSource(selected);
        $('detail-source').textContent = nodeSourceLabel(selected) + (s.id ? uiTextStarmap(' · 来源 #') + s.id : '') + (s.type === 'mcp' ? uiTextStarmap(' · 仅工具名称与说明，不含工具执行结果或远端文档正文；不会调用工具。') : s.state && s.state !== 'ready' ? ' · ' + sourceStateLabel(s.state) : '');
    }
    for (const box of [$('results'), $('ai-found')])
        for (const b of box.querySelectorAll('[data-source-node]')) {
            const current = nodeByID.get(b.dataset.sourceNode), original = b.sourceNode;
            const n = current ? { ...current, format: current.origin === original?.origin ? original?.format || current.format : current.format } : original;
            if (n) {
                b.textContent = nodeSourceLabel(n);
                b.title = b.textContent;
            }
        }
}
function appendSourceLabel(parent, n) { const meta = document.createElement('small'); meta.className = 'source-meta'; meta.dataset.sourceNode = n.id; meta.sourceNode = n; meta.textContent = nodeSourceLabel(n); meta.title = meta.textContent; parent.append(meta); return meta; }
const edgeKey = (e) => JSON.stringify([e.from, e.to, e.kind, e.line || 0, e.column || 0, e.evidence || '', e.confidence || '']);
function birthAlpha(n, now) { if (!n.bornAt)
    return 1; return easing(clamp((now - n.bornAt) / 680, 0, 1)); }
function liveReady() { return !locked && !pageLeaving && !loading && (document.hidden || !drag && !cosmicFlight); }
function stopLive(clearCursor = false) { clearTimeout(liveTimer); liveTimer = 0; liveEpoch++; liveAbort?.abort(); liveAbort = null; if (clearCursor)
    liveCursor = ''; }
// Continue unfinished catalogues promptly; completed/failed sources retain their normal cadence.
function progressiveSummary(g) {
    const sources = (g.sources || []).filter((s) => s.state !== 'unavailable' && s.coverage?.progressive && (s.coverage.pending > 0 && !s.coverage.discoveryBlocked || s.coverage.materialPending > 0));
    return sources.length ? uiTextStarmap('分批扫描中 · 已载入 ') + g.nodes.length + uiTextStarmap(' 个节点 · 待扫 ') + sources.reduce((sum, s) => sum + (s.coverage.pending || 0), 0) + uiTextStarmap(' 个目录任务 · 待复核 ') + sources.reduce((sum, s) => sum + (s.coverage.materialPending || 0), 0) + uiTextStarmap(' 个条目') : '';
}
function updateSummary(update) {
    if (update?.provisional)
        return uiTextStarmap('首次索引尚未完成 · 当前显示已发现内容，将继续扫描');
    return progressiveSummary(graph) || (update?.stale ? uiTextStarmap('正在建立最新索引 · 当前显示上次完整星图') : '');
}
// A cold host may initially return only the session catalogue. That reset is
// not evidence that every indexed file was removed. Keep the original cursor
// so the first publication can either send a real delta or reset the view.
function keepPublishedSky(update) {
    return !!(update.provisional && cacheIdentity?.cacheScope && cacheIdentity.cacheScope === update.cacheScope &&
        cacheIdentity.workspace === graph.workspace && graph.workspace === update.workspace && cacheIdentity.mode === codeView &&
        liveCursor && cacheIdentity.published === liveCursor && graph.nodes.length);
}
function dropSkyScope(nextWorkspace = '') {
    clearTimeout(cacheWriteTimer);
    cacheWriteTimer = 0;
    cacheIdentity = null;
    liveCursor = '';
    applyLiveUpdate({ workspace: nextWorkspace, revision: 'pending', reset: true, nodes: [], edges: [], sources: [], warnings: [] }, true);
}
function acceptSkyRevision(update) {
    liveCursor = update.revision;
    liveFailures = 0;
    if (cacheIdentity)
        cacheIdentity.published = update.provisional ? '' : liveCursor;
    knowledgeTimeline.sync({ workspace: graph.workspace, code: codeView, revision: liveCursor });
    if (!update.provisional)
        scheduleGraphCache();
}
function progressiveDelay(g, duration = 0) {
    const scanning = (g.sources || []).some((s) => s.state !== 'unavailable' && s.coverage?.progressive && (s.coverage.pending > 0 && !s.coverage.discoveryBlocked || s.coverage.materialPending > 0));
    return scanning ? Math.max(350, Math.min(1500, Math.round(duration * .5))) : 2000;
}
function scheduleLive(delay = 2000) { clearTimeout(liveTimer); liveTimer = 0; if (backdropMode || locked || pageLeaving)
    return; liveTimer = setTimeout(pollLive, document.hidden ? Math.max(2000, delay) : delay); }
function scheduleGraphCache() {
    // Coalesce to the latest graph at a bounded deadline. Debouncing each live
    // update starves persistence while a progressive scan keeps adding nodes.
    if (cacheWriteTimer || locked || !cacheIdentity || !liveCursor || !window.AideStarmapCache)
        return;
    const identity = cacheIdentity, mode = codeView, epoch = liveEpoch;
    const timer = setTimeout(() => {
        const save = () => {
            if (cacheWriteTimer !== timer)
                return;
            cacheWriteTimer = 0;
            if (locked || cacheIdentity !== identity || codeView !== mode || liveEpoch !== epoch || graph.workspace !== identity.workspace || !liveCursor || identity.published !== liveCursor)
                return;
            window.AideStarmapCache.write(mode ? 'code' : 'knowledge', identity, graph, liveCursor).catch(() => { });
        };
        if ('requestIdleCallback' in window)
            requestIdleCallback(save, { timeout: 1800 });
        else
            setTimeout(save, 0);
    }, 1200);
    cacheWriteTimer = timer;
}
async function pollLive() {
    liveTimer = 0;
    if (!liveReady()) {
        scheduleLive(650);
        return;
    }
    if (liveAbort)
        return;
    // Initial/transient load failures must retry the restoration path, not seed
    // a graph through delta polling and silently replace the saved camera.
    if (!graph.workspace || recoveryScopeLoaded !== graph.workspace) {
        load();
        return;
    }
    const started = performance.now(), epoch = liveEpoch, mode = codeView, cursor = liveCursor, controller = new AbortController();
    liveAbort = controller;
    const timeout = setTimeout(() => controller.abort(), 14000);
    try {
        const update = await api('/updates?background=1&code=' + (mode ? '1' : '0') + '&preview=1&cursor=' + encodeURIComponent(cursor), { signal: controller.signal });
        if (epoch !== liveEpoch || mode !== codeView || !liveReady())
            return;
        // The server keeps scanning even if Safari freezes this page. Retain the
        // old cursor and catch up on visibility; don't rebuild a large hidden scene.
        if (document.hidden) {
            liveFailures = 0;
            return;
        }
        if (graph.workspace && update.workspace !== graph.workspace) {
            persistSkyView();
            dropSkyScope(update.workspace);
            load();
            return;
        }
        if (cacheIdentity?.cacheScope !== update.cacheScope) {
            dropSkyScope();
            load();
            return;
        }
        if (keepPublishedSky(update)) {
            liveFailures = 0;
            say(() => uiTextStarmap('正在建立最新索引 · 当前显示上次完整星图'));
            return;
        }
        applyLiveUpdate(update);
        acceptSkyRevision(update);
    }
    catch (e) {
        if (epoch === liveEpoch && !locked && !pageLeaving) {
            liveFailures++;
            stellarLogbook.interrupted();
            if (liveFailures === 1)
                sayIndexFailure(e, !!cursor, true);
        }
    }
    finally {
        clearTimeout(timeout);
        if (liveAbort === controller)
            liveAbort = null;
        if (epoch === liveEpoch)
            scheduleLive(liveFailures ? Math.min(30000, 2000 * Math.pow(2, liveFailures)) : progressiveDelay(graph, performance.now() - started));
    }
}
const retrievalMode = () => codeView ? 'nodes' : $('retrieval-mode').value;
let animate = !backdropMode, frame = 0, pageLeaving = false;
let driftTime = 0;
const skyFloat = { x: 0, y: 0 };
let skyTime = 0, lastPaint = null, pausedAt = document.hidden ? performance.now() : null, cameraTween = null, graphFade = null;
let wheelZoom = null, interactionUntil = 0, paintRequested = true, renderRevision = 0, renderKey = '';
let structure = null, layerState = null, nodeByID = new Map(), edgeAdjacency = new Map(), renderNodes = [], renderEdges = [], edgeBatches = [], highlightedStarIDs = new Set();
let searchQuery = '', resultIDs = new Set(), callDepth = 'all', skyCache = null;
const glowCache = new Map(), cloudCache = new Map(), tau = Math.PI * 2;
let cosmos = null, cosmicEnabled = true, cosmicScene = null, cosmicKey = '', cosmicRecords = [], cosmicLinks = [], cosmicSelected = '', cosmicHover = '', cosmicFlight = null;
let cosmicWheel = 0, cosmicWheelLast = 0, cosmicGate = 0, cosmicScopeKey = '', cosmicStars = [], cosmicStarEdges = [], cosmicGates = [], cosmicFocusID = '', cosmicAimX = 0, cosmicAimY = 0, cosmicLocalHits = [], cosmicLensHits = [], cosmicLensedStarIDs = new Set(), cosmicLensOwnerByStar = new Map(), cosmicLensAssignmentCamera = '', cosmicLensAssignmentScene = null;
const cosmicTextureCache = new Map(), cosmicSceneCache = new Map();
let cosmicDustFrameCache = null;
const panelAnimations = new Map();
// Read the same appearance contract as the workbench, once per change. Canvas
// keeps its own prepared textures; it never reads CSS in the animation loop.
function readMapPalette() {
    const css = getComputedStyle(document.documentElement), pixel = document.createElement('canvas');
    pixel.width = pixel.height = 1;
    const sample = pixel.getContext('2d', { willReadFrequently: true });
    // Normalize CSS colors, including system high-contrast colors, to cached hex.
    // Alpha suffixes below never depend on a user's choice of CSS color notation.
    const read = (name, fallback) => { sample.clearRect(0, 0, 1, 1); sample.fillStyle = fallback; sample.fillStyle = css.getPropertyValue(name).trim() || fallback; sample.fillRect(0, 0, 1, 1); return '#' + Array.from(sample.getImageData(0, 0, 1, 1).data).slice(0, 3).map((v) => v.toString(16).padStart(2, '0')).join(''); }, light = document.documentElement.dataset.theme === 'light';
    return { light, highContrast: matchMedia('(forced-colors: active)').matches, file: read('--map-source-file', light ? '#55779e' : '#9bb5d1'), reference: read('--map-source-reference', light ? '#71849b' : '#91a5bd'), session: read('--map-source-session', light ? '#596574' : '#b0b7c1'), bg: read('--map-canvas-bg', light ? '#f2f3f5' : '#202328'), text: read('--map-canvas-text', light ? '#293039' : '#dfe3e9'), star: read('--map-canvas-star', light ? '#55779e' : '#b6c7d9'), nebula: read('--map-canvas-nebula', light ? '#71849b' : '#91a5bd'), muted: read('--map-muted', light ? '#596574' : '#b0b7c1') };
}
let mapPalette = readMapPalette();
const skyText = () => mapPalette.highContrast ? mapPalette.text : '#e3ebf3', skyMuted = () => mapPalette.highContrast ? mapPalette.muted : '#aebdca';
// Celestial colors are a visual metaphor; degree is unique non-structural neighbors.
const stellarBands = [{ min: 0, name: uiTextStarmap('孤立灰星'), dark: '#8e969f', light: '#8b9198' }, { min: 1, name: uiTextStarmap('暖红星'), dark: '#d8a294', light: '#ad7668' }, { min: 3, name: uiTextStarmap('金色星'), dark: '#e1c293', light: '#9c8259' }, { min: 7, name: uiTextStarmap('白色星'), dark: '#e4e2d6', light: '#71808d' }, { min: 15, name: uiTextStarmap('蓝白星'), dark: '#b4d2eb', light: '#6086a7' }, { min: 31, name: uiTextStarmap('蓝色星'), dark: '#93c4eb', light: '#4b80a8' }, { min: 63, name: uiTextStarmap('蓝色强光星'), dark: '#7db9e8', light: '#3b76a6' }];
function stellarScale(value) {
    const count = Number.isFinite(value) ? Math.min(Number.MAX_SAFE_INTEGER, Math.max(0, Math.floor(value))) : 0;
    // Each rank adds 1, 2, 4, 8... connections: cumulative thresholds 1, 3, 7...
    // Volume follows the actual degree continuously,
    // so radius grows by cbrt(2) per rank without a top-rank size plateau.
    let level = count ? Math.floor(Math.log2(count + 1)) : 0;
    if (level && count < 2 ** level - 1)
        level--; // log2 rounds just below large powers.
    return { count, level, min: 2 ** level - 1, next: level < 53 ? 2 ** (level + 1) - 1 : null, radius: count ? 1.4 * Math.cbrt(count) : .72 };
}
function stellarRadius(n) { return Number.isFinite(n.stellarRadius) ? n.stellarRadius : stellarScale(n.connectionCount).radius; }
function prepareStellarConnections() {
    const neighbors = new Map(graph.nodes.map((n) => [n.id, new Set()]));
    const link = (a, b) => { if (a === b || !neighbors.has(a) || !neighbors.has(b))
        return; neighbors.get(a).add(b); neighbors.get(b).add(a); };
    for (const e of graph.edges) {
        if (['contains', 'defines'].includes(e.kind))
            continue;
        link(e.from, e.to);
        const a = nodeByID.get(e.from), b = nodeByID.get(e.to);
        if (a && b)
            link(a.parentFile || a.id, b.parentFile || b.id);
    }
    for (const n of graph.nodes) {
        n.connectionCount = neighbors.get(n.id).size;
        applyStellarColor(n);
    }
    highlightedStarIDs = window.AideStarGravity?.analyze(graph.nodes, graph.edges).highlightedIds || new Set();
}
function applyStellarColor(n) {
    const scale = stellarScale(n.connectionCount), count = scale.count, band = stellarBands.findLast((b) => count >= b.min);
    n.stellarBand = band.name;
    n.stellarLevel = scale.level;
    n.stellarRadius = scale.radius;
    n.nextStellarThreshold = scale.next;
    n.stellarStrength = count ? Math.min(1, Math.log2(count + 1) / 6) : 0;
    n.starColor = n.spectralColor = mapPalette.highContrast ? mapPalette.star : band[mapPalette.light ? 'light' : 'dark'];
    n.glow = glowSprite(n.starColor);
}
function stellarVisual(n, depth, chosen = false, incoming = false) {
    const strength = n.stellarStrength || 0, attenuation = codeView && Number.isFinite(depth) ? Math.max(.22, 1 / (1 + Math.min(depth, 16) * .38)) : 1;
    const highlight = highlightedStarIDs.has(n.id), radius = stellarRadius(n);
    return { highlight, radius: radius * (chosen ? 1.65 : incoming ? 1.2 : highlight ? 1.4 : attenuation), halo: radius * (chosen ? 24 : incoming ? 16 : highlight ? 18 : 10) * attenuation, alpha: chosen || highlight || mapPalette.highContrast ? 1 : incoming ? .86 : (.38 + strength * .54) * attenuation };
}
function syncMapPalette() {
    const next = readMapPalette();
    if (JSON.stringify(next) === JSON.stringify(mapPalette))
        return;
    mapPalette = next;
    glowCache.clear();
    cloudCache.clear();
    cosmicTextureCache.clear();
    cosmicSceneCache.clear();
    cosmicDustFrameCache = null;
    for (const c of clusters) {
        c.color = colors(c);
        c.texture = cloudTexture(c.key, c.color);
    }
    for (const n of graph.nodes)
        applyStellarColor(n);
    invalidateView();
    // Lens ownership uses scene and hole identity. Replace them together.
    if (cosmicScene) {
        const data = cosmicData(cosmicKey);
        if (data) {
            cosmicScene = data.scene;
            cosmicRecords = data.records;
            cosmicStars = data.stars;
            cosmicStarEdges = data.edges;
            projection = data.projection;
        }
    }
    graphFade = null;
    cosmicFlight = null;
    if (width && height)
        makeSky();
    redraw();
}
const easing = (u) => u * u * u * (u * (u * 6 - 15) + 10);
const clamp = (x, a, b) => Math.max(a, Math.min(b, x));
function motionEnabled() { return animate && !motionReduced(); }
function nearestYaw(value) { return yaw + Math.atan2(Math.sin(value - yaw), Math.cos(value - yaw)); }
function updateCamera(now) {
    if (wheelZoom) {
        const elapsed = clamp(now - wheelZoom.last, 0, 80), k = 1 - Math.exp(-elapsed / 70);
        zoom = Math.exp(Math.log(zoom) + (Math.log(wheelZoom.target) - Math.log(zoom)) * k);
        wheelZoom.last = now;
        if (Math.abs(Math.log(wheelZoom.target / zoom)) < .0003) {
            zoom = wheelZoom.target;
            wheelZoom = null;
        }
    }
    if (!cameraTween)
        return;
    const u = clamp((now - cameraTween.start) / cameraTween.duration, 0, 1), k = easing(u), { from, to } = cameraTween;
    yaw = from.yaw + (to.yaw - from.yaw) * k;
    pitch = from.pitch + (to.pitch - from.pitch) * k;
    zoom = Math.exp(Math.log(from.zoom) + (Math.log(to.zoom) - Math.log(from.zoom)) * k);
    if (u === 1)
        cameraTween = null;
}
function moveCamera(to, duration = 700) {
    const now = performance.now();
    updateCamera(now);
    wheelZoom = null;
    const target = { yaw: nearestYaw(to.yaw ?? yaw), pitch: clamp(to.pitch ?? pitch, -1, 1), zoom: clamp(to.zoom ?? zoom, .5, 2.8) };
    if (!motionEnabled()) {
        cameraTween = null;
        ({ yaw, pitch, zoom } = target);
        redraw();
        return;
    }
    cameraTween = { from: { yaw, pitch, zoom }, to: target, start: now, duration };
    redraw();
}
function interruptCamera() { updateCamera(performance.now()); cameraTween = null; wheelZoom = null; }
function beginGraphTransition() {
    if (!motionEnabled() || locked || !canvas.width)
        return;
    // A single local snapshot blends filters/index refreshes; no second render loop.
    const c = document.createElement('canvas');
    c.width = canvas.width;
    c.height = canvas.height;
    c.getContext('2d').drawImage(canvas, 0, 0);
    graphFade = { canvas: c, start: performance.now(), duration: 260 };
    redraw();
}
function revealPanel(el, shown) {
    const old = panelAnimations.get(el), style = old ? getComputedStyle(el) : null;
    const current = style ? { opacity: style.opacity, transform: style.transform } : null;
    old?.cancel();
    panelAnimations.delete(el);
    el.inert = !shown;
    if (!motionEnabled() || typeof el.animate !== 'function') {
        el.hidden = !shown;
        return;
    }
    const entering = el.hidden;
    if (!shown && entering)
        return;
    el.hidden = false;
    const first = current || (shown ? { opacity: entering ? 0 : .8, transform: entering ? 'translateY(4px)' : 'none' } : { opacity: 1, transform: 'none' });
    const last = shown ? { opacity: 1, transform: 'none' } : { opacity: 0, transform: 'translateY(3px)' };
    const a = el.animate([first, last], { duration: shown ? (entering ? 180 : 130) : 110, easing: 'cubic-bezier(.22,1,.36,1)' });
    panelAnimations.set(el, a);
    a.finished.then(() => { if (panelAnimations.get(el) !== a)
        return; if (!shown)
        el.hidden = true; panelAnimations.delete(el); }, () => { });
}
function settlePanels() { for (const [el, a] of panelAnimations) {
    a.cancel();
    if (el.inert)
        el.hidden = true;
} panelAnimations.clear(); }
function openAI() { revealPanel($('ai-body'), true); $('ai-toggle').setAttribute('aria-expanded', 'true'); }
let localizedIndexStatus = null;
function say(s) { localizedIndexStatus = typeof s === 'function' ? s : null; $('status').textContent = localizedIndexStatus ? localizedIndexStatus() : s; }
function sayIndexFailure(error, hasSnapshot, automatic = false) {
    const detail = String(error?.message || '');
    const busy = error?.status === 503 && (detail === '资料更新扫描繁忙；尚无可用的完整快照，请稍后重试' || detail === '资料更新扫描繁忙；保留当前星图，稍后重试');
    if (busy)
        say(() => uiTextStarmap(hasSnapshot ? '索引扫描繁忙 · 正在显示已有星图，将自动重试。' : '索引扫描繁忙 · 当前索引视图尚无快照，将自动重试。'));
    else if (automatic)
        say(() => uiTextStarmap('自动同步暂不可用，保留当前星图并稍后重试。'));
    else
        say(() => uiTextStarmap(detail));
}
// @ts-expect-error -- 独立页面脚本；api 仅在星图页面加载，与 mobile-capture 不同页
async function api(p, options = {}) { const r = await fetch('/api/knowledge-map' + p, { ...options, headers: { Authorization: 'Bearer ' + token, 'Content-Type': 'application/json' } }); const d = await r.json(); if (!r.ok) {
    window.AideCrash?.reportServer(d);
    throw Object.assign(Error(d.error || uiTextStarmap('读取失败，请回到工作台登录')), { status: r.status });
} return d; }
function seeded(s) { let h = 2166136261; for (const c of s) {
    h ^= c.charCodeAt(0);
    h = Math.imul(h, 16777619);
} h ^= h >>> 16; h = Math.imul(h, 0x7feb352d); h ^= h >>> 15; h = Math.imul(h, 0x846ca68b); h ^= h >>> 16; return (h >>> 0) / 4294967296; }
function skyHash(x, y) { let h = Math.imul(x | 0, 0x45d9f3b) ^ Math.imul(y | 0, 0x119de1f3); h = Math.imul(h ^ (h >>> 16), 0x45d9f3b); return ((h ^ (h >>> 16)) >>> 0) / 4294967296; }
function skyNoise(x, y, columns, rows) { const px = x * columns, py = y * rows, x0 = Math.floor(px), y0 = Math.floor(py), fx = px - x0, fy = py - y0, sx = fx * fx * (3 - 2 * fx), sy = fy * fy * (3 - 2 * fy), a = skyHash(x0, y0), b = skyHash(x0 + 1, y0), c = skyHash(x0, y0 + 1), d = skyHash(x0 + 1, y0 + 1); return (a + (b - a) * sx) + ((c + (d - c) * sx) - (a + (b - a) * sx)) * sy; }
let nebulaCache;
function nebulaField() {
    if (nebulaCache && nebulaCache.light === mapPalette.light)
        return nebulaCache.field;
    // A deterministic, one-time fractal field adds survey-like dust structure;
    // it is deliberately a visual texture, never an astronomical observation.
    const c = document.createElement('canvas');
    c.width = 512;
    c.height = 256;
    const g = c.getContext('2d'), image = g.createImageData(c.width, c.height);
    const clamp01 = (value) => Math.max(0, Math.min(1, value)), mix = (a, b, t) => Math.round(a + (b - a) * t);
    for (let y = 0; y < c.height; y++)
        for (let x = 0; x < c.width; x++) {
            const u = x / (c.width - 1), v = y / (c.height - 1), broad = skyNoise(u, v, 6, 4), middle = skyNoise(u, v, 15, 9), fine = skyNoise(u, v, 34, 19), detail = skyNoise(u, v, 72, 40), fbm = broad * .43 + middle * .29 + fine * .19 + detail * .09;
            const spine = .54 - (u - .5) * .24 + (middle - .5) * .09 + Math.sin(u * 10 + middle * 3) * .018, distance = Math.abs(v - spine), envelope = clamp01(1 - distance / .43), filament = clamp01((fbm - .34) * 2.35), warm = skyNoise(u + .31, v - .13, 9, 7), dust = distance < .045 && skyNoise(u, v, 23, 13) > .43;
            const i = (y * c.width + x) * 4;
            if (dust) {
                image.data[i] = 2;
                image.data[i + 1] = 5;
                image.data[i + 2] = 10;
                image.data[i + 3] = Math.round(108 * envelope);
                continue;
            }
            const glow = envelope * filament * (.20 + Math.max(0, detail - .48) * .72);
            if (glow < .012)
                continue;
            const warmMix = clamp01((warm - .57) * 2.6), cool = [30, 83, 125], amber = [132, 91, 52], purple = [72, 66, 119];
            let r = mix(cool[0], amber[0], warmMix), gg = mix(cool[1], amber[1], warmMix), bb = mix(cool[2], amber[2], warmMix);
            const violet = clamp01((broad - .63) * 1.7);
            r = mix(r, purple[0], violet);
            gg = mix(gg, purple[1], violet);
            bb = mix(bb, purple[2], violet);
            const lightScale = mapPalette.light ? .52 : 1;
            image.data[i] = Math.round(r * lightScale);
            image.data[i + 1] = Math.round(gg * lightScale);
            image.data[i + 2] = Math.round(bb * lightScale);
            image.data[i + 3] = Math.round(Math.min(mapPalette.light ? 38 : 82, glow * (mapPalette.light ? 92 : 184)));
        }
    g.putImageData(image, 0, 0);
    nebulaCache = { light: mapPalette.light, field: c };
    return c;
}
const colors = (n) => mapPalette.highContrast ? mapPalette.star : n.kind === 'symbol' || n.region === 'sessions' ? mapPalette.session : n.region === 'workspace' ? mapPalette.file : mapPalette.reference;
// Static sky, nebula textures and stellar glows are rasterized once. Interaction
// frames only project cached graph records; they never rebuild gradients or hashes.
const stars = Array.from({ length: 64 }, (_, i) => ({ x: seeded('x' + i), y: seeded('y' + i), a: seeded('a' + i), r: .35 + seeded('r' + i) * 1.05 }));
let clusters = [];
function glowSprite(color) {
    if (glowCache.has(color))
        return glowCache.get(color);
    const c = document.createElement('canvas');
    c.width = c.height = 128;
    const g = c.getContext('2d'), fog = g.createRadialGradient(64, 64, 0, 64, 64, 62);
    // Broad low-frequency haze gives high-energy stars a luminous halo instead
    // of a hard circular outline; the pre-rendered sprite is reused each frame.
    fog.addColorStop(0, color + 'ff');
    fog.addColorStop(.025, color + 'ee');
    fog.addColorStop(.09, color + '78');
    fog.addColorStop(.24, color + '32');
    fog.addColorStop(.58, color + '0c');
    fog.addColorStop(1, color + '00');
    g.fillStyle = fog;
    g.fillRect(0, 0, 128, 128);
    glowCache.set(color, c);
    return c;
}
function makeSky() {
    const c = document.createElement('canvas'), scale = Math.min(1, 1900 / width);
    c.width = Math.ceil(width * scale);
    c.height = Math.ceil(height * scale);
    const g = c.getContext('2d');
    g.scale(scale, scale);
    g.fillStyle = mapPalette.highContrast ? mapPalette.bg : '#03070d';
    g.fillRect(0, 0, width, height);
    // Layered cool emission, warm star-forming dust, and dark molecular lanes
    // borrow the color balance of astronomical survey imagery. This remains a
    // symbolic backdrop; only plotted stars and links are indexed records.
    const haze = g.createRadialGradient(width * .68, height * .42, 0, width * .68, height * .42, width * .58);
    haze.addColorStop(0, mapPalette.nebula + '20');
    haze.addColorStop(.38, mapPalette.nebula + '0d');
    haze.addColorStop(1, mapPalette.nebula + '00');
    g.fillStyle = haze;
    g.fillRect(0, 0, width, height);
    if (!mapPalette.highContrast) {
        const field = nebulaField();
        g.save();
        g.globalCompositeOperation = 'screen';
        g.translate(width * .53, height * .53);
        g.rotate(-.25);
        g.globalAlpha = mapPalette.light ? .72 : 1;
        g.drawImage(field, -width * .88, -height * .84, width * 1.76, height * 1.68);
        g.restore();
    }
    const emission = (x, y, r, color, alpha) => { const f = g.createRadialGradient(x, y, 0, x, y, r); f.addColorStop(0, color + alpha); f.addColorStop(.24, color + (mapPalette.light ? '12' : '22')); f.addColorStop(.7, color + '06'); f.addColorStop(1, color + '00'); g.fillStyle = f; g.fillRect(x - r, y - r, r * 2, r * 2); };
    emission(width * .30, height * .59, width * .35, '#4d8db8', mapPalette.light ? '10' : '25');
    emission(width * .73, height * .34, width * .26, '#d39b5e', mapPalette.light ? '09' : '1b');
    emission(width * .54, height * .79, width * .22, '#786bb4', mapPalette.light ? '07' : '14');
    g.save();
    g.translate(width * .49, height * .43);
    g.rotate(-.37);
    g.scale(1, .25);
    const mist = g.createRadialGradient(0, 0, 0, 0, 0, width * .56);
    mist.addColorStop(0, '#79aeca' + (mapPalette.light ? '12' : '20'));
    mist.addColorStop(.34, '#638ba8' + (mapPalette.light ? '0b' : '13'));
    mist.addColorStop(.72, '#35465d08');
    mist.addColorStop(1, '#18233100');
    g.fillStyle = mist;
    g.fillRect(-width, -height * 2, width * 2, height * 4);
    g.restore();
    // Filamentary dust is stable while the camera moves; sparse stars remain crisp.
    for (let i = 0; i < 900; i++) {
        const u = seeded('sky-u' + i), v = seeded('sky-v' + i), band = i < 500;
        const x = u * width, y = band ? height * .54 - (u - .5) * height * .62 + (v - .5) * height * .30 : v * height;
        if (y < 0 || y > height)
            continue;
        const light = seeded('sky-light' + i);
        g.globalAlpha = .05 + light * (mapPalette.light ? .16 : .27);
        g.fillStyle = mapPalette.star;
        g.beginPath();
        g.arc(x, y, .2 + light * .55, 0, tau);
        g.fill();
    }
    g.globalAlpha = 1;
    skyCache = c;
}
function cloudTexture(key, color) {
    // Six seeded dust variants per source color bound texture memory as clusters grow.
    const textureKey = color + '|' + Math.floor(seeded(key) * 6);
    if (cloudCache.has(textureKey))
        return cloudCache.get(textureKey);
    key = textureKey;
    const c = document.createElement('canvas');
    c.width = c.height = 384;
    const g = c.getContext('2d');
    for (let i = 0; i < 48; i++) {
        const angle = seeded(key + i + 'a') * tau, r = Math.sqrt(seeded(key + i + 'r')) * 112, x = 192 + Math.cos(angle) * r, y = 192 + Math.sin(angle) * r * .57, size = 22 + seeded(key + i + 's') * 63;
        const fog = g.createRadialGradient(x, y, 0, x, y, size);
        fog.addColorStop(0, color + '1a');
        fog.addColorStop(.35, color + '0a');
        fog.addColorStop(1, color + '00');
        g.fillStyle = fog;
        g.fillRect(x - size, y - size, size * 2, size * 2);
    }
    g.globalCompositeOperation = 'destination-out';
    for (let i = 0; i < 13; i++) {
        const x = 64 + i * 21, y = 186 + Math.sin(i * .69) * 28, f = g.createRadialGradient(x, y, 0, x, y, 27);
        f.addColorStop(0, '#00000075');
        f.addColorStop(1, '#00000000');
        g.fillStyle = f;
        g.fillRect(x - 27, y - 27, 54, 54);
    }
    g.globalCompositeOperation = 'source-over';
    cloudCache.set(textureKey, c);
    return c;
}
// Spatial scale comes from qualified, real child units. Source/path zoning is
// only a layout cue: an unlabeled dust region never adds a galaxy to the model.
function cosmicTexture(depth, variant = 0) {
    const key = depth + '|' + variant;
    if (cosmicTextureCache.has(key))
        return cosmicTextureCache.get(key);
    const c = document.createElement('canvas');
    c.width = c.height = 384;
    const g = c.getContext('2d');
    // Atmospheric gas only. Every visible foreground star is drawn from a real ID.
    const flattened = depth === 4 || depth === 5, stretch = flattened ? .31 : .65;
    g.save();
    g.translate(192, 192);
    g.rotate(-.32 + variant * .19);
    g.scale(1, stretch);
    for (let i = 0; i < 38; i++) {
        const u = seeded(key + 'u' + i), v = seeded(key + 'v' + i), x = (u - .5) * 235, y = (v - .5) * 110 + Math.sin(u * 5) * 24, r = 24 + seeded(key + 'r' + i) * 52, f = g.createRadialGradient(x, y, 0, x, y, r);
        f.addColorStop(0, mapPalette.nebula + (flattened ? '14' : '10'));
        f.addColorStop(.4, mapPalette.nebula + '07');
        f.addColorStop(1, mapPalette.nebula + '00');
        g.fillStyle = f;
        g.fillRect(x - r, y - r, r * 2, r * 2);
    }
    g.restore();
    // Irregular dark interstellar lanes, never a fake repeated celestial icon.
    g.globalCompositeOperation = 'destination-out';
    for (let i = 0; i < 12; i++) {
        const x = 54 + i * 23, y = 185 + Math.sin(i * .57 + variant) * 24, r = 14 + seeded(key + 'dark' + i) * 15, f = g.createRadialGradient(x, y, 0, x, y, r);
        f.addColorStop(0, '#00000099');
        f.addColorStop(1, '#00000000');
        g.fillStyle = f;
        g.fillRect(x - r, y - r, r * 2, r * 2);
    }
    g.globalCompositeOperation = 'source-over';
    cosmicTextureCache.set(key, c);
    while (cosmicTextureCache.size > 12)
        cosmicTextureCache.delete(cosmicTextureCache.keys().next().value);
    return c;
}
function cosmicLabel(depth) { return cosmos?.levels?.[depth] || [uiTextStarmap('宇宙'), uiTextStarmap('超星系团'), uiTextStarmap('星系团'), uiTextStarmap('星系群'), uiTextStarmap('银河'), uiTextStarmap('旋臂'), uiTextStarmap('恒星系统'), uiTextStarmap('节点')][depth]; }
function cosmicEmptyMessage() {
    const text = (value) => globalThis.aideI18n?.t(value) || value;
    const source = region ? sourceByRegion.get(region) : null;
    if (source?.state === 'disabled')
        return text(uiTextStarmap('此来源已停用，请在引用配置中启用'));
    if (source?.detached)
        return text(uiTextStarmap('当前索引未报告此来源，请选择其他星域'));
    if (source?.state === 'unavailable')
        return text(uiTextStarmap('来源暂不可用，请在星际日志查看原因'));
    const sources = source ? [source] : sourceCatalog;
    if (loading || sources.some((s) => s.coverage?.pending > 0 || s.coverage?.refreshProgress))
        return text(uiTextStarmap('正在分批扫描，节点将陆续显示'));
    if (graph.nodes.some((n) => !region || n.region === region))
        return text(uiTextStarmap('当前视图没有匹配节点，请调整聚焦或返回上层'));
    if (!source && sources.some((s) => s.state === 'unavailable'))
        return text(uiTextStarmap('部分来源暂不可用，请在星际日志查看原因'));
    return text(source ? uiTextStarmap('当前来源暂无节点，请检查目录或索引范围') : uiTextStarmap('尚未发现节点，请添加引用或检查工作区'));
}
function cosmicData(key) {
    if (cosmicSceneCache.has(key))
        return cosmicSceneCache.get(key);
    const scene = cosmos?.scene(key);
    if (!scene)
        return null;
    // Session previews occupy a different part of the sky from file catalogues.
    // Reusing their origin on first publication can put every file offscreen.
    const sessionsOnly = scene.members.length > 0 && scene.members.every((id) => nodeByID.get(id)?.kind === 'session');
    const previousScene = liveStableScenes.get(key);
    const stable = previousScene?.sessionsOnly === sessionsOnly ? previousScene : null, stableRecords = new Map((stable?.records || []).map((r) => [r.group.key, r])), stableStars = new Map((stable?.stars || []).map((r) => [r.n.id, r]));
    const children = scene.children.length ? scene.children : scene.group.nodeID ? [scene.group] : [], ordered = [...children].sort((a, b) => a.key.localeCompare(b.key)), records = [], owner = new Map();
    // Retain one local frame across live batches; an empty scene cannot anchor it.
    let frame = stable?.frame;
    if (!frame?.count) {
        frame = { x: 0, y: 0, count: 0 };
        for (const id of scene.members) {
            const n = nodeByID.get(id);
            if (n) {
                frame.x += n.x || 0;
                frame.y += n.y || 0;
                frame.count++;
            }
        }
        frame.x = frame.x / Math.max(1, frame.count) * .72;
        frame.y = frame.y / Math.max(1, frame.count) * .66;
    }
    for (let i = 0; i < ordered.length; i++) {
        const group = ordered[i], leaf = !!group.nodeID, n = leaf ? nodeByID.get(group.nodeID) : null;
        // Retain familiar source/path constellations when no higher unit qualifies.
        const members = group.members.map((id) => nodeByID.get(id)).filter(Boolean), centroid = members.reduce((a, n) => ({ x: a.x + (n.x || 0), y: a.y + (n.y || 0) }), { x: 0, y: 0 });
        const x = members.length ? centroid.x / members.length * .72 : 0, y = members.length ? centroid.y / members.length * .66 : 0;
        const spread = leaf ? 0 : Math.min(.24, .055 + Math.sqrt(members.length) * .012), record = { group, x: x - frame.x, y: y - frame.y, z: .96 + seeded(group.key + 'z') * .09, spread, phase: seeded(group.key + 'phase'), p: { x: 0, y: 0, onScreen: false }, radius: 12, texture: leaf ? null : cosmicTexture(group.depth, Math.floor(seeded(group.key) * 2)) };
        const previous = stableRecords.get(group.key);
        if (previous) {
            for (const prop of ['x', 'y', 'z', 'spread', 'radius'])
                record[prop] = previous[prop];
            record.p = previous.p;
        }
        record.label = group.label.length > 30 ? group.label.slice(0, 29) + '…' : group.label;
        records.push(record);
        for (const id of group.members)
            owner.set(id, record);
    }
    const stars = [];
    for (const id of scene.members) {
        const n = nodeByID.get(id);
        if (!n)
            continue;
        const r = owner.get(id);
        if (!r)
            continue;
        let x, y;
        if (r.group.nodeID) {
            x = (n.x || 0) * .72 - frame.x;
            y = (n.y || 0) * .66 - frame.y;
            r.x = x;
            r.y = y;
        }
        else {
            const a = seeded(id + 'cosmic-a') * tau, rr = Math.sqrt(seeded(id + 'cosmic-r')) * r.spread, disc = r.group.depth === 4 || r.group.depth === 5;
            x = r.x + Math.cos(a) * rr;
            y = r.y + Math.sin(a) * rr * (disc ? .30 : .68) + (disc ? Math.sin(a * 2) * rr * .08 : 0);
        }
        const star = { n, dustSlot: stars.length, x, y, z: (r.z + (seeded(id + 'cosmic-z') - .5) * .07) * (1 + Math.min(n.globalVisualDepth ?? 5, 12) * .035), p: { n, x: 0, y: 0, depth: 0, onScreen: false }, owner: r };
        const previous = stableStars.get(id);
        if (previous) {
            star.x = previous.x;
            star.y = previous.y;
            star.z = previous.z;
            star.p = previous.p;
            star.p.n = n;
        }
        star.p.depth = star.z;
        stars.push(star);
    }
    const starByID = new Map(stars.map((r) => [r.n.id, r]));
    const edges = renderEdges.map((e) => ({ ...e, a: starByID.get(e.from)?.p, b: starByID.get(e.to)?.p })).filter((e) => e.a && e.b), batches = new Map();
    let dustSlot = stars.length;
    for (const e of edges) {
        e.dustSlot = dustSlot++;
        const a = starByID.get(e.from)?.n, b = starByID.get(e.to)?.n, energy = Math.sqrt((a?.stellarStrength || 0) * (b?.stellarStrength || 0)), energyBand = Math.min(4, Math.floor(energy * 5)), key = e.kind + '|' + energyBand;
        if (!batches.has(key))
            batches.set(key, { kind: e.kind, dashed: e.dashed, hierarchy: e.hierarchy, energyBand, edges: [] });
        batches.get(key).edges.push(e);
    }
    // Faint source gas preserves region recognition; it is not counted as a unit.
    const gas = new Map();
    for (const star of stars) {
        const key = star.n.cluster?.key || star.n.region || 'source';
        if (!gas.has(key))
            gas.set(key, { x: 0, y: 0, z: 0, count: 0, energy: 0, key, texture: cloudTexture(key, mapPalette.nebula) });
        const zone = gas.get(key);
        zone.x += star.x;
        zone.y += star.y;
        zone.z += star.z;
        zone.count++;
        zone.energy += window.AideCosmicPhysics?.powerProxy(star.n.connectionCount) || 0;
    }
    const maxGasEnergy = Math.max(1, ...[...gas.values()].map((zone) => zone.energy));
    for (const zone of gas.values()) {
        zone.x /= zone.count;
        zone.y /= zone.count;
        zone.z /= zone.count;
        zone.spread = Math.min(.28, .05 + Math.sqrt(zone.count) * .012);
        zone.luminosity = zone.energy;
        zone.illumination = zone.count ? Math.log1p(zone.energy) / Math.log1p(maxGasEnergy) : 0;
        // Gas column density is a normalized visualization proxy from real members;
        // it drives Beer–Lambert extinction as well as the nebula's scattered light.
        zone.opticalDepth = Math.min(.85, .08 + Math.log1p(zone.count) * .11 + zone.illumination * .16);
    }
    // Precompute inter-region illumination once per cached scene. Only sources
    // behind the dust contribute; the source-to-dust vector and camera direction
    // set the Henyey–Greenstein scattering angle. Scene distances remain proxies.
    const physics = window.AideCosmicPhysics, observerDirection = { x: 0, y: 0, z: -1 }, backgroundSources = [...gas.values()].filter((source) => source.luminosity > 0).sort((a, b) => b.luminosity - a.luminosity || a.key.localeCompare(b.key)).slice(0, 64);
    for (const zone of gas.values()) {
        let incident = 0, angleMoment = 0;
        for (const source of backgroundSources) {
            if (source === zone || source.z <= zone.z || !source.luminosity)
                continue;
            const distance = Math.hypot(zone.x - source.x, zone.y - source.y, zone.z - source.z), flux = physics?.inverseSquareFlux(source.luminosity, distance) || 0;
            if (!flux)
                continue;
            incident += flux;
            angleMoment += flux * (physics?.scatteringCosine({ x: source.x, y: source.y, z: source.z }, { x: zone.x, y: zone.y, z: zone.z }, observerDirection) || 0);
        }
        zone.incidentRadiance = incident;
        zone.scatteringCosine = incident ? angleMoment / incident : 0;
    }
    const gravity = window.AideStarGravity?.analyze(graph.nodes, graph.edges, records.map((record) => record.group));
    const recordByGroup = new Map(records.map((record) => [record.group.key, record]));
    const blackHoles = (gravity?.blackHoles || []).map((hole) => ({ ...hole, record: recordByGroup.get(hole.groupKey), phase: seeded(hole.groupKey + 'black-hole-phase') })).filter((hole) => hole.record);
    const data = { scene, frame, sessionsOnly, records, stars, starByID, edges, batches: [...batches.values()], gas: [...gas.values()], blackHoles, projection: stars.map((star) => star.p) };
    cosmicSceneCache.set(key, data);
    while (cosmicSceneCache.size > 4)
        cosmicSceneCache.delete(cosmicSceneCache.keys().next().value);
    return data;
}
function cosmicPath(group) { const path = []; for (let g = group; g; g = g.parent)
    path.unshift(g); return path; }
function cosmicPreferred() { return cosmicRecords.find((r) => r.group.key === cosmicSelected)?.group || cosmicRecords.find((r) => r.group.key === cosmicHover)?.group || cosmicScene?.children.reduce((best, g) => !best || g.members.length > best.members.length ? g : best, null); }
function syncCosmicNav() {
    const hud = $('cosmic-nav');
    if (!hud)
        return;
    hud.hidden = !cosmicScene;
    document.body.classList.toggle('cosmic-mode', cosmicEnabled);
    document.body.classList.remove('cosmic-legacy');
    if (!cosmicScene) {
        $('cosmic-title').textContent = uiTextStarmap('知识星域');
        $('cosmic-meta').textContent = uiTextStarmap('等待索引');
        return;
    }
    const counts = cosmicScene.scaleCounts || [], units = [];
    for (let depth = 1; depth < 7; depth++)
        if (counts[depth])
            units.push(counts[depth] + ' ' + cosmicLabel(depth));
    const calls = structure?.entry('calls'), hasCalls = cosmicScene.members.some((id) => calls?.levels.has(id));
    $('cosmic-title').textContent = cosmicScene.group.nodeID ? cosmicScene.group.label : cosmicScene.group.parent ? cosmicScene.group.label + ' · ' + cosmicLabel(cosmicScene.depth) : uiTextStarmap('宇宙');
    $('cosmic-meta').textContent = (units.length ? units.join(' · ') + ' · ' : '') + cosmicScene.members.length + uiTextStarmap(' 个真实节点 · ') + (hasCalls ? uiTextStarmap('星色按关联数 · 星等按调用层') : uiTextStarmap('星色与光晕按有效关联数'));
    canvas.setAttribute('aria-label', uiTextStarmap('知识星域。拖动环顾，滚轮靠近；恒星系统近景可点击跃迁门前往已连接星域。双击进入，滚轮远离或 Alt 加左方向键返回。'));
}
function enterCosmic(key, animateFlight = true, keepSelection = false) {
    if (!cosmos || locked)
        return;
    const data = cosmicData(key);
    if (!data)
        return;
    if (key === cosmicKey) {
        syncCosmicNav();
        return;
    }
    const oldScene = cosmicScene, anchor = cosmicRecords.find((r) => r.group.key === key)?.p, now = performance.now(), inward = oldScene && cosmicPath(data.scene.group).some((g) => g.key === oldScene.group.key);
    if (animateFlight && motionEnabled() && oldScene && canvas.width) {
        const snapshot = document.createElement('canvas');
        snapshot.width = canvas.width;
        snapshot.height = canvas.height;
        snapshot.getContext('2d').drawImage(canvas, 0, 0);
        cosmicFlight = { canvas: snapshot, start: now, duration: 760, direction: inward ? 1 : -1, anchor: { x: anchor?.x ?? width * .57, y: anchor?.y ?? height * .5 } };
    }
    else
        cosmicFlight = null;
    cosmicKey = key;
    cosmicScene = data.scene;
    cosmicRecords = data.records;
    cosmicStars = data.stars;
    cosmicStarEdges = data.edges;
    cosmicSelected = '';
    cosmicHover = '';
    cosmicLocalHits = [];
    projection = [];
    drag = null;
    interruptCamera();
    yaw = 0;
    pitch = .1;
    zoom = 1;
    cosmicWheel = 0;
    cosmicGate = now + 800;
    graphFade = null;
    if (!keepSelection || !cosmicStars.some((star) => star.n.id === cosmicFocusID))
        cosmicFocusID = '';
    const focus = cosmicStars.find((star) => star.n.id === cosmicFocusID);
    cosmicAimX = focus ? -focus.x : 0;
    cosmicAimY = focus ? -focus.y : 0;
    if (!keepSelection) {
        selected = null;
        revealPanel($('detail'), false);
    }
    syncCosmicNav();
    redraw();
}
function ensureCosmicView() {
    if (!cosmicEnabled || locked || !window.AideStarCosmos)
        return;
    const key = [layoutGeneration, region, codeView, edgeMode, focusCode, focusCode ? selected?.id || '' : '', focusCode ? callDepth : ''].join('|');
    if (key === cosmicScopeKey)
        return;
    const previousScope = cosmicScopeKey.slice(cosmicScopeKey.indexOf('|') + 1), nextScope = key.slice(key.indexOf('|') + 1);
    const keep = liveReconcile && previousScope === nextScope;
    liveReconcile = false;
    const oldPath = cosmicScene ? cosmicPath(cosmicScene.group).map((g) => g.key) : [], transition = graphFade;
    if (keep) {
        liveStableScenes = new Map(cosmicSceneCache);
    }
    const visibleIDs = new Set(renderNodes.map((n) => n.id)), modelEdges = graph.edges.filter((e) => visibleIDs.has(e.from) && visibleIDs.has(e.to));
    cosmicScopeKey = key;
    cosmos = AideStarCosmos.build(renderNodes, modelEdges);
    cosmicSceneCache.clear();
    cosmicDustFrameCache = null;
    if (keep) {
        const target = [...oldPath].reverse().find((k) => cosmos.find(k)) || cosmos.root.key, data = cosmicData(target);
        cosmicKey = target;
        cosmicScene = data.scene;
        cosmicRecords = data.records;
        cosmicStars = data.stars;
        cosmicStarEdges = data.edges;
        projection = data.projection;
        if (!cosmicStars.some((star) => star.n.id === cosmicFocusID))
            cosmicFocusID = '';
        const focus = cosmicStars.find((star) => star.n.id === cosmicFocusID);
        cosmicAimX = focus ? -focus.x : 0;
        cosmicAimY = focus ? -focus.y : 0;
        cosmicHover = cosmos.find(cosmicHover) ? cosmicHover : '';
        cosmicSelected = cosmos.find(cosmicSelected) ? cosmicSelected : '';
        syncCosmicNav();
    }
    else {
        liveStableScenes.clear();
        cosmicScene = null;
        cosmicKey = '';
        enterCosmic(cosmos.root.key, false, true);
        graphFade = transition;
    }
}
function cosmicLocate(n) {
    const path = cosmos?.pathFor(n.id);
    if (!path?.length)
        return;
    const target = path.length > 2 ? path.at(-2) : path[0];
    if (target.key === cosmicKey) {
        const star = cosmicSceneCache.get(cosmicKey)?.starByID.get(n.id);
        if (!star)
            return;
        interruptCamera();
        cosmicFlight = null;
        yaw = 0;
        pitch = .1;
        focusCosmicStar(star);
        redraw();
        return;
    }
    cosmicFocusID = n.id;
    enterCosmic(target.key, true, true);
}
function returnToSkyOverview() {
    cosmicFocusID = cosmicSelected = '';
    cosmicAimX = cosmicAimY = 0;
    if (cosmicEnabled && cosmos && cosmicKey !== cosmos.root.key)
        enterCosmic(cosmos.root.key);
    else
        moveCamera({ yaw: 0, pitch: .1, zoom: 1 }, 850);
}
function focusCosmicStar(star) { if (!star)
    return; cosmicFocusID = star.n.id; cosmicSelected = star.owner.group.key; cosmicAimX = -star.x; cosmicAimY = -star.y; }
function cosmicPick(x, y) { let nearest = null, score = Infinity; for (const r of cosmicRecords) {
    if (!r.p.onScreen)
        continue;
    const radius = r.group.nodeID ? 12 : Math.min(90, r.radius + 15), d = Math.hypot(r.p.x - x, r.p.y - y);
    if (d < radius && d / radius < score) {
        nearest = r;
        score = d / radius;
    }
} return nearest; }
function cosmicStarPick(x, y) { let nearest = null, distance = 11; for (const hit of cosmicLensHits) {
    const d = Math.hypot(hit.x - x, hit.y - y);
    if (d < hit.radius && d < distance) {
        distance = d;
        nearest = hit.star;
    }
} for (const star of cosmicLocalHits) {
    const d = Math.hypot(star.p.x - x, star.p.y - y);
    if (d < distance) {
        distance = d;
        nearest = star;
    }
} for (const star of cosmicStars) {
    if (!star.p.onScreen || cosmicLensedStarIDs.has(star.n.id))
        continue;
    const d = Math.hypot(star.p.x - x, star.p.y - y);
    if (d < distance) {
        distance = d;
        nearest = star;
    }
} return nearest; }
function cosmicGatePick(x, y) { let nearest = null, distance = 13; for (const gate of cosmicGates) {
    if (!gate.p?.onScreen)
        continue;
    const d = Math.hypot(gate.p.x - x, gate.p.y - y);
    if (d < distance) {
        distance = d;
        nearest = gate;
    }
} return nearest; }
function drawBlackHole(hole, now, fade = 1) {
    const p = hole.record.p;
    if (!p.onScreen)
        return;
    // The image scale is graph-derived, but disk color and sector brightness use
    // Schwarzschild redshift, local orbital velocity and relativistic beaming.
    const physics = window.AideCosmicPhysics, view = physics?.diskView(pitch) || .28, tilt = physics?.diskPositionAngle(yaw) || 0, shadowR = Math.max(.55, cosmicProjectedShadowRadius(hole)), rs = shadowR / (1.5 * Math.sqrt(3));
    ctx.save();
    ctx.translate(p.x, p.y);
    ctx.rotate(tilt);
    ctx.scale(1, view);
    // Render a continuous, optically thin annulus. The previous short arc strokes
    // left visible gaps and made the disk read as dotted concentric UI rings.
    // Each wedge now carries its own redshifted temperature and Doppler brightness.
    const bands = [[3, 3.8], [3.8, 5.1], [5.1, 6.8], [6.8, 9]], segments = 112;
    ctx.globalCompositeOperation = 'screen';
    for (const [inner, outer] of bands) {
        for (let i = 0; i < segments; i++) {
            const a = tau * i / segments, b = tau * (i + 1) / segments, mid = (a + b) * .5, los = Math.sin(mid) * Math.sqrt(1 - view * view), radius = rs * (inner + outer) * .5;
            const emission = physics?.accretionEmission(rs, radius, los) || { intensity: .2, observedTemperature: .5 };
            const base = physics?.displayRadiance(emission.intensity, 10) || 0, opacity = clamp(.035 + base * .62, .035, .48) * (1 - Math.abs(Math.cos(mid)) * .13);
            ctx.globalAlpha = fade * opacity;
            ctx.fillStyle = physics?.temperatureColor(emission.observedTemperature) || (los > 0 ? '#cde8ff' : '#e38b61');
            ctx.beginPath();
            ctx.moveTo(Math.cos(a) * rs * inner, Math.sin(a) * rs * inner);
            ctx.arc(0, 0, rs * outer, a, b);
            ctx.lineTo(Math.cos(b) * rs * inner, Math.sin(b) * rs * inner);
            ctx.arc(0, 0, rs * inner, b, a, true);
            ctx.closePath();
            ctx.fill();
        }
    }
    // The disk is flattened by inclination; a Schwarzschild shadow is not.
    // Draw a near-critical optical ring and capture shadow in circular screen space.
    ctx.restore();
    ctx.save();
    ctx.translate(p.x, p.y);
    ctx.rotate(tilt);
    ctx.globalCompositeOperation = 'screen';
    const glow = ctx.createRadialGradient(0, 0, shadowR * .99, 0, 0, shadowR * 1.12);
    glow.addColorStop(0, '#ffffff00');
    glow.addColorStop(.42, mapPalette.light ? '#c9e4ff20' : '#eaf4ff24');
    glow.addColorStop(.7, mapPalette.light ? '#f4c98e48' : '#ffd7a94c');
    glow.addColorStop(1, '#ffffff00');
    ctx.globalAlpha = fade * .7;
    ctx.fillStyle = glow;
    ctx.beginPath();
    ctx.arc(0, 0, shadowR * 1.12, 0, tau);
    ctx.fill();
    // The photon ring is deliberately a narrow, uneven lensed image, not a solid
    // outline. Its brightness follows the same orbital beaming as the disk.
    for (let i = 0; i < segments; i++) {
        const a = tau * i / segments, b = tau * (i + 1) / segments, mid = (a + b) * .5, los = Math.sin(mid) * Math.sqrt(1 - view * view), emission = physics?.accretionEmission(rs, Math.max(3 * rs, shadowR * 1.035), los), boost = emission ? physics.dopplerFactor(emission.beta, los) : 1;
        ctx.globalAlpha = fade * clamp(.025 + boost * .055, .025, .09);
        ctx.strokeStyle = physics?.temperatureColor(emission?.observedTemperature || .35) || '#e8cba1';
        ctx.lineWidth = Math.max(.45, shadowR * .035);
        ctx.beginPath();
        ctx.arc(0, 0, shadowR * 1.035, a, b);
        ctx.stroke();
    }
    ctx.globalCompositeOperation = 'source-over';
    ctx.globalAlpha = fade * .995;
    ctx.fillStyle = '#010205';
    ctx.beginPath();
    ctx.arc(0, 0, shadowR, 0, tau);
    ctx.fill();
    ctx.restore();
    ctx.globalCompositeOperation = 'source-over';
}
function drawBlackHoleLensOverlay(hole, stars, edges, fade = 1) {
    const p = hole.record.p, lensing = window.AideStarLensing;
    if (!p.onScreen || !lensing)
        return;
    const r = hole.radius, shadowR = Math.max(.55, cosmicProjectedShadowRadius(hole));
    // Separate optical compositing pass: background stars use the Schwarzschild
    // null-geodesic deflection curve with a projected thin-lens mapping. Graph
    // coordinates and picking remain untouched; only optical images are drawn.
    ctx.save();
    ctx.globalCompositeOperation = 'screen';
    const referenceDepth = hole.record.z + .25, referenceEinstein = cosmicEinsteinRadius(hole, referenceDepth), fieldRadius = referenceEinstein * 3.2, lensPhysics = window.AideCosmicPhysics, lensRs = lensPhysics?.schwarzschildRadius(cosmicLensMassLength(hole)) || 0, observerDistance = hole.record.z, pixelsPerRadian = Math.min(width, height) * zoom;
    if (!fieldRadius) {
        ctx.restore();
        ctx.globalCompositeOperation = 'source-over';
        return;
    }
    // Warp only connections whose projected segment passes through the lensing
    // field. The dim image is an optical overlay, never a new indexed relation.
    const closestOnSegment = (a, b) => { const dx = b.x - a.x, dy = b.y - a.y, den = dx * dx + dy * dy, t = den ? clamp(((p.x - a.x) * dx + (p.y - a.y) * dy) / den, 0, 1) : 0; return Math.hypot(a.x + dx * t - p.x, a.y + dy * t - p.y); };
    ctx.lineCap = 'round';
    ctx.lineJoin = 'round';
    for (const edge of edges || []) {
        const a = edge.a, b = edge.b;
        if (!a?.onScreen || !b?.onScreen || Math.min(a.depth || 0, b.depth || 0) <= hole.record.z || closestOnSegment(a, b) > fieldRadius)
            continue;
        const steps = 16, branches = new Map();
        for (let i = 0; i <= steps; i++) {
            const t = i / steps, sourceDepth = (a.depth || 0) + ((b.depth || 0) - (a.depth || 0)) * t, thetaE = cosmicEinsteinRadius(hole, sourceDepth), maxBeta = thetaE * 3.2, betaX = a.x + (b.x - a.x) * t - p.x, betaY = a.y + (b.y - a.y) * t - p.y, beta = Math.hypot(betaX, betaY);
            const images = beta <= maxBeta ? (lensing.schwarzschildImages?.(betaX, betaY, lensRs, observerDistance, sourceDepth, pixelsPerRadian, 0) || lensing.pointMassImages(betaX, betaY, thetaE)) : [];
            const present = new Set();
            for (const image of images) {
                const branch = image.branch, radius = Math.hypot(image.x, image.y);
                if (!branches.has(branch))
                    branches.set(branch, Array(i).fill(null));
                branches.get(branch).push(radius >= shadowR * 1.0005 && radius <= fieldRadius * 1.25 ? { x: p.x + image.x, y: p.y + image.y } : null);
                present.add(branch);
            }
            for (const [branch, points] of branches)
                if (!present.has(branch))
                    points.push(null);
        }
        for (const [branch, points] of branches) {
            let started = false;
            ctx.beginPath();
            for (const point of points) {
                if (!point) {
                    started = false;
                    continue;
                }
                if (!started) {
                    ctx.moveTo(point.x, point.y);
                    started = true;
                }
                else
                    ctx.lineTo(point.x, point.y);
            }
            const relativistic = branch.startsWith('relativistic-');
            ctx.globalAlpha = fade * (relativistic ? .07 : branch === 'primary' ? .2 : .12);
            ctx.strokeStyle = mapPalette.light ? '#638aaa' : '#c5ddf2';
            ctx.lineWidth = Math.max(.4, r * (relativistic ? .007 : .012));
            ctx.stroke();
        }
    }
    // Nearby real stars produce faint calculated images. Their original stars
    // remain the sole selectable objects, so optical duplicates cannot mislead
    // search, counts, relationships, or click targets.
    for (const star of stars || []) {
        const q = star.p;
        if (!q?.onScreen || star.z <= hole.record.z || cosmicLensOwnerByStar.get(star.n.id) !== hole)
            continue;
        const thetaE = cosmicEinsteinRadius(hole, star.z), maxBeta = thetaE * 3.2, betaX = q.x - p.x, betaY = q.y - p.y, beta = Math.hypot(betaX, betaY);
        if (!thetaE || beta > maxBeta)
            continue;
        const fade = 1 - beta / maxBeta;
        const images = lensing.visibleSchwarzschildImages?.(betaX, betaY, lensRs, observerDistance, star.z, pixelsPerRadian, shadowR * 1.0005, fieldRadius * 1.25, 1) || lensing.visiblePointMassImages(betaX, betaY, thetaE, shadowR * 1.08, fieldRadius * 1.25);
        if (!images.length)
            continue;
        cosmicLensedStarIDs.add(star.n.id);
        for (const image of images) {
            const magnification = Math.min(12, image.magnification), relativistic = Boolean(image.windingOrder), alpha = (relativistic ? .16 : 1) * clamp(1 - Math.exp(-.16 * magnification), .08, .72), baseRadius = Math.max(.55, Math.min(1.7, Math.sqrt(star.n.connectionCount || 1) * .22)), imageRadius = Math.min(4.2, baseRadius * Math.sqrt(magnification)), x = p.x + image.x, y = p.y + image.y;
            ctx.globalAlpha = fade * alpha;
            ctx.fillStyle = star.n.starColor || mapPalette.star;
            ctx.beginPath();
            ctx.arc(x, y, imageRadius, 0, tau);
            ctx.fill();
            cosmicLensHits.push({ star, x, y, radius: Math.max(6, imageRadius + 3) });
        }
    }
    ctx.restore();
    ctx.globalCompositeOperation = 'source-over';
}
function drawCosmicGate(gate, cx, cy, zoom, fade = 1, orbitScale = 1) {
    // The indexed endpoint vector sets the gate bearing. The aperture is turned
    // across that route; gates on one bearing use deterministic clearance lanes.
    const bearing = Math.atan2((gate.directionY || 0) * height, (gate.directionX || 1) * width);
    const orbit = (20 + (gate.clearanceRing || 0) * 15) * orbitScale, gx = cx + Math.cos(bearing) * orbit, gy = cy + Math.sin(bearing) * orbit;
    gate.p = { x: gx, y: gy, onScreen: gx > -110 && gx < width + 110 && gy > -24 && gy < height + 24 };
    if (!gate.p.onScreen)
        return;
    const capacity = clamp(gate.capacity || 0, 0, 1), stability = clamp(gate.stability || 0, 0, 1), brightness = clamp(gate.brightness || 0, 0, 1), emission = window.AideCosmicPhysics?.displayRadiance(brightness, 3.8) || 0, scale = .68 + capacity * .92, aperture = mapPalette.light ? '#8dbbd8' : '#b6e7ff';
    ctx.save();
    ctx.translate(gx, gy);
    ctx.rotate(bearing + Math.PI / 2);
    ctx.scale(scale, scale);
    // An active throat floats inside separated, curved superconducting rails.
    // Glow, frame heft, and aperture size all follow bilateral gate capacity.
    ctx.globalCompositeOperation = 'lighter';
    ctx.globalAlpha = fade * (.08 + emission * .42);
    const haze = ctx.createRadialGradient(0, 0, 1, 0, 0, 32);
    haze.addColorStop(0, '#ffffff');
    haze.addColorStop(.12, aperture + 'e0');
    haze.addColorStop(.42, aperture + '42');
    haze.addColorStop(1, aperture + '00');
    ctx.fillStyle = haze;
    ctx.fillRect(-32, -32, 64, 64);
    ctx.globalCompositeOperation = 'source-over';
    ctx.globalAlpha = fade * (.38 + stability * .55);
    ctx.lineWidth = .85 + stability * 1.35;
    ctx.strokeStyle = aperture;
    ctx.beginPath();
    ctx.ellipse(0, 0, 8 + capacity * 3, 15 + capacity * 5, -.08, Math.PI * .12, Math.PI * .88);
    ctx.stroke();
    ctx.beginPath();
    ctx.ellipse(0, 0, 8 + capacity * 3, 15 + capacity * 5, .08, Math.PI * 1.12, Math.PI * 1.88);
    ctx.stroke();
    ctx.lineWidth = .65 + stability * .7;
    ctx.globalAlpha = fade * (.3 + stability * .5);
    ctx.strokeStyle = skyText();
    for (const side of [-1, 1]) {
        ctx.beginPath();
        ctx.moveTo(side * 12, -13);
        ctx.quadraticCurveTo(side * (7 + capacity * 3), 0, side * 12, 13);
        ctx.stroke();
        ctx.beginPath();
        ctx.moveTo(side * 12, -13);
        ctx.lineTo(side * 5, -17);
        ctx.moveTo(side * 12, 13);
        ctx.lineTo(side * 5, 17);
        ctx.stroke();
    }
    ctx.globalCompositeOperation = 'lighter';
    ctx.globalAlpha = fade * (.24 + emission * .72);
    const core = ctx.createRadialGradient(0, 0, 0, 0, 0, 9 + capacity * 5);
    core.addColorStop(0, '#ffffff');
    core.addColorStop(.18, aperture);
    core.addColorStop(.54, aperture + 'a0');
    core.addColorStop(1, aperture + '00');
    ctx.fillStyle = core;
    ctx.beginPath();
    ctx.ellipse(0, 0, 3 + capacity * 2, 6 + capacity * 4, 0, 0, tau);
    ctx.fill();
    ctx.restore();
    ctx.globalCompositeOperation = 'source-over';
    if (zoom >= 1.55) {
        ctx.font = '10px -apple-system,sans-serif';
        ctx.fillStyle = skyText();
        ctx.fillText(uiTextStarmap('跃迁门 · ') + gate.targetLabel, gx + 12, gy - 7);
        ctx.globalAlpha = fade * .76;
        ctx.font = '9px -apple-system,sans-serif';
        ctx.fillStyle = skyMuted();
        ctx.fillText(uiTextStarmap('稳定 ') + Math.round(stability * 100) + uiTextStarmap('% · 通行规模 ') + Math.round(capacity * 100) + '%', gx + 12, gy + 7);
    }
}
function drawKeplerOrbit(cx, cy, semiMajor, eccentricity, argument, inclination, color, fade) {
    const b = semiMajor * Math.sqrt(1 - eccentricity * eccentricity);
    ctx.save();
    ctx.translate(cx - eccentricity * semiMajor * Math.cos(argument), cy - eccentricity * semiMajor * Math.sin(argument) * inclination);
    ctx.rotate(argument);
    ctx.scale(1, inclination);
    ctx.globalAlpha = fade * .14;
    ctx.strokeStyle = color;
    ctx.lineWidth = .5;
    ctx.beginPath();
    ctx.ellipse(0, 0, semiMajor, b, 0, 0, tau);
    ctx.stroke();
    ctx.restore();
}
function drawCosmicPlanet(node, x, y, r, hostPower, orbitDistance, lightX, lightY, fade = 1) {
    const physics = window.AideCosmicPhysics, observerAngle = yaw * .6 - Math.PI / 2, observerX = Math.cos(observerAngle), observerY = Math.sin(observerAngle), dx = lightX - x, dy = lightY - y, lightLength = Math.hypot(dx, dy) || 1;
    // Lambert phase uses the angle between the starward and observerward rays.
    // Only normalized scene coordinates are available; this is a phase cue, not
    // a measured planetary albedo or spectrum.
    const phaseAngle = Math.acos(clamp((dx * observerX + dy * observerY) / lightLength, -1, 1)), albedo = node.kind === 'symbol' ? .36 : node.kind === 'session' ? .24 : .29;
    const illumination = physics?.planetIllumination(hostPower, orbitDistance, phaseAngle, albedo) || { displayIllumination: .28, incidentFlux: .05, equilibriumProxy: .45 }, display = clamp(illumination.displayIllumination, .035, .92), color = node.starColor || mapPalette.star;
    const lightAzimuth = Math.atan2(dy, dx), phaseBin = Math.round(phaseAngle * 40), azimuthBin = Math.round(lightAzimuth * 32), fluxBin = Math.round(Math.log1p(illumination.incidentFlux) * 12), cacheKey = [node.id, color, phaseBin, azimuthBin, fluxBin, albedo].join('|');
    drawCosmicPlanet.surfaceCache ||= new Map();
    let surface = drawCosmicPlanet.surfaceCache.get(cacheKey);
    if (!surface) {
        const resolution = 80, offscreen = document.createElement('canvas');
        offscreen.width = offscreen.height = resolution;
        const surfaceCtx = offscreen.getContext('2d'), pixels = surfaceCtx.createImageData(resolution, resolution), rgb = color.match(/[a-f\d]{2}/gi)?.map((value) => parseInt(value, 16)) || [170, 200, 230], alpha = Math.sin(phaseAngle), light = { x: Math.cos(lightAzimuth) * alpha, y: Math.sin(lightAzimuth) * alpha, z: Math.cos(phaseAngle) }, mapChannel = (value) => { const linear = value / 255 <= .04045 ? value / 255 / 12.92 : Math.pow((value / 255 + .055) / 1.055, 2.4); return (intensity) => Math.round(255 * (intensity * linear <= .0031308 ? intensity * linear * 12.92 : 1.055 * Math.pow(Math.max(0, intensity * linear), 1 / 2.4) - .055)); }, channels = rgb.map(mapChannel);
        for (let py = 0; py < resolution; py++)
            for (let px = 0; px < resolution; px++) {
                const nx = (px + .5 - resolution / 2) / (resolution / 2), ny = (py + .5 - resolution / 2) / (resolution / 2), rr = nx * nx + ny * ny, index = (py * resolution + px) * 4;
                if (rr > 1)
                    continue;
                const nz = Math.sqrt(1 - rr), normalDotLight = Math.max(0, nx * light.x + ny * light.y + nz * light.z), radiance = physics?.planetSurfaceRadiance(hostPower, orbitDistance, albedo, normalDotLight) || 0, ambient = .018 + Math.min(.028, radiance * .06);
                pixels.data[index] = channels[0](ambient + radiance);
                pixels.data[index + 1] = channels[1](ambient + radiance);
                pixels.data[index + 2] = channels[2](ambient + radiance);
                pixels.data[index + 3] = 255;
            }
        surfaceCtx.putImageData(pixels, 0, 0);
        surface = offscreen;
        drawCosmicPlanet.surfaceCache.set(cacheKey, surface);
        if (drawCosmicPlanet.surfaceCache.size > 48)
            drawCosmicPlanet.surfaceCache.delete(drawCosmicPlanet.surfaceCache.keys().next().value);
    }
    ctx.save();
    ctx.globalAlpha = fade * (.2 + display * .22);
    ctx.fillStyle = '#05080d';
    ctx.beginPath();
    ctx.arc(x, y, r * 1.12, 0, tau);
    ctx.fill();
    ctx.globalAlpha = fade;
    ctx.drawImage(surface, x - r, y - r, r * 2, r * 2);
    // A thin atmosphere follows incident energy; the shaded sphere itself uses
    // per-pixel Lambert normals and the star/observer phase geometry above.
    const air = Math.max(6, r * 2.4), aura = ctx.createRadialGradient(x, y, r * .72, x, y, air);
    aura.addColorStop(0, color + '00');
    aura.addColorStop(.72, color + (illumination.equilibriumProxy > .7 ? '25' : '13'));
    aura.addColorStop(1, color + '00');
    ctx.globalCompositeOperation = 'screen';
    ctx.globalAlpha = fade * Math.min(.3, .08 + Math.sqrt(Math.max(0, illumination.incidentFlux)) * .08);
    ctx.fillStyle = aura;
    ctx.beginPath();
    ctx.arc(x, y, air, 0, tau);
    ctx.fill();
    ctx.globalCompositeOperation = 'source-over';
    ctx.globalAlpha = fade * (.16 + display * .2);
    ctx.strokeStyle = color;
    ctx.lineWidth = Math.max(.35, r * .075);
    ctx.beginPath();
    ctx.arc(x, y, r * .94, -Math.PI * .78, Math.PI * .78);
    ctx.stroke();
    ctx.restore();
}
function cosmicLensDistance(point, a, b) { const dx = b.x - a.x, dy = b.y - a.y, den = dx * dx + dy * dy, t = den ? clamp(((point.x - a.x) * dx + (point.y - a.y) * dy) / den, 0, 1) : 0; return Math.hypot(a.x + dx * t - point.x, a.y + dy * t - point.y); }
function cosmicLensMassLength(hole) {
    const physics = window.AideCosmicPhysics, dl = hole?.record?.z, pixels = Math.min(width, height) * zoom;
    const graphMass = Math.log1p(Math.max(0, hole?.massDensity || 0)) * .0008;
    if (!physics || !Number.isFinite(dl) || dl <= 0)
        return graphMass;
    // The catalogue has graph density, not solar masses or measured distances.
    // Calibrate that proxy to the already-visible density-scaled black-hole mark
    // so its Schwarzschild shadow, photon ring, disk and lens share one scale.
    const visibleShadowRadius = clamp((hole.radius || 0) * .22, 1.6, 7.5);
    const renderMass = physics.massLengthForProjectedShadowRadius(visibleShadowRadius, dl, pixels);
    return Math.max(graphMass, renderMass);
}
function cosmicProjectedShadowRadius(hole) {
    const physics = window.AideCosmicPhysics, dl = hole.record?.z;
    if (!physics || !Number.isFinite(dl) || dl <= 0)
        return 0;
    return physics.projectedBlackHoleShadowRadius(cosmicLensMassLength(hole), dl, Math.min(width, height) * zoom);
}
function cosmicEinsteinRadius(hole, sourceDepth) {
    const physics = window.AideCosmicPhysics, dl = hole.record?.z, ds = sourceDepth;
    if (!physics || !Number.isFinite(dl) || !Number.isFinite(ds) || ds <= dl)
        return 0;
    // Density is a dimensionless graph mass proxy; depth is the normalized
    // projection distance. The scale factor tunes this fictional scene only.
    return physics.projectedEinsteinRadius(cosmicLensMassLength(hole), dl, ds, Math.min(width, height) * zoom);
}
function cosmicLensAffectsStar(star) { return cosmicLensOwnerByStar.has(star.n.id); }
function assignCosmicLensOwners(holes, stars) {
    const camera = [width, height, zoom, yaw, pitch, cosmicAimX, cosmicAimY].join(':');
    // Screen drift translates every source and lens equally, so their relative
    // lens geometry is unchanged between frames. Re-solve only after camera,
    // viewport, or scene changes instead of repeating the costly lens equation per frame.
    if (cosmicLensAssignmentScene === cosmicScene && cosmicLensAssignmentCamera === camera)
        return;
    cosmicLensAssignmentScene = cosmicScene;
    cosmicLensAssignmentCamera = camera;
    cosmicLensOwnerByStar = new Map();
    const lensing = window.AideStarLensing, physics = window.AideCosmicPhysics;
    if (!holes?.length || !lensing || !physics)
        return;
    for (const star of stars || []) {
        let owner = null, bestScore = 0;
        for (const hole of holes || []) {
            const p = hole.record?.p;
            if (!p || star.z <= hole.record.z)
                continue;
            const thetaE = cosmicEinsteinRadius(hole, star.z), betaX = star.p.x - p.x, betaY = star.p.y - p.y, beta = Math.hypot(betaX, betaY);
            if (!thetaE || beta > thetaE * 3.2)
                continue;
            const field = cosmicEinsteinRadius(hole, hole.record.z + .25) * 3.2, shadow = Math.max(.55, cosmicProjectedShadowRadius(hole)), images = lensing.visibleSchwarzschildImages?.(betaX, betaY, physics.schwarzschildRadius(cosmicLensMassLength(hole)), hole.record.z, star.z, Math.min(width, height) * zoom, shadow * 1.0005, field * 1.25, 0) || lensing.visiblePointMassImages(betaX, betaY, thetaE, shadow * 1.08, field * 1.25);
            if (!images.length)
                continue;
            // Overlapping lenses are resolved by the strongest visible total
            // magnification. A source is suppressed only when an optical image survives.
            const score = images.reduce((sum, image) => sum + image.magnification, 0);
            if (score > bestScore) {
                bestScore = score;
                owner = hole;
            }
        }
        if (owner)
            cosmicLensOwnerByStar.set(star.n.id, owner);
    }
}
function cosmicLensAffectsEdge(edge, holes) { return holes.length > 0 && holes.some((hole) => { if (!hole.record.p.onScreen || Math.min(edge.a?.depth || 0, edge.b?.depth || 0) <= hole.record.z)
    return false; const depth = ((edge.a?.depth || 0) + (edge.b?.depth || 0)) * .5, einstein = cosmicEinsteinRadius(hole, depth); return einstein > 0 && cosmicLensDistance(hole.record.p, edge.a, edge.b) < einstein * 3.2; }); }
// Dust is invariant under the common skyFloat translation. Keep one scene /
// camera snapshot; camera movement or rebuilt gas invalidates every sample.
function cosmicDustFrame(data) {
    const camera = [width, height, zoom, yaw, pitch, cosmicAimX, cosmicAimY].join(':');
    if (!cosmicDustFrameCache || cosmicDustFrameCache.data !== data || cosmicDustFrameCache.gas !== data?.gas || cosmicDustFrameCache.camera !== camera) {
        // Dense slots are local to this scene. Avoid rebuilding a WeakMap of
        // thousands of objects on each zoom step. Transmission is always in [0, 1].
        const samples = new Float64Array(data.stars.length + data.edges.length).fill(-1);
        cosmicDustFrameCache = { data, gas: data.gas, camera, index: buildCosmicDustIndex(data.gas, 0, 0), samples };
    }
    return cosmicDustFrameCache;
}
function cosmicDustSample(frame, object, x, y, depth, cx, cy) {
    const cached = frame.samples[object.dustSlot];
    if (cached >= 0)
        return cached;
    const transmission = cosmicDustTransmission(x - cx, y - cy, depth, frame.index);
    frame.samples[object.dustSlot] = transmission;
    return transmission;
}
function buildCosmicDustIndex(zones, cx, cy) {
    const cellSize = 128, cells = new Map();
    const add = (zone, x, y) => {
        let row = cells.get(y);
        if (!row)
            cells.set(y, row = new Map());
        let cell = row.get(x);
        if (!cell)
            row.set(x, cell = []);
        cell.push(zone);
    };
    for (const zone of zones || []) {
        if (!Number.isFinite(zone.z) || zone.z <= 0)
            continue;
        const x = cx + (zone.x + cosmicAimX + yaw * .22) * width * zoom / zone.z, y = cy + (zone.y + cosmicAimY + (pitch - .1) * .18) * height * zoom / zone.z, sx = Math.max(22, zone.spread * width * 3.1 * zoom / zone.z * .25), sy = Math.max(16, sx * .54), field = { x, y, sx, sy, z: zone.z, opticalDepth: zone.opticalDepth };
        for (let gx = Math.floor((x - 3 * sx) / cellSize); gx <= Math.floor((x + 3 * sx) / cellSize); gx++)
            for (let gy = Math.floor((y - 3 * sy) / cellSize); gy <= Math.floor((y + 3 * sy) / cellSize); gy++)
                add(field, gx, gy);
    }
    return { cellSize, cells };
}
function cosmicDustTransmission(x, y, sourceDepth, index) {
    const physics = window.AideCosmicPhysics;
    if (!physics || !index)
        return 1;
    let tau = 0;
    const cell = index.cellSize, zones = index.cells.get(Math.floor(y / cell))?.get(Math.floor(x / cell));
    if (!zones)
        return 1;
    for (const zone of zones) {
        if (sourceDepth <= zone.z + .008)
            continue;
        const dx = (x - zone.x) / zone.sx, dy = (y - zone.y) / zone.sy, r2 = dx * dx + dy * dy;
        if (r2 < 9)
            tau += zone.opticalDepth * Math.exp(-.5 * r2);
    }
    return physics.beerLambert(tau);
}
function drawCosmicLocalSystem(now, fade = 1) {
    cosmicLocalHits = [];
    const focus = cosmicSceneCache.get(cosmicKey)?.starByID.get(cosmicFocusID);
    if (!focus?.p.onScreen)
        return;
    const center = focus.p, edges = (edgeAdjacency.get(focus.n.id) || []).filter((edge) => !['contains', 'defines'].includes(edge.kind)), byID = new Map();
    for (const edge of edges) {
        const id = edge.from === focus.n.id ? edge.to : edge.from, node = nodeByID.get(id);
        if (node && !byID.has(id))
            byID.set(id, { node, edge });
    }
    const neighbors = [...byID.values()].sort((a, b) => (b.node.connectionCount || 0) - (a.node.connectionCount || 0) || a.node.name.localeCompare(b.node.name) || a.node.id.localeCompare(b.node.id)).slice(0, 10);
    // A gate can be anchored to another node in the same system rather than to
    // the focused node. Include those real anchors in the local layout so the
    // corresponding gate is never silently dropped from the close-up.
    const gateAnchors = [...cosmicGates].sort((a, b) => b.count - a.count || a.targetLabel.localeCompare(b.targetLabel)).slice(0, 8);
    for (const gate of gateAnchors) {
        const node = nodeByID.get(gate.anchorNodeID);
        if (node && !byID.has(node.id)) {
            byID.set(node.id, { node, edge: null, gateAnchor: true });
            neighbors.push({ node, edge: null, gateAnchor: true });
        }
    }
    const localScale = 1 + Math.max(0, zoom - 1) * .48, positions = new Map([[focus.n.id, center]]);
    if (neighbors.length) {
        const hostPower = window.AideCosmicPhysics?.powerProxy(focus.n.connectionCount) || .1, hostMass = window.AideCosmicPhysics?.massProxy(focus.n.connectionCount) || .35, inclination = .72;
        neighbors.forEach(({ node, edge }, index) => {
            const physics = window.AideCosmicPhysics, a = 1 + index * .22, eccentricity = .025 + seeded(node.id + 'orbit-eccentricity') * .12, argument = seeded(node.id + 'orbit-argument') * tau, initial = seeded(node.id + 'orbit-phase') * tau, meanMotion = physics?.keplerMeanMotion(hostMass, a) || .5, mean = initial + (motionEnabled() ? now / 50000 * meanMotion : 0), state = physics?.keplerOrbit(mean, eccentricity, hostMass, a) || { x: a * Math.cos(mean), y: a * Math.sin(mean), radius: a }, scale = 58 * localScale, x0 = state.x * scale, y0 = state.y * scale * inclination, x = center.x + Math.cos(argument) * x0 - Math.sin(argument) * y0, y = center.y + (Math.sin(argument) * x0 + Math.cos(argument) * y0), orbitRadius = state.radius, mag = Math.sqrt(zoom), r = stellarRadius(node) * .85 * mag;
            drawKeplerOrbit(center.x, center.y, a * scale, eccentricity, argument, inclination, node.starColor || mapPalette.star, fade);
            positions.set(node.id, { x, y });
            const hit = { n: node, p: { x, y, onScreen: true }, owner: { group: focus.owner.group }, local: true };
            cosmicLocalHits.push(hit);
            if (edge) {
                ctx.globalAlpha = fade * .36;
                ctx.strokeStyle = mapPalette.star;
                ctx.lineWidth = .7;
                ctx.setLineDash(edge.dashed ? [3, 4] : []);
                ctx.beginPath();
                ctx.moveTo(center.x, center.y);
                ctx.lineTo(x, y);
                ctx.stroke();
                ctx.setLineDash([]);
            }
            drawCosmicPlanet(node, x, y, r, hostPower, orbitRadius, center.x, center.y, fade);
            const halo = Math.max(7, Math.log2((node.connectionCount || 0) + 1) * 5) * mag;
            ctx.globalAlpha = fade * .32;
            ctx.drawImage(glowSprite(node.starColor || mapPalette.star), x - halo / 2, y - halo / 2, halo, halo);
            if (zoom >= 1.7) {
                ctx.globalAlpha = fade * .92;
                ctx.font = '10px -apple-system,sans-serif';
                ctx.fillStyle = skyText();
                ctx.fillText(node.drawLabel || node.name || node.id, x + 7, y - 5);
                ctx.globalAlpha = fade * .68;
                ctx.font = '9px -apple-system,sans-serif';
                ctx.fillStyle = skyMuted();
                ctx.fillText((node.connectionCount || 0) + uiTextStarmap(' 条连接'), x + 7, y + 8);
            }
        });
        ctx.restore();
    }
    for (const gate of gateAnchors) {
        const anchor = positions.get(gate.anchorNodeID);
        if (anchor)
            drawCosmicGate(gate, anchor.x, anchor.y, zoom, fade, 1.85 * localScale);
    }
    const visual = stellarVisual(focus.n, null, true, false), size = visual.radius * (1 + Math.max(0, zoom - 1) * .72), halo = visual.halo * Math.sqrt(1 + Math.max(0, zoom - 1) * .72), color = focus.n.starColor || mapPalette.star;
    ctx.save();
    ctx.globalCompositeOperation = 'lighter';
    ctx.globalAlpha = fade * .48;
    ctx.drawImage(glowSprite(color), center.x - halo / 2, center.y - halo / 2, halo, halo);
    // Uneven diffraction rays and layered plasma bloom keep the star luminous,
    // not an outlined disk or a UI selection ring.
    const ray = ctx.createLinearGradient(center.x - size * 4, center.y, center.x + size * 4, center.y);
    ray.addColorStop(0, color + '00');
    ray.addColorStop(.5, '#ffffffcc');
    ray.addColorStop(1, color + '00');
    ctx.globalAlpha = fade * .48;
    ctx.fillStyle = ray;
    ctx.fillRect(center.x - size * 3.6, center.y - .55, size * 7.2, 1.1);
    const core = ctx.createRadialGradient(center.x - size * .22, center.y - size * .25, 0, center.x, center.y, Math.max(2, size * 1.35));
    core.addColorStop(0, '#ffffff');
    core.addColorStop(.24, '#fff7dc');
    core.addColorStop(.52, color + 'e8');
    core.addColorStop(1, color + '00');
    ctx.globalAlpha = fade * .94;
    ctx.fillStyle = core;
    ctx.beginPath();
    ctx.arc(center.x, center.y, Math.max(2, size * 1.35), 0, tau);
    ctx.fill();
    ctx.restore();
}
function drawCosmos(now, t) {
    if (!cosmicScene)
        return;
    const data = cosmicSceneCache.get(cosmicKey);
    if (!data)
        return;
    const flight = cosmicFlight, u = flight ? clamp((now - flight.start) / flight.duration, 0, 1) : 1, k = easing(u), fade = flight ? k : 1, scale = flight ? (flight.direction > 0 ? .83 + .17 * k : 1.17 - .17 * k) : 1;
    const cx = width * (.57 + skyFloat.x), cy = height * (.5 + skyFloat.y), drift = 0;
    ctx.save();
    ctx.globalAlpha = fade;
    ctx.translate(cx, cy);
    ctx.scale(scale, scale);
    ctx.translate(-cx, -cy);
    // Nebulae both scatter incident starlight into the view and absorb sources
    // behind their screen. The dust texture is a visualization of this transfer,
    // not a NASA survey image or an independently luminous decorative layer.
    for (const zone of data?.gas || []) {
        const x = cx + (zone.x + cosmicAimX + yaw * .22 + drift) * width * zoom / zone.z, y = cy + (zone.y + cosmicAimY + (pitch - .1) * .18) * height * zoom / zone.z, size = Math.max(90, zone.spread * width * 3.1 * zoom / zone.z);
        if (x + size / 2 < 0 || x - size / 2 > width || y - size * .4 < 0 || y - size * .4 > height)
            continue;
        const physics = window.AideCosmicPhysics, incident = zone.incidentRadiance || 0, transfer = physics?.dustTransfer(incident, zone.opticalDepth, .58, zone.scatteringCosine || 0, .68), scattered = transfer ? transfer.scatteredRadiance * transfer.phase * 4 * Math.PI : 0, intrinsicEmission = Math.max(0, zone.luminosity || 0) * .025 + Math.max(0, zone.illumination || 0) * .12, visible = physics?.displayRadiance(scattered + intrinsicEmission, 3.8) || 0;
        ctx.save();
        ctx.globalCompositeOperation = 'screen';
        ctx.globalAlpha = fade * Math.min(.20, .018 + visible * .16);
        ctx.translate(x, y);
        ctx.rotate(-.32);
        ctx.drawImage(zone.texture, -size / 2, -size * .36, size, size * .72);
        ctx.restore();
    }
    for (const r of cosmicRecords) {
        const p = r.p;
        p.x = cx + (r.x + cosmicAimX + yaw * .22 + drift) * width * zoom / r.z;
        p.y = cy + (r.y + cosmicAimY + (pitch - .1) * .18) * height * zoom / r.z;
        p.onScreen = p.x > -100 && p.x < width + 100 && p.y > -100 && p.y < height + 100;
        r.radius = r.group.nodeID ? 10 : Math.max(25, r.spread * width * zoom / r.z * .65);
        if (r.texture && p.onScreen) {
            const size = Math.max(110, r.spread * width * 3.6 * zoom / r.z);
            ctx.save();
            ctx.globalAlpha = fade * .09;
            ctx.translate(p.x, p.y);
            ctx.rotate(-.32 + r.phase * .13);
            ctx.drawImage(r.texture, -size / 2, -size / 2, size, size);
            ctx.restore();
        }
    }
    for (const star of cosmicStars) {
        const p = star.p;
        p.x = cx + (star.x + cosmicAimX + yaw * .22 + drift) * width * zoom / star.z;
        p.y = cy + (star.y + cosmicAimY + (pitch - .1) * .18) * height * zoom / star.z;
        p.onScreen = p.x > -30 && p.x < width + 30 && p.y > -30 && p.y < height + 30;
        if (star.owner.group.nodeID) {
            star.owner.p.x = p.x;
            star.owner.p.y = p.y;
            star.owner.p.onScreen = p.onScreen;
        }
    }
    const lensHoles = data?.blackHoles || [], dustFrame = cosmicDustFrame(data);
    cosmicLensHits = [];
    cosmicLensedStarIDs = new Set();
    assignCosmicLensOwners(lensHoles, cosmicStars);
    if (infrared.enabled || infrared.transitioning)
        infrared.draw(ctx, cosmicStars.map((star) => ({ x: star.p.x, y: star.p.y, degree: star.n.connectionCount || 0, distance: star.z, scale: zoom / star.z, birth: birthAlpha(star.n, now) })), width, height, now);
    const style = cosmicStyle(data);
    for (const batch of data?.batches || []) {
        if (cosmicStars.length > 140 && batch.hierarchy)
            continue;
        const band = batch.energyBand || 0, edgeBins = batch.bins ??= Array.from({ length: 5 }, () => ({ edges: [], transmission: 0 }));
        for (const bin of edgeBins) {
            bin.edges.length = 0;
            bin.transmission = 0;
        }
        for (const e of batch.edges) {
            if (!edgeInView(e) || cosmicLensAffectsEdge(e, lensHoles) || selected && (e.from === selected.id || e.to === selected.id))
                continue;
            if (birthAlpha(e.a.n, now) < .97 || birthAlpha(e.b.n, now) < .97)
                continue;
            const depth = ((e.a.depth || 0) + (e.b.depth || 0)) * .5, transmission = cosmicDustSample(dustFrame, e, (e.a.x + e.b.x) * .5, (e.a.y + e.b.y) * .5, depth, cx, cy), bin = Math.max(0, Math.min(4, Math.floor(transmission * 5))), bucket = edgeBins[bin];
            bucket.edges.push(e);
            bucket.transmission += transmission;
        }
        for (const bucket of edgeBins) {
            const edges = bucket.edges;
            if (!edges.length)
                continue;
            const transmission = bucket.transmission / edges.length;
            ctx.setLineDash(batch.dashed ? [3, 7] : []);
            ctx.beginPath();
            for (const e of edges) {
                ctx.moveTo(e.a.x, e.a.y);
                ctx.lineTo(e.b.x, e.b.y);
            }
            if (band >= 2 && !batch.hierarchy) {
                ctx.save();
                ctx.globalCompositeOperation = 'lighter';
                ctx.globalAlpha = fade * transmission;
                ctx.strokeStyle = (mapPalette.light ? '#6b98b8' : '#a3d5ff') + (band === 2 ? '1a' : band === 3 ? '2a' : '38');
                ctx.lineWidth = .8 + band * .34;
                ctx.shadowColor = mapPalette.light ? '#6b98b8' : '#81c7ff';
                ctx.shadowBlur = 2 + band * 1.7;
                ctx.stroke();
                ctx.restore();
            }
            ctx.globalAlpha = fade * transmission;
            ctx.strokeStyle = mapPalette.star + (batch.hierarchy ? '12' : (12 + band * 9).toString(16).padStart(2, '0'));
            ctx.lineWidth = .32 + band * .17;
            ctx.stroke();
            ctx.globalAlpha = fade;
        }
    }
    ctx.setLineDash([]);
    let particles = 0;
    for (const e of style.incident) {
        if (!edgeInView(e) || cosmicLensAffectsEdge(e, lensHoles) || birthAlpha(e.a.n, now) < .97 || birthAlpha(e.b.n, now) < .97)
            continue;
        const depth = (e.a.depth + e.b.depth) * .5, transmission = cosmicDustSample(dustFrame, e, (e.a.x + e.b.x) * .5, (e.a.y + e.b.y) * .5, depth, cx, cy);
        ctx.globalAlpha = fade * transmission;
        ctx.strokeStyle = mapPalette.star + '90';
        ctx.lineWidth = 1;
        ctx.setLineDash(e.dashed ? [3, 6] : []);
        ctx.beginPath();
        ctx.moveTo(e.a.x, e.a.y);
        ctx.lineTo(e.b.x, e.b.y);
        ctx.stroke();
        ctx.setLineDash([]);
        if (motionEnabled() && particles++ < 24) {
            const q = (t / 6500 + e.phase) % 1;
            ctx.fillStyle = mapPalette.star;
            ctx.beginPath();
            ctx.arc(e.a.x + (e.b.x - e.a.x) * q, e.a.y + (e.b.y - e.a.y) * q, 1, 0, tau);
            ctx.fill();
        }
        ctx.globalAlpha = fade;
    }
    // Gate icons use only indexed edges that cross established stellar systems.
    cosmicGates = cosmicScene.gates || [];
    for (const gate of cosmicGates)
        if (gate.p)
            gate.p.onScreen = false;
    if (cosmicScene.depth === 6 && zoom >= 1.28)
        for (const gate of cosmicGates) {
            const anchor = data.starByID.get(gate.anchorNodeID);
            if (!anchor?.p.onScreen)
                continue;
            drawCosmicGate(gate, anchor.p.x, anchor.p.y, zoom, fade);
        }
    const layers = cosmicRaster(dustFrame, style, now, cx, cy), labels = style.labels;
    labels.length = 0;
    if (!layers?.ready) {
        drawCosmicStarLayers(layers, style, dustFrame, now, fade, cx, cy);
        if (layers)
            layers.ready = true;
    }
    const primary = selected && data.starByID.get(selected.id);
    const showPrimary = primary?.p.onScreen && !cosmicLensAffectsStar(primary) && primary.paint?.birth > .5;
    if (layers) {
        const x = cx - layers.cx - layers.padX, y = cy - layers.cy - layers.padY;
        ctx.globalAlpha = fade;
        ctx.globalCompositeOperation = 'screen';
        ctx.drawImage(layers.glow.canvas, x, y, layers.w, layers.h);
        ctx.globalCompositeOperation = 'source-over';
        ctx.drawImage(layers.cores.canvas, x, y, layers.w, layers.h);
    }
    if (showPrimary) {
        const { paint, p } = primary, pulse = motionEnabled() ? 1 + Math.sin(t / 1000) * .08 : 1;
        const size = paint.halo * Math.sqrt(1 + Math.max(0, zoom - 1) * .72) * 2.35 * pulse;
        ctx.globalCompositeOperation = 'screen';
        ctx.globalAlpha = fade * paint.birth * .2;
        ctx.drawImage(paint.sprite, p.x - size / 2, p.y - size / 2, size, size);
        ctx.globalCompositeOperation = 'source-over';
    }
    ctx.globalAlpha = fade;
    for (const hole of lensHoles)
        drawBlackHole(hole, now, fade);
    if (cosmicScene.depth === 7 && zoom >= 1.18)
        drawCosmicLocalSystem(now, fade);
    for (const hole of lensHoles)
        drawBlackHoleLensOverlay(hole, cosmicStars, cosmicStarEdges, fade);
    for (const r of cosmicRecords) {
        if (!r.p.onScreen || r.group.nodeID || r.group.key !== cosmicHover && r.group.key !== cosmicSelected)
            continue;
        ctx.font = '11px -apple-system,sans-serif';
        ctx.fillStyle = skyText();
        ctx.fillText(r.label, r.p.x + 15, r.p.y - 15);
        ctx.font = '9px -apple-system,sans-serif';
        ctx.fillStyle = skyMuted();
        ctx.fillText(r.group.members.length + uiTextStarmap(' 个真实节点'), r.p.x + 15, r.p.y);
    }
    const labelPrimary = showPrimary && !backdropMode && primary.p.x >= 0 && primary.p.y >= 0 && primary.p.x <= width && primary.p.y <= height ? primary : null;
    if (labelPrimary || labels.length)
        drawCosmicLabels(labelPrimary, labels);
    // A decorative backdrop has no controls for the standalone map guidance.
    if (!backdropMode && !cosmicScene.members.length) {
        ctx.font = '13px -apple-system,sans-serif';
        ctx.fillStyle = skyText();
        const maxWidth = Math.max(1, Math.min(520, width - 32)), labelX = Math.min(Math.max(cx, 16 + maxWidth / 2), width - 16 - maxWidth / 2);
        ctx.textAlign = 'center';
        ctx.fillText(cosmicEmptyMessage(), labelX, cy, maxWidth);
    }
    ctx.restore();
    projection = data?.projection || [];
    drawLiveGhosts(now, drift);
    if (flight) {
        ctx.save();
        ctx.globalAlpha = 1 - k;
        const s = flight.direction > 0 ? 1 + .60 * k : 1 - .22 * k;
        ctx.translate(flight.anchor.x, flight.anchor.y);
        ctx.scale(s, s);
        ctx.translate(-flight.anchor.x, -flight.anchor.y);
        ctx.drawImage(flight.canvas, 0, 0, width, height);
        ctx.restore();
        if (u === 1)
            cosmicFlight = null;
    }
}
// Only the current camera can retain two transparent surfaces (screen bloom
// and source-over cores). Keep projection, hits, pulses and edges live. The
// overscan covers the full excursion from one extreme of skyFloat to the other.
function cosmicRaster(frame, style, now, cx, cy) {
    if (cosmicStars.length < 1200 || searchQuery || cosmicFlight || now < liveAnimationUntil || !motionEnabled())
        return null;
    if (frame.style !== style || frame.dpr !== pixelRatio) {
        frame.style = style;
        frame.dpr = pixelRatio;
        frame.raster = null;
        frame.stableFrames = 0;
    }
    if (++frame.stableFrames < 3)
        return null;
    if (frame.raster !== null)
        return frame.raster;
    const padX = Math.ceil(width * .076) + 1, padY = Math.ceil(height * .048) + 1, w = width + padX * 2, h = height + padY * 2;
    const pw = Math.ceil(w * pixelRatio), ph = Math.ceil(h * pixelRatio);
    // At most 40 MiB of RGBA pixels. A missing backing store falls back to direct drawing.
    if (pw * ph > 5 * 1024 * 1024 || pw > 8192 || ph > 8192)
        return frame.raster = false;
    const surface = () => {
        const c = document.createElement('canvas');
        c.width = pw;
        c.height = ph;
        const g = c.getContext('2d');
        if (!g)
            return null;
        g.setTransform(pixelRatio, 0, 0, pixelRatio, padX * pixelRatio, padY * pixelRatio);
        return g;
    };
    const glow = surface(), cores = surface();
    return frame.raster = glow && cores ? { glow, cores, cx, cy, w: pw / pixelRatio, h: ph / pixelRatio, padX, padY, ready: false } : false;
}
function drawCosmicStarLayers(layers, style, dustFrame, now, fade, cx, cy) {
    const glow = layers ? layers.glow : ctx, cores = layers ? layers.cores : ctx;
    // Draw the bloom as one screen layer. Cores remain crisp even when a
    // neighbouring star has a large halo, without changing degree or hit radius.
    const magnification = 1 + Math.max(0, zoom - 1) * .72, haloScale = Math.sqrt(magnification);
    const visible = style.visible;
    visible.length = 0;
    glow.save();
    glow.globalCompositeOperation = 'screen';
    for (const star of cosmicStars) {
        const { n, p } = star;
        if (layers ? Math.abs(p.x - width / 2) > width / 2 + layers.padX + 30 || Math.abs(p.y - height / 2) > height / 2 + layers.padY + 30 : !p.onScreen)
            continue;
        if (cosmicLensAffectsStar(star))
            continue;
        const paint = star.paint?.revision === style.revision ? star.paint : prepareCosmicStar(star, style);
        const halo = paint.halo * haloScale, birth = birthAlpha(n, now), optical = paint.intensity * cosmicDustSample(dustFrame, star, p.x, p.y, star.z, cx, cy);
        const alpha = fade * birth * (searchQuery && !n.match && !paint.chosen ? .18 : paint.alpha);
        paint.birth = birth;
        paint.coreAlpha = alpha * (.72 + .28 * optical);
        paint.size = paint.radius * magnification * (.4 + .6 * birth);
        visible.push(star);
        glow.globalAlpha = alpha * paint.bloom * optical;
        glow.drawImage(paint.sprite, p.x - halo / 2, p.y - halo / 2, halo, halo);
        if (paint.wide) {
            const size = halo * paint.wide;
            glow.globalAlpha = alpha * paint.wideAlpha * optical;
            glow.drawImage(paint.sprite, p.x - size / 2, p.y - size / 2, size, size);
        }
        if (paint.highlight && !paint.chosen) {
            const size = halo * 1.9;
            glow.globalAlpha = alpha * .14;
            glow.drawImage(paint.sprite, p.x - size / 2, p.y - size / 2, size, size);
        }
    }
    glow.restore();
    for (const star of visible) {
        const { n, p, paint } = star;
        cores.globalAlpha = paint.coreAlpha;
        cores.fillStyle = paint.color;
        cores.beginPath();
        cores.arc(p.x, p.y, paint.size, 0, tau);
        cores.fill();
        if (!backdropMode && n.match && !paint.chosen && paint.birth > .5 && p.x >= 0 && p.y >= 0 && p.x <= width && p.y <= height && style.labels.length < 96)
            style.labels.push(star);
    }
}
// Appearance is stable across camera movement and sky drift. The scene
// owns this cache so topology/permission changes cannot reuse old records.
function cosmicStyle(data) {
    const previous = data.style, id = selected?.id;
    if (previous && previous.id === id && previous.palette === mapPalette && previous.structure === structure && previous.highlights === highlightedStarIDs && previous.codeView === codeView)
        return previous;
    const calls = structure?.entry('calls'), layers = id && calls?.levels.has(id) ? structure.describe(id, 'calls') : calls;
    const incident = id ? data.edges.filter((e) => e.from === id || e.to === id) : [];
    return data.style = { revision: (previous?.revision || 0) + 1, id, palette: mapPalette, structure, highlights: highlightedStarIDs, codeView, calls, layers, incident, visible: [], labels: [] };
}
function prepareCosmicStar(star, style) {
    const n = star.n, chosen = style.id === n.id, depth = style.calls?.levels.has(n.id) ? style.layers?.levels.get(n.id) : null;
    const visual = stellarVisual(n, depth, chosen, !!style.layers?.incoming.has(n.id)), strong = visual.highlight;
    // The standalone sky stays dark in both themes. Keep the spectral bands
    // legible there without changing the workbench backdrop or forced colours.
    let color = n.starColor;
    if (!mapPalette.highContrast) {
        if (strong)
            color = mapPalette.light && backdropMode ? '#356f9e' : '#d8edff';
        else if (mapPalette.light && !backdropMode)
            color = stellarBands.findLast((b) => n.connectionCount >= b.min).dark;
    }
    const strength = Math.min(1, n.stellarStrength || 0);
    return star.paint = { ...visual, revision: style.revision, chosen, color, sprite: color === n.starColor ? n.glow : glowSprite(color),
        intensity: window.AideStarOptics?.apparentIntensity(n.connectionCount, star.z) || 1,
        bloom: chosen ? .42 : strong ? .32 : .045 + strength * .22, wide: chosen ? 2.15 : strong ? 1.9 : strength > .55 ? 1.7 : 0, wideAlpha: chosen ? .2 : strong ? .16 : .075 };
}
function drawCosmicLabels(primary, matches) {
    // Reserve space for the selection first. Limit only annotations; the
    // search list, projected stars and picking still include every match.
    const occupied = [], maxWidth = Math.min(260, width - 16);
    if (maxWidth <= 0 || height < 24)
        return;
    ctx.save();
    ctx.textAlign = 'left';
    ctx.textBaseline = 'middle';
    ctx.lineJoin = 'round';
    ctx.lineWidth = 3;
    ctx.strokeStyle = mapPalette.highContrast ? mapPalette.bg : '#060c17eb';
    function place(star, chosen) {
        const { p, n, paint } = star, text = n.drawLabel || n.name;
        if (paint.label !== text) {
            paint.label = text;
            paint.labelWidth = ctx.measureText(text).width;
        }
        const w = Math.min(maxWidth, paint.labelWidth), pad = paint.size + 6, y = clamp(p.y, 12, height - 12);
        const right = p.x + pad, left = p.x - pad - w;
        for (const side of [right, left]) {
            const x = chosen && side === left ? clamp(side, 8, width - 8 - w) : side;
            if (x < 8 || x + w > width - 8 || occupied.some(b => Math.abs(y - b.y) < 19 && x < b.end + 8 && x + w + 8 > b.x))
                continue;
            occupied.push({ x, y, end: x + w });
            ctx.strokeText(text, x, y, maxWidth);
            ctx.fillText(text, x, y, maxWidth);
            return;
        }
    }
    if (primary) {
        const { p, paint } = primary;
        const outline = ctx.strokeStyle;
        ctx.beginPath();
        ctx.arc(p.x, p.y, paint.size + 3, 0, tau);
        ctx.stroke();
        ctx.strokeStyle = skyText();
        ctx.lineWidth = 1.25;
        ctx.stroke();
        ctx.strokeStyle = outline;
        ctx.lineWidth = 3;
        ctx.font = '600 13px -apple-system,sans-serif';
        ctx.fillStyle = skyText();
        place(primary, true);
    }
    ctx.font = '12px -apple-system,sans-serif';
    ctx.fillStyle = skyText();
    for (const star of matches) {
        if (occupied.length >= 24)
            break;
        place(star, false);
    }
    ctx.restore();
}
function relationshipOverview() {
    cosmicEnabled = true;
    cosmicScopeKey = '';
    cosmicSceneCache.clear();
    cosmicDustFrameCache = null;
    cosmicScene = null;
    cosmicKey = '';
    projection = [];
    renderKey = '';
    moveCamera({ yaw: 0, pitch: .1, zoom: 1 }, 650);
    redraw();
}
addEventListener('keydown', (e) => { if (!cosmicEnabled || locked || e.target.closest?.('input,textarea,select,[contenteditable=true]'))
    return; if ((e.altKey && e.key === 'ArrowLeft') || (e.key === 'Escape' && !selected)) {
    if (cosmicScene?.group.parent) {
        e.preventDefault();
        enterCosmic(cosmicScene.group.parent.key);
    }
} });
function invalidateView() { renderRevision++; renderKey = ''; focusCache = null; focusKey = ''; }
function layout(preserve = false) {
    // Data revisions may advance without changing any spatial grouping.
    layoutGeneration++;
    const oldClusters = new Map(clusters.map((c) => [c.key, c])), oldPositions = new Map(preserve ? graph.nodes.filter((n) => Number.isFinite(n.x)).map((n) => [n.id, { x: n.x, y: n.y, depth: n.depth }]) : []);
    const regions = [...new Set(graph.nodes.map((n) => n.region))], buckets = new Map();
    nodeByID = new Map(graph.nodes.map((n) => [n.id, n]));
    edgeAdjacency = new Map();
    structure = window.AideStarStructure?.build(graph.nodes, graph.edges) || null;
    prepareStellarConnections();
    for (const n of graph.nodes) {
        const path = (n.path || '').split('/').filter((x) => x && x !== '.');
        const branch = n.kind === 'session' ? 'conversations' : path.length > 2 ? path.slice(0, 2).join('/') : path.length > 1 ? path[0] : 'root';
        const key = n.region + '/' + branch;
        if (!buckets.has(key))
            buckets.set(key, { key, name: branch === 'root' ? (n.region === 'workspace' ? 'Workspace' : n.region === 'sessions' ? 'Conversations' : n.name) : branch, region: n.region, nodes: [] });
        buckets.get(key).nodes.push(n);
    }
    clusters = [...buckets.values()];
    for (const r of regions) {
        const group = clusters.filter((c) => c.region === r), ri = regions.indexOf(r), rx = r === 'workspace' ? .05 : r === 'sessions' ? -.9 : .65 + (ri % 3) * .2, ry = r === 'workspace' ? .04 : r === 'sessions' ? .15 : (ri % 3 - 1) * .42;
        group.forEach((c, i) => {
            const angle = i * 2.399963, ring = group.length === 1 ? 0 : .12 + .17 * Math.sqrt(i / group.length);
            const old = preserve && oldClusters.get(c.key);
            c.x = old?.x ?? rx + Math.cos(angle) * ring;
            c.y = old?.y ?? ry + Math.sin(angle) * ring * 1.4;
            c.depth = old?.depth ?? .95 + seeded(c.key) * .15;
            c.phase = seeded(c.key);
            c.color = colors(c);
            c.projected = { x: 0, y: 0, onScreen: false };
            c.texture = cloudTexture(c.key, c.color);
            const spread = old?.radius ?? Math.min(.3, .055 + Math.sqrt(c.nodes.length) * .014);
            c.radius = spread;
            c.nodes.forEach((n) => {
                const angle = seeded(n.id + 'a') * tau, r = Math.sqrt(seeded(n.id + 'r')) * spread;
                n.x = c.x + Math.cos(angle) * r;
                n.y = c.y + Math.sin(angle) * r * .68;
                n.depth = c.depth + (seeded(n.id + 'z') - .5) * .08;
                if (oldPositions.has(n.id))
                    Object.assign(n, oldPositions.get(n.id));
                n.cluster = c;
                n.drawLabel = n.name.length > 27 ? n.name.slice(0, 27) + '…' : n.name;
                n.projected = preserve && n.projected ? n.projected : { n, x: 0, y: 0, onScreen: false };
            });
        });
    }
    for (const n of graph.nodes) {
        if (n.kind !== 'symbol' || preserve && oldPositions.has(n.id))
            continue;
        const p = nodeByID.get(n.parentFile);
        if (!p)
            continue;
        const a = seeded(n.id + 'orbit') * tau, r = .016 + seeded(n.id + 'span') * .038;
        n.x = p.x + Math.cos(a) * r;
        n.y = p.y + Math.sin(a) * r;
        n.depth = p.depth - .01;
    }
    for (const e of graph.edges) {
        e.a = nodeByID.get(e.from)?.projected;
        e.b = nodeByID.get(e.to)?.projected;
        e.phase = seeded(e.from + e.to);
        e.hierarchy = ['contains', 'defines'].includes(e.kind);
        e.dashed = ['mention', 'call_candidate', 'dom_event', 'event_callback', 'http_request', 'http_route', 'route_handler'].includes(e.kind);
        e.directed = ['call_candidate', 'call_typed', 'dom_event', 'event_callback', 'http_request', 'http_route', 'route_handler', 'imports'].includes(e.kind);
        for (const id of [e.from, e.to]) {
            if (!edgeAdjacency.has(id))
                edgeAdjacency.set(id, []);
            edgeAdjacency.get(id).push(e);
        }
    }
    invalidateView();
    if (preserve) {
        liveReconcile = true;
        return;
    }
    cosmos = null;
    cosmicSceneCache.clear();
    cosmicDustFrameCache = null;
    cosmicTextureCache.clear();
    cosmicScene = null;
    cosmicKey = '';
    cosmicRecords = [];
    cosmicLinks = [];
    cosmicStars = [];
    cosmicStarEdges = [];
    cosmicFlight = null;
    cosmicScopeKey = '';
    liveStableScenes.clear();
    if (!window.AideStarCosmos) {
        cosmicEnabled = false;
        syncCosmicNav();
        return;
    }
    // Build the initial scene from the same scoped nodes and edges as the first frame.
    cosmicEnabled = true;
    liveReconcile = false;
    selected = null;
    cosmicFocusID = '';
    graphFade = null;
    refreshView();
    ensureCosmicView();
}
function eligibleEdge(e) { return !codeView || edgeMode === 'all' || edgeMode === 'calls' && ['call_candidate', 'call_typed', 'dom_event', 'event_callback', 'http_request', 'http_route', 'route_handler'].includes(e.kind) || edgeMode === 'imports' && e.kind === 'imports' || edgeMode === 'hierarchy' && e.hierarchy; }
function focusIDs() {
    if (!codeView || !focusCode || !selected)
        return null;
    const key = selected.id + '|' + edgeMode + '|' + callDepth + '|' + renderRevision;
    if (focusKey === key && focusCache)
        return focusCache;
    const max = callDepth === 'all' ? Infinity : Number(callDepth) || 2, ids = new Set([selected.id]);
    if (structure) {
        const layers = structure.describe(selected.id, edgeMode);
        for (const [id, depth] of layers.levels) {
            if (depth <= max)
                ids.add(id);
        }
        for (const id of layers.incoming || [])
            ids.add(id);
    }
    else {
        let frontier = [selected.id];
        for (let depth = 0; depth < max && frontier.length; depth++) {
            const next = [];
            for (const id of frontier) {
                for (const e of edgeAdjacency.get(id) || []) {
                    if (!eligibleEdge(e))
                        continue;
                    const to = e.from === id ? e.to : e.from;
                    if (!ids.has(to)) {
                        ids.add(to);
                        next.push(to);
                    }
                }
            }
            frontier = next;
        }
    }
    focusKey = key;
    focusCache = ids;
    return ids;
}
function refreshView() {
    const key = [renderRevision, region, codeView, focusCode, selected?.id || '', edgeMode, callDepth, searchQuery].join('|');
    if (key === renderKey)
        return;
    renderKey = key;
    const focus = focusIDs(), globalLayers = structure?.entry('calls'), callLayers = selected && globalLayers?.levels.has(selected.id) ? structure.describe(selected.id, 'calls') : globalLayers;
    layerState = structure ? (selected ? structure.describe(selected.id, edgeMode) : globalLayers) : null;
    renderNodes = [];
    const visibleIDs = new Set();
    for (const n of graph.nodes) {
        if (region && n.region !== region || focus && !focus.has(n.id) || codeView && n.kind === 'session')
            continue;
        const depth = callLayers?.levels.get(n.id), finite = !!globalLayers?.levels.has(n.id) && Number.isFinite(depth);
        n.visualDepth = finite ? depth : null;
        // Call distance remains a separate static structure cue; connection degree
        // controls the color/halo baseline. Neither is a physical measurement.
        const d = finite ? Math.min(depth, 16) : 9;
        n.magnitude = finite ? 1.1 + 1.65 * Math.log2(d + 1) : 4.3;
        n.luminosity = finite ? Math.max(.10, Math.pow(10, -.4 * (n.magnitude - 1.1))) : .24;
        n.apparentRadius = Math.max(1, .9 + 2.3 / (1 + d * .48));
        n.globalVisualDepth = globalLayers?.levels.get(n.id);
        const globalDepth = Number.isFinite(n.globalVisualDepth) ? n.globalVisualDepth : 9;
        n.spatialDepth = n.depth * (1 + Math.min(globalDepth, 12) * .07);
        n.match = !!searchQuery && resultIDs.has(n.id);
        n.chosen = selected?.id === n.id;
        n.incoming = !!selected && !!callLayers?.incoming.has(n.id);
        const visual = stellarVisual(n, finite ? depth : null, n.chosen, n.incoming);
        n.apparentRadius = visual.radius;
        n.drawAlpha = searchQuery && !n.match && !n.chosen ? .20 : visual.alpha;
        n.glowSize = visual.halo;
        renderNodes.push(n);
        visibleIDs.add(n.id);
    }
    renderEdges = graph.edges.filter((e) => eligibleEdge(e) && visibleIDs.has(e.from) && visibleIDs.has(e.to));
    if (selected)
        renderEdges.sort((a, b) => Number(b.from === selected.id || b.to === selected.id) - Number(a.from === selected.id || a.to === selected.id));
    const batches = new Map();
    for (const e of renderEdges) {
        if (!batches.has(e.kind))
            batches.set(e.kind, { edges: [], kind: e.kind, dashed: e.dashed, hierarchy: e.hierarchy });
        batches.get(e.kind).edges.push(e);
    }
    edgeBatches = [...batches.values()];
    projection = renderNodes.map((n) => n.projected);
    // The optional UI consumes the same traversal that drives brightness/focus.
    updateLayerLabels();
}
function updateLayerLabels() {
    const title = layerState?.mode === 'calls' ? uiTextStarmap('静态调用候选') : layerState?.mode === 'imports' ? uiTextStarmap('模块导入') : layerState?.mode === 'hierarchy' ? uiTextStarmap('声明层级') : uiTextStarmap('关系');
    const maxDepth = layerState?.maxDepth ?? 0, hasLayers = !!layerState?.levels.size, hopName = layerState?.mode === 'calls' ? uiTextStarmap('调用') : layerState?.mode === 'imports' ? uiTextStarmap('导入') : uiTextStarmap('结构');
    const localRange = selected ? uiTextStarmap('已解析至 ') + maxDepth + uiTextStarmap(' 跳') + (focusCode ? uiTextStarmap(' · 聚焦 ') + (callDepth === 'all' ? uiTextStarmap('全部已解析跳数') : uiTextStarmap('向外 ') + callDepth + uiTextStarmap(' 跳')) : '') : '';
    if ($('layer-summary'))
        $('layer-summary').textContent = hasLayers ? `${title} · ${selected ? uiTextStarmap('从当前节点向外') : (layerState.rootIDs?.size || 0) + uiTextStarmap(' 个入口候选')} · ${selected ? localRange : uiTextStarmap('全局 ') + (maxDepth + 1) + uiTextStarmap(' 层')}` : uiTextStarmap('当前索引没有可分层的连接');
    const callLayers = structure?.entry('calls'), selectedHasCalls = selected && callLayers?.levels.has(selected.id);
    if ($('magnitude-key'))
        $('magnitude-key').textContent = callLayers?.levels.size ? (selectedHasCalls ? uiTextStarmap('当前节点最亮 · 调用跳数 1、2、3…逐步变暗') : uiTextStarmap('同等关联数下，静态调用层 1、2、3…逐层变暗')) + uiTextStarmap(' · 星等仅表示调用结构距离') : uiTextStarmap('无调用层证据 · 星色与光晕按有效关联数');
    if ($('detail-level')) {
        $('detail-level').hidden = !selected;
        const globalDepth = selected?.globalVisualDepth, cycle = selected && callLayers?.cycles.has(selected.id);
        $('detail-level').textContent = (selected ? uiTextStarmap("{0} 个有效关联 · {1}级恒星 · {2} · 下一级 {3} 个关联{4} · ", selected.connectionCount || 0, selected.stellarLevel || 0, selected.stellarBand, selected.nextStellarThreshold ?? uiTextStarmap('超出安全计数范围'), highlightedStarIDs.has(selected.id) ? uiTextStarmap(' · 高亮星') : '') : '') + (Number.isFinite(globalDepth) ? uiTextStarmap("调用星等 · 全局静态调用层 {0}", globalDepth + 1) : uiTextStarmap('调用关系未知 · 基准星等')) + (selected ? uiTextStarmap(' · 当前节点（选中增亮）') : '') + (cycle ? uiTextStarmap(' · 候选闭环') : '');
    }
}
function projectInto(n, out, driftX, driftY, depth = n.depth) { out.x = width * (.57 + skyFloat.x) + Math.sin(n.x + yaw + driftX) * width * .43 * zoom / depth; out.y = height * (.5 + skyFloat.y) + Math.sin(n.y + pitch + driftY) * height * .47 * zoom / depth; out.onScreen = out.x > -70 && out.x < width + 70 && out.y > -70 && out.y < height + 70; return out; }
function edgeInView(e) { const a = e.a, b = e.b; return a && b && Math.max(a.x, b.x) >= -70 && Math.min(a.x, b.x) <= width + 70 && Math.max(a.y, b.y) >= -70 && Math.min(a.y, b.y) <= height + 70; }
// The normal map and the workbench backdrop share this Canvas, its sky,
// topology, projection, and optics. Only the evidence playback is different.
let backdropInput, backdropRead;
let backdropRoute;
let backdropFrame = 0, backdropLast = 0, backdropRetry = 0;
let backdropCursor = '', backdropEpoch = 0, backdropBusy = false;
const backdropWarmModes = new Set(), backdropScanning = new Set();
let backdropJobs = [];
const backdropHopMs = 1050, backdropRefreshMs = 30_000;
const backdropStages = (input) => input.journey ?? (input.route ? [input.route] : []);
function syncBackdrop(input) {
    if (!backdropMode || !/^F[a-f0-9]{12}$/.test(input?.workspace))
        return;
    const old = backdropInput, next = backdropStages(input), previous = old ? backdropStages(old) : [];
    backdropInput = input;
    if (old?.workspace === input.workspace && old.scope === input.scope && old.motion === input.motion &&
        previous.length <= next.length && previous.every((stage, i) => JSON.stringify(stage) === JSON.stringify(next[i]))) {
        backdropJobs.push(...next.slice(previous.length));
        startBackdropJob();
        return;
    }
    backdropEpoch++;
    backdropJobs = input.motion ? next.slice() : [];
    backdropBusy = false;
    backdropRoute = undefined;
    cancelAnimationFrame(backdropFrame);
    backdropFrame = 0;
    clearTimeout(backdropRetry);
    backdropRead?.abort();
    backdropRead = undefined;
    if (old?.workspace !== input.workspace) {
        backdropWarmModes.clear();
        backdropScanning.clear();
        resetBackdropGraph();
    }
    drawBackdropRoute(performance.now());
    redraw();
    if (backdropJobs.length)
        startBackdropJob();
    else
        loadBackdropGraph(undefined);
}
function startBackdropJob() {
    if (backdropBusy || backdropRoute || !backdropInput?.motion || document.hidden)
        return;
    const route = backdropJobs.shift();
    if (route)
        loadBackdropGraph(route);
}
function stopBackdropRoute() {
    backdropRoute = undefined;
    startBackdropJob();
    if (!backdropBusy && backdropInput && !document.hidden)
        loadBackdropGraph();
}
function resolveBackdropPath(route) {
    const p = route.resolve;
    if (!p)
        return route;
    if (p.revision !== backdropCursor || p.hops >= graph.nodes.length || !nodeByID.has(p.from) || !nodeByID.has(p.to))
        return;
    const adjacent = new Map();
    const add = (from, step) => { const row = adjacent.get(from); if (row)
        row.push(step);
    else
        adjacent.set(from, [step]); };
    for (const e of graph.edges) {
        if ((e.kind === 'contains' && !p.includeStructure) || !nodeByID.has(e.from) || !nodeByID.has(e.to) || e.from === e.to)
            continue;
        const key = JSON.stringify([e.from, e.to, e.kind]);
        add(e.from, { next: e.to, edge: e, key });
        if (p.undirected)
            add(e.to, { next: e.from, edge: e, key });
    }
    const previous = new Map([[p.from, null]]);
    const queue = [p.from];
    for (let head = 0; head < queue.length && !previous.has(p.to); head++) {
        const id = queue[head], items = adjacent.get(id) || [];
        items.sort((a, b) => a.key < b.key ? -1 : a.key > b.key ? 1 : 0);
        for (const { next, edge } of items)
            if (!previous.has(next)) {
                previous.set(next, { id, edge });
                queue.push(next);
            }
    }
    if (!previous.has(p.to))
        return;
    const nodes = [p.to], edges = [];
    for (let step = previous.get(p.to); step; step = previous.get(step.id)) {
        nodes.push(step.id);
        edges.push({ from: step.edge.from, to: step.edge.to, kind: step.edge.kind });
    }
    if (edges.length !== p.hops)
        return;
    return { code: route.code, nodes: nodes.reverse(), edges: edges.reverse() };
}
function loadBackdropGraph(route) {
    const input = backdropInput;
    if (!input)
        return;
    const epoch = backdropEpoch, workspace = input.workspace;
    const initialCode = route?.code ?? (graph.workspace === workspace && codeView);
    clearTimeout(backdropRetry);
    backdropRetry = 0;
    backdropBusy = true;
    let played = false;
    async function read(attempt, code, refresh = false, allowWarm = true) {
        if (epoch !== backdropEpoch)
            return;
        if (document.hidden) {
            backdropBusy = false;
            return;
        }
        const controller = new AbortController();
        backdropRead = controller;
        const timeout = setTimeout(() => controller.abort(), 15000);
        let pending = false, empty = false, settled = false;
        try {
            const cursor = graph.workspace === workspace && codeView === code ? backdropCursor : '';
            const warm = allowWarm && !backdropWarmModes.has(code);
            if (warm)
                backdropWarmModes.add(code);
            const update = await api('/updates?scope=ai&background=1&published=1&workspace=' + encodeURIComponent(workspace) + '&code=' + (code ? '1' : '0') + (warm ? '&warm=1' : '') + (refresh ? '&refresh=1' : '') + (cursor ? '&cursor=' + encodeURIComponent(cursor) : ''), { signal: controller.signal });
            if (epoch !== backdropEpoch)
                return;
            if (controller.signal.aborted) {
                pending = true;
                return;
            }
            if (update.workspace !== workspace) {
                resetBackdropGraph();
                return;
            }
            // A full, restricted view can legitimately have no nodes (or no edges).
            // An unchanged cursor, on the other hand, is not an empty snapshot.
            if (update.reset) {
                update.nodes ??= [];
                update.edges ??= [];
            }
            if (update.scope !== 'ai')
                return;
            if (update.scanning === true)
                backdropScanning.add(code);
            else
                backdropScanning.delete(code);
            pending = backdropScanning.has(code) || !!update.stale;
            if (!Array.isArray(update.nodes) || !Array.isArray(update.edges))
                return; // HTTP 202: host accepted but has no graph yet.
            const hasNodes = update.nodes.length > 0;
            settled = !pending;
            empty = update.reset && !hasNodes || !update.reset && !hasNodes && !graph.nodes.length;
            // An empty reset in the confirmed AI scope is authoritative even while a
            // scan is stale. Do not keep the old graph when visibility may have changed.
            if ((update.reset || hasNodes || !pending) && update.revision !== cursor) {
                codeView = code;
                applyLiveUpdate(update, true);
                backdropCursor = /^[A-Za-z0-9_-]{1,128}$/.test(update.revision) ? update.revision : '';
            }
            if (route && !played && backdropInput?.motion && codeView === code) {
                const checked = resolveBackdropPath(route);
                if (checked && matchesBackdropGraph(checked)) {
                    played = true;
                    yaw = 0;
                    pitch = .1;
                    zoom = 1;
                    cosmicAimX = 0;
                    cosmicAimY = 0;
                    backdropRoute = { ids: checked.nodes, last: null, elapsed: 0, ...(checked.search ? { search: checked.search } : {}) };
                    redraw();
                }
            }
        }
        catch (error) {
            if (epoch !== backdropEpoch)
                return;
            pending = error?.status === 503 || error?.status === 409 || !error?.status;
            backdropScanning.delete(code); // Do not treat old progress as proof that this worker is still live.
            if (!error?.status)
                backdropWarmModes.delete(code);
            if (error?.status === 401 || error?.status === 403) {
                backdropScanning.clear();
                resetBackdropGraph();
            }
        }
        finally {
            clearTimeout(timeout);
            if (backdropRead === controller)
                backdropRead = undefined;
            if (epoch === backdropEpoch) {
                if (!route && !backdropJobs.length && !document.hidden && !graph.nodes.length && (pending || backdropScanning.has(!code) || empty && attempt === 0)) {
                    // Read the other authorized index promptly if the first publication is
                    // empty or unavailable. A settled empty pair needs no idle polling.
                    if (attempt === 0 || attempt < 9 || backdropScanning.size) {
                        const delay = attempt === 0 ? 0 : Math.min(3000, 1000 * 2 ** Math.min(attempt - 1, 2));
                        // If the host has already accepted one mode, peek at the other
                        // publication once without creating a second cold scan for display.
                        const next = attempt > 0 && backdropScanning.has(code) ? code : !code;
                        const mayWarm = !backdropScanning.has(!next);
                        backdropBusy = delay === 0;
                        backdropRetry = setTimeout(() => { backdropBusy = true; void read(attempt + 1, next, false, mayWarm); }, delay);
                    }
                    else
                        backdropBusy = false;
                }
                else if (!played && pending && !document.hidden && (!route && backdropScanning.has(code) || attempt < 9) && (!backdropJobs.length || !!route)) {
                    // A nonempty partial publication must stay subscribed until its host
                    // worker settles, not lose the final view after a finite retry budget.
                    backdropRetry = setTimeout(() => void read(Math.min(attempt + 1, 9), code), Math.min(route ? 12000 : 3000, 1000 * 2 ** attempt));
                }
                else {
                    backdropBusy = false;
                    startBackdropJob();
                    if (route && !played && !backdropBusy && !document.hidden && settled)
                        loadBackdropGraph();
                    else if (!route && settled && !backdropBusy && !document.hidden) {
                        // A settled graph does not repaint, but an enabled, visible backdrop
                        // asks the same incremental host catalogue to check occasionally.
                        const mode = code;
                        backdropRetry = setTimeout(() => { backdropBusy = true; void read(0, mode, true); }, backdropRefreshMs);
                    }
                }
            }
        }
    }
    void read(0, initialCode, !route);
}
function resetBackdropGraph() {
    backdropCursor = '';
    graph = { nodes: [], edges: [], sources: [], warnings: [] };
    region = '';
    selected = null;
    layout();
    redraw();
}
function matchesBackdropGraph(route) {
    // The AI-visible revision and the regular view can have different IDs.
    // Allow only nodes and each directed relation that the current owner view
    // still verifies. Never draw plugin-supplied labels or fabricate a hop.
    if (!route.nodes.every(id => nodeByID.has(id)))
        return false;
    const key = (e) => e.from + '\0' + e.to + '\0' + e.kind;
    const missing = new Set(route.edges.map(key));
    for (const edge of graph.edges) {
        if (!missing.size)
            break;
        missing.delete(key(edge));
    }
    return missing.size === 0;
}
const backdropDopplerDecayMs = 680;
function drawBackdropDoppler(ctx, x, y, dx, dy, red, blue) {
    const distance = Math.hypot(dx, dy);
    if (distance < 2 || (!red && !blue))
        return;
    const fx = dx / distance, fy = dy / distance;
    const scale = Math.min(1, distance / 110);
    ctx.save();
    ctx.lineCap = 'round';
    for (const [direction, power, color] of [[-1, red, '#ff746c'], [1, blue, '#65c3ff']]) {
        if (power <= .008)
            continue;
        const span = (direction < 0 ? 78 : 48) * scale * (.25 + .75 * Math.sqrt(power));
        const vx = fx * direction, vy = fy * direction, ox = x + vx * span, oy = y + vy * span;
        const gradient = ctx.createLinearGradient(x, y, ox, oy);
        gradient.addColorStop(0, color + 'e0');
        gradient.addColorStop(.42, color + 'a0');
        gradient.addColorStop(1, color + '00');
        ctx.strokeStyle = gradient;
        ctx.shadowColor = color;
        ctx.shadowBlur = 7;
        ctx.globalAlpha = power * .82;
        ctx.lineWidth = 2.4;
        ctx.beginPath();
        ctx.moveTo(x, y);
        ctx.lineTo(ox, oy);
        ctx.stroke();
        ctx.globalAlpha = power * .52;
        ctx.lineWidth = .9;
        for (const offset of [-12, -6, 6, 12]) {
            const side = offset * scale;
            ctx.beginPath();
            ctx.moveTo(x + vx * span * .20 - fy * side * .34, y + vy * span * .20 + fx * side * .34);
            ctx.lineTo(x + vx * span * .84 - fy * side, y + vy * span * .84 + fx * side);
            ctx.stroke();
        }
    }
    ctx.restore();
}
function drawBackdropRoute(now) {
    const route = backdropRoute;
    if (!backdropTrail)
        return;
    const dpr = pixelRatio || 1, pixelWidth = Math.round(width * dpr), pixelHeight = Math.round(height * dpr);
    if (backdropTrail.width !== pixelWidth || backdropTrail.height !== pixelHeight) {
        backdropTrail.width = pixelWidth;
        backdropTrail.height = pixelHeight;
    }
    const ctx = backdropTrail.getContext('2d');
    if (!ctx)
        return;
    ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
    ctx.clearRect(0, 0, width, height);
    if (!route || !backdropInput?.motion || motionReduced() || !cosmicScene || document.hidden)
        return;
    if (route.sceneStars !== cosmicStars) {
        const wanted = new Set(route.ids), found = new Map();
        for (const star of cosmicStars) {
            if (wanted.delete(star.n.id))
                found.set(star.n.id, star);
            if (!wanted.size)
                break;
        }
        if (wanted.size) {
            stopBackdropRoute();
            return;
        }
        route.sceneStars = cosmicStars;
        route.endpoints = route.ids.map(id => found.get(id));
    }
    const endpoints = route.endpoints;
    const steps = endpoints.length - 1;
    const wide = steps > 16 || !!route.search;
    const elapsed = route.elapsed + clamp(route.last === null ? 0 : now - route.last, 0, 1000 / 15);
    const step = Math.min(Math.max(0, steps - 1), Math.floor(elapsed / backdropHopMs));
    if (route.last === null || wide && route.framedStep !== step) {
        if (wide) {
            const a = endpoints[step], b = endpoints[Math.min(steps, step + 1)];
            const z = (a.z + b.z) / 2, span = Math.max(Math.abs(a.x - b.x) / .43, Math.abs(a.y - b.y) / .29) / z;
            zoom = clamp(1 / Math.max(.36, span), .60, 2.7);
            cosmicAimX = -(a.x + b.x) / 2 + (width * .68 - width * .57) * z / (width * zoom);
            cosmicAimY = -(a.y + b.y) / 2 + (height * .35 - height * .5) * z / (height * zoom);
        }
        else {
            const xs = endpoints.map(s => s.p.x), ys = endpoints.map(s => s.p.y);
            const mx = (Math.min(...xs) + Math.max(...xs)) / 2, my = (Math.min(...ys) + Math.max(...ys)) / 2;
            const span = Math.max((Math.max(...xs) - Math.min(...xs)) / (width * .47), (Math.max(...ys) - Math.min(...ys)) / (height * .32));
            zoom = clamp(1 / Math.max(.3, span), .64, 3);
            const z = endpoints.reduce((sum, s) => sum + s.z, 0) / endpoints.length;
            cosmicAimX = (width * .57 - mx) * z / width + (width * .68 - width * .57) * z / (width * zoom);
            cosmicAimY = (height * .5 - my) * z / height + (height * .35 - height * .5) * z / (height * zoom);
        }
        route.framedStep = step;
        route.elapsed = elapsed;
        route.last = now;
        redraw();
        return;
    }
    // Slower frames must not skip a station or its afterglow.
    route.elapsed = elapsed;
    route.last = Math.max(route.last, now);
    if (elapsed > steps * backdropHopMs + 1450) {
        stopBackdropRoute();
        return;
    }
    const phase = (elapsed - step * backdropHopMs) / backdropHopMs, travelling = steps > 0 && phase > .23 && phase < .67;
    const active = steps === 0 ? 0 : phase >= .67 ? step + 1 : step;
    const pt = (i) => endpoints[i].p, ink = '#96ddff';
    ctx.save();
    ctx.strokeStyle = ink;
    ctx.lineWidth = 1.4;
    ctx.globalAlpha = .64;
    ctx.beginPath();
    if (!route.search)
        for (let i = Math.max(0, active - 16); i < active; i++) {
            ctx.moveTo(pt(i).x, pt(i).y);
            ctx.lineTo(pt(i + 1).x, pt(i + 1).y);
        }
    ctx.stroke();
    ctx.globalAlpha = 1;
    let { x, y } = pt(active);
    if (travelling) {
        const u = clamp((phase - .23) / .44, 0, 1), k = u * u * (3 - 2 * u), a = pt(step), b = pt(step + 1);
        if (route.search) {
            const end = u >= .5 ? b : a;
            x = end.x;
            y = end.y;
            const pulse = Math.sin(Math.PI * (u < .5 ? 2 * u : 2 * u - 1));
            ctx.globalAlpha = .35 + .45 * pulse;
            ctx.strokeStyle = u < .5 ? '#ff746c' : '#65c3ff';
            ctx.beginPath();
            ctx.arc(x, y, 8 + 12 * pulse, 0, tau);
            ctx.stroke();
            ctx.globalAlpha = 1;
        }
        else {
            x = a.x + (b.x - a.x) * k;
            y = a.y + (b.y - a.y) * k;
            const gain = easing(clamp(u / .37, 0, 1)) * (1 - .38 * easing(clamp((u - .52) / .48, 0, 1)));
            drawBackdropDoppler(ctx, x, y, b.x - a.x, b.y - a.y, gain, gain);
        }
    }
    else {
        if (active > 0 && !route.search) {
            const age = elapsed - ((active - 1) + .67) * backdropHopMs;
            if (age >= 0 && age < backdropDopplerDecayMs) {
                const incoming = pt(active - 1), decay = (duration) => .62 * (1 - clamp(age / duration, 0, 1)) ** 2;
                drawBackdropDoppler(ctx, x, y, x - incoming.x, y - incoming.y, decay(backdropDopplerDecayMs), decay(400));
            }
        }
        const pulse = clamp((phase - .67) / .33, 0, 1);
        ctx.globalAlpha = .74 - pulse * .32;
        ctx.beginPath();
        ctx.arc(x, y, 9 + pulse * 11, 0, tau);
        ctx.stroke();
        ctx.globalAlpha = 1;
        ctx.font = '13px system-ui,sans-serif';
        ctx.fillStyle = '#e0f6ff';
        const hitLine = route.search?.lines?.[route.ids[active]];
        const label = (endpoints[active].n.drawLabel || endpoints[active].n.name) + (hitLine ? ' · L' + hitLine : '');
        ctx.fillText(label, clamp(x + 13, 8, Math.max(8, width - 140)), clamp(y - 13, 16, height - 12), 130);
    }
    if (route.search) {
        ctx.font = '12px system-ui,sans-serif';
        ctx.fillStyle = '#d5eeff';
        ctx.fillText(uiTextStarmap('搜索命中回放 · 本页 {0}/{1}', active + 1, endpoints.length), 18, 28);
        if (route.search.cached)
            ctx.fillText(uiTextStarmap('复用同版本搜索结果'), 18, 46);
        else if (route.search.examined)
            ctx.fillText(uiTextStarmap('本次检查 {0} 个节点 · {1} 个区域', route.search.examined, route.search.regions), 18, 46);
    }
    ctx.shadowBlur = travelling ? 13 : 23;
    ctx.shadowColor = ink;
    ctx.fillStyle = '#e2f9ff';
    ctx.beginPath();
    ctx.arc(x, y, travelling ? 3 : 4, 0, tau);
    ctx.fill();
    ctx.restore();
    if (!backdropFrame)
        backdropFrame = requestAnimationFrame(paintBackdropTrail);
}
function paintBackdropTrail(now) {
    backdropFrame = 0;
    if (now - backdropLast < 1000 / 30 - 1) {
        backdropFrame = requestAnimationFrame(paintBackdropTrail);
        return;
    }
    backdropLast = now;
    drawBackdropRoute(now);
}
function draw(now = performance.now()) {
    frame = 0;
    if (document.hidden)
        return;
    const paintMotion = motionEnabled();
    const active = !!(drag || cameraTween || wheelZoom || graphFade || cosmicFlight || now < interactionUntil || now < liveAnimationUntil), budget = active ? 1000 / 60 : 1000 / 30;
    if (!paintRequested && lastPaint !== null && now - lastPaint < budget - 1) {
        redraw(false);
        return;
    }
    paintRequested = false;
    const delta = lastPaint === null ? 0 : clamp(now - lastPaint, 0, 64);
    lastPaint = now;
    if (paintMotion)
        skyTime += delta;
    // A bounded, rigid sky drift preserves relations and hit testing. Its clock
    // pauses during manipulation and while motion is disabled, without snapping.
    if (paintMotion && !drag && !cameraTween && !wheelZoom && !cosmicFlight && now >= interactionUntil) {
        driftTime += delta;
        skyFloat.x = Math.sin(driftTime / 22000) * .038;
        skyFloat.y = Math.sin(driftTime / 29000) * .024;
    }
    const t = skyTime;
    updateCamera(now);
    const dpr = Math.min(devicePixelRatio, 1.75);
    if (width !== innerWidth || height !== innerHeight || pixelRatio !== dpr) {
        width = innerWidth;
        height = innerHeight;
        pixelRatio = dpr;
        canvas.width = Math.round(width * dpr);
        canvas.height = Math.round(height * dpr);
        ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
        graphFade = null;
        makeSky();
    }
    ctx.drawImage(skyCache, 0, 0, width, height);
    for (const s of stars) {
        const x = ((s.x * width - yaw * 33 - t / 2800) % width + width) % width, y = ((s.y * height + pitch * 20) % height + height) % height;
        ctx.globalAlpha = .06 + s.a * .16 + Math.sin(t / 2400 + s.a * 17) * .04;
        ctx.fillStyle = mapPalette.star;
        ctx.beginPath();
        ctx.arc(x, y, s.r, 0, tau);
        ctx.fill();
    }
    ctx.globalAlpha = 1;
    refreshView();
    ensureCosmicView();
    if (cosmicEnabled && cosmicScene) {
        drawCosmos(now, t);
        drawEvidencePath();
        if (backdropMode)
            drawBackdropRoute(now);
        if (graphFade) {
            const u = clamp((now - graphFade.start) / graphFade.duration, 0, 1);
            ctx.save();
            ctx.globalAlpha = 1 - easing(u);
            ctx.drawImage(graphFade.canvas, 0, 0, width, height);
            ctx.restore();
            if (u === 1)
                graphFade = null;
        }
        if (infrared.transitioning || paintMotion || cameraTween || wheelZoom || graphFade || cosmicFlight || now < liveAnimationUntil)
            redraw(false);
        return;
    }
    refreshView();
    const driftX = 0, driftY = 0;
    for (const c of clusters) {
        if (region && c.region !== region)
            continue;
        const p = projectInto(c, c.projected, driftX, driftY), size = Math.max(110, c.radius * width * 3.3 * zoom), density = Math.min(.85, .16 + c.nodes.length / 85);
        if (p.x + size / 2 < 0 || p.x - size / 2 > width || p.y + size * .4 < 0 || p.y - size * .4 > height)
            continue;
        ctx.save();
        ctx.globalAlpha = density;
        ctx.translate(p.x, p.y);
        ctx.rotate(-.3 + Math.sin(t / 32000 + c.phase) * .018);
        ctx.drawImage(c.texture, -size / 2, -size * .38, size, size * .76);
        ctx.restore();
        if (c.nodes.length > 8) {
            ctx.font = '10px -apple-system,sans-serif';
            ctx.fillStyle = c.color + '99';
            ctx.fillText(c.name + ' / ' + c.nodes.length, p.x + 18, p.y - size * .2);
        }
    }
    for (const n of renderNodes)
        projectInto(n, n.projected, driftX, driftY, n.spatialDepth);
    if (infrared.enabled || infrared.transitioning)
        infrared.draw(ctx, renderNodes.map((n) => ({ x: n.projected.x, y: n.projected.y, degree: n.connectionCount || 0, distance: n.spatialDepth, scale: zoom, birth: birthAlpha(n, now) })), width, height, now);
    // Each non-selected relation kind is stroked as one path. A dense graph no
    // longer dispatches a separate Canvas stroke/state change for every edge.
    for (const batch of edgeBatches) {
        if (renderNodes.length > 120 && batch.hierarchy)
            continue;
        ctx.strokeStyle = mapPalette.star + (batch.hierarchy ? '18' : '30');
        ctx.lineWidth = .55;
        ctx.setLineDash(batch.dashed ? [3, 5] : []);
        ctx.beginPath();
        for (const e of batch.edges) {
            if (selected && (e.from === selected.id || e.to === selected.id) || !edgeInView(e) || birthAlpha(nodeByID.get(e.from) || {}, now) < .97 || birthAlpha(nodeByID.get(e.to) || {}, now) < .97)
                continue;
            ctx.moveTo(e.a.x, e.a.y);
            ctx.lineTo(e.b.x, e.b.y);
        }
        ctx.stroke();
    }
    let particles = 0, lastDash = null;
    for (const e of renderEdges) {
        if (!edgeInView(e) || birthAlpha(nodeByID.get(e.from) || {}, now) < .97 || birthAlpha(nodeByID.get(e.to) || {}, now) < .97)
            continue;
        const a = e.a, b = e.b, activeEdge = !!selected && (e.from === selected.id || e.to === selected.id);
        if (renderNodes.length > 120 && !activeEdge && e.hierarchy)
            continue;
        if (activeEdge || e.directed && renderNodes.length < 120) {
            ctx.strokeStyle = mapPalette.star + (activeEdge ? '90' : '30');
            ctx.lineWidth = activeEdge ? 1.2 : .55;
            if (lastDash !== e.dashed) {
                ctx.setLineDash(e.dashed ? [3, 5] : []);
                lastDash = e.dashed;
            }
            if (activeEdge) {
                ctx.beginPath();
                ctx.moveTo(a.x, a.y);
                ctx.lineTo(b.x, b.y);
                ctx.stroke();
            }
            if (e.directed) {
                const angle = Math.atan2(b.y - a.y, b.x - a.x), x = b.x - Math.cos(angle) * 7, y = b.y - Math.sin(angle) * 7;
                ctx.beginPath();
                ctx.moveTo(x, y);
                ctx.lineTo(x - Math.cos(angle - .45) * 5, y - Math.sin(angle - .45) * 5);
                ctx.moveTo(x, y);
                ctx.lineTo(x - Math.cos(angle + .45) * 5, y - Math.sin(angle + .45) * 5);
                ctx.stroke();
            }
        }
        if (paintMotion && !e.hierarchy && particles < 48 && (activeEdge || e.phase < .20)) {
            const progress = (t / 6500 + e.phase) % 1, px = a.x + (b.x - a.x) * progress, py = a.y + (b.y - a.y) * progress;
            ctx.fillStyle = mapPalette.star + (activeEdge ? 'ff' : '88');
            ctx.beginPath();
            ctx.arc(px, py, activeEdge ? 1.65 : .9, 0, tau);
            ctx.fill();
            particles++;
        }
    }
    ctx.setLineDash([]);
    for (const n of renderNodes) {
        const { x, y, onScreen } = n.projected;
        if (!onScreen)
            continue;
        const chosen = n.chosen, match = n.match, r = n.apparentRadius + (chosen ? 1.5 : 0), g = n.glowSize;
        ctx.globalAlpha = n.drawAlpha * birthAlpha(n, now);
        ctx.drawImage(n.glow, x - g / 2, y - g / 2, g, g);
        ctx.fillStyle = n.starColor;
        ctx.beginPath();
        ctx.arc(x, y, r * (.4 + .6 * birthAlpha(n, now)), 0, tau);
        ctx.fill();
        ctx.globalAlpha = 1;
        if (birthAlpha(n, now) > .5 && (chosen || match || renderNodes.length < 120 && n.kind === 'directory' && n.path === '.')) {
            ctx.font = '11px -apple-system,sans-serif';
            ctx.fillStyle = chosen ? mapPalette.text : mapPalette.muted;
            ctx.fillText(n.drawLabel, x + 10, y + 4);
        }
        // Selection is conveyed by the star's bloom, scale and label. Avoid a
        // geometric reticle here: it reads as a UI crosshair over an astronomical
        // object and breaks the photographic treatment.
    }
    drawEvidencePath();
    ctx.font = '9px -apple-system,sans-serif';
    ctx.fillStyle = mapPalette.muted + '66';
    for (let i = 0; i < 9; i++) {
        const x = width * (i + 1) / 10;
        ctx.fillRect(x, height * .82, 1, 5);
        ctx.fillText(String(i * 30).padStart(3, '0') + '°', x - 8, height * .82 + 19);
    }
    if (graphFade) {
        const u = clamp((now - graphFade.start) / graphFade.duration, 0, 1);
        ctx.save();
        ctx.globalAlpha = 1 - easing(u);
        ctx.drawImage(graphFade.canvas, 0, 0, width, height);
        ctx.restore();
        if (u === 1)
            graphFade = null;
    }
    drawLiveGhosts(now, 0);
    if (infrared.transitioning || paintMotion || cameraTween || wheelZoom || graphFade || now < liveAnimationUntil)
        redraw(false);
}
function redraw(dirty = true) { if (dirty)
    paintRequested = true; if (!frame && !document.hidden)
    frame = requestAnimationFrame(draw); }
function nodeOutlineMatch(n, terms) {
    if (n.readState === 'pending' || n.readState === 'unavailable' || !terms.length)
        return null;
    return (n.outline?.entries || []).slice(0, 32).filter((e) => Number.isInteger(e.line) && e.line > 0 && typeof e.text === 'string').map((e) => ({ entry: e, hits: terms.filter((t) => e.text.toLowerCase().includes(t)).length })).filter((e) => e.hits).sort((a, b) => b.hits - a.hits || a.entry.line - b.entry.line)[0]?.entry || null;
}
function nodeResults(announce = true) {
    const q = $('search').value.trim().toLowerCase(), terms = q.split(/\s+/).filter(Boolean);
    searchQuery = q;
    results = graph.nodes.filter((n) => n.kind !== 'directory' && (!region || region === n.region)).map((n) => ({ n, score: terms.reduce((score, k) => score + (n.id.toLowerCase() === k ? 100 : n.name.toLowerCase().includes(k) ? 15 : n.signature?.toLowerCase().includes(k) ? 12 : n.path?.toLowerCase().includes(k) ? 10 : n.text?.toLowerCase().includes(k) ? 2 : nodeOutlineMatch(n, [k]) ? 4 : 0), 0) })).filter((v) => !q || v.score > 0).sort((a, b) => b.score - a.score || a.n.id.localeCompare(b.n.id)).map((v) => v.n);
    resultIDs = new Set(results.map((n) => n.id));
    invalidateView();
    const box = $('results'), previous = new Map([...box.children].map((el) => [el.dataset.nodeID, el])), keep = new Set();
    for (const [i, n] of results.slice(0, 40).entries()) {
        let button = previous.get(n.id);
        if (!button) {
            button = document.createElement('button');
            button.className = 'result';
            button.type = 'button';
            button.dataset.nodeID = n.id;
            button.append(document.createElement('code'), document.createElement('span'));
            const path = document.createElement('small');
            path.className = 'result-path';
            button.lastChild.append(path);
            appendSourceLabel(button.lastChild, n);
            button.onclick = () => { const node = nodeByID.get(button.dataset.nodeID); if (node)
                select(node); };
        }
        const mark = button.firstChild, label = button.lastChild, path = label.querySelector('.result-path'), meta = label.querySelector('.source-meta');
        if (mark.textContent !== n.id)
            mark.textContent = n.id;
        if (!label.firstChild || label.firstChild === path)
            label.insertBefore(document.createTextNode(n.name), path);
        else if (label.firstChild.textContent !== n.name)
            label.firstChild.textContent = n.name;
        const outlineMatch = nodeOutlineMatch(n, terms), locator = (n.path || uiTextStarmap('会话 #') + n.number) + (outlineMatch ? ' · L' + outlineMatch.line + ' · ' + outlineMatch.text : '');
        if (path.textContent !== locator)
            path.textContent = locator;
        meta.sourceNode = n;
        meta.textContent = nodeSourceLabel(n);
        meta.title = meta.textContent;
        keep.add(button);
        if (box.children[i] !== button)
            box.insertBefore(button, box.children[i] || null);
    }
    for (const child of [...box.children])
        if (!keep.has(child))
            child.remove();
    if (announce) {
        const s = sourceByRegion.get(region);
        say(!results.length && s ? uiTextStarmap("{0} · {1} · 当前范围暂无可检索节点", s.name, sourceStateLabel(s.state)) : q ? uiTextStarmap("找到 {0} 个节点", results.length) : uiTextStarmap('点击星点，开始探索'));
    }
    redraw();
}
function search() { resetDocumentBatch(); searchQuery = $('search').value.trim().toLowerCase(); if (retrievalMode() !== 'nodes') {
    documentGeneration++;
    selected = null;
    revealPanel($('detail'), false);
    documentAbort?.abort();
    $('results').replaceChildren();
    results = [];
    resultIDs.clear();
    invalidateView();
    say(uiTextStarmap('输入问题后点击探索，检索文档正文。'));
    redraw();
    return;
} nodeResults(); }
function nodeDetailText(n) { if (n.readState === 'unavailable')
    return uiTextStarmap('正文暂不可读取；当前仅显示文件信息，其他文件继续索引。'); if (n.readState === 'pending')
    return uiTextStarmap('当前内容等待分批复核；仅显示文件信息。'); return n.text || uiTextStarmap('此节点仅索引名称，尚未读取正文。'); }
function select(n, focus = true) { if (selected?.id !== n.id) {
    beginGraphTransition();
    $('detail').scrollTop = 0;
} $('document-insight').hidden = true; selected = nodeByID.get(n.id) || n; revealPanel($('detail'), true); if (cosmicEnabled && focus)
    cosmicLocate(selected);
else if (!cosmicEnabled && focus && Number.isFinite(selected.x))
    moveCamera({ yaw: -selected.x, pitch: -selected.y, zoom: Math.max(zoom, 1.08) }, 650); $('detail-name').textContent = n.name; $('detail-region').textContent = n.kind === 'symbol' ? 'CODE / ' + n.language : n.region === 'sessions' ? uiTextStarmap('CONVERSATION / 会话') : n.region === 'workspace' ? uiTextStarmap('WORKSPACE / 工作区') : uiTextStarmap('REFERENCE / 引用'); $('detail-id').textContent = n.id; $('detail-path').textContent = (n.path || uiTextStarmap('会话 #') + n.number) + (n.line ? ' : ' + n.line + '–' + n.endLine : ''); $('detail-text').textContent = nodeDetailText(n); const edges = edgeAdjacency.get(n.id) || []; $('neighbors').textContent = uiTextStarmap("{0} 条连接 · {1}", edges.length, n.kind === 'symbol' ? uiTextStarmap('声明附近片段') : (n.size || 0) + uiTextStarmap(' 字节')); $('insert').disabled = n.kind === 'directory'; $('understand').disabled = n.kind === 'directory'; syncNodeSourceChrome(); renderCodeInsight(n); redraw(); }
function renderCodeInsight(n) {
    const on = codeView || n.kind === 'symbol';
    $('code-insight').hidden = !on;
    if (!on)
        return;
    $('code-signature').textContent = n.signature || '';
    $('code-location').textContent = n.kind === 'symbol' ? `${n.language} · ${n.symbolKind} · L${n.line}–L${n.endLine} · ${n.id}` + (n.contentHash ? ' · SHA ' + n.contentHash.slice(0, 10) : '') : uiTextStarmap('文件 / 模块视角');
    $('code-open').hidden = !n.path || n.kind === 'directory';
    const spec = { root: n.root, path: n.path, readOnly: true, origin: n.origin || '', knowledgeWorkspace: graph.workspace };
    if (n.line) {
        spec.line = n.line;
        spec.endLine = n.endLine;
        spec.codeHash = n.contentHash;
    }
    if (n.source)
        spec.source = n.source;
    if (n.format)
        spec.format = n.format;
    $('code-open').href = '/#file=' + encodeURIComponent(JSON.stringify(spec));
    const byID = nodeByID, edges = graph.edges;
    function list(id, title, items) { const box = $(id); box.replaceChildren(); const h = document.createElement('h3'); h.textContent = title + ' · ' + items.length; box.append(h); for (const { node, edge, label } of items.slice(0, 24)) {
        const b = document.createElement('button');
        b.type = 'button';
        b.className = 'code-relation';
        b.textContent = (label || '') + node.name + (edge?.line ? ' · L' + edge.line : '');
        const confidence = evidenceConfidenceLabel(edge?.confidence);
        if (confidence) {
            const tag = document.createElement('small');
            tag.textContent = confidence;
            b.append(tag);
        }
        b.title = (node.path || '') + ' / ' + node.id + (edge?.evidence ? ' / ' + edge.evidence : '');
        b.onclick = () => select(node);
        box.append(b);
    } if (items.length > 24) {
        const p = document.createElement('p');
        p.textContent = uiTextStarmap('仅显示前24项，可用函数名继续搜索。');
        box.append(p);
    } if (!items.length) {
        const p = document.createElement('p');
        p.textContent = uiTextStarmap('当前索引内未发现；不代表项目中不存在。');
        box.append(p);
    } }
    const mapped = (es, dir) => es.map((e) => ({ node: byID.get(e[dir]), edge: e })).filter((x) => x.node);
    const hierarchy = [...mapped(edges.filter((e) => ['defines', 'contains'].includes(e.kind) && e.to === n.id), 'from').map((x) => ({ ...x, label: uiTextStarmap('上级 / ') })), ...mapped(edges.filter((e) => ['defines', 'contains'].includes(e.kind) && e.from === n.id), 'to').map((x) => ({ ...x, label: uiTextStarmap('声明 / ') }))];
    list('code-hierarchy', uiTextStarmap('代码层级'), hierarchy);
    list('code-callers', uiTextStarmap('调用关系 ←'), mapped(edges.filter((e) => ['call_candidate', 'call_typed', 'dom_event', 'event_callback', 'http_request', 'http_route', 'route_handler'].includes(e.kind) && e.to === n.id), 'from'));
    list('code-callees', uiTextStarmap('调用关系 →'), mapped(edges.filter((e) => ['call_candidate', 'call_typed', 'dom_event', 'event_callback', 'http_request', 'http_route', 'route_handler'].includes(e.kind) && e.from === n.id), 'to'));
    list('code-imports', uiTextStarmap('导入路径证据'), mapped(edges.filter((e) => e.kind === 'imports' && (e.from === n.id || e.from === n.parentFile)), 'to'));
    const unresolved = (graph.code?.unresolvedRelations || []).filter((r) => r.from === n.id || r.file === n.id), unresolvedBox = $('code-unresolved');
    unresolvedBox.replaceChildren();
    const unresolvedTitle = document.createElement('h3');
    unresolvedTitle.textContent = uiTextStarmap('未解析关系 · ') + unresolved.length + (graph.code?.relationsTruncated ? uiTextStarmap('（记录达到上限）') : '');
    unresolvedBox.append(unresolvedTitle);
    const reasons = { dynamic_binding: uiTextStarmap('动态绑定'), ambiguous_name: uiTextStarmap('名称歧义'), outside_index_or_unknown_binding: uiTextStarmap('索引外或绑定未知'), outside_index_or_unresolved_path: uiTextStarmap('索引外或路径未解析') };
    for (const r of unresolved.slice(0, 24)) {
        const file = byID.get(r.file), row = document.createElement(file?.path ? 'a' : 'p');
        row.className = 'code-relation';
        row.textContent = (r.kind === 'import' ? uiTextStarmap('导入 / ') : uiTextStarmap('调用 / ')) + r.name + (r.line ? ' · L' + r.line : '');
        const reason = document.createElement('small');
        reason.textContent = reasons[r.reason] || uiTextStarmap('未解析');
        row.append(reason);
        if (file?.path) {
            const link = { root: file.root, path: file.path, origin: file.origin || '', readOnly: true, knowledgeWorkspace: graph.workspace, codeHash: file.contentHash };
            if (file.source)
                link.source = file.source;
            if (r.line)
                link.line = r.line;
            row.dataset.filePreview = '';
            row.href = '/#file=' + encodeURIComponent(JSON.stringify(link));
            row.target = '_blank';
            row.rel = 'noopener';
            row.title = uiTextStarmap('查看源位置 · ') + file.path;
        }
        unresolvedBox.append(row);
    }
    if (unresolved.length > 24 || !unresolved.length) {
        const p = document.createElement('p');
        p.className = 'code-caveat';
        p.textContent = unresolved.length > 24 ? uiTextStarmap('仅显示前24项；更多记录可在索引证据中检查。') : uiTextStarmap('当前记录未发现；不代表没有未解析关系。');
        unresolvedBox.append(p);
    }
    const adj = new Map();
    for (const e of edges.filter((e) => ['call_candidate', 'call_typed', 'dom_event', 'event_callback', 'http_request', 'http_route', 'route_handler'].includes(e.kind))) {
        if (!adj.has(e.from))
            adj.set(e.from, []);
        adj.get(e.from).push(e.to);
    }
    let cycle = null, visited = 0;
    const pending = [[n.id]];
    while (pending.length && visited++ < 600) {
        const route = pending.shift();
        if (route.length > 12)
            continue;
        for (const to of adj.get(route.at(-1)) || []) {
            if (to === n.id) {
                cycle = [...route, to];
                break;
            }
            if (!route.includes(to) && pending.length < 600)
                pending.push([...route, to]);
        }
        if (cycle)
            break;
    }
    $('code-recursion').textContent = cycle ? uiTextStarmap('静态候选闭环：') + cycle.map((id) => byID.get(id)?.name || id).join(' → ') : uiTextStarmap('未发现12层 / 600步范围内的候选闭环；不构成无递归证明。');
}
function syncCodeView() { for (const [id, on] of [['view-code', codeView], ['view-knowledge', !codeView]]) {
    $(id).setAttribute('aria-pressed', String(on));
    $(id).disabled = loading;
} $('code-tools').hidden = !codeView; $('retrieval-mode').disabled = codeView; document.body.classList.toggle('code-view', codeView); }
$('view-code').onclick = () => { if (loading || codeView)
    return; aiExplorer.cancel(); $('answer').textContent = ''; $('usage').textContent = ''; $('ai-found').replaceChildren(); codeView = true; syncCodeView(); load(); };
$('view-knowledge').onclick = () => { if (loading || !codeView)
    return; aiExplorer.cancel(); $('answer').textContent = ''; $('usage').textContent = ''; $('ai-found').replaceChildren(); codeView = false; syncCodeView(); load(); };
if ($('call-depth')) {
    callDepth = $('call-depth').value;
    $('call-depth').onchange = () => { beginGraphTransition(); relationshipOverview(); callDepth = $('call-depth').value; if (selected) {
        focusCode = true;
        $('focus-code').setAttribute('aria-pressed', 'true');
    }
    else
        say(uiTextStarmap('先选中节点，深度将用于向外聚焦。')); invalidateView(); redraw(); };
}
$('edge-mode').onchange = () => { beginGraphTransition(); relationshipOverview(); edgeMode = $('edge-mode').value; redraw(); };
$('focus-code').onclick = () => { beginGraphTransition(); relationshipOverview(); focusCode = !focusCode; $('focus-code').setAttribute('aria-pressed', String(focusCode)); if (focusCode && !selected)
    say(uiTextStarmap('先选中一个文件或函数，再查看指定深度的关系。')); redraw(); };
syncCodeView();
function syncGraphChrome() {
    stellarLogbook.observe({ ...graph, sources: sourceCatalog }, { code: codeView, region });
    $('counts').textContent = `${graph.nodes.length} STARS / ${graph.edges.length} CONNECTIONS`;
    $('code-summary').textContent = graph.code ? uiTextStarmap("{0} 份源码 · {1} 个声明 · {2} 条调用候选 · {3} 条类型绑定 · {4} 个未解析调用 · {5} 个未解析导入", graph.code.files, graph.code.symbols, graph.code.calls, graph.code.typedCalls || 0, graph.code.unresolved, graph.code.unresolvedImports || 0) : '';
    $('warnings').textContent = [...(graph.warnings || []), ...(graph.code?.diagnostics || []), ...(graph.truncated ? [uiTextStarmap('索引达到数量、深度或时间上限；未覆盖全部文件。')] : [])].join('\n');
    const box = $('regions'), previous = new Map([...box.children].map((el) => [el.dataset.region, el])), keep = new Set();
    sourceCatalog = currentSources();
    // A removed source does not silently broaden an existing search to all sources.
    // Retain its selected chip until the user explicitly chooses another region.
    if (region && !sourceCatalog.some((s) => s.region === region)) {
        const old = previous.get(region)?.sourceDescriptor;
        sourceCatalog.push({ id: old?.id || region, name: old?.name || fallbackSourceName(region), type: old?.type || '', region, state: 'unavailable', nodeCount: graph.nodes.filter((n) => n.region === region).length, detached: true, message: uiTextStarmap('当前索引不再报告此来源，已保留筛选。请选择其他星域以继续。') });
    }
    sourceByRegion = new Map(sourceCatalog.map((s) => [s.region, s]));
    for (const [i, s] of [{ region: '', name: uiTextStarmap('全部星域') }, ...sourceCatalog].entries()) {
        const r = s.region;
        let button = previous.get(r);
        if (!button) {
            button = document.createElement('button');
            button.type = 'button';
            button.dataset.region = r;
            button.append(document.createElement('span'), document.createElement('small'));
            button.firstChild.className = 'source-chip-name';
            button.lastChild.className = 'source-chip-meta';
            button.onclick = () => { beginGraphTransition(); documentGeneration++; documentAbort?.abort(); aiExplorer.cancel(); $('ai-found').replaceChildren(); $('answer').textContent = ''; $('usage').textContent = ''; selected = null; revealPanel($('detail'), false); region = button.dataset.region; cosmicSceneCache.clear(); cosmicDustFrameCache = null; cosmicKey = ''; if (cosmos)
                enterCosmic(cosmos.root.key, true); syncGraphChrome(); search(); };
        }
        button.sourceDescriptor = s;
        button.classList.toggle('source-chip', !!r);
        button.dataset.state = s.state || '';
        button.firstChild.textContent = s.name;
        const state = s.detached ? uiTextStarmap('已移除') : sourceCoverageState(s), type = sourceTypeLabel(s.type), meta = r ? uiTextStarmap("{0} · {1} · {2} 颗星", type, state, s.nodeCount) : '';
        button.dataset.count = r ? String(s.nodeCount) : String(graph.nodes.length);
        button.lastChild.textContent = r ? state : uiTextStarmap('已索引节点，非文件总数');
        button.lastChild.hidden = false;
        button.title = r ? [s.name, meta, uiTextStarmap('来源 #') + s.id, sourceCoverageLabel(s), sourceIndexMessage(s.message)].filter(Boolean).join(' · ') : uiTextStarmap('查看全部已索引来源');
        button.setAttribute('aria-label', r ? s.name + '，' + meta + uiTextStarmap('，来源 ') + s.id : s.name);
        button.setAttribute('aria-pressed', String(region === r));
        keep.add(button);
        if (box.children[i] !== button)
            box.insertBefore(button, box.children[i] || null);
    }
    for (const child of [...box.children])
        if (!keep.has(child))
            child.remove();
    const catalog = $('source-catalog'), prior = new Map([...catalog.children].map((el) => [el.dataset.region, el])), retained = new Set();
    for (const [i, s] of sourceCatalog.entries()) {
        let item = prior.get(s.region);
        if (!item) {
            item = document.createElement('li');
            item.dataset.region = s.region;
            item.append(document.createElement('strong'), document.createElement('span'), document.createElement('small'));
        }
        item.dataset.state = s.state;
        item.classList.toggle('source-current', s.region === region);
        item.children[0].textContent = s.name;
        item.children[1].textContent = uiTextStarmap("{0} · {1} · {2} 颗星 · 来源 #{3}", sourceTypeLabel(s.type), s.detached ? uiTextStarmap('已移除') : sourceStateLabel(s.state), s.nodeCount, s.id) + (s.region === region ? uiTextStarmap(' · 当前筛选') : '');
        item.children[2].textContent = [sourceCoverageLabel(s), sourceIndexMessage(s.message)].filter(Boolean).join(' · ') || (s.type === 'mcp' ? uiTextStarmap('仅已保存的工具名称与说明；不调用工具，也不读取工具执行结果。') : s.state === 'ready' && !s.nodeCount ? uiTextStarmap('当前来源尚无可索引节点。') : '');
        item.children[2].hidden = !item.children[2].textContent;
        retained.add(item);
        if (catalog.children[i] !== item)
            catalog.insertBefore(item, catalog.children[i] || null);
    }
    for (const item of [...catalog.children])
        if (!retained.has(item))
            item.remove();
    $('source-catalog-section').hidden = !sourceCatalog.length;
    syncNodeSourceChrome();
}
function drawLiveGhosts(now, drift) {
    if (!liveGhosts.length)
        return;
    const remaining = [];
    ctx.save();
    for (const ghost of liveGhosts) {
        const age = (now - ghost.start) / 380;
        if (age >= 1)
            continue;
        remaining.push(ghost);
        const x = ghost.cosmic ? width * (.57 + skyFloat.x) + (ghost.x + yaw * .22 + drift) * width * zoom / ghost.z : ghost.x, y = ghost.cosmic ? height * (.5 + skyFloat.y) + (ghost.y + (pitch - .1) * .18) * height * zoom / ghost.z : ghost.y;
        ctx.globalAlpha = (1 - easing(clamp(age, 0, 1))) * .55;
        ctx.fillStyle = ghost.color;
        ctx.beginPath();
        ctx.arc(x, y, ghost.radius * (1 - age * .4), 0, tau);
        ctx.fill();
    }
    ctx.restore();
    liveGhosts = remaining;
}
function applyLiveUpdate(update, initial = false) {
    if (!update || typeof update.revision !== 'string' || !Array.isArray(update.nodes) || !Array.isArray(update.edges))
        throw Error(uiTextStarmap('自动同步响应不完整'));
    if (documentBatch) {
        const incoming = new Map(update.nodes.map((node) => [node.id, node])), removed = new Set(update.removedNodes || []);
        const activeSources = Array.isArray(update.sources) ? new Set(update.sources.filter((source) => !['removed', 'disabled'].includes(source.state)).map((source) => source.id)) : null;
        const invalidHits = (documentBatch.hits || []).filter((hit) => {
            const file = hit.file, current = incoming.get(file.id);
            if (graph.workspace !== update.workspace || removed.has(file.id) || (update.reset && !current))
                return true;
            if (activeSources && !activeSources.has(file.source || file.root || file.region))
                return true;
            return current && ['origin', 'path', 'source', 'contentHash', 'modified', 'size'].some((field) => file[field] !== undefined && current[field] !== undefined && file[field] !== current[field]);
        });
        if (graph.workspace !== update.workspace || invalidHits.length) {
            documentGeneration++;
            documentAbort?.abort();
            resetDocumentBatch();
            $('results').textContent = uiTextStarmap('检索来源已变化，请重新探索文档正文。');
            $('document-insight').hidden = true;
            if (selected?.documentCitation && invalidHits.some((hit) => hit.file.id === selected.id)) {
                filePreview.close();
                selected = null;
                $('insert').disabled = true;
                $('understand').disabled = true;
                revealPanel($('detail'), false);
            }
        }
    }
    if (initial || update.workspace !== graph.workspace)
        clearEvidencePath(uiTextStarmap('星图已同步，请选择路径节点。'), true);
    else if (update.revision !== liveCursor) {
        if (pathAbort)
            clearEvidencePath(uiTextStarmap('查询期间索引已更新，请重新查询。'));
        else if (pathResult) {
            const ids = new Set(pathResult.nodes.map((n) => n.id)), keys = new Set(pathResult.steps.map((s) => edgeKey(s.edge)));
            const changed = !pathResult.found || (update.reset && pathResult.nodes.some((n) => !update.nodes.some((current) => current.id === n.id))) || (update.removedNodes || []).some((id) => ids.has(id)) || update.nodes.some((n) => ids.has(n.id) && liveWireNodes.get(n.id) !== JSON.stringify(n)) || (update.removedEdges || []).some((e) => keys.has(edgeKey(e))) || (update.reset && pathResult.steps.some((s) => !update.edges.some((e) => edgeKey(e) === edgeKey(s.edge))));
            if (changed)
                clearEvidencePath(uiTextStarmap('路径涉及的节点或关系已变化，请重新查询。'));
            else
                pathResult.revision = update.revision; // Every displayed node and edge is still present, unchanged.
        }
    }
    const differentWorkspace = !!graph.workspace && graph.workspace !== update.workspace;
    if (initial || differentWorkspace || !graph.workspace) {
        if (differentWorkspace) {
            filePreview.close();
            resetDocumentBatch();
            pendingRecoveredView = null;
            graphFade = null;
            $('search').value = '';
            $('question').value = '';
            $('answer').textContent = '';
            $('usage').textContent = '';
            $('ai-found').replaceChildren();
            for (const id of ['detail-name', 'detail-path', 'detail-region', 'detail-text', 'detail-source', 'neighbors'])
                $(id).textContent = '';
        }
        if (!initial)
            graphGeneration++;
        if (aiAbort && !aiAbort.signal.aborted && $('ask').disabled)
            $('answer').textContent = uiTextStarmap('工作区资料已更新，当前理解已中止；请重新探索。');
        aiExplorer.cancel();
        if (differentWorkspace)
            aiAbort = null;
        liveGhosts = [];
        liveAnimationUntil = 0;
        liveStableScenes.clear();
        liveReconcile = false;
        liveWireNodes = new Map(update.nodes.map((n) => [n.id, JSON.stringify(n)]));
        graph = { workspace: update.workspace, nodes: update.nodes, edges: update.edges, sources: Array.isArray(update.sources) ? update.sources : null, warnings: update.warnings || [], truncated: !!update.truncated, code: update.code };
        documentGeneration++;
        documentAbort?.abort();
        $('document-insight').hidden = true;
        selected = null;
        revealPanel($('detail'), false);
        if (differentWorkspace)
            settlePanels();
        region = '';
        layout();
        syncGraphChrome();
        search();
        const summary = updateSummary(update);
        if (summary)
            say(() => updateSummary(update));
        return;
    }
    const incoming = new Map(update.nodes.map((n) => [n.id, n])), removed = new Set(update.removedNodes || []), oldNodes = new Map(graph.nodes.map((n) => [n.id, n]));
    if (update.reset)
        for (const id of oldNodes.keys())
            if (!incoming.has(id))
                removed.add(id);
    const changed = [], added = [];
    let layoutChanged = removed.size > 0;
    for (const raw of update.nodes) {
        if (liveWireNodes.get(raw.id) === JSON.stringify(raw))
            continue;
        changed.push(raw);
        const old = oldNodes.get(raw.id);
        if (!old) {
            added.push(raw);
            layoutChanged = true;
        }
        else if (nodeLayoutFields.some((field) => old[field] !== raw[field]))
            layoutChanged = true;
    }
    const oldEdges = new Map(graph.edges.map((e) => [edgeKey(e), e])), nextEdges = update.reset ? new Map(update.edges.map((e) => [edgeKey(e), oldEdges.get(edgeKey(e)) || e])) : new Map(oldEdges);
    if (!update.reset) {
        for (const e of update.removedEdges || [])
            nextEdges.delete(edgeKey(e));
        for (const e of update.edges)
            nextEdges.set(edgeKey(e), oldEdges.get(edgeKey(e)) || e);
    }
    for (const [key, e] of nextEdges)
        if (removed.has(e.from) || removed.has(e.to))
            nextEdges.delete(key);
    const edgesChanged = oldEdges.size !== nextEdges.size || [...nextEdges.keys()].some((k) => !oldEdges.has(k));
    layoutChanged = layoutChanged || edgesChanged;
    // Additive catalogue progress must not cancel an already running document
    // search. Content/identity/removal changes still invalidate its snapshot.
    const sourceLost = Array.isArray(update.sources) && (graph.sources || []).some((old) => old.state !== 'disabled' && old.state !== 'unavailable' && !update.sources.some((s) => s.id === old.id && s.type === old.type && s.state !== 'disabled' && s.state !== 'unavailable'));
    const documentChanged = sourceLost || removed.size > 0 || changed.some((raw) => { const old = oldNodes.get(raw.id); return old && (['origin', 'root', 'source', 'path', 'size', 'modified'].some((field) => old[field] !== raw[field]) || typeof old.text === 'string' && old.text !== raw.text || !!old.contentHash && old.contentHash !== raw.contentHash || old.readState !== 'pending' && old.readState !== raw.readState); });
    if (documentChanged) {
        documentGeneration++;
        documentAbort?.abort();
    }
    if (Array.isArray(update.sources))
        graph.sources = update.sources;
    graph.warnings = update.warnings || [];
    graph.truncated = !!update.truncated;
    graph.code = update.code;
    syncGraphChrome();
    if (!changed.length && !removed.size && !edgesChanged) {
        say(() => updateSummary(update) || uiTextStarmap('已同步'));
        if (!cosmicScene?.members.length)
            redraw();
        return;
    }
    const now = performance.now(), motion = motionEnabled(), selectionID = selected?.id, selectionChanged = changed.some((n) => n.id === selectionID), citation = selected?.documentCitation;
    if (selectionChanged && incoming.get(selectionID)?.origin !== selected?.origin)
        filePreview.close();
    if (motion)
        for (const star of cosmicStars) {
            if (removed.has(star.n.id) && star.p.onScreen)
                liveGhosts.push({ cosmic: true, x: star.x, y: star.y, z: star.z, color: mapPalette.star, radius: 1.3, start: now });
        }
    if (liveGhosts.length > 512)
        liveGhosts = liveGhosts.slice(-512);
    for (const id of removed) {
        oldNodes.delete(id);
        liveWireNodes.delete(id);
    }
    for (const raw of changed) {
        let node = oldNodes.get(raw.id);
        if (!node) {
            node = {};
            oldNodes.set(raw.id, node);
        }
        for (const field of nodeFields)
            if (!(field in raw))
                delete node[field];
        Object.assign(node, raw);
        liveWireNodes.set(raw.id, JSON.stringify(raw));
    }
    if (motion)
        for (const [i, raw] of added.entries())
            oldNodes.get(raw.id).bornAt = now + Math.min(i, 20) * 32;
    graph.nodes = [...oldNodes.values()];
    graph.edges = [...nextEdges.values()];
    graphGeneration++;
    aiExplorer.updated();
    if (selectionID && !oldNodes.has(selectionID)) {
        filePreview.close();
        selected = null;
        $('insert').disabled = true;
        $('understand').disabled = true;
        revealPanel($('detail'), false);
    }
    else if (selectionID)
        selected = !selectionChanged && citation ? { ...oldNodes.get(selectionID), documentCitation: citation } : oldNodes.get(selectionID);
    if (layoutChanged)
        layout(true);
    else
        invalidateView();
    if (selected && citation && !selectionChanged)
        selected = { ...nodeByID.get(selectionID), documentCitation: citation };
    if (retrievalMode() === 'nodes')
        nodeResults(false);
    else {
        invalidateView();
        if (selectionChanged)
            $('document-note').textContent = uiTextStarmap('当前原文已更新；保留检索结果，重新探索可核对最新摘录。');
    }
    refreshView();
    ensureCosmicView();
    syncGraphChrome();
    if (selected) {
        $('detail-name').textContent = selected.name;
        $('detail-path').textContent = (selected.path || uiTextStarmap('会话 #') + selected.number) + (selected.line ? ' : ' + selected.line + '–' + selected.endLine : '');
        $('detail-region').textContent = selected.kind === 'symbol' ? 'CODE / ' + selected.language : selected.region === 'sessions' ? uiTextStarmap('CONVERSATION / 会话') : selected.region === 'workspace' ? uiTextStarmap('WORKSPACE / 工作区') : uiTextStarmap('REFERENCE / 引用');
        $('insert').disabled = selected.kind === 'directory';
        $('understand').disabled = selected.kind === 'directory';
        $('neighbors').textContent = uiTextStarmap("{0} 条连接", (edgeAdjacency.get(selected.id) || []).length);
        if (selectionChanged) {
            $('detail-text').textContent = nodeDetailText(selected);
            $('document-insight').hidden = true;
            delete selected.documentCitation;
        }
        renderCodeInsight(selected);
    }
    // A smaller update must not let a still-fading earlier batch enter the raster cache.
    liveAnimationUntil = motion ? Math.max(liveAnimationUntil, now + (added.length ? Math.min(added.length - 1, 20) * 32 + 680 : 380)) : 0;
    say(() => (updateSummary(update) || uiTextStarmap('已同步')) + (added.length ? ' · ' + added.length + uiTextStarmap(' 颗新星') : '') + (removed.size ? ' · ' + removed.size + uiTextStarmap(' 个节点移出') : '') + (changed.length > added.length ? ' · ' + (changed.length - added.length) + uiTextStarmap(' 个节点更新') : ''));
    redraw();
}
async function load() {
    clearEvidencePath(uiTextStarmap('正在同步星图，请同步完成后查询。'), true);
    if (loading || locked)
        return;
    stopLive(true);
    clearTimeout(cacheWriteTimer);
    cacheWriteTimer = 0;
    cacheIdentity = null;
    loading = true;
    stellarLogbook.connecting();
    let generation = ++graphGeneration;
    const mode = codeView, input = recoveryInput;
    loadAbort = new AbortController();
    syncCodeView();
    say(uiTextStarmap('正在连接本地星图…'));
    if (!recoveryAttempt)
        recoveryAttempt = { workspace: graph.workspace || '', input };
    try {
        const identity = await api('/identity?code=' + (mode ? '1' : '0'), { signal: loadAbort.signal });
        if (locked || generation !== graphGeneration || mode !== codeView)
            return;
        cacheIdentity = { workspace: identity.workspace, epoch: identity.epoch, policy: identity.policy, cacheScope: identity.cacheScope, mode, published: '' };
        const identityChanged = !!graph.workspace && graph.workspace !== identity.workspace;
        // Keep the first interaction boundary across failed startup requests too.
        if (recoveryScopeLoaded !== identity.workspace && recoveryAttempt.workspace !== identity.workspace)
            recoveryAttempt = { workspace: identity.workspace, input: recoveryAttempt.workspace ? input : recoveryAttempt.input };
        if (identityChanged) {
            applyLiveUpdate({ workspace: identity.workspace, revision: 'pending', reset: true, nodes: [], edges: [], sources: [], warnings: [] }, true);
            liveCursor = '';
        }
        const cached = await window.AideStarmapCache?.read(mode ? 'code' : 'knowledge', cacheIdentity).catch(() => null);
        if (locked || generation !== graphGeneration || mode !== codeView)
            return;
        if (cached?.graph && cached.revision) {
            applyLiveUpdate({ ...cached.graph, workspace: cached.workspace, revision: cached.revision, reset: true, removedNodes: [], removedEdges: [] }, graph.workspace !== cached.workspace);
            generation = graphGeneration;
            cacheIdentity.published = liveCursor = cached.revision;
            say(() => uiTextStarmap('已载入本地星图 · 正在同步最新变化…'));
        }
        const update = await api('/updates?background=1&code=' + (mode ? '1' : '0') + '&preview=1' + (liveCursor ? '&cursor=' + encodeURIComponent(liveCursor) : ''), { signal: loadAbort.signal });
        if (locked || generation !== graphGeneration || mode !== codeView)
            return;
        if (update.workspace !== identity.workspace || identity.cacheScope !== update.cacheScope) {
            dropSkyScope(update.workspace !== identity.workspace ? update.workspace : '');
            graphGeneration++;
            return; // Recheck identity before displaying new data.
        }
        const retained = keepPublishedSky(update);
        if (!retained) {
            if (cached?.revision === liveCursor) {
                applyLiveUpdate(update);
            }
            else {
                beginGraphTransition();
                applyLiveUpdate(update, graph.workspace !== update.workspace);
            }
        }
        generation = graphGeneration; // Own delta application must not invalidate this load.
        if (recoveryScopeLoaded !== update.workspace) {
            recoveryLoading = true;
            const saved = await window.AideContinuity?.readTab('knowledge:' + update.workspace, 'scene', 'starmap').catch(() => null);
            recoveryLoading = false;
            if (locked || generation !== graphGeneration || mode !== codeView)
                return;
            const changedWorkspace = identityChanged || !!graph.workspace && graph.workspace !== update.workspace;
            recoveryScopeLoaded = update.workspace;
            pendingRecoveredView = recoveryAttempt?.workspace === update.workspace && recoveryAttempt.input === recoveryInput ? (saved?.version === 1 ? saved : changedWorkspace ? defaultSkyView() : null) : null;
            if (changedWorkspace) {
                aiExplorer.cancel();
                aiAbort = null;
                $('answer').textContent = '';
                $('usage').textContent = '';
                $('question').value = '';
                $('ai-found').replaceChildren();
                resetDocumentBatch();
            }
            if (pendingRecoveredView?.version === 1 && !params.has('code') && typeof pendingRecoveredView.codeView === 'boolean' && pendingRecoveredView.codeView !== codeView) {
                codeView = pendingRecoveredView.codeView;
                graphGeneration++;
                return;
            }
        }
        if (pendingRecoveredView) {
            restoreSkyView(pendingRecoveredView);
            pendingRecoveredView = null;
        }
        if (retained) {
            liveFailures = 0;
            say(() => uiTextStarmap('正在建立最新索引 · 当前显示上次完整星图'));
            return;
        }
        acceptSkyRevision(update);
        const summary = updateSummary(update);
        if (summary)
            say(() => updateSummary(update));
    }
    catch (e) {
        if (!locked && e.name !== 'AbortError') {
            liveFailures++;
            stellarLogbook.interrupted();
            sayIndexFailure(e, !!liveCursor);
        }
    }
    finally {
        loading = false;
        syncCodeView();
        redraw();
        if (!locked && generation !== graphGeneration)
            load();
        else
            scheduleLive(progressiveDelay(graph));
    }
}
function syncMotion() {
    const enabled = motionEnabled();
    $('motion').textContent = enabled ? uiTextStarmap('动效 · 开') : uiTextStarmap('动效 · 关');
    $('motion').setAttribute('aria-pressed', String(enabled));
}
function respectMotion() {
    if (!motionEnabled()) {
        for (const n of graph.nodes)
            delete n.bornAt;
        liveGhosts = [];
        liveAnimationUntil = 0;
        if (cameraTween) {
            ({ yaw, pitch, zoom } = cameraTween.to);
            cameraTween = null;
        }
        if (wheelZoom) {
            zoom = wheelZoom.target;
            wheelZoom = null;
        }
        graphFade = null;
        cosmicFlight = null;
        settlePanels();
    }
    syncMotion();
    redraw();
}
$('motion').onclick = () => {
    if (motionReduced()) {
        say(uiTextStarmap('当前已减少动态效果，请在工作台外观或系统设置中调整。'));
        return;
    }
    animate = !animate;
    respectMotion();
};
syncMotion();
addEventListener('visibilitychange', () => {
    const now = performance.now();
    cancelAnimationFrame(frame);
    frame = 0;
    if (document.hidden) {
        persistSkyView();
        scheduleLive(2000);
        pausedAt = now;
        drag = null;
        settlePanels();
    }
    else {
        scheduleLive(0);
        if (pausedAt !== null) {
            if (cameraTween)
                cameraTween.start += now - Math.max(pausedAt, cameraTween.start);
            if (graphFade)
                graphFade.start += now - Math.max(pausedAt, graphFade.start);
            if (cosmicFlight)
                cosmicFlight.start += now - Math.max(pausedAt, cosmicFlight.start);
            const pause = now - pausedAt;
            cosmicGate += pause;
        }
        pausedAt = null;
        if (wheelZoom)
            wheelZoom.last = now;
        lastPaint = now;
        redraw();
    }
});
$('search-form').onsubmit = (e) => { e.preventDefault(); if (retrievalMode() === 'nodes')
    search();
else
    searchDocuments(); };
$('search').oninput = search;
$('close-detail').onclick = () => { beginGraphTransition(); selected = null; revealPanel($('detail'), false); redraw(); };
$('home').onclick = returnToSkyOverview;
canvas.onpointerdown = (e) => { if (locked || cosmicEnabled && cosmicFlight)
    return; interruptCamera(); interactionUntil = performance.now() + 220; drag = { x: e.clientX, y: e.clientY, startX: e.clientX, startY: e.clientY }; canvas.setPointerCapture(e.pointerId); };
canvas.onpointermove = (e) => { if (!drag) {
    if (cosmicEnabled && !cosmicFlight) {
        const gate = cosmicGatePick(e.clientX, e.clientY), r = gate ? null : cosmicPick(e.clientX, e.clientY), next = gate?.targetKey || r?.group.key || '';
        if (next !== cosmicHover) {
            cosmicHover = next;
            canvas.style.cursor = next ? 'pointer' : 'grab';
            redraw();
        }
    }
    return;
} yaw += (e.clientX - drag.x) / width * 2; if (cosmicEnabled)
    yaw = clamp(yaw, -2.5, 2.5); pitch = clamp(pitch + (e.clientY - drag.y) / height * 1.5, -1, 1); drag.x = e.clientX; drag.y = e.clientY; interactionUntil = performance.now() + 220; redraw(); };
canvas.onpointerup = (e) => { if (drag && Math.hypot(e.clientX - drag.startX, e.clientY - drag.startY) < 5) {
    if (cosmicEnabled) {
        const gate = cosmicGatePick(e.clientX, e.clientY);
        if (gate) {
            enterCosmic(gate.targetKey);
            say(uiTextStarmap('跃迁星门已连接至 ') + gate.targetLabel + ' · ' + gate.count + uiTextStarmap(' 条真实索引连线。'));
        }
        else {
            const star = cosmicStarPick(e.clientX, e.clientY);
            if (star) {
                if (star.local)
                    cosmicLocate(star.n);
                else
                    focusCosmicStar(star);
                select(star.n, false);
            }
            else {
                const r = cosmicPick(e.clientX, e.clientY);
                if (r && !r.group.nodeID) {
                    cosmicSelected = r.group.key;
                    cosmicFocusID = '';
                    cosmicAimX = cosmicAimY = 0;
                    syncCosmicNav();
                    say(uiTextStarmap('已选中 ') + r.group.label + uiTextStarmap('，双击或继续滚轮靠近，进入这个星域。'));
                    redraw();
                }
            }
        }
    }
    else {
        let nearest = null, distance = 20;
        for (const p of projection) {
            if (!p.onScreen)
                continue;
            const d = Math.hypot(p.x - e.clientX, p.y - e.clientY);
            if (d < distance) {
                nearest = p;
                distance = d;
            }
        }
        if (nearest)
            select(nearest.n, false);
    }
} drag = null; interactionUntil = performance.now() + 180; };
canvas.ondblclick = (e) => { if (!cosmicEnabled || cosmicFlight || locked)
    return; const star = cosmicStarPick(e.clientX, e.clientY); if (star) {
    if (star.local)
        cosmicLocate(star.n);
    else {
        focusCosmicStar(star);
        const path = cosmos.pathFor(star.n.id), index = path.findIndex((g) => g.key === cosmicKey), child = path[index + 1];
        if (child)
            enterCosmic(child.key, true, true);
    }
    select(star.n, false);
    return;
} const r = cosmicPick(e.clientX, e.clientY); if (r && !r.group.nodeID)
    enterCosmic(r.group.key);
else if (cosmicScene?.group.parent)
    enterCosmic(cosmicScene.group.parent.key); };
canvas.onpointerleave = () => { cosmicHover = ''; canvas.style.cursor = 'grab'; };
canvas.onpointercancel = () => { drag = null; };
canvas.addEventListener('wheel', (e) => {
    e.preventDefault();
    if (locked)
        return;
    const now = performance.now();
    updateCamera(now);
    if (cameraTween) {
        cameraTween = null;
    }
    const units = e.deltaMode === 1 ? 16 : e.deltaMode === 2 ? height : 1, delta = clamp(e.deltaY * units, -240, 240), base = wheelZoom?.target ?? zoom, target = clamp(base * Math.exp(-delta * .001), .5, 2.8);
    interactionUntil = now + 250;
    if (cosmicEnabled && cosmicScene) {
        if (now - cosmicWheelLast > 260 || Math.sign(cosmicWheel) !== Math.sign(delta))
            cosmicWheel = 0;
        cosmicWheel += delta;
        cosmicWheelLast = now;
        if (now > cosmicGate && delta < 0 && target >= 2.15 && cosmicWheel < -65 && cosmicScene.children.length) {
            const child = cosmicStars.find((star) => star.n.id === cosmicFocusID)?.owner.group || cosmicStarPick(e.clientX, e.clientY)?.owner.group || cosmicPick(e.clientX, e.clientY)?.group || cosmicPreferred();
            if (child && child.depth > cosmicScene.depth) {
                enterCosmic(child.key, true, !!cosmicFocusID);
                if (child.nodeID) {
                    const n = nodeByID.get(child.nodeID);
                    if (n)
                        select(n, false);
                }
                return;
            }
        }
        if (now > cosmicGate && delta > 0 && target <= .64 && cosmicWheel > 65 && cosmicScene.group.parent) {
            enterCosmic(cosmicScene.group.parent.key, true, !!cosmicFocusID);
            return;
        }
    }
    if (!motionEnabled()) {
        zoom = target;
        wheelZoom = null;
    }
    else {
        wheelZoom = { target, last: now };
    }
    redraw();
}, { passive: false });
$('ai-toggle').onclick = () => { const shown = $('ai-toggle').getAttribute('aria-expanded') !== 'true'; revealPanel($('ai-body'), shown); $('ai-toggle').setAttribute('aria-expanded', String(shown)); };
$('understand').onclick = () => { openAI(); $('question').value = selected?.documentCitation ? uiTextStarmap('请依据原文关键词 ') + $('search').value + uiTextStarmap(' 解释这份文档的相关内容，引用片段编号及定位，并列出缺口。') : codeView ? uiTextStarmap('请依据源码和行号解释此节点的代码层级、输入输出、分支、副作用、调用链与未解析调用。区分声明证据和调用候选，不假定已经运行。') : uiTextStarmap('请解释这个节点的内容、相关文件与证据缺口。'); $('question').focus(); askAI(false); };
const filePreview = window.AideStarmapPreview.create({ origin: location.origin, workspace: () => graph.workspace, locked: () => locked, openWindow: (href) => window.open(href, '_blank'), note: (message) => say(message), key: crypto.randomUUID() });
function openNodePreview(n) { const match = nodeOutlineMatch(n, searchQuery.split(/\s+/).filter(Boolean)); const href = pathSourceLink(selected?.id === n?.id && selected.documentCitation ? selected : n, match?.line); if (href)
    filePreview.open(href); }
document.addEventListener('click', (event) => {
    const link = event.target.closest?.('a[data-file-preview]');
    if (!link || event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey)
        return;
    event.preventDefault();
    filePreview.open(link.href);
});
const aiExplorer = window.AideStarmapAssist.create({
    busy(value) { $('ask').disabled = value; $('find-ai').disabled = value; $('ai-stop').hidden = !value; $('answer').setAttribute('aria-busy', String(value)); },
    scope(value) { $('ai-scope').textContent = value; }
});
$('ai-stop').onclick = () => { if (aiExplorer.cancel())
    $('answer').textContent = uiTextStarmap('已停止本次探索，可以修改问题后重试。'); };
async function askAI(find = false) {
    if (locked)
        return;
    let spec;
    try {
        spec = window.AideStarmapAssist.selection({ find, docs: retrievalMode() !== 'nodes', selected, results, question: $('question').value, search: $('search').value });
    }
    catch (e) {
        $('answer').textContent = e.message;
        $('question').focus();
        return;
    }
    const workspace = graph.workspace, mode = codeView, source = region, retrieval = retrievalMode();
    const job = aiExplorer.start(spec.label);
    aiAbort = job.controller;
    const current = () => !locked && aiExplorer.current(job) && workspace === graph.workspace && mode === codeView && source === region && retrieval === retrievalMode();
    const timeout = setTimeout(() => { if (current()) {
        aiExplorer.cancel();
        $('answer').textContent = uiTextStarmap('探索超时，请缩小资料范围或稍后重试。');
    } }, 55000);
    job.controller.signal.addEventListener('abort', () => clearTimeout(timeout), { once: true });
    $('answer').textContent = uiTextStarmap('正在读取资料并生成回答…');
    $('usage').textContent = '';
    $('ai-found').replaceChildren();
    try {
        const d = await api('/assist', { method: 'POST', signal: job.controller.signal, body: JSON.stringify({ query: spec.query, ids: spec.ids, workspace, code: mode, retrievalMode: retrieval !== 'nodes' ? 'rag' : 'nodes', region: source }) });
        if (!current())
            return;
        const references = d.retrieval ? (d.retrieval.hits || []).map((hit) => ({ id: hit.id, name: hit.file.name, node: hit.file, hit })) : (d.references || []).map((n) => ({ ...n, node: n }));
        window.AideStarmapAssist.render($('answer'), d.answer, references, (ref) => {
            if (locked || workspace !== graph.workspace || mode !== codeView || source !== region || retrieval !== retrievalMode())
                return;
            const node = nodeByID.get(ref.node.id);
            if (!node || node.origin !== ref.node.origin) {
                say(uiTextStarmap('来源已移出当前索引，请重新探索。'));
                return;
            }
            if (ref.hit)
                selectDocument(ref.hit);
            else
                select(node);
            openNodePreview(ref.hit ? { ...node, format: ref.hit.file.format || node.format } : node);
        });
        if (d.retrieval) {
            renderDocumentResults(d.retrieval, 'ai-found');
            $('warnings').textContent = (d.retrieval.warnings || []).join('\n');
        }
        const u = d.usage || {};
        $('usage').textContent = [d.model, u.total != null ? uiTextStarmap('用量 ') + u.total + ' tokens' + (u.estimated ? uiTextStarmap('（估算）') : '') : ''].filter(Boolean).join(' · ');
        for (const n of d.retrieval ? [] : (d.references || [])) {
            const b = document.createElement('button');
            b.type = 'button';
            b.className = 'result';
            const code = document.createElement('code'), label = document.createElement('span');
            code.textContent = n.id;
            label.textContent = n.name;
            appendSourceLabel(label, n);
            b.append(code, label);
            b.onclick = () => { const node = nodeByID.get(n.id); if (node && node.origin === n.origin) {
                select(node);
                openNodePreview(node);
            }
            else
                say(uiTextStarmap('来源已移出当前索引，请重新探索。')); };
            $('ai-found').append(b);
        }
    }
    catch (e) {
        if (current() && e.name !== 'AbortError')
            $('answer').textContent = e.message;
    }
    finally {
        clearTimeout(timeout);
        aiExplorer.finish(job);
        if (aiAbort === job.controller)
            aiAbort = null;
    }
}
$('question').addEventListener('keydown', (e) => { if ((e.ctrlKey || e.metaKey) && e.key === 'Enter' && !$('ask').disabled) {
    e.preventDefault();
    askAI(false);
} });
$('ask').onclick = () => askAI(false);
$('find-ai').onclick = () => askAI(true);
let insertionSessions = [];
function requestInsertionSessions() { if (channel && !locked)
    channel.postMessage({ type: 'sessions' }); }
$('insert-session').addEventListener('focus', requestInsertionSessions);
$('insert').onclick = () => {
    if (locked || !selected)
        return;
    if (!channel) {
        say(uiTextStarmap('请从工作台的星图按钮打开，以连接会话。'));
        return;
    }
    const value = $('insert-session').value.trim();
    const target = value ? insertionSessions.find((s) => s.id === value || String(s.number) === value.replace(/^#/, '') || ('#' + s.number + ' · ' + s.title) === value) : null;
    if (value && !target) {
        say(uiTextStarmap('未找到目标会话，请选择列表中的会话或输入完整 ID／#编号。'));
        requestInsertionSessions();
        return;
    }
    channel.postMessage({ type: 'insert', session: target?.id || '', id: selected.id, workspace: graph.workspace, origin: selected.origin || '', document: selected.documentCitation || null });
    say(uiTextStarmap('正在插入目标会话草稿…'));
};
if (channel) {
    channel.onmessage = (e) => {
        if (e.data?.type === 'ack')
            say(e.data.message);
        if (e.data?.type === 'sessions') {
            if (locked)
                return;
            if (e.data.error) {
                say(e.data.error);
                return;
            }
            insertionSessions = Array.isArray(e.data.sessions) ? e.data.sessions : [];
            $('insert-sessions').replaceChildren(...insertionSessions.map((s) => { const option = document.createElement('option'); option.value = s.id; option.label = '#' + s.number + ' · ' + s.title; return option; }));
            const original = insertionSessions.find((s) => s.id === e.data.originalSession);
            $('insert-target-note').textContent = (original ? uiTextStarmap('默认原会话 #') + original.number + '；' : '') + uiTextStarmap('支持完整 ID 或 #编号，仅插入草稿。');
        }
    };
}
addEventListener('resize', redraw);
addEventListener('pagehide', () => { persistSkyView(); pageLeaving = true; filePreview.close(); aiExplorer.cancel(); stopLive(); cancelAnimationFrame(frame); frame = 0; settlePanels(); channel?.close(); });
let locked = true, lockStateKnown = false;
addEventListener('pageshow', () => { pageLeaving = false; scheduleLive(0); redraw(); });
function setLocked(value) {
    // Presence heartbeats may repeat the same effective state. Only a transition
    // should clear or reload the graph; the first notification still initializes it.
    if (lockStateKnown && locked === value)
        return;
    if (value && !locked)
        persistSkyView();
    lockStateKnown = true;
    locked = value;
    if (value)
        AideContinuity.abortPendingWrites?.();
    if (value)
        filePreview.close();
    knowledgeTimeline.lock(value);
    if (value)
        stellarLogbook.lock();
    if (value) {
        clearEvidencePath(uiTextStarmap('星图已锁定。'), true);
        say(() => uiTextStarmap('星图已锁定。'));
    }
    if (value) {
        clearTimeout(recoveryTimer);
        clearTimeout(cacheWriteTimer);
        cacheWriteTimer = 0;
        cacheIdentity = null;
        recoveryScopeLoaded = '';
        pendingRecoveredView = null;
        recoveryAttempt = null;
        recoveryInput++;
    }
    if (value) {
        insertionSessions = [];
        $('insert-sessions').replaceChildren();
    }
    else
        requestInsertionSessions();
    if (value) {
        logbook.open = false;
        stopLive(true);
        liveWireNodes.clear();
        liveStableScenes.clear();
        liveGhosts = [];
        liveAnimationUntil = 0;
        drag = null;
        settlePanels();
        cameraTween = null;
        wheelZoom = null;
        graphFade = null;
    }
    document.body.classList.toggle('map-locked', value);
    if (value) {
        resetDocumentBatch();
        documentGeneration++;
        documentAbort?.abort();
        $('document-insight').hidden = true;
        graphGeneration++;
        loadAbort?.abort();
        aiExplorer.cancel();
        graph = { nodes: [], edges: [], sources: [], warnings: [] };
        sourceCatalog = [];
        sourceByRegion.clear();
        $('regions').replaceChildren();
        $('source-catalog').replaceChildren();
        $('source-catalog-section').hidden = true;
        $('detail-source').textContent = '';
        $('warnings').textContent = '';
        $('code-summary').textContent = '';
        $('code-insight').hidden = true;
        projection = [];
        clusters = [];
        renderNodes = [];
        renderEdges = [];
        edgeBatches = [];
        structure = null;
        layerState = null;
        cosmos = null;
        cosmicScene = null;
        cosmicKey = '';
        cosmicRecords = [];
        cosmicLinks = [];
        cosmicStars = [];
        cosmicStarEdges = [];
        cosmicScopeKey = '';
        cosmicSelected = '';
        cosmicHover = '';
        cosmicFlight = null;
        cosmicSceneCache.clear();
        cosmicDustFrameCache = null;
        cosmicTextureCache.clear();
        syncCosmicNav();
        nodeByID.clear();
        edgeAdjacency.clear();
        resultIDs.clear();
        searchQuery = '';
        invalidateView();
        $('ai-found').replaceChildren();
        $('detail').hidden = true;
        $('results').replaceChildren();
        $('answer').textContent = '';
        $('usage').textContent = '';
    }
    else
        load();
    redraw();
}
if (backdropMode) {
    // The workbench owns the lock and destroys the frame when it locks. The
    // existing authenticated index endpoint is still the authority on reads.
    locked = false;
    window.AideStarMapBackdrop = syncBackdrop;
    addEventListener('pagehide', () => { backdropEpoch++; backdropInput = undefined; backdropJobs = []; clearTimeout(backdropRetry); backdropRead?.abort(); });
    addEventListener('visibilitychange', () => {
        if (!document.hidden && !backdropRead && backdropInput && !backdropRoute) {
            backdropBusy = false;
            if (backdropJobs.length)
                startBackdropJob();
            else
                loadBackdropGraph();
        }
    });
}
else if (window.LockCluster) {
    LockCluster.on('effective', setLocked);
    LockCluster.onReady().then(() => setLocked(LockCluster.effectiveLocked()));
}
else
    setLocked(false);
for (const event of ['pointerdown', 'pointermove', 'keydown', 'wheel'])
    addEventListener(event, () => { if (!locked)
        window.LockCluster?.noteActivity(); }, { passive: true });
redraw();
addEventListener('aide:motion', respectMotion);
motionMedia.addEventListener('change', respectMotion);
// Repaint owned map chrome after a same-origin language preference change; no model request or page reload.
window.addEventListener('aide:language', () => {
    sourceCatalog = currentSources();
    sourceByRegion = new Map(sourceCatalog.map((source) => [source.region, source]));
    syncMotion();
    syncCodeView();
    syncGraphChrome();
    syncCosmicNav();
    if (localizedIndexStatus)
        $('status').textContent = localizedIndexStatus();
    if (selected)
        select(selected, false);
    if (retrievalMode() === 'nodes')
        nodeResults(false);
    updateLayerLabels();
    redraw();
});
window.aideUI?.subscribe(syncMapPalette);
matchMedia('(forced-colors: active)').addEventListener('change', syncMapPalette);
$('retrieval-mode').onchange = () => { beginGraphTransition(); documentGeneration++; documentAbort?.abort(); aiExplorer.cancel(); $('ai-found').replaceChildren(); $('answer').textContent = ''; $('usage').textContent = ''; selected = null; revealPanel($('detail'), false); search(); };
function selectDocument(hit) {
    select(hit.file);
    selected = { ...selected, ...hit.file, origin: hit.file.origin || '', documentCitation: { locator: hit.locator, offset: hit.offset, hash: hit.hash, origin: hit.file.origin || '' } };
    if (Number.isSafeInteger(hit.line) && hit.line > 0) {
        selected.line = hit.line;
        selected.endLine = hit.line;
        selected.contentHash = hit.hash;
    }
    syncNodeSourceChrome();
    $('detail-text').textContent = hit.text;
    $('document-insight').hidden = false;
    $('document-locator').textContent = hit.id + ' · ' + hit.locator + uiTextStarmap(' · 段内字符偏移 ') + hit.offset;
    $('document-hash').textContent = 'SHA-256 ' + hit.hash;
    $('document-open').href = pathSourceLink(selected);
}
function renderDocumentResults(data, id = 'results') { const box = $(id); box.replaceChildren(); for (const hit of data.hits || []) {
    const b = document.createElement('button');
    b.type = 'button';
    b.className = 'result document-result';
    const title = document.createElement('span');
    title.textContent = hit.file.name + ' · ' + hit.locator;
    appendSourceLabel(title, hit.file);
    const snippet = document.createElement('small');
    snippet.textContent = hit.text.slice(0, 220);
    title.append(snippet);
    const code = document.createElement('code');
    code.textContent = hit.file.id;
    b.append(code, title);
    b.onclick = () => { selectDocument(hit); if (id === 'ai-found')
        openNodePreview(hit.file); };
    box.append(b);
} if (!(data.hits || []).length) {
    const p = document.createElement('p');
    p.textContent = uiTextStarmap('未检索到匹配原文；请检查关键词、来源范围与提取诊断。');
    box.append(p);
} }
async function searchDocuments(continuing = false) {
    if (locked || loading)
        return;
    const mode = retrievalMode(), query = $('search').value, workspace = graph.workspace;
    const key = JSON.stringify({ query, mode, workspace, region });
    const previous = continuing && documentBatch?.key === key ? documentBatch : null;
    if (continuing && !previous?.cursor)
        return;
    const gen = ++documentGeneration;
    documentAbort?.abort();
    documentAbort = new AbortController();
    $('document-next').disabled = true;
    if (!previous)
        resetDocumentBatch();
    say(uiTextStarmap('正在提取与检索文档正文…'));
    try {
        const d = await api('/documents/search', { method: 'POST', signal: documentAbort.signal, body: JSON.stringify({ query, mode, workspace, region, cursor: previous?.cursor || '' }) });
        if (locked || gen !== documentGeneration || workspace !== graph.workspace)
            return;
        const hits = [...(previous?.hits || []), ...d.hits], seen = new Set();
        documentBatch = { key, cursor: d.nextCursor || '', hits: hits.filter((h) => !seen.has(h.id) && seen.add(h.id)) };
        renderDocumentResults({ hits: documentBatch.hits });
        $('document-progress').hidden = false;
        $('document-coverage').textContent = globalThis.aideI18n?.t(uiTextStarmap('已检查 {0} / {1} 份已索引文档{2}{3}'), d.scanned, d.total, d.matchOffset ? globalThis.aideI18n.t(uiTextStarmap(' · 已返回 {0} 条命中'), d.matchOffset) : '', d.nextCursor ? globalThis.aideI18n.t(uiTextStarmap(' · 可继续检索')) : globalThis.aideI18n.t(uiTextStarmap(' · 当前范围检查完毕'))) || uiTextStarmap("已检查 {0} / {1} 份已索引文档{2}{3}", d.scanned, d.total, d.matchOffset ? uiTextStarmap(" · 已返回 {0} 条命中", d.matchOffset) : '', d.nextCursor ? uiTextStarmap(' · 可继续检索') : uiTextStarmap(' · 当前范围检查完毕'));
        $('document-next').hidden = !d.nextCursor;
        $('warnings').textContent = [...d.warnings, ...(d.truncated ? [uiTextStarmap('索引／提取／结果达到限制，不能据此声称全文无匹配。')] : [])].join('\n');
        say(uiTextStarmap("{0} 份文档 · {1} 个片段 · 累计 {2} 条结果 · {3}", d.files, d.chunks, documentBatch.hits.length, mode === 'original' ? uiTextStarmap('逐字原文') : d.engine?.startsWith('weighted-rrf') ? uiTextStarmap('关键词 + 向量 RAG') : uiTextStarmap('本地关键词 RAG')));
    }
    catch (e) {
        if (!locked && gen === documentGeneration && e.name !== 'AbortError') {
            resetDocumentBatch();
            say(e.message);
        }
    }
    finally {
        if (gen === documentGeneration)
            $('document-next').disabled = false;
    }
}
$('document-next').onclick = () => searchDocuments(true);
function uiTextStarmap(key, ...values) { return globalThis.window?.aideI18n?.t(key, ...values) ?? String(key).replace(/\{(\d+)\}/g, (match, index) => index < values.length ? String(values[index]) : match); }
