"use strict";
(function () {
    'use strict';
    const STATUS_LABEL = {
        pending: '待执行', in_progress: '进行中', awaiting_acceptance: '待验收',
        completed: '已完成', failed: '失败', blocked: '受阻', closed: '已关闭', cancelled: '已停止',
    };
    let input = null;
    let entries = [];
    let rail = null;
    let tooltip = null;
    let activeTooltipMarker = null;
    let resizeObserver = null;
    let measureFrame = 0;
    let dynamicSheet = null;
    let railCSS = '';
    let tooltipCSS = '';
    const expandedSessions = new Set();
    function buildEntries(session) {
        const plan = Array.isArray(session?.plan) ? session.plan : [];
        // Show explicit goals and every run's root execution plan in the
        // conversation rail. Ordinary tasks must be visible without first opening
        // the trajectory sheet or creating a parent goal by hand.
        return plan.filter((item) => item?.source === 'user' ||
            item?.source === 'aide' && !!item.runId && !item.parentId).map((item, index) => ({
            id: String(item.id || index), title: String(item.title || ''), detail: String(item.detail || ''),
            status: String(item.status || 'pending'), at: item.updated || item.created, item,
        }));
    }
    function currentIndex(items) {
        const index = items.findIndex(item => !['completed', 'closed', 'cancelled'].includes(item.status));
        return index >= 0 ? index : Math.max(0, items.length - 1);
    }
    function buildView(items, expanded) {
        const focus = currentIndex(items);
        return { focus, historyCount: focus, visible: expanded ? items : items.slice(focus) };
    }
    function glyph(status) {
        if (status === 'completed')
            return '✓';
        if (status === 'failed')
            return '✕';
        if (status === 'blocked' || status === 'awaiting_acceptance')
            return '!';
        if (status === 'in_progress')
            return '●';
        if (status === 'closed' || status === 'cancelled')
            return '—';
        return '';
    }
    function statusLabel(status, t) {
        return t(STATUS_LABEL[status] || '待执行');
    }
    function ensureElements(t) {
        if (rail && tooltip)
            return true;
        if (typeof document === 'undefined' || !document.body)
            return false;
        rail = document.createElement('nav');
        rail.id = 'session-plan-rail';
        rail.className = 'session-plan-rail';
        rail.setAttribute('aria-label', t('计划状态导航'));
        rail.hidden = true;
        tooltip = document.createElement('aside');
        tooltip.id = 'session-plan-popover';
        tooltip.className = 'session-plan-popover';
        tooltip.setAttribute('role', 'tooltip');
        tooltip.hidden = true;
        document.body.append(rail, tooltip);
        return true;
    }
    function syncDynamicStyles() {
        if (typeof CSSStyleSheet === 'undefined')
            return;
        if (!dynamicSheet) {
            dynamicSheet = new CSSStyleSheet();
            document.adoptedStyleSheets = [...document.adoptedStyleSheets, dynamicSheet];
        }
        dynamicSheet.replaceSync(railCSS + tooltipCSS);
    }
    function hideTooltip() {
        if (tooltip)
            tooltip.hidden = true;
        activeTooltipMarker?.removeAttribute('aria-describedby');
        activeTooltipMarker = null;
    }
    function showTooltip(entry, marker) {
        if (!tooltip || !input)
            return;
        hideTooltip();
        const title = document.createElement('h3');
        title.textContent = entry.title || input.t('未命名任务');
        const body = document.createElement('p');
        body.textContent = entry.detail;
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
        status.textContent = statusLabel(entry.status, input.t);
        footer.append(time, status);
        tooltip.replaceChildren(title, body, footer);
        tooltip.hidden = false;
        marker.setAttribute('aria-describedby', tooltip.id);
        activeTooltipMarker = marker;
        const anchor = marker.getBoundingClientRect();
        const box = tooltip.getBoundingClientRect();
        const left = Math.max(12, Math.min(anchor.left - box.width - 12, window.innerWidth - box.width - 12));
        const top = Math.max(12, Math.min(anchor.top - 12, window.innerHeight - box.height - 12));
        tooltipCSS = `#session-plan-popover{left:${Math.round(left)}px;top:${Math.round(top)}px;}`;
        syncDynamicStyles();
    }
    function draw() {
        if (!rail || !input)
            return;
        hideTooltip();
        const sessionID = String(input.session?.id || '');
        const expanded = expandedSessions.has(sessionID);
        const view = buildView(entries, expanded);
        const track = document.createElement('div');
        track.className = 'session-plan-track';
        if (view.historyCount > 0) {
            const history = document.createElement('button');
            history.type = 'button';
            history.className = 'session-plan-history';
            history.dataset.count = String(view.historyCount);
            const dots = document.createElement('span');
            dots.className = 'session-plan-history-dots';
            dots.setAttribute('aria-hidden', 'true');
            for (let index = 0; index < 3; index += 1)
                dots.append(document.createElement('i'));
            const count = document.createElement('span');
            count.className = 'session-plan-history-count';
            count.textContent = String(view.historyCount);
            count.setAttribute('aria-hidden', 'true');
            history.append(dots, count);
            history.setAttribute('aria-label', input.t(expanded ? '收起 {0} 项历史任务' : '展开 {0} 项历史任务', view.historyCount));
            history.title = input.t(expanded ? '收起 {0} 项历史任务' : '展开 {0} 项历史任务', view.historyCount);
            history.setAttribute('aria-expanded', String(expanded));
            history.addEventListener('click', () => {
                if (expandedSessions.has(sessionID))
                    expandedSessions.delete(sessionID);
                else
                    expandedSessions.add(sessionID);
                draw();
            });
            track.append(history);
        }
        for (const entry of view.visible) {
            const marker = document.createElement('button');
            marker.type = 'button';
            marker.className = 'session-plan-marker status-' + entry.status.replace(/[^a-z_]/g, '');
            if (entry === entries[view.focus])
                marker.classList.add('current');
            marker.dataset.planId = entry.id;
            marker.textContent = glyph(entry.status);
            marker.setAttribute('aria-label', entry.title + ' · ' + statusLabel(entry.status, input.t));
            marker.addEventListener('mouseenter', () => showTooltip(entry, marker));
            marker.addEventListener('mouseleave', hideTooltip);
            marker.addEventListener('focus', () => showTooltip(entry, marker));
            marker.addEventListener('blur', hideTooltip);
            marker.addEventListener('click', () => {
                if (!input)
                    return;
                hideTooltip();
                input.open(entry.item);
            });
            track.append(marker);
        }
        rail.replaceChildren(track);
    }
    function measure() {
        measureFrame = 0;
        if (!input || !entries.length || document.hidden || !rail)
            return;
        const rect = input.conversation.getBoundingClientRect();
        if (rect.width <= 0 || rect.height <= 0)
            return;
        rail.hidden = false;
        railCSS = `#session-plan-rail{left:${Math.round(rect.right - 28)}px;top:${Math.round(rect.top + 10)}px;height:${Math.max(0, Math.round(rect.height - 20))}px;}`;
        syncDynamicStyles();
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
        input = null;
        entries = [];
        rail?.replaceChildren();
        if (rail)
            rail.hidden = true;
        if (dynamicSheet)
            document.adoptedStyleSheets = document.adoptedStyleSheets.filter(sheet => sheet !== dynamicSheet);
        dynamicSheet = null;
        railCSS = '';
        tooltipCSS = '';
    }
    function render(next) {
        clear();
        if (!next.session || document.hidden)
            return;
        const nextEntries = buildEntries(next.session);
        if (!nextEntries.length || !ensureElements(next.t))
            return;
        input = next;
        entries = nextEntries;
        rail.setAttribute('aria-label', next.t('计划状态导航'));
        draw();
        if (typeof ResizeObserver !== 'undefined') {
            resizeObserver = new ResizeObserver(scheduleMeasure);
            resizeObserver.observe(next.conversation);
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
    const api = Object.freeze({ render, clear, buildEntries, buildView, glyph, statusLabel });
    if (typeof module !== 'undefined' && module.exports)
        module.exports = api;
    if (typeof window !== 'undefined')
        window.AideSessionPlanRail = api;
})();
