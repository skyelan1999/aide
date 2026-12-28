"use strict";
/* Online plugin replacement; all installation and validation stays server-side. */
(() => {
    'use strict';
    const busyPlugins = new Set();
    function setBusy(id, value, t) {
        if (value)
            busyPlugins.add(id);
        else
            busyPlugins.delete(id);
        for (const button of document.querySelectorAll('[data-plugin-upgrade]')) {
            if (button.dataset.pluginUpgrade !== id)
                continue;
            button.disabled = value;
            button.textContent = t(value ? '升级中…' : '升级');
        }
    }
    async function upgrade(plugin, services, options = {}, onProgress) {
        if (busyPlugins.has(plugin.id))
            return false;
        const { api, refresh, toast, t } = services;
        setBusy(plugin.id, true, t);
        const progress = onProgress ? null : window.AidePluginInstallProgress.dialog(t('插件升级：{0}', plugin.name), t);
        try {
            let body = JSON.stringify(options);
            if (options.bundle) {
                body = new FormData();
                body.append('bundle', options.bundle);
                body.append('sha256', options.sha256 || '');
            }
            const result = await window.AidePluginInstallProgress.request(api, '/plugins/' + encodeURIComponent(plugin.id) + '/upgrade', { method: 'POST', body }, onProgress || progress.update);
            progress?.done();
            progress?.close();
            try {
                await refresh();
            }
            catch (_) {
                toast(t('插件已升级，列表刷新失败，请手动刷新'));
                return true;
            }
            toast(result.unchanged ? t('插件已是最新版本') : result.version === plugin.version ? t('插件内容已更新，版本 {0}', result.version) : t('插件已升级：{0} → {1}', plugin.version || '—', result.version || '—'));
            return true;
        }
        catch (error) {
            if (!error.status)
                error.message = t('升级请求未完成，请刷新列表核对状态');
            progress?.fail(error.message);
            progress?.finish();
            toast(error.message || t('插件升级失败'));
            throw error;
        }
        finally {
            setBusy(plugin.id, false, t);
        }
    }
    function openSource(plugin, services) {
        if (busyPlugins.has(plugin.id))
            return;
        const { el, t } = services;
        let existing = document.getElementById('plugin-upgrade-dialog');
        if (existing) {
            existing.close();
            existing.remove();
        }
        const dialog = el('dialog', 'plugin-settings-dialog');
        dialog.id = 'plugin-upgrade-dialog';
        const form = el('form'), heading = el('div', 'dialog-heading'), title = el('h2', '', t('插件升级：{0}', plugin.name));
        title.id = 'plugin-upgrade-title';
        dialog.setAttribute('aria-labelledby', title.id);
        const close = el('button', 'icon-button', '×');
        close.type = 'button';
        close.setAttribute('aria-label', t('关闭对话框'));
        close.onclick = () => dialog.close();
        heading.append(title, close);
        const hint = el('p', 'muted', t('选择本地 ZIP 升级包，或填写 HTTPS ZIP 地址。升级保留原设置和可恢复备份。'));
        const label = el('label', '', t('升级来源')), input = el('input');
        input.type = 'url';
        input.required = true;
        input.value = plugin.updateURL || '';
        input.placeholder = 'https://…/plugin.zip';
        input.autocomplete = 'off';
        input.maxLength = 2048;
        label.append(input);
        const localLabel = el('label', '', t('本地 ZIP 升级包')), local = el('input');
        local.type = 'file';
        local.accept = '.zip,application/zip';
        localLabel.append(local);
        local.onchange = () => { input.required = !local.files?.length; input.disabled = !!local.files?.length; };
        const details = el('details'), summary = el('summary', '', t('SHA-256 校验（可选）')), hashLabel = el('label', '', t('发布方提供的 SHA-256')), hash = el('input');
        hash.type = 'text';
        hash.pattern = '[a-fA-F0-9]{64}';
        hash.maxLength = 64;
        hash.autocomplete = 'off';
        hashLabel.append(hash);
        details.append(summary, hashLabel);
        const status = el('p', 'muted');
        status.setAttribute('role', 'status');
        status.setAttribute('aria-live', 'polite');
        const progress = window.AidePluginInstallProgress.view(form, t);
        progress.element.hidden = true;
        let submitting = false;
        dialog.addEventListener('cancel', (event) => { if (submitting)
            event.preventDefault(); });
        const actions = el('div', 'dialog-actions'), cancel = el('button', 'quiet', t('取消')), submit = el('button', 'primary', t('保存来源并升级'));
        cancel.type = 'button';
        cancel.onclick = () => dialog.close();
        submit.type = 'submit';
        actions.append(cancel, submit);
        form.append(heading, hint, localLabel, label, details, status, actions);
        dialog.append(form);
        document.body.append(dialog);
        form.onsubmit = async (event) => {
            event.preventDefault();
            if (busyPlugins.has(plugin.id))
                return;
            const selected = local.files?.[0];
            if (selected && selected.size > 96 * 1024 * 1024) {
                status.textContent = t('本地升级包超过96 MiB');
                return;
            }
            submit.disabled = true;
            input.disabled = true;
            hash.disabled = true;
            local.disabled = true;
            submitting = true;
            close.disabled = cancel.disabled = true;
            status.textContent = '';
            progress.reset();
            try {
                if (await upgrade(plugin, services, selected ? { bundle: selected, sha256: hash.value.trim() } : { url: input.value.trim(), sha256: hash.value.trim() }, progress.update)) {
                    progress.done();
                    dialog.close();
                }
            }
            catch (error) {
                progress.fail(error.message || t('插件升级失败'));
            }
            finally {
                submitting = false;
                close.disabled = cancel.disabled = false;
                submit.disabled = false;
                input.disabled = !!local.files?.length;
                hash.disabled = false;
                local.disabled = false;
            }
        };
        dialog.addEventListener('close', () => dialog.remove(), { once: true });
        dialog.showModal();
        input.focus();
    }
    function button(plugin, services) {
        const busy = busyPlugins.has(plugin.id), b = services.el('button', 'plugin-upgrade-button', services.t(busy ? '升级中…' : '升级'));
        b.type = 'button';
        b.dataset.pluginUpgrade = plugin.id;
        b.disabled = busy;
        b.title = plugin.updateURL ? services.t('从已配置来源在线升级') : services.t('设置来源并在线升级');
        b.onclick = () => { if (!plugin.updateURL) {
            openSource(plugin, services);
            return;
        } upgrade(plugin, services).catch(() => { }); };
        return b;
    }
    async function checkAll(plugins, services) {
        const candidates = plugins.filter((plugin) => plugin && typeof plugin.id === 'string' && plugin.id && plugin.installed !== false && plugin.installedSource !== 'bundled'), updates = [], failures = [];
        let cursor = 0;
        if (candidates.length) {
            try {
                const market = await services.api('/plugin-market?refresh=1');
                if (market?.refreshError)
                    failures.push({ id: 'plugin-market', name: services.t('官方插件市场'), message: market.refreshError });
            }
            catch (error) {
                failures.push({ id: 'plugin-market', name: services.t('官方插件市场'), message: error.message });
            }
        }
        async function worker() { while (cursor < candidates.length) {
            const plugin = candidates[cursor++];
            try {
                const result = await services.api('/plugins/' + encodeURIComponent(plugin.id) + '/source/sync', { method: 'POST', body: '{}' });
                if (result.updateAvailable && result.update)
                    updates.push({ ...result.update, name: plugin.name });
            }
            catch (error) {
                failures.push({ id: plugin.id, name: plugin.name, message: error.message });
            }
        } }
        await Promise.all(Array.from({ length: Math.min(3, candidates.length) }, worker));
        updates.sort((a, b) => String(a.name || a.id).localeCompare(String(b.name || b.id)));
        return { updates, failures };
    }
    async function upgradeAll(updates, services) {
        const succeeded = [], failures = [];
        if (!updates.length)
            return { succeeded, failures, refreshError: '' };
        const { t } = services, progress = window.AidePluginInstallProgress.dialog(t('升级插件'), t);
        for (const [index, update] of updates.entries()) {
            progress.title(t('插件升级：{0}', update.name || update.id) + ' · ' + (index + 1) + ' / ' + updates.length);
            progress.reset();
            try {
                const result = await window.AidePluginInstallProgress.request(services.api, '/plugins/' + encodeURIComponent(update.id) + '/upgrade', { method: 'POST', body: '{}' }, progress.update);
                succeeded.push({ ...update, result });
            }
            catch (error) {
                failures.push({ ...update, message: error.message });
            }
        }
        if (failures.length) {
            progress.fail(t('{0} 个插件升级失败，请单独重试', failures.length));
            progress.finish();
        }
        else {
            progress.done();
            progress.close();
        }
        let refreshError = '';
        if (succeeded.length) {
            try {
                await services.refresh();
            }
            catch (error) {
                refreshError = error.message || services.t('列表刷新失败');
            }
        }
        return { succeeded, failures, refreshError };
    }
    window.AidePluginUpgrade = Object.freeze({ button, openSource, upgrade, checkAll, upgradeAll });
})();
