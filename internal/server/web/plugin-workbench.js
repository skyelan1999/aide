"use strict";
'use strict';
(function () {
    let active = null;
    function selection(value) {
        if (!value || typeof value !== 'object')
            return undefined;
        const out = {};
        for (const side of ['left', 'right']) {
            const v = value[side];
            if (!v)
                continue;
            if (typeof v.path !== 'string' || !v.path || v.path.length > 2048 || v.path.startsWith('/') || v.path.split('/').includes('..') || /[\\\x00-\x1f]/.test(v.path) || !/^(workspace|context|source:[A-Za-z0-9_-]{1,64})$/.test(v.source || ''))
                return undefined;
            out[side] = { path: v.path, source: v.source, directory: v.directory === true };
        }
        return out.left ? out : undefined;
    }
    function close(force = false, reason = 'close') { if (!active)
        return; const item = active; if (item.documentDirty && !force && !window.confirm(item.services.t('插件中有未保存修改，仍要离开吗？')))
        return false; active = null; item.closeMarkdown?.(); item.stopTerminalOutput?.(); item.closeDetachedWindows?.(); item.pendingViewerPopup?.close(); item.stopSpeech?.(); clearInterval(item.timer); clearTimeout(item.preloadTimer); if (item.startupTimer)
        clearTimeout(item.startupTimer); item.themeObserver?.disconnect(); if (item.themeFrame)
        cancelAnimationFrame(item.themeFrame); const release = () => { item.abort.abort(); if (item.bridge)
        item.services.api('/plugins/' + encodeURIComponent(item.plugin.id) + '/workbench/' + item.bridge.instanceId, { method: 'DELETE', keepalive: true }).catch(() => { }); }; if (!force && item.plugin.daemon && item.plugin.workbench.closeBehavior === 'detach' && item.inflight)
        item.inflight.then(release, release);
    else
        release(); if (item.port) {
        try {
            item.port.postMessage({ protocol: 1, event: 'scope.revoked' });
        }
        catch (_) { }
        item.port.close();
    } if (item.editorId)
        item.services.api('/plugins/brdplan/editor/' + item.editorId, { method: 'DELETE' }).catch(() => { }); if (item.download)
        URL.revokeObjectURL(item.download.url); if (item.listener)
        window.removeEventListener('message', item.listener); item.frame.src = 'about:blank'; item.host.remove(); item.reviewBack?.remove(); item.focus?.focus(); item.services.onClose?.(reason, !!item.documentDirty); return true; }
    async function open(plugin, services) {
        if (!services.preloading && !services.document && !services.inPage && active?.preloaded && active.plugin.id === plugin.id)
            return reveal(plugin.id);
        if (!services.preloading && !services.document && !services.inPage && services.openPage)
            return services.openPage(plugin, services.selection);
        if (close(false, 'replace') === false)
            return false;
        if (services.blocked() || !plugin.enabled)
            return false;
        const focus = document.activeElement, scope = services.scope(), abort = new AbortController();
        const host = document.createElement('section');
        host.className = 'plugin-workbench' + (services.inPage ? ' plugin-workbench-page' : '');
        host.hidden = !!services.preloading;
        host.setAttribute('role', 'dialog');
        host.setAttribute('aria-modal', 'true');
        host.setAttribute('aria-label', plugin.workbench.title);
        const header = document.createElement('header'), title = document.createElement('strong'), notice = document.createElement('span'), button = document.createElement('button'), frame = document.createElement('iframe');
        title.textContent = plugin.workbench.title;
        notice.textContent = services.t('插件工作台');
        button.textContent = services.t('关闭工作台');
        button.type = 'button';
        button.onclick = () => { if (close() !== false && services.inPage)
            window.close(); };
        frame.title = plugin.workbench.title;
        frame.setAttribute('allow', 'fullscreen *');
        frame.setAttribute('allowfullscreen', '');
        frame.setAttribute('sandbox', 'allow-scripts allow-downloads');
        frame.referrerPolicy = 'no-referrer';
        const speechStart = document.createElement('button'), speechStop = document.createElement('button');
        speechStart.textContent = services.t('开始本机录音');
        speechStop.textContent = services.t('停止本机录音');
        speechStart.hidden = true;
        speechStop.hidden = true;
        header.append(speechStart, speechStop);
        header.append(title, notice, button);
        host.append(header, frame);
        document.body.append(host);
        if (services.guide) {
            const help = document.createElement('button');
            help.type = 'button';
            help.textContent = services.t('使用说明');
            help.onclick = () => { help.focus(); services.guide(plugin); };
            header.insertBefore(help, button);
        }
        const reviewBack = document.createElement('button');
        reviewBack.type = 'button';
        reviewBack.className = 'plugin-workbench-return';
        reviewBack.hidden = true;
        reviewBack.textContent = services.t('返回插件工作台');
        document.body.append(reviewBack);
        const review = document.createElement('button');
        review.type = 'button';
        review.hidden = true;
        review.textContent = services.t('查看待审批提案');
        header.append(review);
        const save = document.createElement('button');
        save.type = 'button';
        save.className = 'plugin-workbench-export';
        save.hidden = true;
        header.append(save);
        const editor = document.createElement('button');
        editor.type = 'button';
        editor.hidden = true;
        header.append(editor);
        const documentSave = document.createElement('button');
        documentSave.type = 'button';
        documentSave.hidden = true;
        documentSave.textContent = services.t('保存到原文件');
        header.append(documentSave);
        if (services.document) {
            title.textContent = services.document.path;
            title.title = services.document.path;
            title.className = 'plugin-document-title';
            const picker = document.createElement('select');
            picker.setAttribute('aria-label', services.t('文件打开方式'));
            for (const p of [...(services.handlers || [plugin]), { id: 'native', name: services.t('工作台原生预览') }]) {
                const opt = document.createElement('option');
                opt.value = p.id;
                opt.textContent = p.name;
                picker.append(opt);
            }
            picker.value = plugin.id;
            picker.onchange = () => { const id = picker.value; services.onSelect?.(id); picker.value = plugin.id; };
            header.append(picker);
            notice.textContent = services.t('插件文件预览') + ' · ' + services.document.path;
        }
        const locationStart = document.createElement('button');
        locationStart.type = 'button';
        locationStart.hidden = true;
        locationStart.textContent = services.t('获取当前位置');
        locationStart.title = services.t('向当前插件提供本次位置，用于查询');
        header.append(locationStart);
        const markdownSessions = new Map(), markdownStages = new Map();
        const item = { host, frame, abort, focus, closeButton: button, preloaded: !!services.preloading, timer: null, preloadedTimer: null, services, plugin, port: null, bridge: null, listener: null, download: null, toolReady: null };
        active = item;
        item.closeMarkdown = () => { for (const session of markdownSessions.values())
            session.close(); markdownSessions.clear(); };
        item.preloadTimer = services.preloading ? setTimeout(() => { if (active === item && item.preloaded)
            close(true, 'preload-expired'); }, 45000) : null;
        item.reviewBack = reviewBack;
        const resumeReview = () => { if (invalid())
            return; item.reviewing = false; host.hidden = false; reviewBack.hidden = true; };
        reviewBack.onclick = resumeReview;
        if (services.document)
            item.startupTimer = setTimeout(() => { if (active === item && !item.port)
                close(true, 'error'); }, 15000);
        if (!services.preloading)
            button.focus();
        const invalid = () => active !== item || services.blocked() || services.scope() !== scope || !services.enabled(plugin.id);
        const detachedWindows = new Map();
        let terminalWindowSerial = 0;
        item.closeDetachedWindows = () => {
            for (const { close: closing } of detachedWindows.values())
                void closing().catch(() => { });
            detachedWindows.clear();
        };
        function rememberWindow(key, close, terminal) {
            void detachedWindows.get(key)?.close().catch(() => { });
            const handle = terminal ? 'tv_' + (++terminalWindowSerial) : undefined;
            detachedWindows.set(key, { close, handle });
            return handle;
        }
        let terminalOutput = null, terminalOutputPaused = false;
        item.stopTerminalOutput = (announce = false) => {
            const stream = terminalOutput;
            if (!stream)
                return;
            terminalOutput = null;
            stream.controller?.abort();
            if (announce && !invalid())
                item.port?.postMessage({ protocol: 1, event: 'terminal.output.end', subscription: stream.subscription });
        };
        function startTerminalOutput(instance) {
            const stream = terminalOutput;
            if (!stream || stream.controller || terminalOutputPaused || invalid())
                return;
            const controller = new AbortController();
            stream.controller = controller;
            void forwardTerminalOutput(instance, stream, controller);
        }
        async function forwardTerminalOutput(instance, stream, controller) {
            const current = () => terminalOutput === stream && stream.controller === controller && !invalid();
            let reader;
            try {
                const path = '/plugins/terminal/workbench/' + instance + '/terminal-output?session=' + stream.id + '&offset=' + stream.offset;
                const response = await services.api(path, { raw: true, redirect: 'error', signal: controller.signal });
                if (!current() || !response.headers.get('Content-Type')?.startsWith('application/x-ndjson') || !response.body)
                    throw Error('Terminal output unavailable');
                const decoder = new TextDecoder();
                reader = response.body.getReader();
                let pending = '';
                while (current()) {
                    const { value, done } = await reader.read();
                    if (done || !current())
                        break;
                    pending += decoder.decode(value, { stream: true });
                    let end;
                    while ((end = pending.indexOf('\n')) >= 0) {
                        if (end > 90 * 1024)
                            throw Error('Terminal output line too large');
                        const line = JSON.parse(pending.slice(0, end));
                        pending = pending.slice(end + 1);
                        if (line.output && current()) {
                            stream.offset = line.output.offset;
                            item.port?.postMessage({ protocol: 1, event: 'terminal.output', subscription: stream.subscription, output: line.output });
                        }
                    }
                    if (pending.length > 90 * 1024)
                        throw Error('Terminal output line too large');
                }
            }
            catch (_) { /* The existing polling path takes over after the stream ends. */ }
            finally {
                if (terminalOutput === stream && stream.controller === controller)
                    item.stopTerminalOutput(true);
                if (reader)
                    void reader.cancel().catch(() => { });
            }
        }
        locationStart.onclick = () => { if (invalid() || plugin.workbench.geolocation !== true || !item.port)
            return; locationStart.disabled = true; const result = (value) => { locationStart.disabled = false; if (!invalid())
            item.port?.postMessage({ protocol: 1, event: 'location.device', result: value }); }; if (!navigator.geolocation) {
            result({ error: services.t('定位不可用，请选择城市或使用网络位置') });
            return;
        } navigator.geolocation.getCurrentPosition(p => { if (!Number.isFinite(p.coords.latitude) || !Number.isFinite(p.coords.longitude)) {
            result({ error: services.t('定位不可用，请选择城市或使用网络位置') });
            return;
        } result({ latitude: Math.round(p.coords.latitude * 1000) / 1000, longitude: Math.round(p.coords.longitude * 1000) / 1000, accuracyMeters: p.coords.accuracy }); }, () => result({ error: services.t('定位不可用，请选择城市或使用网络位置') }), { enableHighAccuracy: false, timeout: 10000, maximumAge: 60000 }); };
        let speechSession = '', speechRecognition = null, speechPoll = null, speechTimer = null;
        const speechEvent = (state, message, text) => { if (!invalid())
            item.port?.postMessage({ protocol: 1, event: 'speech.local', result: { state, message, ...(typeof text === 'string' ? { text: text.slice(0, 60000) } : {}) } }); };
        const nativeSpeech = () => window.AideNativeSpeech;
        item.stopSpeech = async (reason) => { clearInterval(speechPoll); clearTimeout(speechTimer); speechPoll = null; speechTimer = null; try {
            speechRecognition?.stop();
            if (speechSession) {
                const value = await nativeSpeech()?.({ action: 'stop', session: speechSession });
                if (value)
                    speechEvent('stopped', typeof reason === 'string' ? reason : '本机录音已停止，请核对逐字稿', value.text || '');
            }
        }
        catch (_) { } speechSession = ''; speechRecognition = null; speechStart.hidden = true; speechStop.hidden = true; };
        const recoverSpeech = async (message) => {
            await item.stopSpeech();
            if (invalid())
                return;
            speechEvent('error', message);
            speechStart.hidden = false;
            services.toast(message);
        };
        speechStop.onclick = (event) => { if (event.isTrusted)
            void item.stopSpeech(); };
        speechStart.onclick = async (event) => {
            if (!event.isTrusted || invalid() || !plugin.workbench.microphone || !plugin.workbench.onDeviceSpeech)
                return;
            speechStart.hidden = true;
            try {
                if (nativeSpeech()) {
                    const session = crypto.randomUUID();
                    speechSession = session;
                    speechEvent('authorizing', '正在等待系统麦克风和语音识别授权…');
                    let authorizationTimer;
                    const value = await Promise.race([nativeSpeech()({ action: 'start', session }), new Promise((_, reject) => { authorizationTimer = setTimeout(() => reject(Error('本机语音授权等待超时，请重新点击开始并及时确认系统提示。')), 20000); })]).finally(() => clearTimeout(authorizationTimer));
                    if (invalid() || speechSession !== session) {
                        await nativeSpeech()({ action: 'stop', session });
                        return;
                    }
                    if (value.error)
                        throw Error(value.error);
                    speechStop.hidden = false;
                    speechEvent(value.state || 'recording', value.message || '本机录音中');
                    speechPoll = setInterval(async () => { if (invalid()) {
                        void item.stopSpeech();
                        return;
                    } try {
                        const value = await nativeSpeech()({ action: 'status', session });
                        if (speechSession !== session)
                            return;
                        if (value.error)
                            throw Error(value.error);
                        speechEvent(value.state, value.message || '本机录音中', value.text);
                        if (value.state !== 'recording' && value.state !== 'starting')
                            void item.stopSpeech();
                    }
                    catch (error) {
                        await recoverSpeech(error.message);
                    } }, 350);
                }
                else {
                    const Ctor = window.SpeechRecognition || window.webkitSpeechRecognition;
                    if (!Ctor || !('processLocally' in Ctor.prototype))
                        throw Error('当前浏览器不支持强制离线识别。请使用 Aide Mac 桌面版或支持本机识别的浏览器。');
                    if (typeof Ctor.available === 'function' && await Ctor.available({ langs: ['zh-CN'], processLocally: true }) !== 'available')
                        throw Error('本机中文离线语言包不可用，请先安装对应语言包。');
                    if (invalid())
                        return;
                    const recognition = new Ctor();
                    speechRecognition = recognition;
                    recognition.processLocally = true;
                    recognition.lang = 'zh-CN';
                    recognition.continuous = true;
                    recognition.interimResults = true;
                    recognition.onresult = (e) => { const text = Array.from(e.results).map((r) => r[0]?.transcript || '').join(''); speechEvent('recording', '本机录音中', text); };
                    recognition.onerror = (e) => { speechEvent('error', '本机语音失败：' + e.error); void item.stopSpeech(); };
                    recognition.onend = () => speechEvent('stopped', '录音已停止，请核对逐字稿');
                    recognition.start();
                    speechStop.hidden = false;
                    speechEvent('recording', '本机录音中');
                }
                speechTimer = setTimeout(() => { speechEvent('stopped', '已达到15分钟单段录音上限'); void item.stopSpeech(); }, 15 * 60 * 1000);
            }
            catch (error) {
                await recoverSpeech(error.message);
            }
        };
        const stopOnHide = () => { if (document.hidden)
            void item.stopSpeech(); };
        document.addEventListener('visibilitychange', stopOnHide, { signal: abort.signal });
        // Presentation only: never expose host credentials, settings, or arbitrary CSS.
        const themeKeys = ['bg', 'panel', 'surface', 'field', 'text', 'muted', 'line', 'field-border', 'brand-hi', 'brand-text', 'on-brand', 'chip-bg', 'selected', 'focus-ring', 'danger', 'warn', 'success'];
        const sendTheme = () => { item.themeFrame = null; if (invalid() || !item.themeReady)
            return; const root = document.documentElement, style = getComputedStyle(root), colors = {}; for (const key of themeKeys)
            colors[key] = style.getPropertyValue('--' + key).trim(); frame.contentWindow.postMessage({ type: 'aide.workbench.theme', protocol: 1, theme: root.dataset.theme === 'light' ? 'light' : 'dark', palette: ['comfort', 'green', 'professional', 'modern'].includes(root.dataset.palette) ? root.dataset.palette : 'modern', colors }, '*'); };
        item.listener = (e) => {
            if (invalid() || e.source !== frame.contentWindow)
                return;
            const m = e.data;
            if (m?.type === 'aide.workbench.theme.ready' && m.protocol === 1) {
                if (!item.themeReady) {
                    item.themeReady = true;
                    item.themeObserver = new MutationObserver(() => { if (!item.themeFrame)
                        item.themeFrame = requestAnimationFrame(sendTheme); });
                    item.themeObserver.observe(document.documentElement, { attributes: true, attributeFilter: ['data-theme', 'data-palette', 'style', 'class'] });
                }
                sendTheme();
                return;
            }
            if (m?.type === 'aide.workbench.editor') {
                if (plugin.id !== 'brdplan' || m.pluginId !== plugin.id || m.protocol !== 1 || !/^editor_[0-9]{1,32}$/.test(m.requestId || '') || !['schematic', 'pcb'].includes(m.view) || typeof m.sessionPath !== 'string' || m.sessionPath.length > 500 || m.sessionPath.startsWith('/') || m.sessionPath.split('/').some((p) => !p || p === '.' || p === '..') || /[\\\x00-\x1f]/.test(m.sessionPath))
                    return;
                const request = { protocol: 1, requestId: m.requestId, sessionPath: m.sessionPath, view: m.view };
                const reply = (status, error) => frame.contentWindow.postMessage({ type: 'aide.workbench.editor.status', protocol: 1, requestId: request.requestId, status, ...(error ? { error } : {}) }, '*');
                editor.hidden = false;
                editor.disabled = false;
                editor.textContent = m.view === 'pcb' ? '打开 PCB 手画编辑器' : '打开原理图手画编辑器';
                notice.textContent = uiTextPluginWorkbench('手画会锁定AI写入；请在原生窗口保存并正常关闭');
                reply('ready');
                editor.onclick = async (event) => {
                    if (!event.isTrusted || invalid() || editor.disabled)
                        return;
                    editor.disabled = true;
                    const popup = window.open('about:blank', '_blank');
                    if (popup)
                        popup.opener = null;
                    try {
                        const response = await services.api('/plugins/brdplan/editor/open', { method: 'POST', body: JSON.stringify(request), signal: abort.signal });
                        if (invalid())
                            throw Error(uiTextPluginWorkbench('工作区已切换'));
                        if (response.protocol !== 1 || response.status !== 'ready' || !/^\/plugin-editor\/[a-f0-9]{64}\/$/.test(response.url) || !(/^[a-f0-9]{64}$/.test(response.editorId)))
                            throw Error('Invalid editor response');
                        item.editorId = response.editorId;
                        if (!popup)
                            throw Error(uiTextPluginWorkbench('请允许Aide打开编辑器窗口，再次点击恢复'));
                        popup.location = response.url;
                        reply('opened');
                        notice.textContent = uiTextPluginWorkbench('原生窗口已打开；保存后关闭原生窗口，再刷新工程');
                    }
                    catch (error) {
                        popup?.close();
                        reply('error', error.message);
                        services.toast(error.message);
                    }
                    finally {
                        editor.disabled = false;
                    }
                };
                return;
            }
            if (m?.type !== 'aide.workbench.export') {
                item.toolReady?.(e);
                return;
            }
            const respond = (status, error, extra = {}) => frame.contentWindow.postMessage({ type: 'aide.workbench.export.status', protocol: 1, requestId: m.requestId, status, ...(error ? { error } : {}), ...extra }, '*');
            if (m.protocol !== 1 || m.pluginId !== plugin.id || typeof m.requestId !== 'string' || !/^export_[0-9]+$/.test(m.requestId))
                return;
            const validName = (name) => typeof name === 'string' && name.length > 0 && name.length <= 160 && !name.startsWith('.') && !/[\\/\x00-\x1f]/.test(name);
            const publish = (name, blob) => {
                if (item.download)
                    URL.revokeObjectURL(item.download.url);
                const url = URL.createObjectURL(blob);
                item.download = { url, name, requested: false };
                save.hidden = false;
                save.title = name;
                save.textContent = services.t('保存文件') + ' · ' + name;
                save.onclick = () => { if (invalid() || item.download?.url !== url)
                    return; const a = document.createElement('a'); a.href = url; a.download = name; document.body.append(a); a.click(); a.remove(); item.download.requested = true; save.textContent = services.t('再次保存') + ' · ' + name; respond('requested'); };
                respond('ready');
            };
            if (m.action) {
                const fail = (error) => { item.exportTransfer = null; respond('error', error); };
                if (m.action === 'begin') {
                    if (!validName(m.name) || !Number.isSafeInteger(m.size) || m.size < 0) {
                        fail('Invalid export');
                        return;
                    }
                    item.exportTransfer = { id: m.requestId, name: m.name, size: m.size, offset: 0, parts: [] };
                    respond('ack', undefined, { offset: 0 });
                    return;
                }
                const transfer = item.exportTransfer;
                if (!transfer || transfer.id !== m.requestId) {
                    respond('error', 'Export session unavailable');
                    return;
                }
                if (m.action === 'abort') {
                    item.exportTransfer = null;
                    respond('ack', undefined, { offset: 0 });
                    return;
                }
                if (m.action === 'chunk') {
                    if (!(m.bytes instanceof ArrayBuffer) || !m.bytes.byteLength || m.bytes.byteLength > 512 * 1024 || m.offset !== transfer.offset || transfer.offset + m.bytes.byteLength > transfer.size) {
                        fail('Invalid export chunk');
                        return;
                    }
                    transfer.parts.push(new Blob([m.bytes]));
                    transfer.offset += m.bytes.byteLength;
                    respond('ack', undefined, { offset: transfer.offset });
                    return;
                }
                if (m.action === 'finish') {
                    if (transfer.offset !== transfer.size) {
                        fail('Incomplete export');
                        return;
                    }
                    item.exportTransfer = null;
                    publish(transfer.name, new Blob(transfer.parts, { type: 'application/octet-stream' }));
                    return;
                }
                fail('Invalid export action');
                return;
            }
            // Legacy plugins send a single buffer. New clients use the chunk protocol.
            if (!validName(m.name) || !(m.bytes instanceof ArrayBuffer) || m.bytes.byteLength > 16 * 1024 * 1024 || !m.bytes.byteLength) {
                respond('error', 'Invalid or oversized legacy export');
                return;
            }
            publish(m.name, new Blob([m.bytes], { type: 'application/octet-stream' }));
        };
        window.addEventListener('message', item.listener);
        item.timer = setInterval(async () => { if (invalid()) {
            if (active === item)
                close(true);
            return;
        } if (!item.proposal || item.polling || Date.now() - (item.lastPoll || 0) < 1500)
            return; item.polling = true; item.lastPoll = Date.now(); try {
            const response = await services.api('/plugins/' + encodeURIComponent(plugin.id) + '/workbench/' + item.bridge.instanceId + '/call', { method: 'POST', body: JSON.stringify({ protocol: 1, requestId: 'proposal_poll', method: 'proposal.status', proposalId: item.proposal }), signal: abort.signal });
            const signature = JSON.stringify(response.result);
            if (!invalid() && signature !== item.proposalSignature) {
                item.proposalSignature = signature;
                if (response.result?.applied) {
                    review.hidden = true;
                    if (item.reviewing)
                        resumeReview();
                }
                item.port?.postMessage({ protocol: 1, event: 'proposal.changed', proposalId: item.proposal, result: response.result });
            }
        }
        catch (_) { /* No automatic tool retry or approval on failed observation. */ }
        finally {
            item.polling = false;
        } }, 300);
        try {
            const result = await services.api('/plugins/' + encodeURIComponent(plugin.id) + '/workbench/open', { method: 'POST', body: JSON.stringify(services.document ? { document: services.document } : {}), signal: abort.signal });
            if (invalid()) {
                if (active === item)
                    close(true);
                return;
            }
            if (result.protocol !== 1 || !/^\/plugin-workbench\/[a-f0-9]{64}$/.test(result.url))
                throw Error('Invalid workbench route');
            if (result.bridge) {
                const b = result.bridge;
                if (b.protocol !== 1 || !(/^[a-f0-9]{64}$/.test(b.instanceId)) || !Array.isArray(b.tools) || b.tools.length > 16 || b.tools.some((x) => typeof x !== 'string' || !plugin.workbench.tools?.includes(x)))
                    throw Error('Invalid workbench bridge');
                item.bridge = b;
                const views = b.windows ?? [];
                if (!Array.isArray(views) || views.length > 8 || views.some((view) => typeof view?.id !== 'string' || !/^[A-Za-z0-9_-]{1,64}$/.test(view.id) || !['static', 'viewer'].includes(view.kind)))
                    throw Error('Invalid workbench window views');
                const windowViews = new Map(views.map(({ id, kind }) => [id, kind]));
                if (windowViews.size !== views.length)
                    throw Error('Duplicate workbench window view');
                // The native WebView may install its bridge after this message-port handshake.
                // Advertise the message shape, not native availability, which is checked at use.
                const terminalViewerIntent = plugin.id === 'terminal' && views.some((view) => view.kind === 'viewer');
                item.toolReady = (e) => {
                    if (invalid() || item.port || e.source !== frame.contentWindow || e.data?.type !== 'aide.workbench.ready' || e.data?.protocol !== 1)
                        return;
                    const channel = new MessageChannel();
                    item.port = channel.port1;
                    const seen = new Set(), sequenced = e.data.requestIds === 'monotonic';
                    let highest = 0, busy = false, presencePending = false, requests = 0, renewed = Date.now();
                    // Reserve a native viewer gesture before a Terminal request waits on the
                    // single-flight call queue. The reservation itself cannot issue a grant.
                    let viewerIntent = null;
                    const nativeViewer = () => window.AideNativeWorkbenchWindow;
                    const viewerPort = (port) => Number.isInteger(port) && port >= 1024 && port <= 65535;
                    item.port.onmessage = async (event) => {
                        const m = event.data;
                        if (invalid()) {
                            close(true);
                            return;
                        }
                        if (m?.protocol === 1 && m.method === 'terminal.viewer.intent') {
                            const candidate = nativeViewer();
                            if (terminalViewerIntent && candidate?.viewerOnly === true && typeof candidate.open === 'function' &&
                                navigator.userActivation?.isActive && windowViews.get(m.view) === 'viewer' && viewerPort(m.viewerPort) &&
                                typeof m.nonce === 'string' && /^[a-f0-9]{32}$/.test(m.nonce)) {
                                viewerIntent = { nonce: m.nonce, view: m.view, port: m.viewerPort, expires: Date.now() + 15000 };
                            }
                            return;
                        }
                        if (!m || m.protocol !== 1 || typeof m.requestId !== 'string' || !(/^[A-Za-z_][A-Za-z0-9_]{0,63}$/.test(m.requestId || '')))
                            return;
                        const send = (value) => { if (!invalid())
                            item.port?.postMessage(value); };
                        const terminalStreamMethod = m.method === 'terminal.output.start' || m.method === 'terminal.output.stop';
                        const terminalClose = m.method === 'terminal.viewer.close';
                        const presence = m.method === 'file.presence' && b.fileAccess && sequenced;
                        if (busy && !terminalStreamMethod && !presence) {
                            send({ requestId: m.requestId, status: 'error', error: 'A call is already pending' });
                            return;
                        }
                        if (sequenced) {
                            const match = /^r_([1-9][0-9]{0,14})$/.exec(m.requestId), number = match ? Number(match[1]) : 0;
                            if (!Number.isSafeInteger(number) || number <= highest) {
                                send({ requestId: m.requestId, status: 'error', error: 'Invalid or replayed sequence' });
                                return;
                            }
                            highest = number;
                        }
                        else {
                            if (seen.has(m.requestId) || seen.size >= 128) {
                                send({ requestId: m.requestId, status: 'error', error: 'Duplicate or exhausted request' });
                                return;
                            }
                            seen.add(m.requestId);
                        }
                        if (presence) {
                            // Only one ephemeral request. It cannot delay a save or consume a
                            // document replay slot, even when the remote service is slow.
                            if (presencePending) {
                                send({ requestId: m.requestId, status: 'error', error: 'Presence pending' });
                                return;
                            }
                            presencePending = true;
                            try {
                                const body = JSON.stringify({ protocol: 1, method: m.method, requestId: m.requestId, arguments: m.arguments });
                                if (body.length > 12288)
                                    throw Error();
                                send(await services.api('/plugins/' + encodeURIComponent(plugin.id) + '/workbench/' + b.instanceId + '/call', { method: 'POST', body, signal: abort.signal }));
                            }
                            catch {
                                send({ requestId: m.requestId, status: 'error', error: 'Presence unavailable' });
                            }
                            finally {
                                presencePending = false;
                            }
                            return;
                        }
                        if (m.method === 'workbench.label') {
                            const label = m.arguments?.label;
                            if (!services.inPage || services.document || typeof label !== 'string' || label.length > 120 || /[\x00-\x1f\x7f\u202a-\u202e\u2066-\u2069]/.test(label)) {
                                send({ requestId: m.requestId, status: 'error', error: 'Invalid workbench label' });
                                return;
                            }
                            const suffix = plugin.workbench.title;
                            document.title = (label.trim() ? label.trim() + ' · ' : '') + suffix + ' · aide';
                            host.classList.add('plugin-labeled');
                            send({ requestId: m.requestId, status: 'result', result: { updated: true } });
                            return;
                        }
                        if (m.method === 'markdown.stage') {
                            const a = m.arguments || {}, now = Date.now();
                            for (const [id, stage] of markdownStages)
                                if (now - stage.updated > 180000)
                                    markdownStages.delete(id);
                            try {
                                let result = {};
                                if (a.action === 'begin') {
                                    if (markdownStages.size >= 4)
                                        throw Error('Too many Markdown transfers');
                                    const id = crypto.randomUUID().replace(/-/g, '');
                                    markdownStages.set(id, { parts: [], length: 0, updated: now });
                                    result = { id };
                                }
                                else {
                                    const stage = markdownStages.get(a.id);
                                    if (!stage)
                                        throw Error('Markdown transfer unavailable');
                                    if (a.action === 'abort')
                                        markdownStages.delete(a.id);
                                    else if (a.action === 'chunk') {
                                        if (a.offset !== stage.length || typeof a.text !== 'string' || !a.text.length || a.text.length > 24000)
                                            throw Error('Invalid Markdown chunk');
                                        stage.parts.push(a.text);
                                        stage.length += a.text.length;
                                        stage.updated = now;
                                        result = { offset: stage.length };
                                    }
                                    else
                                        throw Error('Invalid Markdown transfer');
                                }
                                send({ requestId: m.requestId, status: 'result', result });
                            }
                            catch (error) {
                                send({ requestId: m.requestId, status: 'error', error: error.message });
                            }
                            return;
                        }
                        const takeMarkdown = (args) => {
                            if (args.stageId === undefined)
                                return args;
                            const stage = markdownStages.get(args.stageId);
                            if (!stage)
                                throw Error('Markdown transfer unavailable');
                            markdownStages.delete(args.stageId);
                            return JSON.parse(stage.parts.join(''));
                        };
                        if (m.method === 'markdown.asset.reply') {
                            const a = m.arguments || {}, session = markdownSessions.get(a.sessionId);
                            if (!session || !session.assetReply(a.request, a.result, a.error)) {
                                send({ requestId: m.requestId, status: 'error', error: 'Markdown asset request is no longer current' });
                                return;
                            }
                            send({ requestId: m.requestId, status: 'result', result: { received: true } });
                            return;
                        }
                        if (m.method === 'markdown.render') {
                            let args;
                            try {
                                args = takeMarkdown(m.arguments || {});
                            }
                            catch (error) {
                                send({ requestId: m.requestId, status: 'error', error: error.message });
                                return;
                            }
                            if (!services.markdownPreview || !services.markdownScope || item.markdownPreviewPending ||
                                Object.keys(args).some(key => key !== 'markdown')) {
                                send({ requestId: m.requestId, status: 'error', error: 'Markdown preview request not permitted' });
                                return;
                            }
                            item.markdownPreviewPending = true;
                            try {
                                const html = await services.markdownPreview(args.markdown);
                                if (!invalid())
                                    send({ requestId: m.requestId, status: 'result', result: { html } });
                            }
                            catch (e) {
                                if (!invalid())
                                    send({ requestId: m.requestId, status: 'error', error: String(e.message || e) });
                            }
                            finally {
                                item.markdownPreviewPending = false;
                            }
                            return;
                        }
                        if (m.method === 'markdown.open') {
                            let args;
                            try {
                                args = takeMarkdown(m.arguments || {});
                            }
                            catch (error) {
                                send({ requestId: m.requestId, status: 'error', error: error.message });
                                return;
                            }
                            if (!window.AideWorkbenchMarkdown || !services.markdownScope || markdownSessions.size >= 4 ||
                                Object.keys(args).some(key => !['title', 'markdown', 'path', 'documents', 'assets', 'presence'].includes(key))) {
                                send({ requestId: m.requestId, status: 'error', error: 'Markdown page request not permitted' });
                                return;
                            }
                            let fallback = null;
                            try {
                                const session = window.AideWorkbenchMarkdown.create({
                                    title: args.title, markdown: args.markdown, path: args.path, documents: args.documents, assets: args.assets === true, presence: !!b.fileAccess && args.presence === true, scope: services.markdownScope(), valid: () => !invalid(),
                                    emit: (value) => { if (!invalid())
                                        item.port?.postMessage({ protocol: 1, ...value }); },
                                    fallback: (open) => {
                                        fallback = document.createElement('button');
                                        fallback.type = 'button';
                                        fallback.textContent = services.t('打开 Markdown 编辑页');
                                        fallback.onclick = (event) => { if (event.isTrusted && !invalid() && !open())
                                            services.toast(services.t('请允许 Aide 打开新页面后重试')); };
                                        header.append(fallback);
                                    },
                                    removeFallback: () => { fallback?.remove(); fallback = null; },
                                    closed: (id) => { markdownSessions.delete(id); if (!invalid())
                                        item.port?.postMessage({ protocol: 1, event: 'markdown.closed', sessionId: id }); }
                                });
                                markdownSessions.set(session.id, session);
                                send({ requestId: m.requestId, status: 'result', result: { sessionId: session.id, opened: session.opened } });
                            }
                            catch (error) {
                                send({ requestId: m.requestId, status: 'error', error: error.message });
                            }
                            return;
                        }
                        if (m.method === 'markdown.reply') {
                            const args = m.arguments || {}, session = markdownSessions.get(args.sessionId);
                            if (!session || typeof args.ok !== 'boolean' || typeof args.applyId !== 'string' ||
                                !session.reply(args.applyId, args.ok, String(args.error || '').slice(0, 500))) {
                                send({ requestId: m.requestId, status: 'error', error: 'Markdown session is no longer current' });
                                return;
                            }
                            send({ requestId: m.requestId, status: 'result', result: { received: true } });
                            return;
                        }
                        if (terminalClose) {
                            const args = m.arguments;
                            if (plugin.id !== 'terminal' || !args || Object.keys(args).length !== 1 || typeof args.handle !== 'string' || !/^tv_[1-9][0-9]{0,14}$/.test(args.handle)) {
                                send({ requestId: m.requestId, status: 'error', error: 'Terminal viewer close not permitted' });
                                return;
                            }
                            const owned = [...detachedWindows].find(([, record]) => record.handle === args.handle);
                            if (!owned) {
                                send({ requestId: m.requestId, status: 'result', result: { closed: true } });
                                return;
                            }
                            const [key, record] = owned;
                            busy = true;
                            try {
                                await record.close();
                                if (detachedWindows.get(key) === record)
                                    detachedWindows.delete(key);
                                send({ requestId: m.requestId, status: 'result', result: { closed: true } });
                            }
                            catch {
                                send({ requestId: m.requestId, status: 'error', error: 'Could not close the Terminal viewer' });
                            }
                            finally {
                                busy = false;
                            }
                            return;
                        }
                        if (terminalStreamMethod) {
                            const { id, offset, subscription } = m.arguments || {};
                            const start = m.method === 'terminal.output.start';
                            if (plugin.id !== 'terminal' || b.terminalOutput !== true || !Number.isSafeInteger(subscription) || subscription < 1 ||
                                (start && (typeof id !== 'string' || !/^[a-f0-9]{24}$/.test(id) || !Number.isSafeInteger(offset) || offset < 0))) {
                                send({ requestId: m.requestId, status: 'error', error: 'Terminal output request not permitted' });
                                return;
                            }
                            if (start) {
                                item.stopTerminalOutput();
                                terminalOutput = { id, offset, subscription, controller: null };
                                send({ requestId: m.requestId, status: 'result', result: {} });
                                startTerminalOutput(b.instanceId);
                            }
                            else {
                                if (terminalOutput?.subscription === subscription)
                                    item.stopTerminalOutput();
                                send({ requestId: m.requestId, status: 'result', result: {} });
                            }
                            return;
                        }
                        if (m.method === 'speech.local') {
                            if (plugin.workbench.microphone !== true || plugin.workbench.onDeviceSpeech !== true) {
                                send({ requestId: m.requestId, status: 'error', error: 'Speech capability not declared' });
                                return;
                            }
                            if (m.arguments?.action === 'stop') {
                                void item.stopSpeech();
                                send({ requestId: m.requestId, status: 'result', result: { stopped: true } });
                                return;
                            }
                            if (m.arguments?.action !== 'prepare' || m.arguments?.lang !== 'zh-CN') {
                                send({ requestId: m.requestId, status: 'error', error: 'Invalid speech request' });
                                return;
                            }
                            speechStart.hidden = false;
                            send({ requestId: m.requestId, status: 'result', result: { prepared: true } });
                            return;
                        }
                        if (m.method === 'location.prepare') {
                            if (plugin.workbench.geolocation !== true) {
                                send({ requestId: m.requestId, status: 'error', error: 'Location capability not declared' });
                                return;
                            }
                            locationStart.hidden = false;
                            send({ requestId: m.requestId, status: 'result', result: { prepared: true } });
                            return;
                        }
                        if (m.method === 'document.dirty') {
                            item.documentDirty = m.arguments?.dirty === true;
                            send({ requestId: m.requestId, status: 'result', result: { dirty: item.documentDirty } });
                            return;
                        }
                        const documentMethods = ['document.package.info', 'document.package.read', 'document.info', 'document.read', 'document.save.begin', 'document.save.chunk', 'document.save.request', 'document.save.abort', 'document.dirty', 'document.error'];
                        if ((!['tool.call', 'proposal.status', 'file.target', 'file.save', ...(b.fileAccess ? ['files.select'] : []), ...(b.fileAccess && b.document && plugin.id === 'professional-project' ? ['file.save.staged'] : []), ...(['mapcanvas', 'ros-map-editor'].includes(plugin.id) ? ['map.document.bind'] : []), ...(b.viewer ? ['viewer.open'] : []), ...(windowViews.size ? ['window.open'] : []), ...(b.hostComponent === true && plugin.id === 'codex-bridge' ? ['host.component'] : []), ...(b.projectMessages ? ['project.messages'] : []), ...(b.mobileCapture ? ['capture.control', 'capture.network'] : []), ...(b.professionalWorkflow && plugin.id === 'professional-workflow' ? ['workflow.control'] : [])].includes(m.method) && !((services.document || b.fileAccess || ['mapcanvas', 'ros-map-editor'].includes(plugin.id)) && b.document && documentMethods.includes(m.method))) || (m.method === 'tool.call' && !b.tools.includes(m.tool))) {
                            send({ requestId: m.requestId, status: 'error', error: 'Method/tool not permitted' });
                            return;
                        }
                        const wantsViewerWindow = m.method === 'viewer.open' && m.arguments?.openInWindow === true;
                        const wantsSharedWindow = m.method === 'window.open';
                        let popup = null, nativeWindow = null, windowOpened = false, windowKind, windowView;
                        busy = true;
                        try {
                            let args = m.arguments || {};
                            if (wantsViewerWindow || wantsSharedWindow) {
                                if (wantsSharedWindow) {
                                    windowView = args.view;
                                    windowKind = windowViews.get(windowView);
                                    if (!windowKind || Object.keys(args).some(key => key !== 'view' && (windowKind !== 'viewer' || key !== 'viewerPort')) ||
                                        (windowKind === 'viewer' && (!Number.isInteger(args.viewerPort) || args.viewerPort < 1024 || args.viewerPort > 65535)))
                                        throw Error('Window view request not permitted');
                                }
                                else {
                                    if (plugin.id !== 'terminal' || b.viewerWindow !== true || !Number.isInteger(args.port) || args.port < 1024 || args.port > 65535)
                                        throw Error('Viewer window request not permitted');
                                    windowKind = 'viewer';
                                    windowView = 'legacy-viewer-' + args.port;
                                }
                                // Only the matching, unexpired intent may supply the delayed gesture.
                                const reserved = plugin.id === 'terminal' && wantsSharedWindow && windowKind === 'viewer' &&
                                    viewerIntent && typeof m.viewerIntent === 'string' && viewerIntent.nonce === m.viewerIntent;
                                if (reserved) {
                                    const intent = viewerIntent;
                                    viewerIntent = null;
                                    const candidate = nativeViewer();
                                    if (intent.view === windowView && intent.port === args.viewerPort && Date.now() < intent.expires &&
                                        candidate?.viewerOnly === true && typeof candidate.open === 'function')
                                        nativeWindow = candidate;
                                }
                                if (!nativeWindow && navigator.userActivation?.isActive) {
                                    const candidate = window.AideNativeWorkbenchWindow;
                                    if (typeof candidate?.open === 'function' && (!candidate.viewerOnly || windowKind === 'viewer'))
                                        nativeWindow = candidate;
                                    else {
                                        popup = window.open('about:blank', '_blank', 'popup');
                                        if (popup) {
                                            popup.opener = null;
                                            item.pendingViewerPopup = popup;
                                        }
                                    }
                                }
                                if (wantsViewerWindow)
                                    args = { port: args.port, ...((popup || nativeWindow) ? { openInWindow: true } : {}) };
                                else if (windowKind === 'static' && !popup && !nativeWindow) {
                                    send({ requestId: m.requestId, status: 'result', result: { protocol: 1, windowOpened: false } });
                                    return;
                                }
                            }
                            const body = JSON.stringify({ protocol: 1, requestId: m.requestId, method: m.method === 'file.save' ? 'file.save.commit' : m.method, tool: m.tool, arguments: args, attachments: m.attachments || [], proposalId: m.proposalId });
                            if (body.length > (m.method === 'document.save.chunk' ? 800000 : 262144))
                                throw Error('Bridge request too large');
                            if (m.method === 'document.dirty') {
                                item.documentDirty = m.arguments?.dirty === true;
                                send({ requestId: m.requestId, status: 'result', result: { dirty: item.documentDirty } });
                                return;
                            }
                            if (m.method === 'document.error') {
                                send({ requestId: m.requestId, status: 'result', result: { fallback: true } });
                                setTimeout(() => { if (active === item)
                                    close(true, 'error'); }, 0);
                                return;
                            }
                            if (sequenced && (requests >= 100 || Date.now() - renewed > 20 * 60 * 1000)) {
                                terminalOutputPaused = true;
                                // Renewal revokes the previous reader. Keep the subscription and offset until the new instance is known.
                                if (terminalOutput?.controller) {
                                    const controller = terminalOutput.controller;
                                    terminalOutput.controller = null;
                                    controller.abort();
                                }
                                try {
                                    item.inflight = services.api('/plugins/' + encodeURIComponent(plugin.id) + '/workbench/' + b.instanceId + '/renew', { method: 'POST', body: '{}', signal: abort.signal });
                                    const next = await item.inflight;
                                    if (next.protocol !== 1 || !(/^[a-f0-9]{64}$/.test(next.instanceId)))
                                        throw Error('Invalid renewed bridge');
                                    b.instanceId = next.instanceId;
                                    requests = 0;
                                    renewed = Date.now();
                                }
                                catch (error) {
                                    item.stopTerminalOutput(true);
                                    throw error;
                                }
                                finally {
                                    terminalOutputPaused = false;
                                }
                                if (invalid()) {
                                    services.api('/plugins/' + encodeURIComponent(plugin.id) + '/workbench/' + b.instanceId, { method: 'DELETE' }).catch(() => { });
                                    return;
                                }
                                startTerminalOutput(b.instanceId);
                            }
                            requests++;
                            item.inflight = services.api('/plugins/' + encodeURIComponent(plugin.id) + '/workbench/' + b.instanceId + '/call', { method: 'POST', body, signal: abort.signal });
                            const value = await item.inflight;
                            if (invalid())
                                return;
                            if (wantsViewerWindow || wantsSharedWindow) {
                                const result = value.result;
                                if (value.requestId !== m.requestId || value.status !== 'result' || result?.protocol !== 1 || typeof result.url !== 'string')
                                    throw Error('Invalid workbench window response');
                                let route = result.url;
                                if (wantsViewerWindow) {
                                    if (!/^\/plugin-viewer\/[a-f0-9]{64}\/websockify$/.test(route))
                                        throw Error('Invalid viewer response');
                                    route = route.replace(/\/websockify$/, '/window');
                                }
                                else if (windowKind === 'viewer') {
                                    if (!/^\/plugin-viewer\/[a-f0-9]{64}\/window$/.test(route) || result.fallbackUrl !== route.replace(/\/window$/, '/websockify'))
                                        throw Error('Invalid viewer window response');
                                }
                                else if (!/^\/plugin-window\/[a-f0-9]{64}$/.test(route))
                                    throw Error('Invalid detached view route');
                                const terminal = plugin.id === 'terminal' && windowKind === 'viewer';
                                const windowKey = terminal ? 'terminal-viewer:' + String(wantsSharedWindow ? args.viewerPort : args.port) : windowView;
                                let terminalViewerHandle;
                                if (nativeWindow) {
                                    const opened = await nativeWindow.open(route);
                                    if (opened?.id) {
                                        const closing = async () => { await nativeWindow.close(opened.id); };
                                        if (invalid()) {
                                            void closing().catch(() => { });
                                            return;
                                        }
                                        terminalViewerHandle = rememberWindow(windowKey, closing, terminal);
                                        windowOpened = true;
                                    }
                                }
                                else if (popup && !popup.closed) {
                                    popup.location.replace(route);
                                    terminalViewerHandle = rememberWindow(windowKey, async () => {
                                        if (terminal && !popup.closed)
                                            popup.postMessage({ type: 'aide.terminal.viewer.close', route }, '*');
                                        popup.close();
                                        if (terminal) {
                                            for (let attempt = 0; attempt < 20 && !popup.closed; attempt++)
                                                await new Promise(resolve => setTimeout(resolve, 50));
                                            if (!popup.closed)
                                                throw Error('Terminal viewer popup did not close');
                                        }
                                    }, terminal);
                                    windowOpened = true;
                                }
                                if (wantsSharedWindow)
                                    value.result = { protocol: 1, windowOpened, ...(terminalViewerHandle ? { terminalViewerHandle } : {}), ...(!windowOpened && windowKind === 'viewer' ? { fallbackUrl: result.fallbackUrl } : {}) };
                                else
                                    result.windowOpened = windowOpened;
                            }
                            if (m.method === 'file.save' && value.hash) {
                                value.requestId = m.requestId;
                                value.status = 'result';
                                value.result = { saved: true, hash: value.hash };
                            }
                            if ((m.method === 'map.document.bind' || (m.method === 'files.select' && m.arguments?.action === 'bind')) && value.status === 'result') {
                                b.document = true;
                                documentSave.hidden = true;
                                documentSave.title = String(value.result?.source || '') + ' / ' + String(value.result?.path || '');
                                if (m.method === 'files.select')
                                    documentSave.textContent = services.t('保存到所选文件');
                            }
                            if (m.method === 'files.select' && m.arguments?.action === 'clear' && value.status === 'result') {
                                b.document = false;
                                documentSave.hidden = true;
                            }
                            send(value);
                            if (value.status === 'result' && m.method === 'document.save.begin')
                                item.documentDirty = true;
                            if (value.status === 'result' && m.method === 'document.save.abort') {
                                item.documentDirty = false;
                                documentSave.hidden = true;
                            }
                            if (value.status === 'result' && m.method === 'document.save.request') {
                                item.documentDirty = true;
                                documentSave.hidden = false;
                                notice.textContent = services.t('插件已准备修改，请点击保存到原文件');
                            }
                            if (value.status === 'result' && m.method === 'file.save.staged' && value.result?.saved) {
                                item.documentDirty = false;
                                documentSave.hidden = true;
                                notice.textContent = services.t('文件已保存');
                            }
                            if (value.status === 'proposal_pending') {
                                item.proposal = value.proposalId;
                                item.proposalSignature = '';
                                review.hidden = false;
                                review.onclick = async () => { if (invalid())
                                    return; item.reviewing = true; host.hidden = true; reviewBack.hidden = false; try {
                                    await services.reviewProposal?.(value.sessionId);
                                }
                                catch (error) {
                                    resumeReview();
                                    services.toast(error.message);
                                } };
                            }
                        }
                        catch (error) {
                            send({ requestId: m.requestId, status: 'error', error: error.message });
                        }
                        finally {
                            if (popup && !windowOpened)
                                popup.close();
                            if (item.pendingViewerPopup === popup)
                                item.pendingViewerPopup = null;
                            item.inflight = null;
                            busy = false;
                        }
                    };
                    documentSave.onclick = async (event) => {
                        if (!event.isTrusted || invalid() || busy || item.inflight || documentSave.disabled)
                            return;
                        busy = true;
                        documentSave.disabled = true;
                        try {
                            if (requests >= 100 || Date.now() - renewed > 20 * 60 * 1000) {
                                const next = await services.api('/plugins/' + encodeURIComponent(plugin.id) + '/workbench/' + b.instanceId + '/renew', { method: 'POST', body: '{}', signal: abort.signal });
                                if (!(/^[a-f0-9]{64}$/.test(next.instanceId)))
                                    throw Error('Invalid renewed bridge');
                                b.instanceId = next.instanceId;
                                requests = 0;
                                renewed = Date.now();
                            }
                            item.inflight = services.api('/plugins/' + encodeURIComponent(plugin.id) + '/workbench/' + b.instanceId + '/call', { method: 'POST', body: JSON.stringify({ protocol: 1, requestId: 'user_save_' + Date.now(), method: 'document.save.commit', arguments: {} }), signal: abort.signal });
                            const saved = await item.inflight;
                            requests++;
                            if (invalid())
                                return;
                            if (!saved.result?.saved)
                                throw Error('Save did not complete');
                            item.documentDirty = false;
                            documentSave.hidden = true;
                            notice.textContent = services.t('文件已保存');
                            sendDocumentEvent(saved.result);
                            if (saved.result.warning)
                                services.toast(saved.result.warning);
                        }
                        catch (error) {
                            if (!invalid())
                                services.toast(error.message);
                        }
                        finally {
                            item.inflight = null;
                            busy = false;
                            documentSave.disabled = false;
                        }
                    };
                    const sendDocumentEvent = (result) => { if (!invalid())
                        item.port?.postMessage({ protocol: 1, event: 'document.saved', result }); };
                    item.port.start();
                    frame.contentWindow.postMessage({ type: 'aide.workbench.connect', protocol: 1, pluginId: plugin.id, tools: b.tools, capabilities: [...(plugin.workbench.geolocation === true ? ['location.device'] : []), ...(plugin.workbench.microphone === true && plugin.workbench.onDeviceSpeech === true ? ['speech.local'] : []), ...(b.hostComponent === true && plugin.id === 'codex-bridge' ? ['host.component.codex-bridge'] : []), ...(b.viewer === true && b.viewerWindow === true && plugin.id === 'terminal' ? ['viewer.window'] : []), ...(plugin.id === 'terminal' && views.some((view) => view.kind === 'viewer') ? ['terminal.viewer.close'] : []), ...(windowViews.size ? ['window.open'] : []), ...(terminalViewerIntent ? ['terminal.viewer.intent'] : []), ...(b.terminalOutput === true && plugin.id === 'terminal' ? ['terminal.output'] : []), 'bridge.renew', 'daemon.detach', 'file.manual-save', 'markdown.live', 'markdown.links', 'markdown.render', 'markdown.assets', ...(plugin.id === 'professional-project' ? ['file.pp365-save', 'file.large-proposal'] : []), ...(b.fileAccess && plugin.id === 'professional-project' ? ['file.staged-save', 'file.pp-stream'] : []), ...(b.fileAccess ? ['files.select', 'file.revision', ...(sequenced ? ['file.presence', 'markdown.presence'] : [])] : []), ...(b.projectMessages ? ['project.messages'] : []), ...(b.mobileCapture ? ['capture.auto-network'] : []), ...(b.mobileCapture ? ['capture', ...(b.mobileCaptureVersion >= 2 ? ['capture.locations', 'capture.unclassified', ...(b.mobileCaptureVersion >= 3 ? ['capture.person-binding'] : [])] : [])] : []), ...(b.document ? ['document.read', 'document.save'] : [])], selection: selection(services.selection) }, '*', [channel.port2]);
                };
            }
            frame.src = result.url;
            return true;
        }
        catch (error) {
            if (active === item) {
                close(true, 'error');
                if (error.name !== 'AbortError')
                    services.toast(error.message);
            }
            return false;
        }
    }
    async function preload(plugin, services) {
        if (services.blocked() || !plugin.enabled || plugin.error || plugin.workbench?.protocol !== 1)
            return false;
        if (active?.preloaded && active.plugin.id === plugin.id)
            return true;
        if (active)
            return active.preloaded ? (close(true, 'preload'), open(plugin, { ...services, openPage: null, preloading: true })) : false;
        return open(plugin, { ...services, openPage: null, preloading: true });
    }
    function reveal(id) {
        if (!active?.preloaded || active.plugin.id !== id)
            return false;
        clearTimeout(active.preloadTimer);
        active.preloaded = false;
        active.host.hidden = false;
        active.closeButton?.focus();
        return true;
    }
    document.addEventListener('keydown', (e) => { if (active && !active.reviewing && e.key === 'Escape' && !document.querySelector('dialog[open]')) {
        e.preventDefault();
        const page = active.services.inPage;
        if (close() !== false && page)
            window.close();
    } });
    window.addEventListener('beforeunload', (event) => { if (active?.documentDirty) {
        event.preventDefault();
        event.returnValue = '';
    } });
    window.addEventListener('pagehide', () => close(true, 'unload'));
    window.AidePluginWorkbench = { open, preload, reveal, close, selection, isDirty: () => active?.documentDirty === true, prepareFileOpen() { if (!active?.services.document)
            return true; return close(false, 'replace') !== false; } };
})();
function uiTextPluginWorkbench(key, ...values) { return globalThis.window?.aideI18n?.t(key, ...values) ?? String(key).replace(/\{(\d+)\}/g, (match, index) => index < values.length ? String(values[index]) : match); }
