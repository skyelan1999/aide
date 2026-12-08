"use strict";
(() => {
    'use strict';
    function render(services) {
        const { el, t, api, toast, getConfig, refreshConfig } = services;
        const wrap = el('div', 'settings-control network-saver-settings');
        wrap.dataset.networkSaver = '';
        wrap.append(el('p', 'section-desc', t('只减少网络传输，不降低模型推理强度，不删除正文、工具调用或续接上下文。')));
        const saved = { ...(getConfig()?.networkSaver || {}) };
        const inputs = {};
        const makeToggle = (key, title, description) => {
            const row = el('label', 'settings-file-checkbox');
            const input = document.createElement('input');
            input.type = 'checkbox';
            input.checked = saved[key] === true;
            input.dataset.networkSaverOption = key;
            input.setAttribute('aria-label', t(title));
            const copy = el('span', 'settings-file-copy');
            copy.append(el('strong', '', t(title)), el('span', '', t(description)));
            row.append(input, copy);
            wrap.append(row);
            inputs[key] = input;
        };
        makeToggle('disableReasoning', '不传输模型思考过程', '模型仍按原强度推理；实时事件和会话同步不再向界面发送思考正文。支持独立关闭思考摘要的模型也会减少上游返回。');
        makeToggle('coalesceDeltas', '低流量流式传输', '把连续正文分片合并后发送，正文不删减、模型请求不改变；首段立即显示，后续分片最多聚合约 40ms。');
        const status = el('p', 'section-desc', t('默认关闭。开关只改变传输方式；已保存的原始记录和模型续接状态仍保留在本机。'));
        status.setAttribute('role', 'status');
        status.setAttribute('aria-live', 'polite');
        wrap.append(status);
        let busy = false;
        const persist = async () => {
            if (busy)
                return;
            busy = true;
            const previous = { ...saved };
            const next = {
                disableReasoning: inputs.disableReasoning.checked,
                coalesceDeltas: inputs.coalesceDeltas.checked,
            };
            Object.values(inputs).forEach((input) => { input.disabled = true; });
            status.textContent = t('正在保存低流量设置…');
            try {
                await api('/settings', { method: 'PUT', body: JSON.stringify({ networkSaver: next }) });
                Object.assign(saved, next);
                await refreshConfig();
                status.textContent = t('已保存。模型能力保持不变，仅减少界面接收的数据。');
                toast(t('低流量设置已保存'));
            }
            catch (error) {
                Object.assign(saved, previous);
                inputs.disableReasoning.checked = previous.disableReasoning === true;
                inputs.coalesceDeltas.checked = previous.coalesceDeltas === true;
                status.textContent = t('保存失败，已恢复原设置：{0}', error.message || String(error));
                toast(t('低流量设置保存失败：{0}', error.message || String(error)));
            }
            finally {
                busy = false;
                Object.values(inputs).forEach((input) => { input.disabled = false; });
            }
        };
        Object.values(inputs).forEach((input) => { input.onchange = persist; });
        return wrap;
    }
    window.AideNetworkSaver = { render };
})();
