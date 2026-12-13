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
    let turnKey = '';
    let expanded = false;
    let historyButton;
    let steps;
    const markers = new Map();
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
    function latestRunId(items, run) {
        if (run?.id)
            return String(run.id);
        // Older session snapshots may have plan entries but no run list.
        for (let i = items.length - 1; i >= 0; i--) {
            if (items[i].item.runId)
                return String(items[i].item.runId);
        }
        return '';
    }
    function buildView(items, expanded, run) {
        const runId = latestRunId(items, run);
        const history = [];
        const current = [];
        // Without run associations retain the manual goal list's original behavior.
        const start = runId ? 0 : currentIndex(items);
        items.forEach((entry, i) => {
            const belongs = runId ? String(entry.item.runId) === runId || entry.id === run?.planTaskId : i >= start;
            (belongs ? current : history).push(entry);
        });
        const active = current.find(entry => entry.status === 'in_progress');
        return {
            active, historyCount: history.length,
            visible: expanded ? history.concat(current) : current,
        };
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
        const track = document.createElement('div');
        track.className = 'session-plan-track';
        steps = document.createElement('div');
        steps.id = 'session-plan-steps';
        steps.className = 'session-plan-steps';
        steps.addEventListener('scroll', () => {
            if (activeTooltipMarker && document.activeElement === activeTooltipMarker)
                positionTooltip(activeTooltipMarker);
            else
                hideTooltip();
        }, { passive: true });
        historyButton = document.createElement('button');
        historyButton.type = 'button';
        historyButton.className = 'session-plan-history';
        historyButton.setAttribute('aria-controls', steps.id);
        const dots = document.createElement('span');
        dots.className = 'session-plan-history-dots';
        dots.setAttribute('aria-hidden', 'true');
        for (let index = 0; index < 3; index += 1)
            dots.append(document.createElement('i'));
        historyButton.append(dots);
        historyButton.addEventListener('click', () => {
            hideTooltip();
            expanded = !expanded;
            draw();
            // Keep the newest history and current steps in reach for long sessions.
            steps.scrollTop = expanded ? steps.scrollHeight : 0;
        });
        track.append(historyButton, steps);
        rail.append(track);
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
        positionTooltip(marker);
    }
    function positionTooltip(marker) {
        if (!tooltip)
            return;
        const anchor = marker.getBoundingClientRect();
        const bounds = steps.getBoundingClientRect();
        if (!anchor.width || anchor.bottom <= bounds.top || anchor.top >= bounds.bottom)
            return hideTooltip();
        const box = tooltip.getBoundingClientRect();
        const left = Math.max(12, Math.min(anchor.left - box.width - 12, window.innerWidth - box.width - 12));
        const top = Math.max(12, Math.min(anchor.top - 12, window.innerHeight - box.height - 12));
        tooltipCSS = `#session-plan-popover{left:${Math.round(left)}px;top:${Math.round(top)}px;}`;
        syncDynamicStyles();
    }
    function statusIcon(status) {
        const icon = document.createElement('span');
        icon.className = 'session-plan-icon';
        icon.setAttribute('aria-hidden', 'true');
        if (status === 'completed' || status === 'failed') {
            const ns = 'http://www.w3.org/2000/svg';
            const svg = document.createElementNS(ns, 'svg');
            svg.setAttribute('viewBox', '0 0 20 20');
            const path = document.createElementNS(ns, 'path');
            path.setAttribute('d', status === 'completed' ? 'M3 10.5 8 15 17 5' : 'M4.5 4.5 15.5 15.5 M15.5 4.5 4.5 15.5');
            svg.append(path);
            icon.append(svg);
        }
        else {
            icon.textContent = glyph(status);
        }
        return icon;
    }
    function draw() {
        if (!rail || !input)
            return;
        const { session, t } = input;
        const run = session.runs?.at(-1);
        const view = buildView(entries, expanded, run);
        historyButton.hidden = !view.historyCount;
        historyButton.title = t(expanded ? '收起 {0} 项历史任务' : '展开 {0} 项历史任务', view.historyCount);
        historyButton.setAttribute('aria-label', historyButton.title);
        historyButton.setAttribute('aria-expanded', String(expanded));
        // Keep buttons mounted across stream updates so focus, scroll and motion
        // survive a refresh. Only a real status transition animates a new symbol.
        const visible = new Set(view.visible.map(entry => entry.id));
        for (const [id, marker] of markers) {
            if (visible.has(id))
                continue;
            if (marker === activeTooltipMarker)
                hideTooltip();
            marker.remove();
            markers.delete(id);
        }
        view.visible.forEach((entry, index) => {
            const historical = expanded && index < view.historyCount;
            let marker = markers.get(entry.id);
            if (!marker) {
                marker = document.createElement('button');
                marker.type = 'button';
                marker.dataset.planId = entry.id;
                markers.set(entry.id, marker);
            }
            const active = entry === view.active && (!run || ['running', 'awaiting_clarification'].includes(run.status));
            marker.className = 'session-plan-marker status-' + entry.status.replace(/[^a-z_]/g, '') +
                (historical ? ' historical' : '') + (active ? ' current' : '');
            if (active)
                marker.setAttribute('aria-current', 'step');
            else
                marker.removeAttribute('aria-current');
            if (marker.dataset.status !== entry.status) {
                const icon = statusIcon(entry.status);
                if (marker.dataset.status && !historical)
                    icon.className += ' changed';
                marker.dataset.status = entry.status;
                marker.replaceChildren(icon);
            }
            marker.setAttribute('aria-label', entry.title + ' · ' + statusLabel(entry.status, t));
            marker.onmouseenter = marker.onfocus = () => showTooltip(entry, marker);
            marker.onmouseleave = marker.onblur = hideTooltip;
            marker.onclick = () => {
                hideTooltip();
                input?.open(entry.item);
            };
            if (steps.children[index] !== marker)
                steps.insertBefore(marker, steps.children[index] || null);
            if (marker === activeTooltipMarker)
                showTooltip(entry, marker);
        });
    }
    function measure() {
        measureFrame = 0;
        if (!input || !entries.length || document.hidden || !rail)
            return;
        const rect = input.conversation.getBoundingClientRect();
        rail.hidden = rect.width <= 0 || rect.height <= 0;
        if (rail.hidden)
            return hideTooltip();
        const css = `#session-plan-rail{left:${rect.right}px;top:${Math.round(rect.top + 10)}px;height:${Math.max(0, Math.round(rect.height - 20))}px;}`;
        if (railCSS !== css) {
            railCSS = css;
            syncDynamicStyles();
            if (activeTooltipMarker)
                positionTooltip(activeTooltipMarker);
        }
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
        expanded = false;
        turnKey = '';
        markers.clear();
        steps?.replaceChildren();
        if (rail)
            rail.hidden = true;
        if (dynamicSheet)
            document.adoptedStyleSheets = document.adoptedStyleSheets.filter(sheet => sheet !== dynamicSheet);
        dynamicSheet = null;
        railCSS = '';
        tooltipCSS = '';
    }
    function render(next) {
        if (!next.session)
            return clear();
        const nextEntries = buildEntries(next.session);
        if (!nextEntries.length || !ensureElements(next.t))
            return clear();
        const nextTurn = JSON.stringify([next.session.id, latestRunId(nextEntries, next.session.runs?.at(-1))]);
        if (nextTurn !== turnKey) {
            hideTooltip();
            expanded = false;
            turnKey = nextTurn;
            markers.clear();
            steps.replaceChildren();
            steps.scrollTop = 0;
        }
        if (input?.conversation !== next.conversation) {
            resizeObserver?.disconnect();
            resizeObserver = null;
        }
        input = next;
        entries = nextEntries;
        rail.setAttribute('aria-label', next.t('计划状态导航'));
        draw();
        if (!resizeObserver && typeof ResizeObserver !== 'undefined') {
            resizeObserver = new ResizeObserver(scheduleMeasure);
            resizeObserver.observe(next.conversation);
        }
        scheduleMeasure();
    }
    if (typeof window !== 'undefined' && typeof document !== 'undefined') {
        window.addEventListener('resize', scheduleMeasure, { passive: true });
        window.addEventListener('pagehide', clear);
        document.addEventListener('visibilitychange', () => {
            if (document.hidden)
                hideTooltip();
            else
                scheduleMeasure();
        });
        document.addEventListener('keydown', event => { if (event.key === 'Escape')
            hideTooltip(); });
    }
    const api = Object.freeze({ render, clear, buildEntries, buildView, glyph, statusLabel });
    if (typeof module !== 'undefined' && module.exports)
        module.exports = api;
    if (typeof window !== 'undefined')
        window.AideSessionPlanRail = api;
})();
