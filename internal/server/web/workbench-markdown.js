"use strict";
(() => {
    'use strict';
    const limit = 131072, channelName = (id) => 'aide-workbench-markdown-' + id;
    const validId = (id) => typeof id === 'string' && /^[a-f0-9]{32}$/.test(id);
    const validText = (value) => typeof value === 'string' && value.length <= limit;
    function route() {
        const id = new URLSearchParams(location.hash.slice(1)).get('workbenchMarkdown');
        return validId(id) ? id : null;
    }
    function create(options) {
        if (!validText(options.markdown) || typeof options.title !== 'string' || !options.title || options.title.length > 160 || !options.valid())
            throw Error('Invalid Markdown document');
        if (typeof BroadcastChannel === 'undefined')
            throw Error('Markdown pages are unavailable in this browser');
        const id = crypto.randomUUID().replace(/-/g, ''), channel = new BroadcastChannel(channelName(id));
        let version = 0, markdown = options.markdown, closed = false, pending = '', proposed = '', timer;
        let seen = Date.now();
        const expiry = setInterval(() => { if (!options.valid() || Date.now() - seen > 180000)
            close(); }, 30000);
        const send = (message) => channel.postMessage(message);
        const close = () => {
            if (closed)
                return;
            closed = true;
            clearTimeout(timer);
            clearInterval(expiry);
            send({ type: 'closed' });
            channel.close();
            options.removeFallback?.();
            options.closed?.(id);
        };
        const fail = (request, error) => send({ type: 'result', request, ok: false, error, version });
        channel.onmessage = (event) => {
            const m = event.data;
            if (closed || !m || typeof m !== 'object')
                return;
            if (!options.valid()) {
                close();
                return;
            }
            seen = Date.now();
            if (m.type === 'ping' && m.scope === options.scope) {
                send({ type: 'pong' });
                return;
            }
            if (m.type === 'hello') {
                if (typeof m.scope !== 'string' || m.scope !== options.scope) {
                    send({ type: 'unavailable' });
                    return;
                }
                send({ type: 'state', title: options.title, markdown, version });
                return;
            }
            if (m.type === 'bye' && m.scope === options.scope) {
                close();
                return;
            }
            if (m.type !== 'apply' || m.scope !== options.scope || typeof m.request !== 'string' || !/^[a-f0-9]{32}$/.test(m.request))
                return;
            if (!validText(m.markdown) || m.version !== version || pending) {
                fail(m.request, '文档版本已变化，请重新打开后核对。');
                return;
            }
            pending = m.request;
            proposed = m.markdown;
            timer = setTimeout(() => { if (pending) {
                const request = pending;
                pending = '';
                fail(request, '回传超时，请先核对项目草稿。');
            } }, 320000);
            options.emit({ event: 'markdown.apply', sessionId: id, applyId: pending, markdown: m.markdown });
        };
        function reply(applyId, ok, error, submitted) {
            if (closed || !pending || pending !== applyId || !options.valid())
                return false;
            clearTimeout(timer);
            pending = '';
            if (ok && validText(submitted)) {
                markdown = submitted;
                version++;
                send({ type: 'result', request: applyId, ok: true, version });
            }
            else
                fail(applyId, error || '回传失败，请核对项目草稿。');
            return true;
        }
        const url = new URL('/workbench-markdown/', location.origin);
        url.hash = 'workbenchMarkdown=' + id;
        const open = () => {
            if (!options.valid()) {
                close();
                return false;
            }
            const page = window.open(url.href, '_blank');
            if (page) {
                page.opener = null;
                options.removeFallback?.();
                return true;
            }
            return false;
        };
        let opened = false;
        if (navigator.userActivation?.isActive)
            opened = open();
        if (!opened)
            options.fallback(open);
        return { id, opened, close, reply: (applyId, ok, error) => reply(applyId, ok, error, proposed) };
    }
    function start(options) {
        const id = route();
        if (!id)
            return false;
        document.body.classList.add('file-view-mode');
        const page = document.createElement('section');
        page.className = 'file-view md-split workbench-markdown-page';
        const head = document.createElement('header');
        head.className = 'file-view-head';
        const heading = document.createElement('div');
        heading.className = 'file-view-head-path';
        const eyebrow = document.createElement('div');
        eyebrow.className = 'sheet-eyebrow';
        eyebrow.textContent = 'MARKDOWN';
        const title = document.createElement('strong');
        title.textContent = options.t('文档');
        heading.append(eyebrow, title);
        const actions = document.createElement('div');
        actions.className = 'file-view-head-actions';
        const status = document.createElement('span');
        status.className = 'muted';
        status.setAttribute('role', 'status');
        status.textContent = options.t('正在连接工作台…');
        const apply = document.createElement('button');
        apply.type = 'button';
        apply.className = 'primary';
        apply.textContent = options.t('应用到工作台');
        apply.disabled = true;
        const close = document.createElement('button');
        close.type = 'button';
        close.className = 'quiet';
        close.textContent = options.t('关闭编辑页');
        actions.append(status, apply, close);
        head.append(heading, actions);
        const editor = document.createElement('textarea');
        editor.className = 'file-view-editor';
        editor.spellcheck = false;
        editor.readOnly = true;
        editor.setAttribute('aria-label', options.t('Markdown 源码'));
        const preview = document.createElement('div');
        preview.className = 'file-view-preview md-body';
        preview.setAttribute('aria-label', options.t('实时预览'));
        const sourcePane = document.createElement('section');
        sourcePane.className = 'workbench-markdown-pane';
        const previewPane = document.createElement('section');
        previewPane.className = 'workbench-markdown-pane';
        const sourceLabel = document.createElement('div');
        sourceLabel.className = 'workbench-markdown-label';
        sourceLabel.textContent = options.t('Markdown 源码');
        const previewLabel = document.createElement('div');
        previewLabel.className = 'workbench-markdown-label';
        previewLabel.textContent = options.t('实时预览');
        sourcePane.append(sourceLabel, editor);
        previewPane.append(previewLabel, preview);
        page.append(head, sourcePane, previewPane);
        document.body.append(page);
        const channel = new BroadcastChannel(channelName(id)), storageKey = 'aide-workbench-markdown-draft-' + id;
        let version = -1, base = '', connected = false, pending = '', initialized = false, closing = false, lastContact = Date.now(), renderTimer;
        const allowedImages = new Set();
        const render = () => {
            // Template contents are inert until inserted. A transient document has
            // no filesystem base, so relative images cannot resolve to host APIs.
            const template = document.createElement('template');
            template.innerHTML = options.render(editor.value);
            template.content.querySelectorAll('img[data-aide-preview-src]').forEach(img => {
                const src = img.getAttribute('data-aide-preview-src') || '';
                img.removeAttribute('data-aide-preview-src');
                if (/^data:image\/(?:png|jpeg|gif|webp);base64,/i.test(src)) {
                    img.setAttribute('src', src);
                    return;
                }
                let remote = null;
                try {
                    const url = new URL(src);
                    if (url.protocol === 'https:' && !url.username && !url.password)
                        remote = url;
                }
                catch { }
                if (!remote) {
                    img.removeAttribute('src');
                    return;
                }
                const address = remote.href;
                img.removeAttribute('src');
                img.setAttribute('referrerpolicy', 'no-referrer');
                if (allowedImages.has(address)) {
                    img.setAttribute('src', address);
                    return;
                }
                const load = document.createElement('button');
                load.type = 'button';
                load.className = 'quiet quiet-sm';
                load.textContent = options.t('加载远程图片') + ' · ' + remote.host;
                load.title = address;
                load.onclick = () => { allowedImages.add(address); img.setAttribute('src', address); load.replaceWith(img); };
                img.replaceWith(load);
            });
            preview.replaceChildren(template.content);
        };
        preview.addEventListener('click', (event) => {
            const link = event.target?.closest?.('a[href]');
            if (!link)
                return;
            const href = link.getAttribute('href') || '';
            event.preventDefault();
            if (href.startsWith('#')) {
                let id = '';
                try {
                    id = decodeURIComponent(href.slice(1));
                }
                catch {
                    return;
                }
                const target = [...preview.querySelectorAll('[id]')].find(el => el.id === id);
                target?.scrollIntoView({ block: 'start' });
                return;
            }
            if (/^https?:\/\//i.test(href)) {
                const tab = window.open(href, '_blank', 'noopener');
                if (tab)
                    tab.opener = null;
            }
        });
        const draft = () => { try {
            sessionStorage.setItem(storageKey, JSON.stringify({ text: editor.value, base, version }));
        }
        catch { } };
        const changed = () => editor.value !== base;
        const disconnect = () => { connected = false; apply.disabled = true; status.textContent = options.t('工作台已断开，草稿可复制'); };
        const hello = () => { if (!options.blocked())
            channel.postMessage({ type: 'hello', scope: options.scope() }); };
        channel.onmessage = (event) => {
            const m = event.data;
            if (!m || options.blocked())
                return;
            lastContact = Date.now();
            if (m.type === 'state' && validText(m.markdown) && Number.isSafeInteger(m.version) && typeof m.title === 'string') {
                if (initialized)
                    return;
                initialized = true;
                connected = true;
                version = m.version;
                base = m.markdown;
                title.textContent = m.title;
                document.title = m.title + ' · aide';
                let saved = null;
                try {
                    saved = JSON.parse(sessionStorage.getItem(storageKey) || 'null');
                }
                catch { }
                const stale = validText(saved?.text) && saved.base !== base;
                editor.value = validText(saved?.text) ? saved.text : base;
                editor.readOnly = false;
                apply.disabled = !changed();
                status.textContent = options.t(stale ? '草稿来自旧版本，请核对后应用' : changed() ? '有未应用修改' : '已连接工作台');
                render();
            }
            else if (m.type === 'result' && m.request === pending) {
                pending = '';
                if (m.ok && Number.isSafeInteger(m.version)) {
                    version = m.version;
                    base = editor.value;
                    try {
                        sessionStorage.removeItem(storageKey);
                    }
                    catch { }
                    status.textContent = options.t('已应用到工作台草稿');
                }
                else
                    status.textContent = String(m.error || options.t('回传失败'));
                apply.disabled = !connected || !changed();
                editor.readOnly = !connected;
            }
            else if (m.type === 'closed' || m.type === 'unavailable')
                disconnect();
        };
        let scrollTarget = null;
        const syncScroll = (from, to) => {
            if (scrollTarget === from) {
                scrollTarget = null;
                return;
            }
            const range = from.scrollHeight - from.clientHeight, other = to.scrollHeight - to.clientHeight;
            if (range <= 0 || other <= 0)
                return;
            const next = Math.round(from.scrollTop / range * other);
            if (Math.abs(to.scrollTop - next) < 2)
                return;
            scrollTarget = to;
            to.scrollTop = next;
        };
        editor.addEventListener('scroll', () => syncScroll(editor, preview), { passive: true });
        preview.addEventListener('scroll', () => syncScroll(preview, editor), { passive: true });
        editor.addEventListener('input', () => {
            if (editor.value.length > limit)
                editor.value = editor.value.slice(0, limit);
            draft();
            apply.disabled = !connected || !changed();
            if (connected)
                status.textContent = options.t(changed() ? '有未应用修改' : '已连接工作台');
            clearTimeout(renderTimer);
            renderTimer = setTimeout(render, 150);
        });
        apply.onclick = () => {
            if (!connected || pending || !changed() || options.blocked())
                return;
            pending = crypto.randomUUID().replace(/-/g, '');
            editor.readOnly = true;
            apply.disabled = true;
            status.textContent = options.t('正在回传…');
            channel.postMessage({ type: 'apply', request: pending, markdown: editor.value, version, scope: options.scope() });
        };
        close.onclick = () => { if (changed() && !confirm(options.t('还有未应用的修改，确定关闭？')))
            return; closing = true; channel.postMessage({ type: 'bye', scope: options.scope() }); try {
            sessionStorage.removeItem(storageKey);
        }
        catch { } channel.close(); window.close(); };
        window.addEventListener('beforeunload', event => { if (!closing && changed()) {
            event.preventDefault();
            event.returnValue = '';
        } });
        window.addEventListener('keydown', event => { if ((event.metaKey || event.ctrlKey) && event.key.toLowerCase() === 's') {
            event.preventDefault();
            apply.click();
        } });
        let attempts = 0, ticks = 0, lockedText = null;
        const heartbeat = setInterval(() => {
            if (options.blocked()) {
                if (initialized && lockedText === null) {
                    lockedText = editor.value;
                    try {
                        sessionStorage.removeItem(storageKey);
                    }
                    catch { }
                    editor.value = '';
                    preview.replaceChildren();
                    title.textContent = options.t('文档');
                    editor.readOnly = true;
                    disconnect();
                }
                return;
            }
            if (lockedText !== null) {
                editor.value = lockedText;
                lockedText = null;
                draft();
                render();
                disconnect();
            }
            if (++ticks % 10 !== 0)
                return;
            if (!initialized) {
                hello();
                if (++attempts === 6) {
                    disconnect();
                    editor.readOnly = true;
                }
            }
            else if (connected) {
                if (Date.now() - lastContact > 45000) {
                    const uncertain = !!pending;
                    pending = '';
                    editor.readOnly = false;
                    disconnect();
                    if (uncertain)
                        status.textContent = options.t('连接中断，请核对回传结果');
                }
                else
                    channel.postMessage({ type: 'ping', scope: options.scope() });
            }
        }, 1000);
        hello();
        window.addEventListener('pagehide', () => { clearInterval(heartbeat); clearTimeout(renderTimer); channel.close(); }, { once: true });
        return true;
    }
    window.AideWorkbenchMarkdown = Object.freeze({ route, create, start });
})();
