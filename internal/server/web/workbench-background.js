"use strict";
/* Optional decoration. StarLink reuses the same-origin, authenticated index; no model requests. */
'use strict';
(function () {
    const root = document.documentElement;
    const layer = document.createElement('div');
    layer.className = 'workbench-background';
    layer.setAttribute('aria-hidden', 'true');
    layer.inert = true;
    document.body.prepend(layer);
    const reduced = window.matchMedia?.('(prefers-reduced-motion: reduce)');
    const forcedColors = window.matchMedia?.('(forced-colors: active)');
    const accepted = new Set(['video/mp4', 'video/webm', 'image/gif', 'image/png', 'image/jpeg', 'image/webp']);
    let mode = '', generation = 0, media = null, url = '', record = null, message = '', saving = false;
    const panels = new Set();
    const WORK_INTERVAL = 20 * 60_000;
    const SNOOZE_INTERVAL = 5 * 60_000;
    const REST_INTERVAL = 20_000;
    let starFrame, starWorkspace = '', starSignature = '', starWarmWorkspace = '';
    let starResize, starResizeTimer;
    let database;
    let pageActive = true, eyeTimer, activeSince = null, workRemaining = WORK_INTERVAL, restEnds = 0;
    let notice, noticeStatus, noticeAction, noticeSnooze, previousFocus;
    function db() {
        if (!database)
            database = new Promise((resolve, reject) => {
                if (!window.indexedDB)
                    return reject(new Error(uiTextWorkbenchBackground('本地背景存储不可用')));
                const request = indexedDB.open('aide.workbench-background', 1);
                request.onupgradeneeded = () => request.result.createObjectStore('assets');
                request.onsuccess = () => { request.result.onversionchange = () => { request.result.close(); database = null; }; resolve(request.result); };
                request.onerror = () => reject(request.error);
                request.onblocked = () => reject(new Error(uiTextWorkbenchBackground('本地背景存储不可用')));
            }).catch((error) => { database = null; throw error; });
        return database;
    }
    async function stored(operation, value) {
        const connection = await db();
        return new Promise((resolve, reject) => {
            const transaction = connection.transaction('assets', operation === 'get' ? 'readonly' : 'readwrite');
            const store = transaction.objectStore('assets');
            const request = operation === 'get' ? store.get('current') : operation === 'put' ? store.put(value, 'current') : store.delete('current');
            transaction.oncomplete = () => resolve(request.result);
            transaction.onerror = transaction.onabort = () => reject(transaction.error || new Error(uiTextWorkbenchBackground('本地背景存储不可用')));
        });
    }
    function pageAvailable() {
        return pageActive && !document.hidden &&
            !document.querySelector('#login-dialog[open],#lock-screen:not([hidden])');
    }
    // lean 构建不嵌入星图页：后台星链（iframe 指向 /starmap.html?backdrop=1）不再挂载，
    // 否则用户只会看到一张 404 说明页当背景。默认构建读不到该旗标，行为不变。
    function starMapUnavailable() {
        try {
            if (typeof assetMissing === 'function' && assetMissing('starmap'))
                return true;
        }
        catch (e) { /* app-core.js 尚未执行时忽略 */ }
        try {
            const meta = document.querySelector('meta[name="aide-build-features"]');
            return !!(meta && String(meta.getAttribute('content') || '').split(',').includes('starmap'));
        }
        catch (e) {
            return false;
        }
    }
    // PNG and WebP carry both still images and animation. Skip chunk payloads when
    // reading PNG metadata so a large color profile does not require decoding it.
    async function animatedImage(type, blob) {
        if (type !== 'image/png' && type !== 'image/webp')
            return type === 'image/gif';
        if (!blob?.slice)
            return true;
        if (type === 'image/webp') {
            const header = new Uint8Array(await blob.slice(0, 21).arrayBuffer());
            return String.fromCharCode(...header.subarray(12, 16)) === 'VP8X' && (header[20] & 2) !== 0;
        }
        let offset = 8;
        // Unusual metadata layouts fall back to the pausable path.
        for (let reads = 0; reads < 32 && offset + 8 <= blob.size; reads++) {
            const bytes = await blob.slice(offset, offset + 1024).arrayBuffer();
            const chunks = new DataView(bytes);
            let cursor = 0;
            while (cursor + 8 <= chunks.byteLength) {
                const tag = chunks.getUint32(cursor + 4);
                if (tag === 0x6163544c)
                    return true; // acTL precedes the first image data chunk.
                if (tag === 0x49444154 || tag === 0x49454e44)
                    return false; // IDAT or IEND.
                cursor += chunks.getUint32(cursor) + 12;
            }
            offset += cursor;
        }
        return true;
    }
    function startEyeRest() {
        if (mode !== 'eye-comfort' || !pageAvailable() || restEnds)
            return;
        activeSince = null;
        workRemaining = WORK_INTERVAL;
        restEnds = performance.now() + REST_INTERVAL;
        lifecycle();
    }
    function showEyeNotice(resting) {
        if (!notice) {
            notice = document.createElement('aside');
            notice.className = 'eye-rest-notice';
            noticeStatus = document.createElement('p');
            noticeStatus.setAttribute('role', 'status');
            noticeAction = document.createElement('button');
            noticeAction.type = 'button';
            noticeAction.className = 'primary';
            noticeAction.onclick = () => {
                if (!restEnds) {
                    startEyeRest();
                    return;
                }
                restEnds = 0;
                lifecycle();
            };
            noticeSnooze = document.createElement('button');
            noticeSnooze.type = 'button';
            noticeSnooze.className = 'quiet';
            noticeSnooze.onclick = () => {
                workRemaining = SNOOZE_INTERVAL;
                lifecycle();
            };
            const actions = document.createElement('div');
            actions.className = 'eye-rest-actions';
            actions.append(noticeAction, noticeSnooze);
            notice.append(noticeStatus, actions);
            notice.addEventListener('focusin', (event) => {
                if (!notice.contains(event.relatedTarget))
                    previousFocus = event.relatedTarget;
            });
            document.body.append(notice);
        }
        notice.hidden = false;
        const text = uiTextWorkbenchBackground(resting
            ? '休息 20 秒。放松视线，看向约 6 米外。'
            : '到远眺休息时间了。眨眨眼，看向屏幕外的远处。');
        if (noticeStatus.textContent !== text)
            noticeStatus.textContent = text;
        noticeAction.textContent = uiTextWorkbenchBackground(resting ? '结束休息' : '休息 20 秒');
        noticeSnooze.textContent = uiTextWorkbenchBackground('5 分钟后提醒');
        noticeSnooze.hidden = resting;
    }
    function hideEyeNotice() {
        if (!notice || notice.hidden)
            return;
        const hadFocus = notice.contains(document.activeElement);
        notice.hidden = true;
        if (hadFocus && pageAvailable() && previousFocus?.isConnected)
            previousFocus.focus({ preventScroll: true });
        previousFocus = null;
    }
    function syncEyeRest(visible) {
        clearTimeout(eyeTimer);
        const now = performance.now();
        if (activeSince !== null) {
            workRemaining = Math.max(0, workRemaining - (now - activeSince));
            activeSince = null;
        }
        if (mode !== 'eye-comfort') {
            workRemaining = WORK_INTERVAL;
            restEnds = 0;
            hideEyeNotice();
            return false;
        }
        if (restEnds <= now)
            restEnds = 0;
        const remind = window.aideUI?.get('eyeRestReminder') !== false;
        if (!remind)
            workRemaining = WORK_INTERVAL;
        if (!visible) {
            hideEyeNotice();
            return !!restEnds;
        }
        if (restEnds || (remind && workRemaining === 0)) {
            showEyeNotice(!!restEnds);
            if (restEnds)
                eyeTimer = setTimeout(lifecycle, Math.ceil(restEnds - now));
        }
        else {
            hideEyeNotice();
            if (remind) {
                activeSince = now;
                eyeTimer = setTimeout(lifecycle, Math.ceil(workRemaining));
            }
        }
        return !!restEnds;
    }
    let journeyScope = '';
    const journeyCache = new Map();
    function parseStage(workspace, tool, result) {
        let data;
        try {
            data = JSON.parse(result);
            if (typeof data === 'string')
                data = JSON.parse(data);
        }
        catch (_) {
            return null;
        }
        const validID = (id) => typeof id === 'string' && /^[A-Za-z0-9_-]{1,128}$/.test(id);
        const count = (v) => Number.isSafeInteger(v) && v >= 0 ? v : 0;
        if (data?.workspace !== workspace || !validID(data.revision) || typeof data.codeMode !== 'boolean')
            return null;
        const code = data.codeMode;
        if (tool === 'starlink_node')
            return validID(data.node?.id) ? { code, nodes: [data.node.id], edges: [] } : null;
        if (tool === 'starlink_search') {
            if (!Array.isArray(data.results) || !data.results.length)
                return null;
            const returned = new Set(data.results.map((item) => item?.node?.id).filter(validID));
            const hits = Array.isArray(data.trace?.hits) ? data.trace.hits : [...returned];
            // A trace can only reorder actually returned matches. No field text, query,
            // excerpt, unmatched node names or model-supplied labels enter the iframe.
            const nodes = [...new Set(hits.filter((id) => validID(id) && returned.has(id)))];
            if (!nodes.length)
                return null;
            const lines = Object.create(null);
            for (const hit of data.results) {
                const id = hit?.node?.id, line = count(hit?.match?.line || hit?.node?.line);
                if (line && returned.has(id))
                    lines[id] = line;
            }
            return { code, nodes, edges: [], search: { examined: count(data.trace?.examined), regions: Array.isArray(data.trace?.regions) ? data.trace.regions.length : 0, total: count(data.totalMatches) || nodes.length, offset: count(data.page?.offset), ...(data.trace?.cached === true ? { cached: true } : {}), ...(Object.keys(lines).length ? { lines } : {}) } };
        }
        if (data.found !== true || data.page?.offset > 0 || !Array.isArray(data.nodes) || !data.nodes.length)
            return null;
        if (data.page?.nextOffset != null) {
            const p = data.playback;
            if (!validID(p?.from) || !validID(p?.to) || p.from !== data.nodes[0]?.id ||
                !Number.isSafeInteger(p.hops) || p.hops < data.nodes.length || p.hops !== data.page.total ||
                typeof p.undirected !== 'boolean' || typeof p.includeStructure !== 'boolean')
                return null;
            return { code, nodes: [], edges: [], resolve: { revision: data.revision, from: p.from, to: p.to, hops: p.hops, undirected: p.undirected, includeStructure: p.includeStructure } };
        }
        if (!Array.isArray(data.steps) || data.steps.length !== data.nodes.length - 1)
            return null;
        const nodes = data.nodes.map((node) => node?.id);
        if (!nodes.every(validID) || new Set(nodes).size !== nodes.length)
            return null;
        const edges = [];
        for (let j = 0; j < data.steps.length; j++) {
            const step = data.steps[j], edge = step?.edge;
            const from = nodes[j], to = nodes[j + 1];
            if (!edge || typeof edge.kind !== 'string' || !/^[a-z_]{1,48}$/.test(edge.kind) ||
                typeof step.reversed !== 'boolean' || edge.from !== (step.reversed ? to : from) ||
                edge.to !== (step.reversed ? from : to))
                return null;
            edges.push({ from: edge.from, to: edge.to, kind: edge.kind });
        }
        return { code, nodes, edges };
    }
    function recordedJourney(workspace, scope, uses) {
        const key = JSON.stringify([workspace, scope]);
        if (key !== journeyScope) {
            journeyScope = key;
            journeyCache.clear();
        }
        const output = [];
        for (const use of uses) {
            if (use?.tool !== 'starlink_search' && use?.tool !== 'starlink_path' && use?.tool !== 'starlink_node')
                continue;
            if (typeof use.result !== 'string' || use.result.length > 256 * 1024)
                continue;
            const receipt = use.tool + '\0' + use.result;
            if (!journeyCache.has(receipt))
                journeyCache.set(receipt, parseStage(workspace, use.tool, use.result));
            const stage = journeyCache.get(receipt);
            if (stage)
                output.push(stage);
        }
        return output;
    }
    function removeStarFrame() {
        starResize?.disconnect();
        starResize = undefined;
        clearTimeout(starResizeTimer);
        starFrame?.remove();
        starFrame = undefined;
        starWorkspace = '';
        starSignature = '';
        journeyScope = '';
        journeyCache.clear();
    }
    function syncStarlink() {
        if (mode !== 'starlink')
            return;
        const latest = window.aideStarlinkBackgroundSnapshot?.();
        const signedIn = !document.querySelector('#login-dialog[open],#lock-screen:not([hidden])');
        if (pageActive && signedIn && latest?.workspace && starWarmWorkspace !== latest.workspace && latest.warm) {
            // Start the finite Go job even when the first background frame cannot
            // mount (e.g. another desktop tab is selected).
            starWarmWorkspace = latest.workspace;
            void latest.warm().catch(() => { }); // Startup retries and errors never block the workbench.
        }
        if (!pageAvailable() || forcedColors?.matches || !latest?.workspace || starMapUnavailable()) {
            removeStarFrame();
            return;
        }
        if (!starFrame || starWorkspace !== latest.workspace) {
            removeStarFrame();
            const next = document.createElement('iframe');
            next.className = 'workbench-starlink-map';
            next.title = 'StarLink';
            next.tabIndex = -1;
            next.inert = true;
            next.referrerPolicy = 'no-referrer';
            next.addEventListener('load', () => {
                if (starFrame !== next)
                    return;
                // A reload retains the iframe element but replaces the receiver and its
                // graph. A matching signature from the old document is not delivery.
                starSignature = '';
                syncStarlink();
            });
            next.src = '/starmap.html?backdrop=1';
            starFrame = next;
            starWorkspace = latest.workspace;
            layer.append(next);
            const main = document.querySelector('body > main');
            if (main) {
                const fit = () => {
                    if (starFrame !== next)
                        return;
                    const box = main.getBoundingClientRect();
                    next.style.left = Math.max(0, box.left) + 'px';
                    next.style.width = box.width + 'px';
                };
                fit();
                if (typeof ResizeObserver === 'function') {
                    starResize = new ResizeObserver(() => {
                        clearTimeout(starResizeTimer);
                        starResizeTimer = setTimeout(fit, 90);
                    });
                    starResize.observe(main);
                }
            }
        }
        let child;
        try {
            child = starFrame.contentWindow?.AideStarMapBackdrop;
        }
        catch (_) {
            return;
        }
        if (typeof child !== 'function')
            return;
        const motion = !root.hasAttribute('data-background-paused');
        const journey = motion && latest.scope ? recordedJourney(latest.workspace, latest.scope, latest.uses) : [];
        const route = journey.at(-1) ?? null;
        const input = { workspace: latest.workspace, scope: latest.scope, route, motion, ...(journey.length > 1 ? { journey } : {}) };
        const signature = JSON.stringify(input);
        if (signature !== starSignature) {
            starSignature = signature;
            child(input);
        }
    }
    function lifecycle() {
        const visible = pageAvailable();
        const resting = syncEyeRest(visible);
        // An explicitly selected StarLink backdrop must not lose its animation
        // because building its own graph caused the workbench to detect pressure.
        const adaptivePause = mode !== 'starlink' && (root.dataset.motionProfile === 'balanced' || root.dataset.motionProfile === 'minimal');
        const paused = !visible || root.dataset.motion === 'reduced' || adaptivePause || reduced?.matches || forcedColors?.matches || resting;
        root.toggleAttribute('data-background-paused', paused);
        syncStarlink();
        if (!media)
            return;
        if (media.tagName === 'VIDEO') {
            if (paused && !media.paused)
                media.pause();
            if (!paused && media.paused)
                media.play()?.catch(() => { });
        }
        else if (root.dataset.backgroundMedia === 'animated') {
            // Animated images lack playback controls. Unload while paused.
            if (paused)
                media.removeAttribute('src');
            else if (!media.hasAttribute('src'))
                media.src = url;
        }
    }
    function release() {
        if (media?.tagName === 'VIDEO') {
            media.pause();
            media.removeAttribute('src');
            media.load();
        }
        media?.remove();
        media = null;
        if (url.startsWith('blob:'))
            URL.revokeObjectURL(url);
        url = '';
        layer.replaceChildren();
        record = null;
        removeStarFrame();
        if (mode !== 'starlink')
            starWarmWorkspace = '';
        root.removeAttribute('data-background-media');
    }
    function refreshPanels() {
        for (const panel of panels) {
            if (!panel.node.isConnected) {
                panels.delete(panel);
                continue;
            }
            panel.update();
        }
    }
    async function apply(force = false) {
        const next = window.aideUI?.get('background') || 'studio';
        const strength = window.aideUI?.get('backgroundStrength');
        root.style?.setProperty('--wb-background-strength', String(typeof strength === 'number' && Number.isFinite(strength) ? Math.min(50, Math.max(10, strength)) / 100 : .22));
        const transparency = window.aideUI?.get('chatSurfaceTransparency') ?? 0;
        root.style?.setProperty('--wb-chat-surface-weight', (100 - transparency) + '%');
        if (next === mode && !force) {
            lifecycle();
            refreshPanels();
            return;
        }
        const ticket = ++generation;
        mode = next;
        release();
        message = '';
        root.dataset.background = mode;
        lifecycle();
        refreshPanels();
        if (mode === 'studio') {
            for (const name of ['plane', 'line', 'halo']) {
                const node = document.createElement('span');
                node.className = 'workbench-studio-' + name;
                layer.append(node);
            }
            return;
        }
        if (mode === 'starlink')
            return;
        if (mode === 'eye-comfort') {
            const glow = document.createElement('span');
            glow.className = 'workbench-eye-glow';
            layer.append(glow);
            return;
        }
        if (mode !== 'local')
            return;
        try {
            const asset = await stored('get');
            if (ticket !== generation)
                return;
            if ((!asset?.blob && !asset?.src) || !accepted.has(asset.type)) {
                message = '请先选择本地背景素材';
                refreshPanels();
                return;
            }
            const animated = await animatedImage(asset.type, asset.blob);
            if (ticket !== generation)
                return;
            record = asset;
            url = asset.src || URL.createObjectURL(asset.blob);
            const video = asset.type.startsWith('video/');
            media = document.createElement(video ? 'video' : 'img');
            if (video) {
                media.muted = true;
                media.defaultMuted = true;
                media.loop = true;
                media.playsInline = true;
                media.preload = 'metadata';
            }
            else
                media.alt = '';
            media.onerror = () => { if (ticket === generation) {
                release();
                message = '背景素材无法播放，请更换文件';
                refreshPanels();
            } };
            root.dataset.backgroundMedia = video ? 'video' : animated ? 'animated' : 'image';
            layer.append(media);
            if (video || !root.hasAttribute('data-background-paused') || root.dataset.backgroundMedia === 'image')
                media.src = url;
            lifecycle();
            refreshPanels();
        }
        catch (_) {
            if (ticket === generation) {
                message = '本地背景存储不可用';
                refreshPanels();
            }
        }
    }
    function renderSettings({ t = (text) => text } = {}) {
        refreshPanels(); // Retire detached settings nodes on every visit, even without a preference change.
        const node = document.createElement('div');
        node.className = 'settings-control background-control';
        const label = document.createElement('div');
        label.className = 'control-label';
        label.textContent = t('工作台背景');
        const choices = document.createElement('div');
        choices.className = 'background-options';
        choices.setAttribute('role', 'group');
        choices.setAttribute('aria-label', t('工作台背景'));
        const buttons = [['off', '关闭'], ['studio', '静域'], ['starlink', 'StarLink'], ['eye-comfort', '护眼'], ['local', '本地素材']].map(([value, text]) => {
            const button = document.createElement('button');
            button.type = 'button';
            button.dataset.value = value;
            button.textContent = t(text);
            button.onclick = () => window.aideUI?.set('background', value);
            choices.append(button);
            return button;
        });
        const picker = document.createElement('label');
        picker.className = 'background-picker';
        const text = document.createElement('span');
        text.textContent = t('加载本地背景');
        const input = document.createElement('input');
        input.type = 'file';
        input.accept = [...accepted].join(',');
        input.setAttribute('aria-label', t('加载本地背景'));
        const remove = document.createElement('button');
        remove.type = 'button';
        remove.className = 'quiet';
        remove.textContent = t('删除本地素材');
        const status = document.createElement('p');
        status.className = 'background-status';
        status.setAttribute('role', 'status');
        const note = document.createElement('p');
        note.className = 'muted';
        note.textContent = t('静域为轻量原生背景，随明暗主题自适应。自选素材支持 MP4、WebM、GIF、PNG、JPEG、WebP，最多 30 MiB，仅保存在当前浏览器。后台、锁屏及减少动态效果时暂停。');
        const intensity = document.createElement('label');
        intensity.className = 'background-intensity';
        const intensityText = document.createElement('span');
        intensityText.textContent = t('背景强度');
        const range = document.createElement('input');
        range.type = 'range';
        range.min = '10';
        range.max = '50';
        range.step = '1';
        range.setAttribute('aria-label', t('背景强度'));
        const value = document.createElement('output');
        intensity.append(intensityText, range, value);
        range.oninput = () => window.aideUI?.set('backgroundStrength', Number(range.value));
        const chatSurface = document.createElement('label');
        chatSurface.className = 'background-intensity';
        const chatText = document.createElement('span');
        chatText.textContent = t('对话背景透明度');
        const chatRange = document.createElement('input');
        chatRange.type = 'range';
        chatRange.min = '0';
        chatRange.max = '85';
        chatRange.step = '1';
        chatRange.setAttribute('aria-label', t('对话背景透明度'));
        const chatValue = document.createElement('output');
        chatSurface.append(chatText, chatRange, chatValue);
        chatRange.oninput = () => window.aideUI?.set('chatSurfaceTransparency', Number(chatRange.value));
        const eyeSettings = document.createElement('div');
        eyeSettings.className = 'eye-rest-settings';
        const eyeNote = document.createElement('p');
        eyeNote.className = 'muted';
        eyeNote.textContent = t('柔光缓慢移动，跟随系统减少动态效果设置。远眺提醒只累计页面可见且未锁屏的时间。');
        const reminderLabel = document.createElement('label');
        const reminder = document.createElement('input');
        reminder.type = 'checkbox';
        reminder.onchange = () => window.aideUI?.set('eyeRestReminder', reminder.checked);
        reminderLabel.append(reminder, t('每 20 分钟提醒远眺'));
        const rest = document.createElement('button');
        rest.type = 'button';
        rest.className = 'quiet';
        rest.textContent = t('现在休息');
        rest.onclick = startEyeRest;
        eyeSettings.append(eyeNote, reminderLabel, rest);
        const panel = { node, update() {
                buttons.forEach(button => { button.setAttribute('aria-pressed', String(mode === button.dataset.value)); button.disabled = saving; });
                input.disabled = remove.disabled = saving;
                range.disabled = mode === 'off';
                eyeSettings.hidden = mode !== 'eye-comfort';
                reminder.checked = window.aideUI?.get('eyeRestReminder') !== false;
                status.hidden = !eyeSettings.hidden && !message && !saving;
                picker.hidden = remove.hidden = !eyeSettings.hidden || mode === 'starlink';
                note.hidden = !eyeSettings.hidden || mode === 'starlink';
                range.value = String(window.aideUI?.get('backgroundStrength') ?? 22);
                value.textContent = range.value + '%';
                range.setAttribute('aria-valuetext', value.textContent);
                chatRange.value = String(window.aideUI?.get('chatSurfaceTransparency') ?? 0);
                chatValue.textContent = chatRange.value + '%';
                chatRange.setAttribute('aria-valuetext', chatValue.textContent);
                status.textContent = saving ? t('正在保存背景…') : message ? t(message) : mode === 'studio' ? t('静域 · 柔光与几何层次') : mode === 'starlink' ? t('StarLink · 星图在背景显示，沿当前会话的已索引证据回放') : record?.name || t('选择本地素材后自动启用');
            } };
        input.onchange = async () => {
            const file = input.files?.[0];
            input.value = '';
            if (!file || saving)
                return;
            if (!accepted.has(file.type) || file.size > 30 * 1024 * 1024 || file.size === 0) {
                message = '请选择支持的素材格式，大小不超过 30 MiB';
                refreshPanels();
                return;
            }
            saving = true;
            refreshPanels();
            try {
                await stored('put', { blob: file, name: file.name, type: file.type });
                window.aideUI?.set('background', 'local');
                await apply(true);
                channel?.postMessage('changed');
            }
            catch (_) {
                message = '背景保存失败，原素材已保留';
            }
            finally {
                saving = false;
                refreshPanels();
            }
        };
        remove.onclick = async () => {
            if (saving)
                return;
            saving = true;
            refreshPanels();
            try {
                await stored('delete');
                if (mode === 'local')
                    window.aideUI?.set('background', 'off');
                channel?.postMessage('changed');
                message = '本地背景素材已删除';
            }
            catch (_) {
                message = '本地背景存储不可用';
            }
            finally {
                saving = false;
                refreshPanels();
            }
        };
        picker.append(text, input);
        node.append(label, choices, picker, remove, status, note, intensity, eyeSettings, chatSurface);
        panels.add(panel);
        panel.update();
        return node;
    }
    const channel = typeof BroadcastChannel === 'function' ? new BroadcastChannel('aide.background') : null;
    if (channel)
        channel.onmessage = () => { if (mode === 'local')
            apply(true); };
    document.addEventListener('visibilitychange', lifecycle);
    window.addEventListener('aide:motion', lifecycle);
    reduced?.addEventListener?.('change', lifecycle);
    forcedColors?.addEventListener?.('change', lifecycle);
    const observer = new MutationObserver(lifecycle);
    for (const node of document.querySelectorAll('#login-dialog,#lock-screen'))
        observer.observe(node, { attributes: true, attributeFilter: ['hidden', 'open', 'class'] });
    window.addEventListener('pagehide', () => { pageActive = false; lifecycle(); ++generation; release(); });
    window.addEventListener('pageshow', () => { if (!pageActive) {
        pageActive = true;
        apply(true);
    } });
    window.aideUI?.subscribe(() => apply());
    window.AideBackground = { renderSettings, syncStarlink, refreshStarlink: () => { removeStarFrame(); syncStarlink(); } };
    apply();
})();
function uiTextWorkbenchBackground(key, ...values) { return globalThis.window?.aideI18n?.t(key, ...values) ?? String(key).replace(/\{(\d+)\}/g, (match, index) => index < values.length ? String(values[index]) : match); }
