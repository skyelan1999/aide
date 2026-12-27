"use strict";
// Run before startup, token processing and crash reporting. Never persist an
// incoming fragment or include it in an error, a DOM attribute or a log.
(() => {
    const scheme = 'aide://reference/add#';
    const marker = 'aide-reference=1&';
    const unsafe = /[\u0000-\u001f\u007f-\u009f\u202a-\u202e\u2066-\u2069\ufffd]/;
    const secret = /#access=|#handoff=|v1\.[a-z0-9_-]{124}|[a-f0-9]{64}/i;
    function parse(fragment) {
        if (!fragment || fragment.length > 8192 || unsafe.test(fragment))
            throw Error();
        const params = new URLSearchParams(fragment);
        for (const [key, value] of params) {
            if (!['v', 'type', 'mode', 'name', 'url'].includes(key) || params.getAll(key).length !== 1 || unsafe.test(value))
                throw Error();
        }
        const type = params.get('type'), mode = params.get('mode') ?? 'read';
        const name = (params.get('name') ?? '').trim(), url = params.get('url') || '';
        if (params.get('v') !== '1' || (mode !== 'read' && mode !== 'write') ||
            new TextEncoder().encode(name).length > 255 || secret.test(name) || url.length > 4096 ||
            !/^https:\/\/[^/\\@\s]+\//.test(url) || /[\\\s?]/.test(url))
            throw Error();
        const u = new URL(url);
        if (u.username || u.password || /(^|\.)(localhost|local|lan|internal)$/.test(u.hostname))
            throw Error();
        if (type === 'pp365') {
            if (!/^\/share\/[a-f0-9]{32}$/.test(u.pathname) ||
                !/^#handoff=[a-f0-9]{64}(&cert=[a-f0-9]{64})?(&aide=1)?$/.test(u.hash))
                throw Error();
        }
        else if (type === 'link') {
            const path = decodeURIComponent(u.pathname);
            if (mode !== 'read' || u.port || url.includes('#') || /[?#\\]|\/share\//i.test(path) || unsafe.test(path) || secret.test(path))
                throw Error();
        }
        else
            throw Error();
        return { type, mode, name, url };
    }
    const pending = [];
    let host, invalid = false, busy = false;
    let active;
    function open(raw) {
        if (window !== window.top || location.pathname !== '/' || location.search ||
            typeof raw !== 'string' || !raw.startsWith(scheme) || pending.length >= 5)
            return false;
        try {
            const request = parse(raw.slice(scheme.length));
            if (!pending.some(p => p.url === request.url))
                pending.push(request);
            resume();
            return true;
        }
        catch {
            invalid = true;
            resume();
            return false;
        }
    }
    function receiveHash() {
        const fragment = location.hash.slice(1);
        if (!new URLSearchParams(fragment).has('aide-reference'))
            return;
        history.replaceState(null, '', location.pathname + location.search);
        if (fragment.startsWith(marker) && location.protocol === 'https:' &&
            ['localhost', '127.0.0.1', '[::1]'].includes(location.hostname))
            open(scheme + fragment.slice(marker.length));
    }
    function resume() {
        const h = host;
        if (!h || busy || h.blocked() || document.querySelector('dialog[open]'))
            return;
        if (invalid) {
            invalid = false;
            h.notice(h.t('无法识别此引用，请检查链接和权限。'));
        }
        if (pending.length)
            void promptReference(h);
    }
    async function promptReference(h) {
        busy = true;
        const request = pending[0], t = h.t;
        const dialog = document.createElement('dialog');
        let submitted = false, deferred = false;
        try {
            const { workspace, workspaceRevision } = await h.api('/sources');
            if (h.blocked() || document.querySelector('dialog[open]')) {
                deferred = true;
                return;
            }
            if (!workspace || workspace !== h.workspace() || !Number.isSafeInteger(workspaceRevision))
                throw Error();
            const target = new URL(request.url);
            dialog.className = 'reference-intake';
            dialog.setAttribute('aria-labelledby', 'reference-intake-title');
            function element(tag, text) {
                const node = document.createElement(tag);
                node.textContent = text;
                return node;
            }
            const title = element('h2', t('添加到引用'));
            title.id = 'reference-intake-title';
            const details = document.createElement('dl');
            const row = (key, text) => details.append(element('dt', t(key)), element('dd', text));
            row('工作区', h.display() || workspace);
            row('来源', request.type === 'pp365' ? 'pp365 · ' + target.host : target.href);
            if (request.name)
                row('名称', request.name);
            row('访问权限', request.mode === 'write' ? t('读写') : t('只读'));
            const buttons = element('footer', '');
            const cancel = element('button', t('取消')), confirm = element('button', t('添加到引用'));
            cancel.autofocus = true;
            confirm.className = 'primary';
            buttons.append(cancel, confirm);
            dialog.append(title, details, element('p', t('仅添加来自可信站点的引用。实际权限以分享方授权为限。')), buttons);
            document.body.append(dialog);
            active = dialog;
            await new Promise(resolve => {
                dialog.onclose = () => { deferred = !submitted && dialog.returnValue === 'suspend'; resolve(); };
                cancel.onclick = () => dialog.close();
                confirm.onclick = () => {
                    if (submitted || h.blocked())
                        return;
                    submitted = true;
                    dialog.close();
                };
                dialog.showModal();
            });
            if (!submitted || h.blocked() || h.workspace() !== workspace)
                return;
            const result = await h.api('/sources/import', { method: 'POST', body: JSON.stringify({ ...request, workspace, workspaceRevision }) });
            if (h.blocked() || h.workspace() !== workspace)
                return;
            h.notice(t(result.existing ? '该引用已存在' : '已添加到引用'));
            await h.show(result.source.id, workspace);
        }
        catch (error) {
            if (h.blocked())
                deferred = !submitted;
            else if (error?.status === 409)
                h.notice(t('工作区已切换，请重新添加引用。'));
            else
                h.notice(t('无法添加引用，请检查链接、设备权限与有效期，或重新生成分享。'));
        }
        finally {
            dialog.remove();
            active = undefined;
            if (!deferred)
                pending.shift();
            busy = false;
            resume();
        }
    }
    window.AideReferenceIntake = {
        open, resume, mount(h) { host = h; resume(); },
        suspend() { if (active?.open)
            active.close('suspend'); }
    };
    window.addEventListener('hashchange', receiveHash);
    document.addEventListener('close', resume, true);
    receiveHash();
})();
