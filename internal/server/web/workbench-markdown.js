"use strict";
(() => {
    'use strict';
    const channelName = (id) => 'aide-workbench-markdown-' + id;
    const validId = (id) => typeof id === 'string' && /^[a-f0-9]{32}$/.test(id);
    const validText = (value) => typeof value === 'string';
    const validDocumentPath = (value) => typeof value === 'string' && value.length <= 16384 &&
        /\.md$/i.test(value) && !/[\x00-\x1f\\?#%:]/.test(value) &&
        value.split('/').every(part => !!part && part !== '.' && part !== '..');
    function resolveDocumentLink(from, href) {
        if (!validDocumentPath(from) || typeof href !== 'string' || href.length > 16384)
            return null;
        const split = href.indexOf('#'), raw = split < 0 ? href : href.slice(0, split);
        let target, anchor;
        try {
            target = decodeURIComponent(raw);
            anchor = split < 0 ? '' : decodeURIComponent(href.slice(split + 1));
        }
        catch {
            return null;
        }
        if (!target || target.startsWith('/') || /[\x00-\x1f\\?#%:]/.test(target))
            return null;
        const parts = from.split('/');
        parts.pop();
        for (const part of target.split('/')) {
            if (part === '.')
                continue;
            if (part === '..') {
                if (!parts.length)
                    return null;
                parts.pop();
            }
            else if (part)
                parts.push(part);
            else
                return null;
        }
        const path = parts.join('/');
        return validDocumentPath(path) ? { path, anchor } : null;
    }
    // Resolve only virtual, document-relative attachment paths. The workbench
    // owns their bytes and decides whether each path exists.
    function resolveAsset(from, href) {
        if (!validDocumentPath(from) || typeof href !== 'string' || href.length > 16384 || /^[a-z][a-z0-9+.-]*:|^[\/\\]|[\\?#]/i.test(href))
            return null;
        const parts = from.split('/');
        parts.pop();
        for (const raw of href.split('/')) {
            let part;
            try {
                part = decodeURIComponent(raw);
            }
            catch {
                return null;
            }
            if (!part || /[\/\\\x00-\x1f\x7f%:?#]/.test(part))
                return null;
            if (part === '..') {
                if (!parts.length)
                    return null;
                parts.pop();
            }
            else if (part !== '.')
                parts.push(part);
        }
        if (parts.length < 2 || !parts[parts.length - 2].endsWith('.assets'))
            return null;
        return parts.join('/');
    }
    function linkedDocuments(options) {
        if (options.documents === undefined) {
            if (options.path !== undefined && !validDocumentPath(options.path))
                throw Error('Invalid Markdown path');
            return null;
        }
        if (!validDocumentPath(options.path) || !Array.isArray(options.documents) || !options.documents.length)
            throw Error('Invalid linked Markdown documents');
        const docs = new Map();
        for (const doc of options.documents) {
            if (!doc || !validDocumentPath(doc.path) || docs.has(doc.path) || typeof doc.title !== 'string' || !doc.title || doc.title.length > 160 || !validText(doc.markdown))
                throw Error('Invalid linked Markdown document');
            docs.set(doc.path, { path: doc.path, title: doc.title, markdown: doc.markdown });
        }
        if (docs.get(options.path)?.markdown !== options.markdown)
            throw Error('Initial Markdown document does not match');
        return docs;
    }
    // Render a bounded, read-only preview with the same parser and diagram
    // renderer as the native Markdown page. The plugin never receives host DOM.
    async function preview(markdown, render, diagrams) {
        if (!validText(markdown))
            throw Error('Invalid Markdown preview');
        const host = document.createElement('div');
        host.innerHTML = render(markdown);
        await diagrams(host);
        // SVG stays inert in the opaque plugin frame. The native renderer owns
        // Mermaid configuration and sanitization.
        for (const diagram of host.querySelectorAll('div.mermaid')) {
            const svg = diagram.querySelector('svg');
            if (!svg)
                continue;
            // Mermaid uses percentage widths in the native page. Give the standalone
            // SVG its viewBox dimensions so an <img> retains the native diagram scale.
            const copy = svg.cloneNode(true);
            const bounds = (copy.getAttribute('viewBox') || '').trim().split(/[\s,]+/).map(Number);
            if (bounds.length === 4 && Number.isFinite(bounds[2]) && Number.isFinite(bounds[3]) && bounds[2] > 0 && bounds[3] > 0) {
                copy.setAttribute('width', String(bounds[2]));
                copy.setAttribute('height', String(bounds[3]));
            }
            const image = document.createElement('img');
            image.alt = 'Mermaid 流程图';
            image.src = 'data:image/svg+xml;charset=utf-8,' + encodeURIComponent(copy.outerHTML);
            const frame = document.createElement('div');
            frame.className = 'aide-native-diagram';
            frame.append(image);
            diagram.replaceWith(frame);
        }
        const html = host.innerHTML;
        return html;
    }
    function route() {
        const id = new URLSearchParams(location.hash.slice(1)).get('workbenchMarkdown');
        return validId(id) ? id : null;
    }
    function create(options) {
        if (!validText(options.markdown) || typeof options.title !== 'string' || !options.title || options.title.length > 160 || !options.valid())
            throw Error('Invalid Markdown document');
        const documents = linkedDocuments(options);
        if (typeof BroadcastChannel === 'undefined')
            throw Error('Markdown pages are unavailable in this browser');
        const id = crypto.randomUUID().replace(/-/g, ''), channel = new BroadcastChannel(channelName(id));
        let version = 0, markdown = options.markdown, closed = false, pending = '', proposed = '', proposedPath = '', timer;
        let seen = Date.now();
        const expiry = setInterval(() => { if (!options.valid() || Date.now() - seen > 180000)
            close(); }, 30000);
        const send = (message) => channel.postMessage(message);
        const assetRequests = new Map();
        function assetReply(request, result, error) {
            const timer = assetRequests.get(request);
            if (!timer || closed || !options.valid())
                return false;
            clearTimeout(timer);
            assetRequests.delete(request);
            send({ type: 'asset.result', request, result, error });
            return true;
        }
        const close = () => {
            if (closed)
                return;
            closed = true;
            clearTimeout(timer);
            clearInterval(expiry);
            for (const t of assetRequests.values())
                clearTimeout(t);
            assetRequests.clear();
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
                send({ type: 'state', title: options.title, markdown, version, ...(options.path ? { path: options.path } : {}), ...(documents ? { documents: [...documents.values()] } : {}), assets: options.assets === true, presence: options.presence === true });
                return;
            }
            if (m.type === 'presence' && options.presence === true && m.scope === options.scope) {
                if (documents && !documents.has(m.documentPath) || typeof m.preview !== 'string' || m.preview.length > 200 ||
                    !Number.isSafeInteger(m.start) || !Number.isSafeInteger(m.end) || m.start < 0 || m.end < m.start)
                    return;
                options.emit({ event: 'markdown.presence', sessionId: id, documentPath: documents ? m.documentPath : options.path,
                    away: m.away === true, typing: m.typing === true, preview: m.typing === true ? m.preview : '', start: m.start, end: m.end });
                return;
            }
            if (m.type === 'bye' && m.scope === options.scope) {
                close();
                return;
            }
            if (m.type === 'asset' && options.assets === true && m.scope === options.scope && typeof m.request === 'string' && /^[a-f0-9]{32}$/.test(m.request)) {
                const a = m.arguments || {};
                if (!['begin', 'chunk', 'finish', 'abort', 'read'].includes(a.op) || assetRequests.size >= 4 || assetRequests.has(m.request) ||
                    JSON.stringify(a).length > 180000) {
                    send({ type: 'asset.result', request: m.request, error: 'Invalid attachment request' });
                    return;
                }
                if ((a.op === 'begin' || a.op === 'read') && (typeof a.path !== 'string' || resolveAsset('document.md', a.path) !== a.path)) {
                    send({ type: 'asset.result', request: m.request, error: 'Invalid attachment path' });
                    return;
                }
                const t = setTimeout(() => assetReply(m.request, undefined, 'Attachment request timed out'), 180000);
                assetRequests.set(m.request, t);
                options.emit({ event: 'markdown.asset', sessionId: id, request: m.request, arguments: a });
                return;
            }
            if (m.type !== 'apply' || m.scope !== options.scope || typeof m.request !== 'string' || !/^[a-f0-9]{32}$/.test(m.request))
                return;
            if (!validText(m.markdown) || m.version !== version || pending || (documents && !documents.has(m.documentPath))) {
                fail(m.request, '文档版本已变化，请重新打开后核对。');
                return;
            }
            pending = m.request;
            proposed = m.markdown;
            proposedPath = documents ? m.documentPath : '';
            timer = setTimeout(() => { if (pending) {
                const request = pending;
                pending = '';
                fail(request, '回传超时，请先核对项目草稿。');
            } }, 320000);
            options.emit({ event: 'markdown.apply', sessionId: id, applyId: pending, markdown: m.markdown, ...(documents ? { documentPath: proposedPath } : {}) });
        };
        function reply(applyId, ok, error, submitted) {
            if (closed || !pending || pending !== applyId || !options.valid())
                return false;
            clearTimeout(timer);
            pending = '';
            if (ok && validText(submitted)) {
                if (documents) {
                    const doc = documents.get(proposedPath);
                    if (!doc) {
                        fail(applyId, '文档已变化。');
                        return false;
                    }
                    doc.markdown = submitted;
                    if (proposedPath === options.path)
                        markdown = submitted;
                }
                else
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
        return { id, opened, close, assetReply, reply: (applyId, ok, error) => reply(applyId, ok, error, proposed) };
    }
    function start(options) {
        const id = route();
        if (!id)
            return false;
        document.body.classList.add('file-view-mode');
        const page = document.createElement('section');
        page.className = 'file-view md-split workbench-markdown-page';
        // Share the file view's controls and editor components. The document is
        // backed by the workbench, so saving sends a draft through the bridge.
        const nativeHead = document.querySelector('#file-view .file-view-head');
        if (!nativeHead)
            throw Error('Markdown file view is unavailable');
        const head = nativeHead.cloneNode(true);
        const control = (name) => head.querySelector('[id="' + name + '"]');
        const title = control('file-view-path');
        const modeSwitch = control('file-view-mode-switch');
        const edit = control('fv-edit'), read = control('fv-preview');
        const scrollLock = control('file-view-scroll-lock');
        const apply = control('file-view-save');
        const exportButton = control('file-view-export-pdf');
        const historyButton = control('file-view-history');
        const auto = control('file-view-autosave');
        const close = control('file-view-back');
        const language = head.querySelector('[data-language-selector]');
        // Clones must not share IDs or native file handlers with the hidden view.
        head.querySelectorAll('*').forEach(node => {
            node.removeAttribute('id');
            for (const attr of [...node.attributes])
                if (attr.name.startsWith('data-i18n-'))
                    node.removeAttribute(attr.name);
        });
        const label = (node, text) => { node.title = options.t(text); node.setAttribute('aria-label', options.t(text)); };
        const heading = head.querySelector('.file-view-head-path');
        head.querySelector('.ro-badge')?.remove();
        title.textContent = options.t('文档');
        const status = document.createElement('span');
        status.className = 'workbench-markdown-status muted';
        status.setAttribute('role', 'status');
        status.textContent = options.t('正在连接工作台…');
        heading.append(status);
        modeSwitch.classList.remove('hidden');
        scrollLock.classList.remove('hidden');
        exportButton.classList.remove('hidden');
        historyButton.hidden = false;
        label(edit, '编辑');
        label(read, '预览');
        label(apply, '应用到工作台');
        label(exportButton, '导出');
        label(historyButton, '本次编辑版本');
        label(close, '关闭编辑页');
        language.value = window.aideUI?.get('language') || 'system';
        language.dataset.languageBound = 'true';
        language.addEventListener('change', () => window.aideUI?.set('language', language.value));
        window.addEventListener('aide:language', () => { language.value = window.aideUI?.get('language') || 'system'; });
        apply.disabled = true;
        auto.setAttribute('role', 'switch');
        auto.setAttribute('aria-checked', 'false');
        const autoLabel = document.createElement('span');
        autoLabel.textContent = options.t('自动应用');
        const rail = document.createElement('span');
        rail.className = 'file-autosave-rail';
        rail.setAttribute('aria-hidden', 'true');
        rail.append(document.createElement('i'));
        auto.replaceChildren(autoLabel, rail);
        label(auto, '自动应用到工作台草稿');
        const editor = document.createElement('textarea');
        editor.className = 'file-view-editor';
        editor.spellcheck = false;
        editor.readOnly = true;
        editor.setAttribute('aria-label', options.t('Markdown 源码'));
        const preview = document.createElement('div');
        preview.className = 'file-view-preview md-body workbench-markdown-preview';
        preview.setAttribute('aria-label', options.t('实时预览'));
        const sourcePane = document.createElement('section');
        sourcePane.className = 'workbench-markdown-pane';
        sourcePane.append(editor);
        page.append(head, sourcePane, preview);
        document.body.append(page);
        window.AideTextEditor?.mount(editor, 'markdown');
        let previewOnly = false, lockedScroll = false, autoApply = false, needsReview = false, autoTimer;
        let afterApply = null;
        let refreshMode = null;
        const setMode = (only) => {
            previewOnly = only;
            page.classList.toggle('md-split', !only);
            sourcePane.hidden = only;
            scrollLock.hidden = only;
            const toolbar = page.querySelector('.md-media-toolbar');
            if (toolbar)
                toolbar.hidden = only;
            edit.classList.toggle('active', !only);
            read.classList.toggle('active', only);
            if (only)
                setScrollLock(false);
            refreshMode?.();
        };
        const setScrollLock = (enabled) => {
            lockedScroll = enabled;
            scrollLock.classList.toggle('locked', enabled);
            scrollLock.setAttribute('aria-pressed', String(enabled));
            label(scrollLock, enabled ? '解锁滚动' : '锁定滚动');
        };
        edit.onclick = () => setMode(false);
        read.onclick = () => setMode(true);
        scrollLock.onclick = () => setScrollLock(!lockedScroll);
        setMode(false);
        setScrollLock(false);
        const channel = new BroadcastChannel(channelName(id)), storageKey = 'aide-workbench-markdown-draft-' + id;
        let version = -1, base = '', connected = false, pending = '', initialized = false, closing = false, lastContact = Date.now(), renderTimer;
        let documents = null, currentPath = '';
        let presenceEnabled = false;
        const drafts = new Map();
        const stalePaths = new Set();
        const views = new Map();
        const viewKey = () => currentPath || 'document.md';
        const view = () => {
            const key = viewKey();
            let result = views.get(key);
            if (!result) {
                result = { spec: { root: 'workbench', path: key }, comments: [], revision: 0, rendered: null, history: [] };
                views.set(key, result);
            }
            return result;
        };
        const rememberVersion = (text) => {
            const history = view().history;
            if (history[0]?.text === text)
                return;
            history.unshift({ text, time: Date.now() });
            if (history.length > 20)
                history.pop();
        };
        // Review is local to this open editor. It never writes sidecar files into
        // the workspace or sends comment content to the plugin.
        const reviewOptions = () => {
            const key = viewKey(), local = view();
            return { spec: local.spec, t: options.t,
                version: () => local.rendered === editor.value ? String(local.revision) : '',
                current: () => initialized && !options.blocked() && viewKey() === key,
                api: async (route, request = {}) => {
                    if (options.blocked() || viewKey() !== key)
                        throw Error(options.t('文档已变化'));
                    const method = request.method || 'GET', body = request.body ? JSON.parse(request.body) : {};
                    const commentId = route.split('?')[0].split('/')[3] || '';
                    if (method === 'GET')
                        return { comments: local.comments.map(c => ({ ...c })) };
                    if (method === 'POST') {
                        if (!body.anchorQuote || !body.text || body.hash !== String(local.revision))
                            throw Error(options.t('文档已变化'));
                        local.comments.push({ id: crypto.randomUUID(), anchorQuote: body.anchorQuote, anchorIndex: body.anchorIndex,
                            docHash: body.hash, text: body.text, status: 'open' });
                    }
                    else {
                        const index = local.comments.findIndex(c => c.id === commentId);
                        if (index < 0)
                            throw Error(options.t('批注不存在'));
                        if (method === 'DELETE')
                            local.comments.splice(index, 1);
                        else if (method === 'PUT' && ['open', 'resolved'].includes(body.status))
                            local.comments[index].status = body.status;
                        else
                            throw Error(options.t('批注操作失败'));
                    }
                    return {};
                } };
        };
        let assetsEnabled = false;
        const assetWait = new Map();
        const assetUrls = new Map();
        const assetCall = (args) => new Promise((resolve, reject) => {
            const request = crypto.randomUUID().replace(/-/g, '');
            const timer = setTimeout(() => { assetWait.delete(request); reject(Error('Attachment request timed out')); }, 180000);
            assetWait.set(request, { resolve, reject, timer });
            channel.postMessage({ type: 'asset', scope: options.scope(), request, arguments: args });
        });
        const uploadAsset = async (path, blob) => {
            const begin = await assetCall({ op: 'begin', path, mime: blob.type || 'application/octet-stream', size: blob.size });
            try {
                for (let offset = 0; offset < blob.size;) {
                    const bytes = new Uint8Array(await blob.slice(offset, offset + 98304).arrayBuffer());
                    let binary = '';
                    for (let i = 0; i < bytes.length; i += 8192)
                        binary += String.fromCharCode(...bytes.subarray(i, i + 8192));
                    const r = await assetCall({ op: 'chunk', id: begin.id, offset, data: btoa(binary) });
                    offset += bytes.length;
                    if (r.offset !== offset)
                        throw Error('Attachment offset mismatch');
                }
                await assetCall({ op: 'finish', id: begin.id });
            }
            catch (error) {
                try {
                    await assetCall({ op: 'abort', id: begin.id });
                }
                catch { }
                throw error;
            }
        };
        const assetUrl = (path) => {
            let result = assetUrls.get(path);
            if (result)
                return result;
            result = (async () => {
                const chunks = [];
                let offset = 0, size = -1, mime = 'application/octet-stream';
                do {
                    const part = await assetCall({ op: 'read', path, offset });
                    if (!Number.isSafeInteger(part.size) || part.size < 0 || part.offset < offset || part.offset > part.size || typeof part.data !== 'string')
                        throw Error('Invalid attachment response');
                    const raw = Uint8Array.from(atob(part.data), c => c.charCodeAt(0));
                    if (part.offset !== offset + raw.length || (!raw.length && offset < part.size) || size !== -1 && size !== part.size)
                        throw Error('Invalid attachment chunk');
                    chunks.push(raw);
                    size = part.size;
                    mime = String(part.mime || mime);
                    offset = part.offset;
                } while (offset < size);
                return URL.createObjectURL(new Blob(chunks, { type: mime }));
            })().catch(error => { assetUrls.delete(path); throw error; });
            assetUrls.set(path, result);
            return result;
        };
        let mediaPath = 'document.md';
        const mountMedia = () => {
            if (window.aideUI?.get('fileMarkdownMedia') === false)
                return;
            window.AideMarkdownMedia?.dispose(editor);
            const mediaSpec = { root: 'workbench', path: currentPath || mediaPath };
            window.AideMarkdownMedia?.mount(editor, { spec: mediaSpec, linksOnly: !assetsEnabled, currentSpec: () => mediaSpec,
                edit: () => { if (previewOnly)
                    setMode(false); }, t: options.t, error: (message) => { status.textContent = message; },
                upload: async (path, blob) => { if (!assetsEnabled)
                    throw Error(options.t('方案文档请使用已有链接')); await uploadAsset(path, blob); } });
            const toolbar = page.querySelector('.md-media-toolbar');
            if (toolbar) {
                page.append(toolbar);
                toolbar.hidden = previewOnly;
            }
        };
        const allowedImages = new Set();
        const render = () => {
            // Template contents are inert until inserted. A transient document has
            // no filesystem base, so relative images cannot resolve to host APIs.
            const template = document.createElement('template');
            template.innerHTML = options.render(editor.value);
            template.content.querySelectorAll('img[data-aide-preview-src]').forEach(img => {
                const src = img.getAttribute('data-aide-preview-src') || '';
                img.removeAttribute('data-aide-preview-src');
                const asset = assetsEnabled && resolveAsset(currentPath || mediaPath, src);
                if (asset) {
                    img.removeAttribute('src');
                    void assetUrl(asset).then(url => { img.src = url; }).catch(() => { img.alt = options.t('附件无法读取'); });
                    return;
                }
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
            // The transient renderer removes supplied IDs. Create local heading IDs
            // for Markdown fragment navigation without exposing host DOM IDs.
            const headingIds = new Set();
            template.content.querySelectorAll('h1,h2,h3,h4,h5,h6').forEach(heading => {
                const stem = (heading.textContent || '').trim().toLowerCase().replace(/[^\p{L}\p{N}\s_-]/gu, '').replace(/\s+/g, '-') || 'section';
                let id = stem, count = 0;
                while (headingIds.has(id))
                    id = stem + '-' + (++count);
                headingIds.add(id);
                heading.id = id;
            });
            const top = preview.scrollTop, local = view();
            if (local.rendered !== editor.value) {
                local.rendered = editor.value;
                local.revision++;
            }
            window.AideMarkdownOutline?.dispose(preview);
            window.AideMarkdownReader?.dispose(preview);
            preview.replaceChildren(template.content);
            if (window.aideUI?.get('fileMarkdownOutline') !== false)
                window.AideMarkdownOutline?.mount(preview, { title: options.t('标题目录') });
            window.AideMarkdownReader?.mount(preview, {
                zoom: options.t('缩放'), zoomOut: options.t('缩小'), zoomIn: options.t('放大'), actualSize: options.t('原始大小'),
                zoomImage: options.t('放大图片'), imagePreview: options.t('图片预览'), closePreview: options.t('关闭预览')
            }, reviewOptions());
            const reviewToggle = head.querySelector('.md-review-toggle');
            if (reviewToggle)
                label(reviewToggle, '本次编辑批注，关闭页面后清除');
            const reviewPanel = preview.querySelector('.md-review-panel');
            if (reviewPanel && !reviewPanel.querySelector('.workbench-review-note')) {
                const note = document.createElement('p');
                note.className = 'workbench-review-note muted';
                note.textContent = options.t('批注仅保留在本次编辑页，关闭后清除。');
                reviewPanel.prepend(note);
            }
            preview.scrollTop = top;
            options.diagrams?.(preview).catch(() => { });
        };
        refreshMode = () => { if (initialized)
            render(); };
        let settingValue = false;
        const setText = (text) => {
            settingValue = true;
            editor.value = text;
            editor.dispatchEvent(new Event('input', { bubbles: true }));
            settingValue = false;
        };
        const scheduleAuto = () => {
            clearTimeout(autoTimer);
            if (autoApply && connected && !pending && !needsReview && changed())
                autoTimer = setTimeout(() => apply.click(), 800);
        };
        auto.onclick = () => {
            autoApply = !autoApply;
            auto.setAttribute('aria-checked', String(autoApply));
            if (autoApply && needsReview)
                status.textContent = options.t('草稿来自旧版本，请核对后应用');
            scheduleAuto();
        };
        const showHistory = () => {
            if (!initialized || options.blocked())
                return;
            const local = view(), dlg = document.createElement('dialog');
            dlg.className = 'md-link-dialog workbench-version-dialog';
            const title = document.createElement('h3');
            title.textContent = options.t('本次编辑版本');
            const note = document.createElement('p');
            note.className = 'muted';
            note.textContent = options.t('版本仅保留在本次编辑页，恢复后可重新应用。');
            const list = document.createElement('div');
            list.className = 'workbench-version-list';
            for (const item of local.history) {
                const row = document.createElement('button');
                row.type = 'button';
                row.className = 'quiet';
                row.textContent = new Date(item.time).toLocaleString() + ' · ' + item.text.length + ' ' + options.t('字符');
                row.onclick = () => {
                    if (pending)
                        return;
                    rememberVersion(editor.value);
                    setText(item.text);
                    draft();
                    apply.disabled = !connected || !changed();
                    status.textContent = options.t(changed() ? '有未应用修改' : '已连接工作台');
                    render();
                    scheduleAuto();
                    dlg.close();
                };
                list.append(row);
            }
            const done = document.createElement('button');
            done.type = 'button';
            done.className = 'quiet';
            done.textContent = options.t('关闭');
            done.onclick = () => dlg.close();
            dlg.append(title, note, list, done);
            dlg.onclose = () => dlg.remove();
            document.body.append(dlg);
            dlg.showModal();
        };
        historyButton.disabled = true;
        historyButton.onclick = showHistory;
        window.AideMarkdownExport?.bind({ button: exportButton, t: options.t, error: (e) => { status.textContent = String(e.message || e); },
            options: () => {
                const key = viewKey(), path = currentPath, scope = options.scope();
                const resolve = (href) => {
                    const target = path && resolveDocumentLink(path, href);
                    return target && documents?.has(target.path) ? target.path : null;
                };
                return { title: documents?.get(path)?.title || title.textContent || 'document', markdown: editor.value,
                    appearanceKey: JSON.stringify([scope, id, key]), renderMarkdown: options.render,
                    valid: () => initialized && !options.blocked() && options.scope() === scope && viewKey() === key,
                    load: options.load, resolve,
                    fetchResource: async (resource, signal) => {
                        if (signal.aborted)
                            throw new DOMException('Cancelled', 'AbortError');
                        const doc = documents?.get(resource);
                        if (!doc)
                            throw Error(options.t('关联文档不存在'));
                        const text = resource === currentPath ? editor.value : (drafts.get(resource)?.text ?? doc.markdown);
                        return new Response(new Blob([text], { type: 'text/markdown;charset=utf-8' }));
                    },
                    renderDiagrams: options.exportDiagrams };
            } });
        preview.addEventListener('click', (event) => {
            const link = event.target?.closest?.('a[href]');
            if (!link)
                return;
            const href = link.getAttribute('href') || '';
            event.preventDefault();
            event.stopPropagation();
            const asset = assetsEnabled && resolveAsset(currentPath || mediaPath, href);
            if (asset) {
                void assetUrl(asset).then(url => {
                    const a = document.createElement('a');
                    a.href = url;
                    a.download = asset.split('/').pop() || 'attachment';
                    a.click();
                }).catch(error => { status.textContent = String(error.message || error); });
                return;
            }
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
                return;
            }
            if (!documents || !currentPath)
                return;
            const target = resolveDocumentLink(currentPath, href), doc = target && documents.get(target.path);
            if (!target || !doc) {
                status.textContent = options.t('关联文档不存在');
                return;
            }
            if (pending) {
                status.textContent = options.t('请等待回传完成');
                return;
            }
            const navigate = () => {
                draft();
                currentPath = target.path;
                base = doc.markdown;
                mountMedia();
                needsReview = stalePaths.has(currentPath);
                setText(drafts.get(currentPath)?.text ?? base);
                if (!view().history.length)
                    rememberVersion(base);
                title.textContent = doc.title;
                document.title = doc.title + ' · aide';
                render();
                draft();
                notifyPresence();
                apply.disabled = !connected || !changed();
                status.textContent = options.t(changed() ? '有未应用修改' : '已连接工作台');
                if (target.anchor) {
                    const el = [...preview.querySelectorAll('[id]')].find(x => x.id === target.anchor);
                    el?.scrollIntoView({ block: 'start' });
                }
                scheduleAuto();
            };
            if (autoApply && changed() && connected && !needsReview) {
                afterApply = navigate;
                apply.click();
            }
            else
                navigate();
        });
        const changed = () => editor.value !== base;
        const draft = () => {
            if (documents && currentPath) {
                if (changed())
                    drafts.set(currentPath, { text: editor.value, base });
                else
                    drafts.delete(currentPath);
            }
            try {
                sessionStorage.setItem(storageKey, JSON.stringify(documents
                    ? { path: currentPath, drafts: [...drafts.entries()] } : { text: editor.value, base, version }));
            }
            catch { }
        };
        const anyChanged = () => changed() || drafts.size > 0;
        const disconnect = () => {
            connected = false;
            clearTimeout(autoTimer);
            afterApply = null;
            apply.disabled = true;
            auto.disabled = true;
            status.textContent = options.t('工作台已断开，草稿可复制');
        };
        const hello = () => { if (!options.blocked())
            channel.postMessage({ type: 'hello', scope: options.scope() }); };
        channel.onmessage = (event) => {
            const m = event.data;
            if (!m || options.blocked())
                return;
            lastContact = Date.now();
            if (m.type === 'asset.result') {
                const wait = assetWait.get(m.request);
                if (!wait)
                    return;
                clearTimeout(wait.timer);
                assetWait.delete(m.request);
                if (m.error)
                    wait.reject(Error(String(m.error)));
                else
                    wait.resolve(m.result);
                return;
            }
            if (m.type === 'state' && validText(m.markdown) && Number.isSafeInteger(m.version) && typeof m.title === 'string') {
                if (initialized)
                    return;
                initialized = true;
                connected = true;
                presenceEnabled = m.presence === true;
                assetsEnabled = m.assets === true;
                mediaPath = validDocumentPath(m.path) ? m.path : 'document.md';
                version = m.version;
                base = m.markdown;
                title.textContent = m.title;
                document.title = m.title + ' · aide';
                let saved = null;
                try {
                    saved = JSON.parse(sessionStorage.getItem(storageKey) || 'null');
                }
                catch { }
                let stale = false;
                if (Array.isArray(m.documents)) {
                    try {
                        documents = linkedDocuments({ path: m.path, documents: m.documents, markdown: m.markdown });
                    }
                    catch {
                        disconnect();
                        return;
                    }
                    currentPath = documents?.has(saved?.path) ? saved.path : m.path;
                    if (Array.isArray(saved?.drafts))
                        for (const entry of saved.drafts) {
                            if (!Array.isArray(entry) || !documents?.has(entry[0]) || !validText(entry[1]?.text) || !validText(entry[1]?.base))
                                continue;
                            drafts.set(entry[0], entry[1]);
                            if (documents.get(entry[0])?.markdown !== entry[1].base) {
                                stale = true;
                                stalePaths.add(entry[0]);
                            }
                        }
                    const doc = documents?.get(currentPath);
                    if (!doc) {
                        disconnect();
                        return;
                    }
                    base = doc.markdown;
                    needsReview = stalePaths.has(currentPath);
                    setText(drafts.get(currentPath)?.text ?? base);
                    title.textContent = doc.title;
                    document.title = doc.title + ' · aide';
                }
                else {
                    stale = validText(saved?.text) && saved.base !== base;
                    needsReview = stale;
                    setText(validText(saved?.text) ? saved.text : base);
                }
                editor.readOnly = false;
                apply.disabled = !changed();
                auto.disabled = false;
                historyButton.disabled = false;
                rememberVersion(base);
                mountMedia();
                status.textContent = options.t(stale ? '草稿来自旧版本，请核对后应用' : changed() ? '有未应用修改' : '已连接工作台');
                render();
                if (!stale)
                    scheduleAuto();
            }
            else if (m.type === 'result' && m.request === pending) {
                pending = '';
                if (m.ok && Number.isSafeInteger(m.version)) {
                    version = m.version;
                    base = editor.value;
                    needsReview = false;
                    stalePaths.delete(currentPath);
                    rememberVersion(base);
                    if (documents && currentPath) {
                        const doc = documents.get(currentPath);
                        if (doc)
                            doc.markdown = base;
                        drafts.delete(currentPath);
                        draft();
                    }
                    else
                        try {
                            sessionStorage.removeItem(storageKey);
                        }
                        catch { }
                    status.textContent = options.t('已应用到工作台草稿');
                }
                else {
                    afterApply = null;
                    status.textContent = String(m.error || options.t('回传失败'));
                }
                apply.disabled = !connected || !changed();
                editor.readOnly = !connected;
                page.querySelector('.md-media-toolbar')?.removeAttribute('inert');
                if (m.ok && afterApply) {
                    const next = afterApply;
                    afterApply = null;
                    next();
                }
            }
            else if (m.type === 'closed' || m.type === 'unavailable')
                disconnect();
        };
        let scrollTarget = null;
        const syncScroll = (from, to) => {
            if (!lockedScroll || previewOnly)
                return;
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
        // An opted-in workbench receives a short plain excerpt near the caret.
        // This is not an apply operation and cannot alter the document version.
        let typingUntil = 0;
        const notifyPresence = (typing = false) => {
            if (!presenceEnabled || !connected || closing || options.blocked() || settingValue)
                return;
            const start = editor.selectionStart, end = editor.selectionEnd;
            if (typing)
                typingUntil = Date.now() + 3000;
            const editing = typingUntil > Date.now() && changed() && !document.hidden;
            channel.postMessage({ type: 'presence', scope: options.scope(), documentPath: currentPath, away: document.hidden,
                start, end, typing: editing, preview: editing ? editor.value.slice(Math.max(0, start - 80), start + 24) : '' });
        };
        editor.addEventListener('focus', () => notifyPresence());
        editor.addEventListener('select', () => notifyPresence());
        document.addEventListener('visibilitychange', () => notifyPresence());
        const presenceTimer = setInterval(() => { if (!document.hidden && presenceEnabled)
            notifyPresence(); }, 2000);
        editor.addEventListener('input', () => {
            if (settingValue)
                return;
            notifyPresence(true);
            draft();
            apply.disabled = !connected || !changed();
            if (connected)
                status.textContent = options.t(changed() ? '有未应用修改' : '已连接工作台');
            clearTimeout(renderTimer);
            renderTimer = setTimeout(render, 150);
            scheduleAuto();
        });
        apply.onclick = () => {
            if (!connected || pending || !changed() || options.blocked())
                return;
            clearTimeout(autoTimer);
            pending = crypto.randomUUID().replace(/-/g, '');
            editor.readOnly = true;
            apply.disabled = true;
            status.textContent = options.t('正在回传…');
            page.querySelector('.md-media-toolbar')?.setAttribute('inert', '');
            channel.postMessage({ type: 'apply', request: pending, markdown: editor.value, version, scope: options.scope(), ...(documents ? { documentPath: currentPath } : {}) });
        };
        auto.disabled = true;
        close.onclick = (event) => {
            event.preventDefault();
            if (pending) {
                status.textContent = options.t('请等待回传完成');
                return;
            }
            if (anyChanged() && !confirm(options.t('还有未应用的修改，确定关闭？')))
                return;
            closing = true;
            channel.postMessage({ type: 'bye', scope: options.scope() });
            try {
                sessionStorage.removeItem(storageKey);
            }
            catch { }
            channel.close();
            window.close();
        };
        window.addEventListener('aide:before-close', event => { if (!closing && (pending || anyChanged()))
            event.preventDefault(); });
        window.addEventListener('beforeunload', event => { if (!closing && anyChanged()) {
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
                    clearTimeout(autoTimer);
                    clearTimeout(renderTimer);
                    views.clear();
                    window.AideMarkdownExport?.close();
                    window.AideMarkdownOutline?.dispose(preview);
                    window.AideMarkdownReader?.dispose(preview);
                    setText('');
                    preview.replaceChildren();
                    title.textContent = options.t('文档');
                    editor.readOnly = true;
                    disconnect();
                }
                return;
            }
            if (lockedText !== null) {
                setText(lockedText);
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
                    page.querySelector('.md-media-toolbar')?.removeAttribute('inert');
                    disconnect();
                    if (uncertain)
                        status.textContent = options.t('连接中断，请核对回传结果');
                }
                else
                    channel.postMessage({ type: 'ping', scope: options.scope() });
            }
        }, 1000);
        hello();
        window.addEventListener('pagehide', () => {
            clearInterval(heartbeat);
            clearInterval(presenceTimer);
            clearTimeout(renderTimer);
            clearTimeout(autoTimer);
            for (const w of assetWait.values()) {
                clearTimeout(w.timer);
                w.reject(Error('Page closed'));
            }
            assetWait.clear();
            for (const p of assetUrls.values())
                void p.then(url => URL.revokeObjectURL(url)).catch(() => { });
            assetUrls.clear();
            channel.close();
            window.AideMarkdownExport?.close();
            window.AideMarkdownMedia?.dispose(editor);
            window.AideMarkdownOutline?.dispose(preview);
            window.AideMarkdownReader?.dispose(preview);
            window.AideTextEditor?.dispose(editor);
        }, { once: true });
        return true;
    }
    window.AideWorkbenchMarkdown = Object.freeze({ route, create, start, resolveDocumentLink, resolveAsset, preview });
})();
