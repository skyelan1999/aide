"use strict";
'use strict';
(function () {
    let translate = key => key;
    const t = (key, ...args) => translate(key, ...args);
    let requestSequence = 0;
    function formatBytes(value) {
        const bytes = Math.max(0, Number(value) || 0);
        const units = ['B', 'KB', 'MB', 'GB', 'TB', 'PB'];
        let scaled = bytes;
        let index = 0;
        while (scaled >= 1000 && index < units.length - 1) {
            scaled /= 1000;
            index += 1;
        }
        const digits = index === 0 ? 0 : scaled < 10 ? 2 : scaled < 100 ? 1 : 0;
        return `${scaled.toFixed(digits)} ${units[index]}`;
    }
    function formatTime(value) {
        const date = new Date(value);
        return Number.isNaN(date.getTime()) ? '' : date.toLocaleString(window.aideI18n?.language() === 'en' ? 'en-US' : 'zh-CN', { hour12: false });
    }
    function utcDay(offset) {
        const date = new Date();
        date.setUTCDate(date.getUTCDate() + offset);
        return date.toISOString().slice(0, 10);
    }
    function selectNetworkDays(days, range) {
        const source = days && typeof days === 'object' ? days : {};
        if (range === 'all')
            return Object.keys(source).sort().map(key => ({ day: key, ...(source[key] || {}) }));
        const count = range === '30' ? 30 : 7;
        return Array.from({ length: count }, (_, index) => {
            const day = utcDay(index - count + 1);
            return { day, ...(source[day] || {}) };
        });
    }
    function totalBytes(item) { return (Number(item?.uploadBytes) || 0) + (Number(item?.downloadBytes) || 0); }
    function sumNetwork(entries) {
        const interfaces = {};
        let uploadBytes = 0;
        let downloadBytes = 0;
        let localUploadBytes = 0;
        let localDownloadBytes = 0;
        entries.forEach(entry => {
            uploadBytes += Number(entry.uploadBytes) || 0;
            downloadBytes += Number(entry.downloadBytes) || 0;
            localUploadBytes += Number(entry.localUploadBytes) || 0;
            localDownloadBytes += Number(entry.localDownloadBytes) || 0;
            Object.entries(entry.interfaces || {}).forEach(([name, value]) => {
                interfaces[name] ||= { uploadBytes: 0, downloadBytes: 0 };
                interfaces[name].uploadBytes += Number(value.uploadBytes) || 0;
                interfaces[name].downloadBytes += Number(value.downloadBytes) || 0;
            });
        });
        return { uploadBytes, downloadBytes, localUploadBytes, localDownloadBytes, interfaces };
    }
    function metric(label, value, caption, className = '') {
        const card = document.createElement('div');
        card.className = `analytics-metric ${className}`;
        const name = document.createElement('span');
        name.className = 'analytics-metric-label';
        name.textContent = label;
        const strong = document.createElement('strong');
        strong.className = 'analytics-metric-value';
        strong.textContent = value;
        const small = document.createElement('small');
        small.className = 'analytics-metric-caption';
        small.textContent = caption;
        card.append(name, strong, small);
        return card;
    }
    function sectionTitle(text) {
        const title = document.createElement('h3');
        title.className = 'analytics-section-title';
        title.textContent = text;
        return title;
    }
    function toolbar(onRange, onRefresh) {
        const element = document.createElement('div');
        element.className = 'analytics-toolbar';
        const ranges = document.createElement('div');
        ranges.className = 'analytics-range';
        ranges.setAttribute('role', 'group');
        ranges.setAttribute('aria-label', t('统计范围'));
        let selected = '7';
        [['7', t('近 7 天')], ['30', t('近 30 天')], ['all', t('全部')]].forEach(([value, label]) => {
            const button = document.createElement('button');
            button.type = 'button';
            button.textContent = label;
            button.dataset.range = value;
            button.setAttribute('aria-pressed', String(value === selected));
            button.addEventListener('click', () => {
                selected = value;
                ranges.querySelectorAll('button').forEach(item => item.setAttribute('aria-pressed', String(item.dataset.range === value)));
                onRange(value);
            });
            ranges.append(button);
        });
        const refresh = document.createElement('button');
        refresh.type = 'button';
        refresh.className = 'analytics-refresh';
        refresh.textContent = t('刷新');
        refresh.addEventListener('click', onRefresh);
        element.append(ranges, refresh);
        return { element, range: () => selected };
    }
    function statusNode() { const node = document.createElement('p'); node.className = 'analytics-status'; node.setAttribute('role', 'status'); return node; }
    function networkChart(entries) {
        const wrap = document.createElement('div');
        wrap.className = 'network-chart';
        const width = 760;
        const height = 240;
        const left = 64;
        const right = 18;
        const top = 18;
        const bottom = 40;
        const plotWidth = width - left - right;
        const plotHeight = height - top - bottom;
        const maximum = Math.max(1, ...entries.map(totalBytes));
        const step = plotWidth / Math.max(1, entries.length);
        const barWidth = Math.max(2, Math.min(18, step * 0.62));
        const svg = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
        svg.setAttribute('viewBox', `0 0 ${width} ${height}`);
        svg.classList.add('network-chart-svg');
        svg.setAttribute('role', 'img');
        svg.setAttribute('aria-label', t('按日上传与下载网络流量图'));
        const title = document.createElementNS(svg.namespaceURI, 'title');
        title.textContent = t('按日上传与下载网络流量图');
        svg.append(title);
        [0, .5, 1].forEach(ratio => {
            const y = top + plotHeight * (1 - ratio);
            const line = document.createElementNS(svg.namespaceURI, 'line');
            line.setAttribute('x1', String(left));
            line.setAttribute('x2', String(width - right));
            line.setAttribute('y1', String(y));
            line.setAttribute('y2', String(y));
            line.classList.add('analytics-grid-line');
            svg.append(line);
            const text = document.createElementNS(svg.namespaceURI, 'text');
            text.setAttribute('x', String(left - 9));
            text.setAttribute('y', String(y + 4));
            text.setAttribute('text-anchor', 'end');
            text.classList.add('analytics-axis-label');
            text.textContent = formatBytes(maximum * ratio);
            svg.append(text);
        });
        entries.forEach((entry, index) => {
            const upload = Number(entry.uploadBytes) || 0;
            const download = Number(entry.downloadBytes) || 0;
            const total = upload + download;
            const x = left + step * index + (step - barWidth) / 2;
            const uploadHeight = upload ? Math.max(1, plotHeight * upload / maximum) : 0;
            const downloadHeight = download ? Math.max(1, plotHeight * download / maximum) : 0;
            const group = document.createElementNS(svg.namespaceURI, 'g');
            const tooltip = document.createElementNS(svg.namespaceURI, 'title');
            tooltip.textContent = `${entry.day}\n${t('上传')} ${formatBytes(upload)}\n${t('下载')} ${formatBytes(download)}\n${t('外部总流量')} ${formatBytes(total)}`;
            group.append(tooltip);
            if (downloadHeight) {
                const rect = document.createElementNS(svg.namespaceURI, 'rect');
                rect.setAttribute('x', String(x));
                rect.setAttribute('width', String(barWidth));
                rect.setAttribute('y', String(top + plotHeight - downloadHeight));
                rect.setAttribute('height', String(downloadHeight));
                rect.setAttribute('rx', '2');
                rect.classList.add('network-bar-download');
                group.append(rect);
            }
            if (uploadHeight) {
                const rect = document.createElementNS(svg.namespaceURI, 'rect');
                rect.setAttribute('x', String(x));
                rect.setAttribute('width', String(barWidth));
                rect.setAttribute('y', String(top + plotHeight - downloadHeight - uploadHeight));
                rect.setAttribute('height', String(uploadHeight));
                rect.setAttribute('rx', '2');
                rect.classList.add('network-bar-upload');
                group.append(rect);
            }
            svg.append(group);
            const every = Math.max(1, Math.ceil(entries.length / 7));
            if (index % every === 0 || index === entries.length - 1) {
                const text = document.createElementNS(svg.namespaceURI, 'text');
                text.setAttribute('x', String(left + step * index + step / 2));
                text.setAttribute('y', String(height - 13));
                text.setAttribute('text-anchor', 'middle');
                text.classList.add('analytics-axis-label');
                text.textContent = entry.day.slice(5);
                svg.append(text);
            }
        });
        wrap.append(svg);
        const legend = document.createElement('div');
        legend.className = 'analytics-legend';
        const upload = document.createElement('span');
        upload.className = 'is-upload';
        upload.textContent = t('上传');
        const download = document.createElement('span');
        download.className = 'is-download';
        download.textContent = t('下载');
        legend.append(upload, download);
        wrap.append(legend);
        return wrap;
    }
    function renderNetwork(options) {
        translate = options.t || translate;
        const api = options.api;
        const control = document.createElement('div');
        control.className = 'control-value usage-analytics network-usage-analytics';
        const tools = toolbar(() => { if (lastData)
            paint(lastData); }, () => { void load(); });
        const status = statusNode();
        const content = document.createElement('div');
        content.className = 'analytics-content';
        control.append(tools.element, status, content);
        let lastData = null;
        const serial = ++requestSequence;
        function paint(data) {
            lastData = data;
            const entries = selectNetworkDays(data.days, tools.range());
            const totals = sumNetwork(entries);
            content.replaceChildren();
            const metrics = document.createElement('div');
            metrics.className = 'analytics-metrics';
            metrics.append(metric(t('外部总流量'), formatBytes(totalBytes(totals)), tools.range() === 'all' ? t('全部记录') : t('近 {0} 天', tools.range()), 'is-total'), metric(t('上传'), formatBytes(totals.uploadBytes), t('Aide 对外发送（已扣除页面连接）')), metric(t('下载'), formatBytes(totals.downloadBytes), t('Aide 从外部接收（已扣除页面连接）')), metric(t('页面连接（已排除）'), formatBytes(totals.localUploadBytes + totals.localDownloadBytes), t('工作台 HTTP 收发，不计入外部流量')));
            content.append(metrics, sectionTitle(t('每日流量趋势')), networkChart(entries));
            content.append(sectionTitle(t('网络接口')));
            const interfaces = Object.entries(totals.interfaces || {}).sort((a, b) => totalBytes(b[1]) - totalBytes(a[1]));
            if (!interfaces.length) {
                const empty = document.createElement('p');
                empty.className = 'analytics-empty';
                empty.textContent = data.available ? t('当前范围还没有网络流量记录。') : t('正在等待可用的网络计数。');
                content.append(empty);
            }
            else {
                const list = document.createElement('div');
                list.className = 'network-interface-list';
                interfaces.forEach(([name, value]) => {
                    const row = document.createElement('div');
                    row.className = 'network-interface-row';
                    const label = document.createElement('strong');
                    label.textContent = name;
                    const upload = document.createElement('span');
                    upload.textContent = `${t('上传')} ${formatBytes(value.uploadBytes)}`;
                    const download = document.createElement('span');
                    download.textContent = `${t('下载')} ${formatBytes(value.downloadBytes)}`;
                    const total = document.createElement('b');
                    total.textContent = formatBytes(totalBytes(value));
                    row.append(label, upload, download, total);
                    list.append(row);
                });
                content.append(list);
            }
            const note = document.createElement('p');
            note.className = 'analytics-note';
            note.textContent = t('按网卡增量估算 Aide 对外通信，并扣除工作台页面 HTTP 收发；包含模型、插件、媒体、实时连接和 SSH。每 5 秒采样，按 UTC 日期归档，不等于运营商计费。');
            content.append(note);
            if (data.legacyExcluded) {
                const warning = document.createElement('p');
                warning.className = 'analytics-warning';
                warning.textContent = t('旧版本混合了页面本机流量，已从当前趋势中排除；原始账本仍保留。');
                content.append(warning);
            }
            if (data.persistenceWarning) {
                const warning = document.createElement('p');
                warning.className = 'analytics-warning';
                warning.textContent = t('历史统计文件暂时无法保存，当前新增数据仅保留在内存中。');
                content.append(warning);
            }
            status.textContent = data.supported && data.available ? `${t('更新于')} ${formatTime(data.sampledAt)}` : t('当前运行环境无法读取 Aide 网络接口计数，未使用 Token 估算替代。');
        }
        async function load() {
            control.setAttribute('aria-busy', 'true');
            status.textContent = t('正在读取网络流量…');
            try {
                const data = await api('/network-usage');
                if (serial !== requestSequence && !control.isConnected)
                    return;
                paint(data);
            }
            catch (error) {
                status.textContent = `${t('网络流量读取失败')}：${error instanceof Error ? error.message : String(error)}`;
            }
            finally {
                control.removeAttribute('aria-busy');
            }
        }
        void load();
        const timer = window.setInterval(() => {
            if (!control.isConnected) {
                window.clearInterval(timer);
                return;
            }
            if (!document.hidden)
                void load();
        }, 30000);
        return control;
    }
    const storageLabels = {
        sessions: '会话与运行记录', memory: '记忆数据', knowledge: '知识索引', config: '配置', stats: '统计数据', audit: '审计日志', plugins: '插件', messages: '消息与协作', market: '插件市场数据', assistant: '小秘数据', '_root': '根目录文件',
    };
    function storageGroup(id) { const source = storageLabels[id] || id; return t(source); }
    const storageColors = ['#4f7cff', '#20a77a', '#f59e42', '#a06ee1', '#e15b78', '#27a9c7', '#8b9a46', '#d67fbf'];
    function selectStorageDisks(data) {
        if (Array.isArray(data?.disks))
            return data.disks;
        const capacity = data?.capacity || {};
        const disks = [{ id: 'aide-data', logicalBytes: data?.data?.logicalBytes, files: data?.data?.files, errors: data?.data?.errors, availableBytes: capacity.dataAvailableBytes }];
        if (data?.workspaceAudit?.reason !== 'ssh-source')
            disks.push({ id: 'current-workspace', logicalBytes: data?.workspace?.logicalBytes, files: data?.workspace?.files, errors: data?.workspace?.errors, availableBytes: capacity.workspaceAvailableBytes });
        return disks;
    }
    function storagePercent(value, total) {
        const percent = total > 0 ? Math.max(0, Number(value) || 0) / total * 100 : 0;
        return `${percent.toFixed(percent > 0 && percent < 1 ? 1 : 0)}%`;
    }
    function storageShareStrip(items, className, label, labelFor = item => storageGroup(String(item.id))) {
        const strip = document.createElement('div');
        strip.className = `storage-share-strip ${className}`;
        strip.setAttribute('role', 'img');
        strip.setAttribute('aria-label', label);
        const total = items.reduce((sum, item) => sum + Math.max(0, Number(item.logicalBytes) || 0), 0);
        items.forEach((item, index) => {
            const bytes = Math.max(0, Number(item.logicalBytes) || 0);
            if (!bytes || !total)
                return;
            const segment = document.createElement('span');
            segment.style.setProperty('--share-color', storageColors[index % storageColors.length]);
            segment.style.width = `${bytes / total * 100}%`;
            segment.title = `${labelFor(item)} ${formatBytes(bytes)} ${storagePercent(bytes, total)}`;
            strip.append(segment);
        });
        return strip;
    }
    function storageDiskLabel(id) {
        if (id === 'aide-data')
            return t('Aide 数据磁盘');
        if (id === 'current-workspace')
            return t('工作区磁盘');
        return id;
    }
    function renderStorage(options) {
        translate = options.t || translate;
        const api = options.api;
        const control = document.createElement('div');
        control.className = 'control-value usage-analytics storage-usage-analytics';
        const actions = document.createElement('div');
        actions.className = 'analytics-toolbar is-end';
        const refresh = document.createElement('button');
        refresh.type = 'button';
        refresh.className = 'analytics-refresh';
        refresh.textContent = t('重新扫描');
        refresh.addEventListener('click', () => { void start(); });
        actions.append(refresh);
        const status = statusNode();
        const content = document.createElement('div');
        content.className = 'analytics-content';
        control.append(actions, status, content);
        const timestamp = statusNode();
        const preview = document.createElement('details');
        preview.hidden = true;
        const previewHeading = document.createElement('summary');
        previewHeading.textContent = t('本次扫描预览：Aide 数据主要分类（最多 8 项）');
        const previewItems = document.createElement('ul');
        preview.append(previewHeading, previewItems);
        control.insertBefore(preview, content);
        control.insertBefore(timestamp, content);
        let previewKey = '';
        let displayedAt = '';
        let busy = false;
        let timer;
        function setBusy(value) {
            busy = value;
            refresh.disabled = value;
        }
        function errorText(error) {
            return error instanceof Error ? error.message : String(error);
        }
        function renderSnapshot(data) {
            content.replaceChildren();
            const disks = selectStorageDisks(data);
            const diskTotal = disks.reduce((sum, item) => sum + Math.max(0, Number(item.logicalBytes) || 0), 0);
            const sshExcluded = data.workspaceAudit?.reason === 'ssh-source';
            const metrics = document.createElement('div');
            metrics.className = 'analytics-metrics';
            metrics.append(metric(t('Aide 数据'), formatBytes(data.data?.logicalBytes), t('{0} 个文件', Number(data.data?.files) || 0), 'is-total'), metric(t('当前工作区'), sshExcluded ? '—' : formatBytes(data.workspace?.logicalBytes), sshExcluded ? t('SSH 来源未计入审计') : t('{0} 个文件', Number(data.workspace?.files) || 0)), metric(t('存储位置'), t('{0} 个磁盘', disks.length), t('按本地审计位置分别统计')));
            content.append(metrics, sectionTitle(t('多磁盘占比')));
            content.append(storageShareStrip(disks, 'storage-disk-strip', t('各存储位置审计文件占比'), item => storageDiskLabel(String(item.id))));
            const diskList = document.createElement('div');
            diskList.className = 'storage-disk-list';
            disks.forEach((item, index) => {
                const row = document.createElement('div');
                row.className = 'storage-disk-row';
                row.style.setProperty('--share-color', storageColors[index % storageColors.length]);
                const name = document.createElement('strong');
                name.textContent = storageDiskLabel(String(item.id));
                const share = document.createElement('span');
                share.textContent = `${storagePercent(item.logicalBytes, diskTotal)} · ${t('{0} 个文件', Number(item.files) || 0)}`;
                const size = document.createElement('b');
                size.textContent = formatBytes(item.logicalBytes);
                const available = document.createElement('small');
                available.textContent = Number(item.availableBytes) >= 0 ? `${t('可用')} ${formatBytes(item.availableBytes)}` : t('容量不可用');
                row.append(name, share, size, available);
                diskList.append(row);
            });
            content.append(diskList, sectionTitle(t('Aide 数据构成')));
            const children = Array.isArray(data.data?.children) ? data.data.children : [];
            if (!children.length) {
                const empty = document.createElement('p');
                empty.className = 'analytics-empty';
                empty.textContent = t('还没有可统计的 Aide 数据。');
                content.append(empty);
            }
            else {
                const dataTotal = children.reduce((sum, item) => sum + Math.max(0, Number(item.logicalBytes) || 0), 0);
                content.append(storageShareStrip(children, 'storage-category-strip', t('Aide 数据分类占比')));
                const list = document.createElement('div');
                list.className = 'storage-category-list';
                children.forEach((item, index) => {
                    const row = document.createElement('div');
                    row.className = 'storage-category-row';
                    row.style.setProperty('--share-color', storageColors[index % storageColors.length]);
                    const head = document.createElement('div');
                    head.className = 'storage-category-head';
                    const label = document.createElement('strong');
                    label.textContent = storageGroup(String(item.id));
                    const files = document.createElement('span');
                    files.textContent = `${storagePercent(item.logicalBytes, dataTotal)} · ${t('{0} 个文件', Number(item.files) || 0)}`;
                    const size = document.createElement('b');
                    size.textContent = formatBytes(item.logicalBytes);
                    head.append(label, files, size);
                    const track = document.createElement('div');
                    track.className = 'storage-category-track';
                    track.setAttribute('aria-hidden', 'true');
                    const bar = document.createElement('span');
                    bar.style.width = `${Math.max(1, (Number(item.logicalBytes) || 0) / Math.max(1, dataTotal) * 100)}%`;
                    track.append(bar);
                    row.append(head, track);
                    list.append(row);
                });
                content.append(list);
            }
            const note = document.createElement('p');
            note.className = 'analytics-note';
            note.textContent = t('按文件逻辑大小统计，不跟随符号链接，不读取文件内容，也不会自动清理任何数据。工作区不重复计入 .aide-data；可用空间来自对应文件系统。SSH 来源不计入本地存储审计。');
            content.append(note);
            if (sshExcluded) {
                const warning = document.createElement('p');
                warning.className = 'analytics-warning';
                warning.textContent = t('当前工作区来自 SSH，未扫描远端文件，也未将无关的本地工作区文件计入。');
                content.append(warning);
            }
            const errors = (Number(data.data?.errors) || 0) + (Number(data.workspace?.errors) || 0);
            if (errors) {
                const warning = document.createElement('p');
                warning.className = 'analytics-warning';
                warning.textContent = t('有 {0} 个项目无法读取，未计入上述总量。', errors);
                content.append(warning);
            }
        }
        function renderPreview(items) {
            const categories = Array.isArray(items) ? items.slice(0, 8) : [];
            const key = JSON.stringify(categories);
            if (key === previewKey)
                return;
            previewKey = key;
            previewItems.replaceChildren();
            preview.hidden = categories.length === 0;
            if (preview.hidden)
                preview.open = false;
            categories.forEach(item => {
                const li = document.createElement('li');
                li.textContent = t('{0}：{1} 个文件，{2}', storageGroup(String(item.id)), Number(item.files) || 0, formatBytes(item.logicalBytes));
                previewItems.append(li);
            });
        }
        async function load() {
            try {
                const result = await api('/storage-usage');
                if (!control.isConnected)
                    return;
                const snapshot = result.snapshot;
                const nextAt = String(snapshot?.generatedAt || '');
                if (nextAt !== displayedAt) {
                    displayedAt = nextAt;
                    if (snapshot)
                        renderSnapshot(snapshot);
                    else
                        content.replaceChildren();
                }
                timestamp.textContent = displayedAt ? t('上次扫描完成于 {0}', formatTime(displayedAt)) : '';
                const scan = result.scan;
                if (scan?.state === 'running') {
                    setBusy(true);
                    renderPreview(scan.completedData?.categories);
                    const running = t('正在扫描 {0}：已读取 {1} 个文件（{2}，尚未完成）。', storageDiskLabel(String(scan.phase)), Number(scan.files) || 0, formatBytes(scan.logicalBytes));
                    const complete = scan.completedData && scan.phase === 'current-workspace'
                        ? ' ' + t('Aide 数据已扫描：{0} 个文件，{1}。', Number(scan.completedData.files) || 0, formatBytes(scan.completedData.logicalBytes))
                        : '';
                    if (status.textContent !== running + complete)
                        status.textContent = running + complete;
                    timer = setTimeout(() => { if (control.isConnected)
                        void load(); }, 1200);
                    return;
                }
                setBusy(false);
                renderPreview(null);
                if (scan?.state === 'failed') {
                    status.textContent = displayedAt ? t('本次存储扫描未完成，仍显示上次扫描快照。') : t('本次存储扫描未完成，请重试。');
                }
                else if (result.snapshotUnavailable) {
                    status.textContent = t('上次存储快照不可读取，请重新扫描。');
                }
                else {
                    status.textContent = displayedAt ? '' : t('暂无存储快照。选择「重新扫描」生成第一份。');
                }
            }
            catch (error) {
                if (!control.isConnected)
                    return;
                setBusy(false);
                renderPreview(null);
                status.textContent = `${t('无法读取存储扫描状态')}：${errorText(error)}`;
            }
        }
        async function start() {
            if (busy)
                return;
            if (timer !== undefined)
                clearTimeout(timer);
            setBusy(true);
            status.textContent = t('正在扫描存储占用，大型工作区可能需要一些时间…');
            try {
                await api('/storage-usage', { method: 'POST', body: '{}' });
            }
            catch (error) {
                if (!control.isConnected)
                    return;
                setBusy(false);
                status.textContent = `${t('存储扫描失败')}：${errorText(error)}`;
                return;
            }
            void load();
        }
        setBusy(true);
        queueMicrotask(() => { if (control.isConnected)
            void load(); });
        return control;
    }
    // Fixed five-second slots union overlapping windows without adding their
    // durations. Persist only occupancy, never actions, text, or workspace IDs.
    const usagePrefix = 'aide.active-usage.v1.';
    const slotMs = 5000, idleMs = 300000, dayMs = 86400000;
    const bitsPerDay = dayMs / slotMs;
    const octets = '0123456789abcdef';
    function recordActiveSlots(storage, from, to) {
        for (let at = Math.ceil(from / slotMs) * slotMs; at + slotMs <= to; at += slotMs) {
            const utc = new Date(at).toISOString().slice(0, 10), key = usagePrefix + utc;
            const slot = (at % dayMs) / slotMs, index = Math.floor(slot / 4), bit = 1 << (slot % 4);
            const raw = storage.getItem(key) || '';
            const code = parseInt(raw[index] || '0', 16) || 0;
            if (!(code & bit))
                storage.setItem(key, raw.slice(0, index).padEnd(index, '0') + octets[code | bit] + raw.slice(index + 1));
        }
    }
    function localDay(date) {
        return [date.getFullYear(), date.getMonth() + 1, date.getDate()].map((v, i) => String(v).padStart(i ? 2 : 4, '0')).join('-');
    }
    function activeDays(storage, range, now = Date.now()) {
        const count = range === 'all' ? 90 : range === '30' ? 30 : 7;
        const end = new Date(now);
        const days = new Map();
        for (let i = count - 1; i >= 0; i--) {
            const date = new Date(end.getFullYear(), end.getMonth(), end.getDate() - i);
            days.set(localDay(date), 0);
        }
        const oldest = [...days.keys()][0];
        const utcCut = new Date(now - (count + 1) * dayMs).toISOString().slice(0, 10);
        const utcNow = new Date(now).toISOString().slice(0, 10);
        for (let k = 0; k < storage.length; k++) {
            const key = storage.key(k) || '';
            if (!key.startsWith(usagePrefix))
                continue;
            const utc = key.slice(usagePrefix.length);
            if (!/^\d{4}-\d{2}-\d{2}$/.test(utc) || utc < utcCut || utc > utcNow)
                continue;
            const start = Date.parse(utc + 'T00:00:00Z'), raw = storage.getItem(key) || '';
            if (!Number.isFinite(start))
                continue;
            for (let i = 0; i < Math.min(raw.length, bitsPerDay / 4); i++) {
                const byte = parseInt(raw[i], 16) || 0;
                if (!byte)
                    continue;
                for (let bit = 0; bit < 4; bit++)
                    if (byte & (1 << bit)) {
                        const at = start + (4 * i + bit) * slotMs;
                        if (at + slotMs > now)
                            continue;
                        const day = localDay(new Date(at));
                        if (day >= oldest && days.has(day))
                            days.set(day, days.get(day) + slotMs / 1000);
                    }
            }
        }
        return [...days].map(([day, seconds]) => ({ day, seconds }));
    }
    function trackActiveUsage() {
        let storage;
        try {
            storage = window.localStorage;
        }
        catch {
            return;
        }
        let lastActivity = 0, started = 0, lastTick = Date.now(), lastPrune = '';
        const eligible = () => document.visibilityState === 'visible' && document.hasFocus() &&
            !document.getElementById('login-dialog')?.hasAttribute('open') &&
            document.getElementById('lock-screen')?.hidden !== false && window.LockCluster?.snapshot()?.locked !== true;
        const update = (mayCount) => {
            const now = Date.now();
            if (started && now >= lastTick && now - lastTick <= 2.5 * slotMs) {
                const from = started, to = Math.min(now, lastActivity + idleMs);
                if (Math.ceil(from / slotMs) * slotMs + slotMs <= to) {
                    try {
                        recordActiveSlots(storage, from, to);
                    }
                    catch { /* settings storage may be disabled */ }
                    started = Math.floor(to / slotMs) * slotMs;
                }
            }
            else
                started = 0;
            lastTick = now;
            if (!mayCount || !eligible() || now >= lastActivity + idleMs)
                started = 0;
            else if (!started)
                started = now;
            const utcDay = new Date(now).toISOString().slice(0, 10);
            if (lastPrune !== utcDay) {
                lastPrune = utcDay;
                const cut = new Date(now - 90 * dayMs).toISOString().slice(0, 10);
                try {
                    for (let i = storage.length - 1; i >= 0; i--) {
                        const key = storage.key(i);
                        if (key?.startsWith(usagePrefix) && key.slice(usagePrefix.length) < cut)
                            storage.removeItem(key);
                    }
                }
                catch { /* local history has no backend */ }
            }
        };
        for (const event of ['keydown', 'pointerdown', 'wheel', 'touchstart'])
            window.addEventListener(event, e => {
                if (!e.isTrusted || !eligible())
                    return;
                const now = Date.now();
                update(true);
                lastActivity = now;
                if (!started)
                    started = now;
            }, { capture: true, passive: true });
        const stateChanged = () => update(eligible());
        window.addEventListener('focus', stateChanged);
        window.addEventListener('blur', () => update(false));
        document.addEventListener('visibilitychange', stateChanged);
        window.addEventListener('pagehide', () => update(false));
        const lockObserver = new MutationObserver(stateChanged);
        for (const id of ['login-dialog', 'lock-screen']) {
            const node = document.getElementById(id);
            if (node)
                lockObserver.observe(node, { attributes: true, attributeFilter: ['open', 'hidden'] });
        }
        window.setInterval(stateChanged, slotMs);
    }
    function durationLabel(total) {
        return total >= 3600 ? t('{0} 小时 {1} 分钟', Math.floor(total / 3600), Math.floor(total / 60) % 60)
            : t('{0} 分钟 {1} 秒', Math.floor(total / 60), total % 60);
    }
    function activeUsageTrend(rows) {
        const section = document.createElement('section');
        section.className = 'active-usage-trend';
        const heading = sectionTitle(t('使用时长趋势'));
        const summary = document.createElement('p');
        summary.className = 'active-usage-trend-detail';
        const plot = document.createElement('div');
        plot.className = 'active-usage-plot';
        const labels = document.createElement('div');
        labels.className = 'active-usage-y';
        labels.setAttribute('aria-hidden', 'true');
        const maximum = Math.max(0, ...rows.map(row => row.seconds));
        // Round the upper bound to a readable interval while always starting at zero.
        const unit = maximum > 3600 ? 1800 : maximum > 600 ? 300 : maximum > 60 ? 60 : 10;
        const ceiling = Math.max(60, Math.ceil(maximum / (unit * 2)) * unit * 2);
        for (const seconds of [ceiling, ceiling / 2, 0]) {
            const label = document.createElement('span');
            label.textContent = durationLabel(seconds);
            labels.append(label);
        }
        const ns = 'http://www.w3.org/2000/svg';
        const svg = document.createElementNS(ns, 'svg');
        svg.setAttribute('viewBox', '0 0 1000 120');
        svg.setAttribute('preserveAspectRatio', 'none');
        svg.setAttribute('role', 'img');
        svg.setAttribute('aria-label', t('本端每日使用时长折线图，纵轴从零开始。'));
        const svgElement = (name, attributes) => {
            const el = document.createElementNS(ns, name);
            for (const [key, value] of Object.entries(attributes))
                el.setAttribute(key, String(value));
            svg.append(el);
            return el;
        };
        for (const y of [0, 60, 120])
            svgElement('line', { x1: 0, x2: 1000, y1: y, y2: y, class: 'analytics-grid-line' });
        const last = rows.length - 1;
        const x = (i) => 1000 * i / Math.max(1, last);
        const y = (row) => 120 * (1 - row.seconds / ceiling);
        const points = (items, offset = 0) => items.map((row, i) => `${x(i + offset)},${y(row)}`).join(' ');
        svgElement('polyline', { points: points(rows.slice(0, last)), class: 'active-usage-line' });
        // Today has not ended, so the final segment is distinguished from completed days.
        svgElement('polyline', { points: points(rows.slice(-2), last - 1), class: 'active-usage-line is-partial' });
        const cursor = svgElement('line', { x1: 0, x2: 0, y1: 0, y2: 120, class: 'active-usage-cursor' });
        const marker = svgElement('line', { class: 'active-usage-marker' });
        const dates = document.createElement('div');
        dates.className = 'active-usage-x';
        dates.setAttribute('aria-hidden', 'true');
        for (const i of [0, Math.floor(last / 2), last]) {
            const date = document.createElement('span');
            date.textContent = rows[i].day.slice(5);
            dates.append(date);
        }
        plot.append(labels, svg, dates);
        const slider = document.createElement('input');
        slider.type = 'range';
        slider.min = '0';
        slider.max = String(last);
        slider.setAttribute('aria-label', t('查看某日使用时长'));
        const selectDay = (index) => {
            const row = rows[index], label = `${row.day} · ${durationLabel(row.seconds)}${index === last ? ` · ${t('今日（截至当前）')}` : ''}`;
            slider.value = String(index);
            slider.setAttribute('aria-valuetext', label);
            summary.textContent = label;
            cursor.setAttribute('x1', String(x(index)));
            cursor.setAttribute('x2', String(x(index)));
            marker.setAttribute('x1', String(x(index)));
            marker.setAttribute('x2', String(x(index)));
            marker.setAttribute('y1', String(y(row)));
            marker.setAttribute('y2', String(y(row) + .05));
        };
        slider.addEventListener('input', () => selectDay(slider.valueAsNumber));
        const pick = (event) => {
            const box = svg.getBoundingClientRect();
            if (box.width > 0)
                selectDay(Math.max(0, Math.min(last, Math.round((event.clientX - box.left) / box.width * last))));
        };
        svg.addEventListener('pointermove', event => { if (event.pointerType === 'mouse')
            pick(event); });
        svg.addEventListener('click', pick);
        selectDay(last);
        section.append(heading, summary, plot, slider);
        return section;
    }
    function renderActive(options) {
        translate = options.t || translate;
        const root = document.createElement('div');
        root.className = 'usage-analytics';
        const result = document.createElement('div');
        const hint = statusNode();
        hint.textContent = t('前台、解锁且近 5 分钟内有操作才计时。只保留此端近 90 天，不跨设备汇总。');
        const tools = toolbar(() => refresh(), () => refresh());
        function refresh() {
            try {
                const rows = activeDays(window.localStorage, tools.range());
                const total = rows.reduce((sum, row) => sum + row.seconds, 0);
                const metrics = document.createElement('div');
                metrics.className = 'analytics-metrics';
                const peak = rows.reduce((best, row) => row.seconds >= best.seconds ? row : best);
                metrics.append(metric(t('所选时段'), durationLabel(total), t('使用时长'), 'is-total'), metric(t('日均使用时长'), durationLabel(Math.round(total / rows.length)), t('含零使用日及今日')), metric(t('单日峰值'), durationLabel(peak.seconds), peak.seconds ? peak.day : t('所选时段')));
                const data = document.createElement('table');
                data.className = 'active-usage-table';
                const title = document.createElement('caption');
                title.textContent = t('每日使用时长');
                data.append(title);
                const tbody = document.createElement('tbody');
                for (const { day, seconds } of [...rows].reverse()) {
                    const row = tbody.insertRow();
                    const heading = document.createElement('th');
                    heading.scope = 'row';
                    heading.textContent = day;
                    row.append(heading);
                    row.insertCell().textContent = durationLabel(seconds);
                }
                data.append(tbody);
                result.replaceChildren(metrics, activeUsageTrend(rows), data);
            }
            catch {
                result.textContent = t('此端无法保存使用时长。');
            }
        }
        root.append(tools.element, hint, result);
        refresh();
        return root;
    }
    window.AideUsageAnalytics = { renderNetwork, renderStorage, renderActive, activeDays, recordActiveSlots, formatBytes, selectNetworkDays, selectStorageDisks };
    if (typeof document !== 'undefined')
        trackActiveUsage();
})();
