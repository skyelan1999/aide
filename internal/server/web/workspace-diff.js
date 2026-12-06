"use strict";
(() => {
    'use strict';
    // One request per panel, with at most one trailing refresh. Invalidating a
    // generation aborts transport where possible and always discards late data.
    function createRefreshGate(load, isActive, onResult, onError) {
        let generation = 0;
        let flight = null;
        let queued = false;
        const request = () => {
            if (!isActive())
                return false;
            if (flight) {
                queued = true;
                return false;
            }
            const ticket = ++generation;
            const controller = new AbortController();
            flight = { ticket, controller };
            void (async () => {
                try {
                    const result = await load(controller.signal);
                    if (ticket === generation && isActive())
                        onResult(result);
                }
                catch (error) {
                    if (ticket === generation && isActive() && error?.name !== 'AbortError')
                        onError(error);
                }
                finally {
                    if (flight?.ticket === ticket) {
                        flight = null;
                        const follow = queued && isActive();
                        queued = false;
                        if (follow)
                            request();
                    }
                }
            })();
            return true;
        };
        const invalidate = () => {
            generation++;
            flight?.controller.abort();
            flight = null;
            queued = false;
        };
        return { request, invalidate, state: () => ({ generation, busy: !!flight, queued }) };
    }
    function mount({ button, api, t, getSessionId }) {
        const el = (tag, cls, text) => {
            const node = document.createElement(tag);
            if (cls)
                node.className = cls;
            if (text != null)
                node.textContent = text;
            return node;
        };
        const dialog = el('dialog', 'workspace-diff-dialog');
        dialog.setAttribute('aria-labelledby', 'workspace-diff-title');
        const header = el('header', 'workspace-diff-header');
        const title = el('strong', '', t('工作区差异'));
        title.id = 'workspace-diff-title';
        const close = el('button', 'icon-button', '×');
        close.type = 'button';
        close.setAttribute('aria-label', t('关闭差异比较'));
        header.append(title, close);
        const controls = el('div', 'workspace-diff-controls');
        const baseline = el('select');
        baseline.setAttribute('aria-label', t('比较基线'));
        for (const [value, label] of [['head', t('HEAD')], ['default', t('默认分支')], ['session', t('会话起点')]]) {
            const option = el('option', '', label);
            option.value = value;
            baseline.append(option);
        }
        const refresh = el('button', 'quiet', t('刷新差异'));
        refresh.type = 'button';
        controls.append(baseline, refresh);
        const summary = el('p', 'workspace-diff-summary');
        summary.setAttribute('role', 'status');
        const files = el('div', 'workspace-diff-files');
        const patch = el('pre', 'workspace-diff-patch');
        dialog.append(header, controls, summary, files, patch);
        document.body.append(dialog);
        const active = () => dialog.open && document.visibilityState === 'visible';
        const gate = createRefreshGate((signal) => {
            const query = new URLSearchParams({ baseline: baseline.value });
            if (baseline.value === 'session')
                query.set('sessionId', getSessionId() || '');
            return api('/workspace/diff?' + query, { signal });
        }, active, (result) => {
            if (!result.available) {
                summary.textContent = result.reason || t('当前工作区不可比较。');
                files.replaceChildren();
                patch.textContent = '';
                return;
            }
            summary.textContent = `${t('基线')}：${result.baseline?.label || result.baseline?.oid?.slice(0, 12) || ''} · ${t('{0} 个文件', result.files?.length || 0)}`;
            files.replaceChildren();
            for (const path of result.files || [])
                files.append(el('span', 'workspace-diff-file', path));
            if (!result.files?.length)
                files.append(el('span', 'muted', t('当前基线与工作区没有文件差异。')));
            patch.textContent = result.patch || '';
            if (result.truncated)
                summary.textContent += ' · ' + t('内容较多，文件列表或补丁已截断。');
        }, (error) => { summary.textContent = error?.message || t('差异读取失败'); });
        const invalidate = () => { gate.invalidate(); files.replaceChildren(); patch.textContent = ''; };
        baseline.onchange = () => { invalidate(); gate.request(); };
        refresh.onclick = () => gate.request();
        close.onclick = () => dialog.close();
        dialog.addEventListener('close', invalidate);
        document.addEventListener('visibilitychange', () => { if (active())
            gate.request();
        else
            gate.invalidate(); });
        button.onclick = () => {
            if (!dialog.open)
                dialog.showModal();
            gate.request();
        };
        window.setInterval(() => { if (active())
            gate.request(); }, 15000);
        return { dialog, gate };
    }
    const api = Object.freeze({ createRefreshGate, mount });
    if (typeof module !== 'undefined' && module.exports)
        module.exports = api;
    if (typeof window !== 'undefined')
        window.AideWorkspaceDiff = api;
})();
