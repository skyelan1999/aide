"use strict";
(function () {
    'use strict';
    const MAX_ENTRIES = 80;
    const MAX_TITLE = 72;
    const MAX_BODY = 360;
    let input = null;
    let entries = [];
    let articles = [];
    let markers = [];
    let rail = null;
    let tooltip = null;
    let activeTooltipMarker = null;
    let activeTooltipEntryId = null;
    let activeTooltipSessionId = null;
    let activeIndex = -1;
    let measureFrame = 0;
    let resizeObserver = null;
    let scrollConversation = null;
    function excerpt(value, maximum = MAX_BODY) {
        if (typeof value !== 'string')
            return '';
        // Bound the source copy before cleanup: large answers must not be duplicated.
        const source = value.slice(0, maximum * 4);
        const compact = source
            .replace(/```[\s\S]*?```/g, ' ')
            .replace(/!\[[^\]]*\]\([^)]*\)/g, ' ')
            .replace(/\[([^\]]+)\]\([^)]*\)/g, '$1')
            .replace(/<[^>]+>/g, ' ')
            .replace(/^\s{0,3}(?:#{1,6}|>|[-*+] |\d+\. )/gm, '')
            .replace(/[*_`~]/g, '')
            .replace(/\s+/g, ' ')
            .trim();
        if (!compact)
            return '';
        return compact.length > maximum ? compact.slice(0, maximum - 1).trimEnd() + '…' : compact;
    }
    function titleOf(value) {
        if (typeof value !== 'string')
            return '';
        return excerpt(value.slice(0, MAX_TITLE * 4).split(/\r?\n/, 1)[0], MAX_TITLE);
    }
    function latestAnswer(run) {
        const steps = Array.isArray(run?.steps) ? run.steps : [];
        for (let index = steps.length - 1; index >= 0; index--) {
            const step = steps[index];
            const segments = Array.isArray(step?.outputSegments) ? step.outputSegments : [];
            for (let part = segments.length - 1; part >= 0; part--) {
                if (excerpt(segments[part]?.content))
                    return segments[part].content;
            }
            if (excerpt(step?.content))
                return step.content;
        }
        return typeof run?.error === 'string' ? run.error : '';
    }
    function boundedEntries(all) {
        if (all.length <= MAX_ENTRIES)
            return all;
        // Preserve an overview of the whole loaded window instead of retaining every
        // long conversation item or showing only the newest entries.
        return Array.from({ length: MAX_ENTRIES }, (_, index) => all[Math.round(index * (all.length - 1) / (MAX_ENTRIES - 1))]);
    }
    function buildEntries(session, t) {
        const all = [];
        const runs = Array.isArray(session?.runs) ? session.runs : [];
        runs.forEach((run, index) => {
            const answer = latestAnswer(run);
            const tools = Array.isArray(run?.toolUses) ? run.toolUses.length : (Array.isArray(run?.toolCalls) ? run.toolCalls.length : 0);
            const body = excerpt(answer) ||
                (tools ? t('未返回回答（已完成 {0} 次工具调用）', tools) : excerpt(run?.prompt) || t('暂无文字输出'));
            all.push({
                id: 'run:' + String(run?.id || index), targetIndex: all.length,
                title: titleOf(run?.prompt) || t('第 {0} 轮', index + 1), body,
                at: run?.updated || run?.created, status: typeof isBackgroundApproval === 'function' && isBackgroundApproval(run) ? 'running' : String(run?.status || 'completed'),
            });
        });
        const messages = Array.isArray(session?.messages) ? session.messages : [];
        messages.forEach((message, index) => {
            if (message?.role !== 'assistant' || !excerpt(message?.content))
                return;
            all.push({
                id: 'message:' + String(message?.id || index), targetIndex: all.length,
                title: t('助手补充'), body: excerpt(message.content),
                at: message?.created, status: 'completed',
            });
        });
        return boundedEntries(all);
    }
    function ensureElements(t) {
        if (rail && tooltip)
            return true;
        if (typeof document === 'undefined' || !document.body)
            return false;
        rail = document.createElement('nav');
        rail.id = 'session-summary-rail';
        rail.className = 'session-summary-rail';
        rail.setAttribute('aria-label', t('会话摘要导航'));
        rail.hidden = true;
        tooltip = document.createElement('aside');
        tooltip.id = 'session-summary-popover';
        tooltip.className = 'session-summary-popover';
        tooltip.setAttribute('role', 'tooltip');
        tooltip.hidden = true;
        document.body.append(rail, tooltip);
        return true;
    }
    function hideTooltip(marker) {
        if (marker && activeTooltipMarker !== marker)
            return;
        if (tooltip)
            tooltip.hidden = true;
        activeTooltipMarker?.removeAttribute('aria-describedby');
        activeTooltipMarker = null;
        activeTooltipEntryId = null;
        activeTooltipSessionId = null;
    }
    function showTooltip(entry, marker) {
        if (!tooltip)
            return;
        hideTooltip();
        const title = document.createElement('h3');
        title.textContent = entry.title;
        const body = document.createElement('p');
        body.textContent = entry.body;
        const footer = document.createElement('footer');
        const time = document.createElement('time');
        const parsed = window.AideSessionTimeline?.timeOf(entry.at);
        if (parsed !== null && parsed !== undefined) {
            const date = new Date(parsed);
            time.dateTime = date.toISOString();
            time.textContent = date.toLocaleString(document.documentElement.lang || undefined, {
                month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit',
            });
        }
        const status = document.createElement('span');
        const statusKeys = {
            running: '运行中', paused: '已暂停', failed: '失败', completed: '已完成',
            awaiting_clarification: '待回答', awaiting_approval: '待审批', cancelled: '已停止',
        };
        status.textContent = input?.t(statusKeys[entry.status] || '已完成') || '';
        footer.append(time, status);
        tooltip.replaceChildren(title, body, footer);
        tooltip.hidden = false;
        marker.setAttribute('aria-describedby', tooltip.id);
        activeTooltipMarker = marker;
        activeTooltipEntryId = entry.id;
        activeTooltipSessionId = String(input?.session?.id || '');
        placeTooltip(marker);
    }
    function placeTooltip(marker) {
        if (!tooltip || tooltip.hidden)
            return;
        const anchor = marker.getBoundingClientRect();
        const box = tooltip.getBoundingClientRect();
        const left = Math.max(12, Math.min(anchor.right + 14, window.innerWidth - box.width - 12));
        const top = Math.max(12, Math.min(anchor.top - 12, window.innerHeight - box.height - 12));
        tooltip.style.left = left + 'px';
        tooltip.style.top = top + 'px';
    }
    function updateActive() {
        if (!input || !entries.length)
            return;
        const readingTop = input.conversation.scrollTop + input.conversation.clientHeight * 0.3;
        let next = 0;
        for (let index = 0; index < entries.length; index++) {
            if ((entries[index].documentTop || 0) <= readingTop)
                next = index;
            else
                break;
        }
        if (next === activeIndex)
            return;
        if (markers[activeIndex])
            markers[activeIndex].classList.remove('active');
        activeIndex = next;
        markers[activeIndex]?.classList.add('active');
        const maxDistance = Math.max(next, markers.length - 1 - next, 1);
        markers.forEach((marker, index) => {
            const depth = 1 - Math.abs(index - next) / maxDistance * 0.68;
            marker.style.setProperty('--summary-depth', depth.toFixed(3));
        });
    }
    function measure() {
        measureFrame = 0;
        if (!input || !entries.length || document.hidden)
            return;
        const conversation = input.conversation;
        const rect = conversation.getBoundingClientRect();
        if (!rail || rect.width <= 0 || rect.height <= 0)
            return;
        rail.hidden = false;
        rail.style.left = Math.round(rect.left + 5) + 'px';
        rail.style.top = Math.round(rect.top + 10) + 'px';
        rail.style.height = Math.max(0, Math.round(rect.height - 20)) + 'px';
        const total = Math.max(1, conversation.scrollHeight);
        const trackHeight = Math.max(1, rect.height - 28);
        entries.forEach((entry, index) => {
            const article = articles[entry.targetIndex];
            const marker = markers[index];
            if (!article || !marker)
                return;
            entry.documentTop = article.getBoundingClientRect().top - rect.top + conversation.scrollTop;
            const ratio = Math.max(0, Math.min(1, entry.documentTop / total));
            marker.style.top = (4 + ratio * trackHeight) + 'px';
        });
        if (activeTooltipMarker)
            placeTooltip(activeTooltipMarker);
        updateActive();
    }
    function scheduleMeasure() {
        if (!measureFrame && input && !document.hidden)
            measureFrame = requestAnimationFrame(measure);
    }
    function clear() {
        hideTooltip();
        if (measureFrame)
            cancelAnimationFrame(measureFrame);
        measureFrame = 0;
        resizeObserver?.disconnect();
        resizeObserver = null;
        scrollConversation?.removeEventListener('scroll', updateActive);
        scrollConversation = null;
        input = null;
        entries = [];
        articles = [];
        markers = [];
        activeIndex = -1;
        rail?.replaceChildren();
        if (rail)
            rail.hidden = true;
    }
    function render(next) {
        const previousMarker = activeTooltipMarker;
        const preserveTooltip = !!previousMarker &&
            activeTooltipSessionId === String(next.session?.id || '') &&
            (previousMarker === document.activeElement || previousMarker.matches(':hover'));
        const previousEntryId = preserveTooltip ? activeTooltipEntryId : null;
        const previousMode = preserveTooltip && previousMarker === document.activeElement ? 'focus' : 'hover';
        clear();
        if (!next.session || document.hidden)
            return;
        const allArticles = Array.from(next.timeline.children).filter((child) => child instanceof HTMLElement && (child.classList.contains('run') || child.classList.contains('assistant-msg')));
        const nextEntries = buildEntries(next.session, next.t).filter(entry => allArticles[entry.targetIndex]);
        if (!nextEntries.length || !ensureElements(next.t))
            return;
        input = next;
        entries = nextEntries;
        articles = allArticles;
        rail.setAttribute('aria-label', next.t('会话摘要导航'));
        const fragment = document.createDocumentFragment();
        markers = entries.map(entry => {
            const marker = document.createElement('button');
            marker.type = 'button';
            marker.className = 'session-summary-marker status-' + entry.status.replace(/[^a-z_]/g, '');
            marker.dataset.summaryId = entry.id;
            marker.setAttribute('aria-label', entry.title + ' · ' + entry.body);
            marker.addEventListener('mouseenter', () => showTooltip(entry, marker));
            marker.addEventListener('mouseleave', () => hideTooltip(marker));
            marker.addEventListener('focus', () => showTooltip(entry, marker));
            marker.addEventListener('blur', () => hideTooltip(marker));
            marker.addEventListener('click', () => {
                const article = articles[entry.targetIndex];
                if (!article || !input)
                    return;
                hideTooltip();
                input.navigate(article, entry);
            });
            fragment.append(marker);
            return marker;
        });
        rail.append(fragment);
        if (previousEntryId) {
            const index = entries.findIndex(entry => entry.id === previousEntryId);
            const marker = markers[index];
            if (index >= 0 && marker) {
                if (previousMode === 'focus')
                    marker.focus({ preventScroll: true });
                else
                    showTooltip(entries[index], marker);
            }
        }
        scrollConversation = next.conversation;
        scrollConversation.addEventListener('scroll', updateActive, { passive: true });
        if (typeof ResizeObserver !== 'undefined') {
            resizeObserver = new ResizeObserver(scheduleMeasure);
            resizeObserver.observe(next.conversation);
            articles.forEach(article => resizeObserver.observe(article));
        }
        scheduleMeasure();
    }
    if (typeof window !== 'undefined' && typeof document !== 'undefined') {
        window.addEventListener('resize', scheduleMeasure, { passive: true });
        window.addEventListener('pagehide', clear);
        document.addEventListener('visibilitychange', () => { if (document.hidden)
            clear(); });
        document.addEventListener('keydown', event => { if (event.key === 'Escape')
            hideTooltip(); });
    }
    const api = Object.freeze({ render, clear, buildEntries, excerpt, MAX_ENTRIES });
    if (typeof module !== 'undefined' && module.exports)
        module.exports = api;
    if (typeof window !== 'undefined')
        window.AideSessionSummaryRail = api;
})();
