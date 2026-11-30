interface Window {
  AideConversationInsights?: {
    render(options: {
      api(path: string): Promise<ConversationInsightsResult>;
      t(label: string, ...args: Array<number | string>): string;
    }): HTMLElement;
  };
}

interface ConversationInsightRow {
  label: string;
  count: number;
}

interface ConversationInsightsResult {
  topics: ConversationInsightRow[];
  inputs: ConversationInsightRow[];
  outputs: ConversationInsightRow[];
  sessions: number;
  inputCount: number;
  outputCount: number;
  limited: boolean;
  skipped: number;
}

'use strict';

(function () {
  const el = <K extends keyof HTMLElementTagNameMap>(tag: K, text?: string): HTMLElementTagNameMap[K] => {
    const node = document.createElement(tag);
    if (text !== undefined) node.textContent = text;
    return node;
  };

  const render: NonNullable<Window['AideConversationInsights']>['render'] = ({ api, t }) => {
    const wrap = el('div');
    wrap.className = 'control-value conversation-insights';
    const toolbar = el('div');
    toolbar.className = 'conversation-insights-toolbar';
    const refresh = el('button', t('重新分析'));
    refresh.type = 'button';
    refresh.className = 'btn';
    const status = el('p');
    status.setAttribute('role', 'status');
    toolbar.append(refresh, status);
    const intro = el('p', t('只使用当前工作区已有的普通会话记录，不调用模型、不上传内容，也不自动修改 Aide 性格。'));
    intro.className = 'section-desc';
    const grid = el('div');
    grid.className = 'conversation-insights-grid';
    wrap.append(intro, toolbar, grid);

    function section(title: string, description: string, rows: ConversationInsightRow[], topics = false): HTMLElement {
      const card = el('section');
      card.className = 'conversation-insights-card';
      const heading = el('h4', t(title));
      const details = el('p', t(description));
      card.append(heading, details);
      if (rows.length === 0) {
        card.append(el('p', t('暂无可统计记录。')));
        return card;
      }
      const list = el('ol');
      list.setAttribute('aria-label', t(title));
      for (const row of rows.slice(0, 10)) {
        const item = el('li');
        const label = el('span', topics || row.label === '内容已隐藏' ? t(row.label) : row.label);
        const count = el('strong', t('{0} 次', row.count));
        if (!topics) label.dir = 'auto';
        item.append(label, count);
        list.append(item);
      }
      card.append(list);
      return card;
    }

    const load = async (): Promise<void> => {
      if (refresh.disabled) return;
      refresh.disabled = true;
      grid.replaceChildren();
      status.textContent = t('正在分析本地会话…');
      try {
        const result = await api('/conversation-insights');
        if (!wrap.isConnected) return;
        const suffix: string[] = [];
        if (result.limited) suffix.push(t('已达到统计上限，仅显示样本。'));
        if (result.skipped > 0) suffix.push(t('有 {0} 个本地记录未能纳入。', result.skipped));
        status.textContent = [t('已分析 {0} 个会话、{1} 条用户输入和 {2} 条 Aide 输出。', result.sessions, result.inputCount, result.outputCount), ...suffix].join(' ');
        grid.replaceChildren(
          section('热门话题前 10', '按关键词分类，同一会话在每类最多计一次。', result.topics, true),
          section('用户输入前 10', '按短预览合并并计数；疑似敏感内容隐藏。', result.inputs),
          section('Aide 输出前 10', '按短预览合并并计数；不含思考、工具和中断输出。', result.outputs),
        );
      } catch {
        if (wrap.isConnected) status.textContent = t('会话分析不可用，请在已解锁的本机工作台重试。');
      } finally {
        refresh.disabled = false;
      }
    };
    refresh.onclick = () => void load();
    setTimeout(() => { if (wrap.isConnected) void load(); }, 0);
    return wrap;
  };

  window.AideConversationInsights = { render };
})();
