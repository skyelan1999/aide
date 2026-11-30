'use strict';
(function (root) {
    function create(opts) {
        const t = opts.translate || ((x) => x), make = (tag, text, cls) => { const n = document.createElement(tag); if (text)
            n.textContent = text; if (cls)
            n.className = cls; return n; };
        const element = make('section', null, 'assistant-memory'), entry = make('button', null, 'assistant-memory-start assistant-composer-action voice-btn');
        entry.innerHTML = '<svg class="ui-icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.65" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M12 20s-7-4.25-8.75-8.2C1.5 7.9 4.1 4.5 7.5 5A5.2 5.2 0 0 1 12 7.8 5.2 5.2 0 0 1 16.5 5c3.4-.5 6 2.9 4.25 6.8C19 15.75 12 20 12 20Z"/><path d="M6.5 12h3l1.25-2.3L13 14l1.2-2h3.3"/></svg>';
        entry.title = t('情感与记忆');
        entry.setAttribute('aria-label', t('情感与记忆'));
        entry.setAttribute('aria-haspopup', 'dialog');
        entry.type = 'button';
        entry.hidden = true;
        element.hidden = true;
        element.append(entry);
        const dialog = make('dialog', null, 'assistant-memory-dialog');
        dialog.setAttribute('aria-label', t('情感与记忆'));
        const header = make('header'), heading = make('div'), title = make('h2', t('情感与记忆')), close = make('button', '×', 'quiet assistant-memory-close');
        close.type = 'button';
        close.title = t('关闭对话框');
        close.setAttribute('aria-label', close.title);
        heading.append(title, make('small', t('查看助理存下的情感记录与长期记忆'), 'assistant-memory-subtitle'));
        header.append(heading, close);
        const tabs = make('div', null, 'assistant-memory-tabs');
        tabs.setAttribute('role', 'group');
        tabs.setAttribute('aria-label', t('情感与记忆'));
        const emotionTab = make('button', t('情感')), memoryTab = make('button', t('记忆'));
        emotionTab.type = memoryTab.type = 'button';
        tabs.append(emotionTab, memoryTab);
        const summary = make('p', null, 'assistant-memory-summary'), notice = make('p', null, 'assistant-memory-note'), rules = make('div'), list = make('div'), footer = make('footer'), prev = make('button', t('上一页')), next = make('button', t('下一页')), status = make('span');
        prev.type = next.type = 'button';
        footer.append(prev, status, next);
        summary.setAttribute('role', 'status');
        dialog.append(header, tabs, notice, summary, rules, list, footer);
        element.append(dialog);
        const kinds = { fact: '事实', preference: '偏好', decision: '决定', promise: '约定', emotion: '情绪事件' }, states = { active: '当前', dormant: '久远', superseded: '已更新', resolved: '已完成', expired: '已失效' };
        let offset = 0, pageSize = 20, generation = 0, requestSeq = 0, session = null, availability = 'idle', busy = false, mode = 'emotion';
        const valid = () => opts.valid() && session === opts.session();
        function resetContent() { requestSeq++; busy = false; list.replaceChildren(); rules.replaceChildren(); summary.textContent = ''; footer.hidden = true; }
        function clear() { generation++; resetContent(); if (dialog.open)
            dialog.close(); session = null; availability = 'idle'; entry.hidden = true; element.hidden = true; }
        async function call(operation, extra = {}) { if (!valid() || opts.engine?.() !== 'mixsoul')
            throw Error(t('请先解锁助理会话')); const ticket = generation, id = session; const data = await opts.api(id, { operation, ...extra }); if (ticket !== generation || !valid())
            throw Error(t('会话已切换')); return data; }
        async function load() {
            if (busy || !valid() || !dialog.open)
                return;
            if (opts.engine?.() !== 'mixsoul') {
                summary.textContent = t('当前助理未启用长期记忆。');
                return;
            }
            if (availability === 'unavailable') {
                summary.textContent = t('情感与记忆暂不可用。');
                return;
            }
            const ticket = ++requestSeq;
            busy = true;
            prev.disabled = next.disabled = true;
            summary.textContent = t('正在读取…');
            try {
                const data = await call('list', { offset, ...(mode === 'emotion' ? { kind: 'emotion' } : {}) });
                if (ticket === requestSeq && dialog.open)
                    render(data);
            }
            catch (e) {
                if (valid() && ticket === requestSeq && dialog.open)
                    summary.textContent = t('情感与记忆暂不可用。');
            }
            finally {
                if (ticket === requestSeq)
                    busy = false;
            }
        }
        function select(nextMode) {
            mode = nextMode;
            offset = 0;
            resetContent();
            emotionTab.setAttribute('aria-pressed', String(mode === 'emotion'));
            memoryTab.setAttribute('aria-pressed', String(mode === 'memory'));
            notice.textContent = t(mode === 'emotion' ? '仅显示已有情感记录，不代表对你当前情绪的判断。' : '管理当前工作区的长期记忆。删除不会清除聊天历史、旧备份或外部模型留存。');
            void load();
        }
        emotionTab.onclick = () => select('emotion');
        memoryTab.onclick = () => select('memory');
        function button(text, operation, extra, container) { const b = make('button', t(text)); b.type = 'button'; b.onclick = async () => { if (busy)
            return; b.disabled = true; try {
            await call(operation, extra);
            await load();
        }
        catch (e) {
            if (valid())
                summary.textContent = e.message;
        }
        finally {
            b.disabled = false;
        } }; container.append(b); return b; }
        function render(data) {
            pageSize = data.pageSize || 20;
            summary.textContent = mode === 'emotion' ? t('情感记录') + ' · ' + data.total : t('记忆条目') + ': ' + data.storage.records + ' / ' + data.storage.limit + ' · ' + t('整理队列') + ': ' + data.storage.queueDepth;
            footer.hidden = data.total <= pageSize;
            list.replaceChildren();
            rules.replaceChildren();
            for (const term of data.mentionRules || []) {
                const row = make('div', term, 'assistant-memory-rule');
                button('解除主题屏蔽', 'allow-topic', { text: term }, row);
                rules.append(row);
            }
            for (const r of data.records) {
                const card = make('article', null, 'assistant-memory-card'), body = make('p', r.text + (r.truncated ? '…' : '')), meta = make('small', `${t(kinds[r.kind] || r.kind)} · ${t(states[r.status] || r.status)} · ${t('权重')} ${r.importance.toFixed(2)} · ${t('保留强度')} ${(r.retention * 100).toFixed(1)}% · ${t('来源')} ${r.sourceCount} · ${r.suppressed ? t('已屏蔽') : t('可提及')}`), dates = make('small', `${t('记录时间')} ${r.recordedAt} · ${t('最后确认')} ${r.lastConfirmedAt}`), version = make('small', r.supersededBy ? t('已被更正') + ' ' + r.supersededBy : r.mergedInto ? t('已合并至') + ' ' + r.mergedInto : ''), actions = make('div', null, 'assistant-memory-actions');
                const validity = make('small', (r.validTo ? t('有效至') + ' ' + r.validTo : '') + (r.dueAt ? ' · ' + t('完成期限') + ' ' + r.dueAt : ''));
                card.append(body, meta, dates, validity, version, actions);
                button(r.suppressed ? '允许提及' : '不再提及', r.suppressed ? 'allow' : 'suppress', { recordId: r.id }, actions);
                if (r.mergedInto)
                    button('撤销合并', 'undo-merge', { recordId: r.id }, actions);
                if (r.kind !== 'emotion') {
                    const edit = make('details'), label = make('summary', t('更正')), form = make('form'), input = make('textarea'), save = make('button', t('保存更正'));
                    input.value = r.text;
                    input.maxLength = 2000;
                    input.setAttribute('aria-label', t('更正记忆内容'));
                    save.type = 'submit';
                    save.disabled = true;
                    let loaded = false;
                    edit.ontoggle = async () => { if (!edit.open || loaded)
                        return; try {
                        const detail = await call('get', { recordId: r.id });
                        input.value = detail.record.text;
                        loaded = true;
                        save.disabled = false;
                    }
                    catch (e) {
                        if (valid())
                            summary.textContent = e.message;
                    } };
                    form.append(input, save);
                    edit.append(label, form);
                    actions.append(edit);
                    form.onsubmit = async (e) => { e.preventDefault(); if (!loaded || !input.value.trim() || busy)
                        return; save.disabled = true; try {
                        await call('correct', { recordId: r.id, text: input.value.trim() });
                        await load();
                    }
                    catch (e) {
                        if (valid())
                            summary.textContent = e.message;
                    }
                    finally {
                        save.disabled = false;
                    } };
                }
                const remove = make('details'), deleteLabel = make('summary', t('删除')), explain = make('p', t('将删除此记忆及其来源和派生关联记录，旧备份不受影响。'));
                remove.append(deleteLabel, explain);
                button('确认删除', 'delete', { recordId: r.id }, remove);
                actions.append(remove);
                list.append(card);
            }
            if (!data.records.length)
                list.append(make('p', t(mode === 'emotion' ? '暂无情感记录' : '暂无长期记忆')));
            status.textContent = `${Math.min(offset + 1, data.total)}–${Math.min(offset + pageSize, data.total)} / ${data.total}`;
            prev.disabled = offset === 0;
            next.disabled = offset + pageSize >= data.total;
        }
        entry.onclick = () => { if (!valid() || dialog.open)
            return; dialog.showModal(); select('emotion'); };
        close.onclick = () => dialog.close();
        dialog.addEventListener('close', () => { if (!dialog.open)
            resetContent(); });
        prev.onclick = () => { offset = Math.max(0, offset - pageSize); void load(); };
        next.onclick = () => { offset += pageSize; void load(); };
        async function sync() {
            if (!opts.valid() || document.visibilityState === 'hidden') {
                clear();
                return;
            }
            const id = opts.session();
            if (session !== id) {
                clear();
                session = id;
            }
            element.hidden = false;
            entry.hidden = false;
            if (opts.engine?.() !== 'mixsoul') {
                availability = 'idle';
                return;
            }
            if (availability !== 'idle')
                return;
            availability = 'loading';
            const ticket = generation;
            try {
                await call('status');
                if (ticket === generation && valid())
                    availability = 'ready';
            }
            catch {
                if (ticket === generation && valid())
                    availability = 'unavailable';
            }
        }
        if (typeof MutationObserver === 'function') {
            const observer = new MutationObserver(() => { if (!opts.valid())
                clear(); });
            for (const id of ['lock-screen', 'login-dialog']) {
                const node = document.getElementById(id);
                if (node)
                    observer.observe(node, { attributes: true, attributeFilter: ['hidden', 'open', 'class'] });
            }
        }
        document.addEventListener('visibilitychange', () => { if (document.visibilityState === 'hidden')
            clear(); });
        return { element, entry, sync, clear };
    }
    root.AideAssistantMemory = { create };
})(typeof window === 'object' ? window : globalThis);
