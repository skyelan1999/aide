interface ResourceSample {
  atMs: number;
  cpuCores?: number;
  cpuBusy?: number;
  cpuTotal?: number;
  cpuUsec?: number;
  memoryUsed?: number;
  memoryTotal?: number;
  diskCount?: number;
  readBytes?: number;
  writeBytes?: number;
}
interface ResourceReading {
  atMs: number;
  cpu?: number;
  memory?: number;
  read?: number;
  write?: number;
}
interface ResourceOptions {
  api: (path: string, options: {signal: AbortSignal}) => Promise<ResourceSample>;
  t: (key: string, ...args: any[]) => string;
  blocked: () => boolean;
  onCleanup: (callback: () => void) => void;
}
interface Window {
  AideResourceMonitor: {
    render: (options: ResourceOptions) => HTMLElement;
    measure: (sample: ResourceSample, previous?: ResourceSample) => ResourceReading;
  };
}

(() => {
  const interval = 2000, horizon = 60000;
  const valid = (n?: number): n is number => typeof n === 'number' && Number.isFinite(n) && n >= 0;
  const delta = (n?: number, prev?: number) => valid(n) && valid(prev) && n >= prev ? n - prev : undefined;
  const percent = (n: number, total: number) => Math.min(100, n * 100 / total);

  function measure(sample: ResourceSample, previous?: ResourceSample): ResourceReading {
    const row: ResourceReading = {atMs: sample.atMs};
    if (valid(sample.memoryUsed) && valid(sample.memoryTotal) && sample.memoryTotal > 0)
      row.memory = percent(sample.memoryUsed, sample.memoryTotal);
    if (!previous) return row;
    const ms = sample.atMs - previous.atMs;
    if (!(ms > 0 && ms <= interval * 3)) return row;
    // The Mac exposes ticks across all processors. The container accounts
    // CPU time in microseconds against its (possibly fractional) allocation.
    const busy = delta(sample.cpuBusy, previous.cpuBusy);
    const total = delta(sample.cpuTotal, previous.cpuTotal);
    const usec = delta(sample.cpuUsec, previous.cpuUsec);
    if (valid(busy) && valid(total) && total > 0 && busy <= total)
      row.cpu = percent(busy, total);
    else if (valid(usec) && valid(sample.cpuCores) && sample.cpuCores > 0 && sample.cpuCores === previous.cpuCores)
      row.cpu = percent(usec, ms * 1000 * sample.cpuCores);
    if (sample.diskCount === previous.diskCount) {
      const read = delta(sample.readBytes, previous.readBytes);
      const write = delta(sample.writeBytes, previous.writeBytes);
      if (valid(read)) row.read = read * 1000 / ms;
      if (valid(write)) row.write = write * 1000 / ms;
    }
    return row;
  }

  function node<K extends keyof HTMLElementTagNameMap>(tag: K, cls: string, label = '') {
    const e = document.createElement(tag);
    e.className = cls; e.textContent = label; return e;
  }
  function button(label: string, cls = '') {
    const b = node('button', cls, label); b.type = 'button'; return b;
  }

  type Metric = 'cpu' | 'memory' | 'read' | 'write';
  // Use elapsed time. Never connect readings across a gap or plot null as 0.
  function plot(card: HTMLElement, keys: Metric[], t: ResourceOptions['t']) {
    const ns = 'http://www.w3.org/2000/svg';
    const svg = document.createElementNS(ns, 'svg');
    svg.setAttribute('viewBox', '0 0 320 80');
    svg.setAttribute('preserveAspectRatio', 'none');
    svg.setAttribute('aria-hidden', 'true');
    const traces = keys.map(key => {
      const path = document.createElementNS(ns, 'path');
      path.setAttribute('class', 'resource-line resource-' + key);
      svg.append(path); return {key, path};
    });
    const axis = node('div', 'resource-axis');
    axis.append(node('span', '', t('60 秒前')), node('span', '', t('30 秒前')), node('span', '', t('现在')));
    card.append(svg, axis);
    return (rows: ResourceReading[], max: number) => {
      for (const {key, path} of traces) {
        const points: string[] = [];
        let last: number | undefined;
        for (const row of rows) {
          const value = row[key];
          if (!valid(value)) { last = undefined; continue; }
          const x = 320 * (1 - (rows[rows.length - 1].atMs - row.atMs) / horizon);
          const y = 78 - 76 * Math.min(value / max, 1);
          const move = last === undefined || row.atMs - last > interval * 3;
          points.push((move ? 'M' : 'L') + x.toFixed(2) + ' ' + y.toFixed(2) + (move ? 'h0' : ''));
          last = row.atMs;
        }
        path.setAttribute('d', points.join(' '));
      }
    };
  }

  function render({api, t, blocked, onCleanup}: ResourceOptions): HTMLElement {
    type HostBridge = {postMessage: (command: 'sample') => Promise<ResourceSample>};
    const host = (window as Window & {webkit?: {messageHandlers?: {aideResourceUsage?: HostBridge}}})
      .webkit?.messageHandlers?.aideResourceUsage;
    const bytes = window.AideUsageAnalytics!.formatBytes;
    const memorySize = (n: number) => {
      if (n === 0) return '0 B';
      const power = Math.min(4, Math.max(0, Math.floor(Math.log2(n) / 10)));
      const value = n / 1024 ** power;
      return Number(value.toFixed(power ? 2 : 0)) + ' ' + ['B', 'KiB', 'MiB', 'GiB', 'TiB'][power];
    };
    const root = node('div', 'control-value usage-analytics resource-monitor');
    const toolbar = node('div', 'analytics-toolbar');
    const scopes = node('div', 'analytics-range');
    scopes.setAttribute('role', 'group'); scopes.setAttribute('aria-label', t('监控范围'));
    const machine = button(t('本机')), container = button(t('Aide 容器'));
    if (host) scopes.append(machine, container);
    else scopes.append(node('strong', 'resource-scope', t('Aide 容器')));
    const pause = button(t('暂停'), 'analytics-refresh');
    const status = node('span', 'resource-status');
    status.setAttribute('role', 'status');
    toolbar.append(scopes, status, pause);
    const grid = node('div', 'resource-grid');
    const card = (title: string, cls: string) => {
      const el = node('section', 'resource-card resource-' + cls);
      const heading = node('h3', 'resource-heading', title);
      el.append(heading); grid.append(el);
      return {el, heading};
    };
    const gauge = (title: string, key: 'cpu' | 'memory') => {
      const {el, heading} = card(title, key);
      const value = node('strong', 'resource-number');
      const detail = node('div', 'resource-detail');
      heading.append(value); el.append(detail);
      return {value, detail, draw: plot(el, [key], t)};
    };
    const cpu = gauge(t('CPU 使用率'), 'cpu'), memory = gauge(t('内存占用'), 'memory');
    const disk = card(t('硬盘 I/O'), 'disk');
    const scale = node('span', 'resource-detail');
    disk.heading.append(scale);
    const rates = node('div', 'resource-rates');
    function rate(title: string, key: Metric) {
      const label = node('span', 'resource-rate resource-' + key, title);
      const value = node('strong', 'resource-number');
      label.append(value); rates.append(label); return value;
    }
    const read = rate(t('读取'), 'read'), write = rate(t('写入'), 'write');
    disk.el.append(rates);
    const drawIO = plot(disk.el, ['read', 'write'], t);
    const note = node('p', 'resource-note');
    root.append(toolbar, grid, note);

    let local = !!host, paused = false, disposed = false, generation = 0;
    let timer: number | undefined, request: AbortController | undefined, last: ResourceSample | undefined;
    const rows: ResourceReading[] = [];
    const pct = (n?: number) => valid(n) ? n.toFixed(1) + '%' : '—';
    const speed = (n?: number) => valid(n) ? bytes(n) + '/s' : '—';
    const unavailable = t('暂不可用');
    function paint(sample?: ResourceSample, row?: ResourceReading) {
      cpu.value.textContent = pct(row?.cpu);
      cpu.detail.textContent = !sample ? '' : sample.cpuCores ?
        (local ? t('{0} 个逻辑核心', sample.cpuCores) : t('可用配额 {0} 核', sample.cpuCores)) : unavailable;
      const used = sample?.memoryUsed;
      memory.value.textContent = valid(used) && !valid(row?.memory) ? memorySize(used) : pct(row?.memory);
      memory.detail.textContent = !sample ? '' : !valid(used) ? unavailable :
        sample.memoryTotal ? t('已用 {0} / {1}', memorySize(used), memorySize(sample.memoryTotal)) : t('内存上限不可用');
      read.textContent = speed(row?.read); write.textContent = speed(row?.write);
      const peak = Math.max(0, ...rows.flatMap(r => [r.read || 0, r.write || 0]));
      scale.textContent = !sample ? '' : !valid(sample.readBytes) && !valid(sample.writeBytes) ? unavailable :
        valid(row?.read) || valid(row?.write) ? t('近 60 秒峰值 {0}', speed(peak)) : '';
      cpu.draw(rows, 100); memory.draw(rows, 100); drawIO(rows, peak || 1);
    }
    function stop() {
      generation++;
      clearTimeout(timer); request?.abort(); last = undefined;
    }
    async function poll(id: number) {
      if (disposed || id !== generation || !root.isConnected || paused || document.hidden) return;
      const start = performance.now();
      try {
        if (blocked()) { last = undefined; return; }
        request = new AbortController();
        const sample: ResourceSample = local && host ? await host.postMessage('sample') :
          await api('/resource-usage', {signal: request.signal});
        if (id !== generation || blocked() || !root.isConnected) return;
        if (!valid(sample?.atMs) || ![sample.cpuBusy, sample.cpuUsec, sample.memoryUsed, sample.readBytes, sample.writeBytes].some(valid))
          throw Error('No counters');
        if (last && sample.atMs <= last.atMs) { rows.length = 0; last = undefined; }
        const row = measure(sample, last);
        rows.push(row);
        while (rows.length > 32 || sample.atMs - rows[0].atMs > horizon) rows.shift();
        paint(sample, row);
        status.textContent = !last ? t('正在采样…') : t('每 2 秒刷新');
        last = sample;
      } catch {
        if (id !== generation) return;
        last = undefined; rows.length = 0; paint();
        status.textContent = t('暂时无法采样，正在重试');
      } finally {
        if (id === generation && root.isConnected && !document.hidden)
          timer = window.setTimeout(() => void poll(id), Math.max(250, interval - (performance.now() - start)));
      }
    }
    function restart() {
      stop();
      if (paused || disposed || document.hidden) return;
      rows.length = 0; paint();
      status.textContent = t('正在采样…');
      void poll(generation);
    }
    function scope(isLocal: boolean) {
      local = isLocal;
      machine.setAttribute('aria-pressed', String(local));
      container.setAttribute('aria-pressed', String(!local));
      note.textContent = local ? t('统计本机所有应用。内存为估算用量，硬盘读写排除虚拟磁盘镜像。') :
        t('按容器配额计算 CPU 使用率。内存包含文件缓存，部分挂载目录的读写可能不计入。');
      paused = false; pause.textContent = t('暂停'); restart();
    }
    machine.onclick = () => { if (!local) scope(true); };
    container.onclick = () => { if (local) scope(false); };
    pause.onclick = () => {
      paused = !paused; pause.textContent = paused ? t('继续采样') : t('暂停');
      if (paused) status.textContent = t('已暂停采样');
      restart();
    };
    onCleanup(() => { disposed = true; stop(); document.removeEventListener('visibilitychange', restart); });
    document.addEventListener('visibilitychange', restart);
    queueMicrotask(() => { if (!disposed) scope(local); });
    return root;
  }
  window.AideResourceMonitor = {render, measure};
})();
