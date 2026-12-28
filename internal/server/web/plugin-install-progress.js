"use strict";
// The server reports bytes for transfers and real transaction stages for the
// remaining work. No timer advances the bar.
(() => {
    'use strict';
    const stages = {
        resolving: ['正在获取插件信息…', 2],
        uploading: ['正在上传插件包…', 5],
        uploaded: ['上传完成，正在处理插件包…', 35],
        downloading: ['正在下载插件包…', 5],
        verifying: ['正在校验插件包…', 72],
        preparing: ['正在准备插件与授权…', 78],
        waiting: ['正在等待插件操作结束…', 82],
        staging: ['正在准备插件文件…', 86],
        checking: ['正在检查插件能否启动…', 92],
        applying: ['正在应用插件变更…', 97]
    };
    function formatBytes(value) {
        if (value >= 1024 * 1024)
            return (value / (1024 * 1024)).toFixed(1) + ' MiB';
        if (value >= 1024)
            return (value / 1024).toFixed(1) + ' KiB';
        return Math.floor(value) + ' B';
    }
    function view(host, t) {
        const box = document.createElement('div'), label = document.createElement('div');
        const bar = document.createElement('progress');
        box.className = 'plugin-install-progress';
        label.className = 'plugin-install-progress-label';
        label.setAttribute('role', 'status');
        label.setAttribute('aria-live', 'polite');
        bar.max = 100;
        bar.setAttribute('aria-label', t('插件操作进度'));
        box.append(label, bar);
        host.append(box);
        let highest = 0;
        function update(event) {
            const entry = stages[event?.stage];
            if (!entry)
                return;
            box.hidden = false;
            let percent = entry[1], detail = '';
            if (event.stage === 'downloading' || event.stage === 'uploading') {
                const bytes = Number(event.bytes ?? 0), total = Number(event.total);
                if (total > 0 && Number.isFinite(bytes) && bytes >= 0) {
                    const fraction = Math.min(1, bytes / total);
                    percent = 5 + Math.floor((event.stage === 'uploading' ? 30 : 65) * fraction);
                    detail = ' · ' + formatBytes(bytes) + ' / ' + formatBytes(total);
                }
                else {
                    label.textContent = t(entry[0]);
                    bar.removeAttribute('value');
                    return;
                }
            }
            highest = Math.max(highest, percent);
            bar.value = highest;
            label.textContent = t(entry[0]) + ' · ' + highest + '%' + detail;
        }
        function done() {
            highest = 100;
            bar.value = 100;
            label.textContent = t('插件操作已完成') + ' · 100%';
        }
        function fail(message) {
            label.textContent = t(message || '插件操作失败');
            box.classList.add('failed');
            bar.hidden = true;
        }
        function reset() {
            highest = 0;
            bar.hidden = false;
            box.classList.remove('failed');
            update({ stage: 'resolving' });
        }
        reset();
        return { update, done, fail, reset, element: box };
    }
    function dialog(title, t) {
        const modal = document.createElement('dialog'), heading = document.createElement('h2');
        const close = document.createElement('button');
        modal.className = 'plugin-settings-dialog plugin-progress-dialog';
        heading.textContent = title;
        close.type = 'button';
        close.className = 'quiet';
        close.textContent = t('关闭');
        let busy = true;
        close.disabled = true;
        close.onclick = () => modal.close();
        modal.addEventListener('cancel', (event) => { if (busy)
            event.preventDefault(); });
        modal.addEventListener('close', () => modal.remove(), { once: true });
        modal.append(heading);
        const progress = view(modal, t);
        modal.append(close);
        document.body.append(modal);
        modal.showModal();
        return {
            ...progress,
            title: (value) => { heading.textContent = value; },
            finish: () => { busy = false; close.disabled = false; },
            close: () => { busy = false; modal.close(); }
        };
    }
    async function request(api, path, options, update) {
        const response = await api(path, {
            ...options, raw: true, headers: { ...options?.headers, Accept: 'application/x-ndjson' },
            ...(typeof FormData !== 'undefined' && options?.body instanceof FormData ? {
                onUploadProgress: (bytes, total, complete) => update?.({ stage: complete ? 'uploaded' : 'uploading', bytes, total })
            } : {})
        });
        // Older hosts still return the existing JSON response.
        if (!response.headers?.get('Content-Type')?.includes('application/x-ndjson'))
            return response.json();
        if (!response.body)
            throw new Error('插件操作进度连接中断，请刷新列表核对状态');
        const reader = response.body.getReader(), decoder = new TextDecoder();
        let pending = '';
        function consume(line) {
            if (!line.trim())
                return {};
            const event = JSON.parse(line);
            if (event.type === 'progress') {
                update?.(event);
                return {};
            }
            if (event.type !== 'result' || !Number.isInteger(event.status) || event.status < 100 ||
                event.status > 599 || !event.data || typeof event.data !== 'object') {
                throw new Error('插件操作进度响应无效');
            }
            if (event.status < 200 || event.status >= 300) {
                const error = new Error(event.data?.error || '插件操作失败');
                error.status = event.status;
                throw error;
            }
            return { result: event.data, finished: true };
        }
        try {
            while (true) {
                const chunk = await reader.read();
                pending += decoder.decode(chunk.value, { stream: !chunk.done });
                let newline;
                while ((newline = pending.indexOf('\n')) >= 0) {
                    const line = pending.slice(0, newline);
                    pending = pending.slice(newline + 1);
                    const event = consume(line);
                    if (event.finished)
                        return event.result;
                }
                if (pending.length > 2 * 1024 * 1024)
                    throw new Error('插件操作进度响应无效');
                if (chunk.done)
                    break;
            }
            throw new Error('插件操作进度连接中断，请刷新列表核对状态');
        }
        finally {
            reader.releaseLock();
        }
    }
    window.AidePluginInstallProgress = Object.freeze({ view, dialog, request });
})();
