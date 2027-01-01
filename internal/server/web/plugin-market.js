"use strict";
/* Official catalog data is untrusted text. Mutations use existing server install transactions. */
(() => {
    'use strict';
    const names = { all: '全部', uninstalled: '未安装', updates: '待升级', creation: '创作与专业', workspace: '工作空间', communication: '连接与通信', planning: '规划与协作', utilities: '日常工具' };
    const paths = { creation: 'M12 3v18M3 12h18M5 5l14 14M19 5L5 19', workspace: 'M3 7h7l2 2h9v11H3ZM3 7V4h7l2 3', communication: 'M8 3v5m8-5v5M6 8h12v3a6 6 0 0 1-12 0ZM12 17v4', planning: 'M8 5h13M8 12h13M8 19h13M3 5h1M3 12h1M3 19h1', utilities: 'M12 3v3m0 12v3M3 12h3m12 0h3M8 8l8 8m0-8-8 8' };
    function icon(category, node) { const box = node('span', 'market-icon'); box.innerHTML = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="' + (paths[category] || paths.creation) + '"/></svg>'; return box; }
    function skillIcon(node) { const box = node('span', 'market-icon skill-market-icon'); box.innerHTML = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M12 6.5c-2.5-2-5.5-2-8-1.5v13c2.5-.5 5.5-.5 8 1.5 2.5-2 5.5-2 8-1.5V5c-2.5-.5-5.5-.5-8 1.5Z"/><path d="M12 6.5v13"/></svg>'; return box; }
    function stateOf(p) { if (p.distribution === 'private')
        return p.commerce?.status === 'available' ? '授权安装' : '付费筹备中'; return !p.compatible ? '不兼容' : p.newerInstalled ? '已安装较新版本' : p.updateAvailable ? '更新' : p.installedVersion ? '已安装' : '安装'; }
    function mount(services) {
        const { api, raw, t, el: node, refreshInstalled, refreshSkillSource, blocked } = services, host = document.getElementById('plugin-market'), panel = document.getElementById('plugin-panel');
        if (!host || host.dataset.mounted)
            return;
        host.dataset.mounted = 'true';
        // Keep the plugin market mountable by lightweight hosts that predate the
        // optional Skill views. The full Aide page provides these nodes in HTML.
        const pluginInstalled = document.getElementById('plugin-installed-view') || node('div'), skillInstalled = document.getElementById('skill-installed-view') || node('div'), skillHost = document.getElementById('skill-market') || node('div'), modeButton = document.getElementById('plugin-library-mode') || node('button'), pluginModeIcon = document.getElementById('plugin-mode-plugin-icon') || node('span'), skillModeIcon = document.getElementById('plugin-mode-skill-icon') || node('span'), panelTitle = document.getElementById('plugin-panel-title') || node('span'), refreshButton = document.getElementById('refresh-plugins') || node('button');
        const installedTab = document.getElementById('plugin-mode-installed'), marketTab = document.getElementById('plugin-mode-market'), pluginCount = document.getElementById('plugin-count');
        let mode = panel.dataset.libraryMode === 'skill' ? 'skill' : 'plugin', skillRefs = null, systemSkills = null, systemSkillsLoading = false, skillInstalledEpoch = 0, skillInstalledLoading = false, skillSearchTimer = 0, skillMarketEpoch = 0, skillMarketController = null, skillMarketQuery = '', skillMarketData = null, prepareBusy = new Set();
        panel.dataset.libraryMode = mode;
        panel.dataset.marketView = panel.dataset.marketView || 'installed';
        const installedSearch = node('input'), installedStatus = node('p', 'market-status'), installedList = node('div', 'skill-reference-list');
        installedSearch.type = 'search';
        installedSearch.placeholder = t('搜索已安装 Skill');
        installedSearch.setAttribute('aria-label', t('搜索已安装 Skill'));
        installedSearch.autocomplete = 'off';
        installedStatus.setAttribute('role', 'status');
        installedStatus.setAttribute('aria-live', 'polite');
        skillInstalled.append(installedSearch, installedStatus, installedList);
        const skillControls = node('div', 'skill-market-controls'), skillSearch = node('input'), skillSearchButton = node('button', 'primary', t('搜索 Skill'));
        const skillStatus = node('p', 'market-status'), skillSyncStatus = node('small', 'market-status'), skillList = node('div', 'market-list');
        skillSearch.type = 'search';
        skillSearch.placeholder = t('搜索公开 Skills');
        skillSearch.setAttribute('aria-label', t('搜索公开 Skills'));
        skillSearch.autocomplete = 'off';
        skillSearchButton.type = 'button';
        skillStatus.setAttribute('role', 'status');
        skillStatus.setAttribute('aria-live', 'polite');
        skillControls.append(skillSearch, skillSearchButton);
        skillHost.append(skillControls, skillStatus, skillSyncStatus, skillList);
        function renderSkillReferences() {
            const all = [...(systemSkills || []).map((x) => ({ ...x, system: true })), ...(skillRefs || []).map((x) => ({ ...x, system: false }))], query = installedSearch.value.trim().toLowerCase(), items = all.filter((x) => !query || [x.name, x.id, x.description, x.repository, x.skillPath, x.path].join(' ').toLowerCase().includes(query));
            installedList.replaceChildren();
            pluginCount.textContent = items.length + ' / ' + all.length;
            if (!all.length) {
                installedStatus.textContent = systemSkills === null ? t('正在读取 Aide 系统 Skills…') : t('当前没有可显示的 Skill');
                if (systemSkillsLoading)
                    installedList.append(node('p', 'muted', t('正在读取 Aide 系统 Skills…')));
                return;
            }
            installedStatus.textContent = t('系统和插件附带的 Skill 只读。工作区引用可单独管理。');
            if (!items.length) {
                installedList.append(node('p', 'muted', t('没有匹配的 Skill')));
                return;
            }
            for (const item of items) {
                const card = node('article', 'plugin-card skill-reference-card'), head = node('div', 'plugin-card-head'), name = node('span', 'plugin-name', item.system ? t(item.name || item.id) : (item.name || item.id)), badge = node('span', 'plugin-badge', item.system ? t('系统 Skill') : item.plugin ? t('插件 Skill') : 'Skill');
                head.append(name, badge);
                card.append(head);
                if (item.description)
                    card.append(node('p', 'plugin-desc', item.system ? t(item.description) : item.description));
                const source = node('p', 'skill-reference-source');
                if (item.plugin)
                    source.textContent = item.plugin + ' · ' + item.version + ' · ' + t('随插件更新');
                else if (item.system)
                    source.textContent = t('Aide 内置 · 只读 · 可由 Aide 助理读取') + ' · ' + item.path;
                else if (item.repository) {
                    source.textContent = item.repository + '/' + (item.skillPath || '') + ' · ' + t('固定提交') + ' ' + String(item.commit || '').slice(0, 12);
                }
                else
                    source.textContent = item.path || '';
                card.append(source);
                if ((item.system || item.plugin) && item.content) {
                    const details = node('details', 'skill-reference-details'), summary = node('summary', '', t('查看使用指引')), content = node('pre', '', item.content);
                    details.append(summary, content);
                    card.append(details);
                }
                const foot = node('div', 'plugin-card-foot'), statusParts = item.plugin ? [t('只读'), t('随插件启停')] : item.system ? [t('Aide 内置'), t('只读'), t('对 AI 可见')] : [item.rw ? t('读写') : t('只读'), item.enabled ? t('已启用') : t('已停用'), item.aiVisible ? t('对 AI 可见') : t('对 AI 隐藏')];
                foot.append(node('small', '', statusParts.join(' · ')));
                if (item.repository && item.commit) {
                    const link = node('a', 'skill-reference-link', t('查看来源'));
                    link.href = 'https://github.com/' + item.repository + '/tree/' + item.commit + (item.skillPath ? '/' + item.skillPath : '');
                    link.target = '_blank';
                    link.rel = 'noopener noreferrer';
                    foot.append(link);
                }
                if (!item.system && !item.plugin) {
                    const actions = node('div', 'skill-reference-actions'), toggleLabel = node('label', 'skill-reference-toggle'), toggle = node('input'), toggleTrack = node('span', 'skill-reference-switch'), toggleText = node('span', '', t('启用'));
                    toggle.type = 'checkbox';
                    toggle.checked = !!item.enabled;
                    toggle.setAttribute('role', 'switch');
                    toggle.setAttribute('aria-label', t(item.enabled ? '停用 Skill {0}' : '启用 Skill {0}', item.name || item.id));
                    toggle.title = t(item.enabled ? '停用 Skill {0}' : '启用 Skill {0}', item.name || item.id);
                    toggleTrack.setAttribute('aria-hidden', 'true');
                    toggleLabel.append(toggle, toggleTrack, toggleText);
                    actions.append(toggleLabel);
                    toggle.onchange = async () => { if (blocked()) {
                        toggle.checked = !!item.enabled;
                        installedStatus.textContent = t('请解锁后管理工作区 Skills');
                        return;
                    } toggle.disabled = true; try {
                        await api('/skills/' + encodeURIComponent(item.id), { method: 'PATCH', body: JSON.stringify({ enabled: toggle.checked }) });
                        const source = skillRefs?.find((x) => x.id === item.id);
                        if (source)
                            source.enabled = toggle.checked;
                        item.enabled = toggle.checked;
                        toggle.setAttribute('aria-label', t(item.enabled ? '停用 Skill {0}' : '启用 Skill {0}', item.name || item.id));
                        toggle.title = t(item.enabled ? '停用 Skill {0}' : '启用 Skill {0}', item.name || item.id);
                        renderSkillReferences();
                        installedStatus.textContent = t(item.enabled ? 'Skill 已启用' : 'Skill 已停用');
                    }
                    catch (e) {
                        toggle.checked = !!item.enabled;
                        installedStatus.textContent = e.message || t('Skill 状态更新失败');
                        toggle.disabled = false;
                    } };
                    const remove = node('button', 'skill-reference-delete', t('删除')), label = t('删除 Skill 引用「{0}」？不会删除原目录或文件。', item.name || item.id);
                    remove.type = 'button';
                    remove.title = label;
                    remove.setAttribute('aria-label', label);
                    remove.onclick = async () => { if (blocked()) {
                        installedStatus.textContent = t('请解锁后管理工作区 Skills');
                        return;
                    } if (!confirm(label))
                        return; remove.disabled = true; try {
                        await api('/skills/' + encodeURIComponent(item.id), { method: 'DELETE' });
                        skillRefs = (skillRefs || []).filter((x) => x.id !== item.id);
                        let refreshFailed = false;
                        try {
                            await refreshSkillSource?.(item.id);
                        }
                        catch (_) {
                            refreshFailed = true;
                        }
                        renderSkillReferences();
                        installedStatus.textContent = t(refreshFailed ? 'Skill 引用已移除；工作区来源列表刷新失败' : 'Skill 引用已移除');
                    }
                    catch (e) {
                        installedStatus.textContent = e.message || t('Skill 删除失败');
                        remove.disabled = false;
                    } };
                    actions.append(remove);
                    card.append(actions);
                }
                card.append(foot);
                installedList.append(card);
            }
        }
        async function loadSystemSkills(force = false) {
            if (systemSkillsLoading || systemSkills && !force)
                return;
            systemSkillsLoading = true;
            if (!systemSkills)
                installedStatus.textContent = t('正在读取 Aide 系统 Skills…');
            try {
                const data = await api('/system-skills');
                systemSkills = Array.isArray(data.skills) ? data.skills : [];
                renderSkillReferences();
            }
            catch (e) {
                if (!systemSkills)
                    installedStatus.textContent = e.message || t('Aide 系统 Skill 加载失败');
            }
            finally {
                systemSkillsLoading = false;
            }
        }
        async function loadSkillReferences(force = false) {
            if (skillInstalledLoading)
                return;
            if (blocked()) {
                renderSkillReferences();
                return;
            }
            skillInstalledLoading = true;
            const captured = ++skillInstalledEpoch;
            if (!skillRefs || force)
                installedStatus.textContent = t('正在读取工作空间 Skills…');
            try {
                const data = await api('/skills');
                if (captured !== skillInstalledEpoch || blocked())
                    return;
                skillRefs = Array.isArray(data.skills) ? data.skills : [];
                renderSkillReferences();
            }
            catch (e) {
                if (captured !== skillInstalledEpoch || blocked())
                    return;
                if (!skillRefs) {
                    skillRefs = [];
                    renderSkillReferences();
                }
                installedStatus.textContent = e.message || t('Skill 列表加载失败');
            }
            finally {
                skillInstalledLoading = false;
            }
        }
        installedSearch.oninput = () => renderSkillReferences();
        function visibleView() {
            const market = panel.dataset.marketView === 'market', isSkill = mode === 'skill';
            pluginInstalled.hidden = isSkill || market;
            host.hidden = isSkill || !market;
            skillInstalled.hidden = !isSkill || market;
            skillHost.hidden = !isSkill || !market;
            installedTab.setAttribute('aria-selected', String(!market));
            marketTab.setAttribute('aria-selected', String(market));
            installedTab.setAttribute('aria-controls', isSkill ? 'skill-installed-view' : 'plugin-installed-view');
            marketTab.setAttribute('aria-controls', isSkill ? 'skill-market' : 'plugin-market');
            modeButton.dataset.mode = mode;
            modeButton.setAttribute('aria-pressed', String(isSkill));
            const modeTitle = t(isSkill ? '当前显示 Skill，点击切换到插件' : '当前显示插件，点击切换到 Skill');
            modeButton.setAttribute('aria-label', modeTitle);
            modeButton.title = modeTitle;
            pluginModeIcon.hidden = isSkill;
            skillModeIcon.hidden = !isSkill;
            panelTitle.textContent = t(isSkill ? '技能' : '插件');
            refreshButton.setAttribute('aria-label', t(isSkill ? '刷新 Skill' : '刷新插件'));
            refreshButton.title = t(isSkill ? '刷新 Skill' : '刷新插件');
        }
        function setMode(next) {
            if (next === mode)
                return;
            mode = next;
            panel.dataset.libraryMode = mode;
            visibleView();
            if (mode === 'skill') {
                if (panel.dataset.marketView === 'market')
                    void searchSkills(false);
                else {
                    void loadSystemSkills();
                    void loadSkillReferences();
                }
            }
            else if (panel.dataset.marketView === 'market') {
                void initRouting();
                void load(false);
            }
            else {
                pluginCount.textContent = '';
                services.paintInstalled();
            }
            window.aideExperience?.revealContent(panel.dataset.marketView === 'market' ? (mode === 'skill' ? skillHost : host) : (mode === 'skill' ? skillInstalled : pluginInstalled));
        }
        modeButton.addEventListener('click', (event) => { event.preventDefault(); setMode(mode === 'plugin' ? 'skill' : 'plugin'); });
        const controls = node('div', 'market-controls'), search = node('input'), select = node('select'), status = node('p', 'market-status'), syncStatus = node('small', 'market-status'), list = node('div', 'market-list'), more = node('button', 'quiet', t('显示更多'));
        search.type = 'search';
        search.placeholder = t('搜索官方插件');
        search.setAttribute('aria-label', t('搜索官方插件'));
        select.setAttribute('aria-label', t('插件分类'));
        for (const [id, label] of Object.entries(names)) {
            const o = node('option', '', t(label));
            o.value = id;
            select.append(o);
        }
        const routing = node('section', 'market-routing'), routingTitle = node('strong', '', t('插件路由')), routingLabel = node('label', 'market-routing-toggle'), autoInstall = node('input'), policyStatus = node('p', 'market-status');
        autoInstall.type = 'checkbox';
        autoInstall.disabled = true;
        autoInstall.setAttribute('aria-label', t('允许 Aide 自动安装所需插件'));
        routingLabel.append(autoInstall, node('span', '', t('允许 Aide 自动安装所需插件')));
        policyStatus.setAttribute('role', 'status');
        routing.append(routingTitle, routingLabel, node('p', 'muted', t('路由索引默认更新；仅加载匹配工具。此开关对当前 Aide 实例生效。仅自动安装官方公开兼容插件，不覆盖已安装或停用插件，执行权限保持原有规则。')), policyStatus);
        let routingPolicy = null, routingLoading = false;
        async function initRouting() { if (blocked() || routingLoading)
            return; routingLoading = true; try {
            const data = await api('/plugin-routing');
            if (blocked())
                return;
            routingPolicy = data;
            autoInstall.checked = data.autoInstall;
            autoInstall.disabled = false;
            policyStatus.textContent = t('索引按需本地匹配，不向模型发送完整目录');
        }
        catch (e) {
            policyStatus.textContent = e.message;
        }
        finally {
            routingLoading = false;
        } }
        autoInstall.onchange = async () => { if (!routingPolicy || blocked())
            return; const previous = routingPolicy.autoInstall; autoInstall.disabled = true; try {
            const data = await api('/plugin-routing', { method: 'PUT', body: JSON.stringify({ autoInstall: autoInstall.checked, generation: routingPolicy.generation }) });
            if (blocked())
                return;
            routingPolicy = data;
            autoInstall.checked = data.autoInstall;
            policyStatus.textContent = t(data.autoInstall ? '已允许 Aide 自动安装匹配的公开插件' : '已关闭自动安装');
        }
        catch (e) {
            autoInstall.checked = previous;
            const message = e.message;
            await initRouting();
            policyStatus.textContent = message;
        }
        finally {
            autoInstall.disabled = blocked();
        } };
        window.AidePluginMarket.initRouting = initRouting;
        window.AidePluginMarket.renderSettings = () => { void initRouting(); return routing; };
        more.hidden = true;
        status.setAttribute('role', 'status');
        status.setAttribute('aria-live', 'polite');
        controls.append(search, select);
        host.append(controls, status, syncStatus, list, more);
        let snapshot = null, category = 'all', limit = 24, busy = false, loading = false, epoch = 0, dialog = null;
        function tab(market) { panel.dataset.marketView = market ? 'market' : 'installed'; visibleView(); if (market) {
            if (mode === 'plugin') {
                void initRouting();
                if (snapshot)
                    paint();
                void load(false);
            }
            else
                void searchSkills(false);
        }
        else if (mode === 'plugin') {
            pluginCount.textContent = '';
            services.paintInstalled();
        }
        else {
            void loadSystemSkills();
            void loadSkillReferences();
        } window.aideExperience?.revealContent(market ? (mode === 'skill' ? skillHost : host) : (mode === 'skill' ? skillInstalled : pluginInstalled)); }
        installedTab.onclick = () => tab(false);
        marketTab.onclick = () => tab(true);
        visibleView();
        function paint() {
            if (!snapshot)
                return;
            list.replaceChildren();
            const q = search.value.trim().toLowerCase(), items = snapshot.plugins.filter((p) => (category === 'all' || category === 'uninstalled' && !p.installedVersion || category === 'updates' && !!p.updateAvailable || category === p.category) && (!q || (p.name + ' ' + p.id + ' ' + p.description + ' ' + (p.routing?.keywords || []).join(' ')).toLowerCase().includes(q)));
            if (panel.dataset.marketView === 'market')
                document.getElementById('plugin-count').textContent = items.length + ' / ' + snapshot.plugins.length;
            if (!items.length)
                list.append(node('p', 'muted', t('没有匹配的插件')));
            for (const p of items.slice(0, limit)) {
                const card = node('article', 'market-card'), head = node('div', 'market-card-head'), title = node('div', 'market-card-title');
                title.append(node('strong', '', p.name), node('small', '', t('Aide 官方') + ' · v' + p.version));
                head.append(icon(p.category, node), title);
                const foot = node('div', 'market-card-foot'), open = node('button', 'quiet', t('查看详情'));
                open.type = 'button';
                open.onclick = () => details(p);
                foot.append(node('small', '', t(stateOf(p))), open);
                card.append(head, node('p', 'market-description', p.description), foot);
                list.append(card);
            }
            more.hidden = items.length <= limit;
        }
        search.oninput = () => { limit = 24; paint(); };
        select.onchange = () => { category = select.value; limit = 24; paint(); };
        more.onclick = () => { limit += 24; paint(); };
        function paintSkillResults() {
            const items = Array.isArray(skillMarketData?.results) ? skillMarketData.results : [];
            skillList.replaceChildren();
            pluginCount.textContent = items.length + ' / ' + Number(skillMarketData?.indexed || items.length);
            if (!items.length) {
                skillList.append(node('p', 'muted', skillMarketQuery ? t('没有匹配的 Skill') : t('输入关键词搜索已配置的公开仓库')));
                return;
            }
            for (const candidate of items.slice(0, 60)) {
                const key = String(candidate.repository || '') + '/' + String(candidate.path || ''), card = node('article', 'market-card skill-market-card'), head = node('div', 'market-card-head'), title = node('div', 'market-card-title'), foot = node('div', 'market-card-foot'), actions = node('div', 'skill-market-actions'), notice = node('p', 'market-status skill-proposal-status');
                title.append(node('strong', '', candidate.name || candidate.path || t('未命名 Skill')), node('small', '', candidate.repository + ' · ' + candidate.path));
                head.append(skillIcon(node), title);
                card.append(head, node('p', 'market-description', candidate.description || t('此 Skill 尚未提供简介。')));
                const commit = node('small', 'skill-commit', t('固定提交') + ' ' + String(candidate.commit || '').slice(0, 12));
                const source = node('a', 'skill-reference-link', t('查看 GitHub 来源'));
                if (/^https:\/\/github\.com\//.test(String(candidate.url || ''))) {
                    source.href = candidate.url;
                    source.target = '_blank';
                    source.rel = 'noopener noreferrer';
                }
                else
                    source.removeAttribute('href');
                const prepare = node('button', 'quiet', t('准备添加'));
                prepare.type = 'button';
                prepare.disabled = prepareBusy.has(key) || blocked();
                prepare.onclick = () => void prepareSkill(candidate, key, prepare, notice);
                actions.append(source, prepare);
                foot.append(commit);
                card.append(foot, actions, notice);
                skillList.append(card);
            }
        }
        async function prepareSkill(candidate, key, button, notice) {
            if (prepareBusy.has(key) || blocked())
                return;
            prepareBusy.add(key);
            button.disabled = true;
            notice.textContent = t('正在校验来源并准备待确认提案…');
            try {
                const data = await api('/skill-library/prepare', { method: 'POST', body: JSON.stringify({ repository: candidate.repository, path: candidate.path, ref: candidate.commit, reason: t('由插件面板 Skill 市场发起') }) });
                if (blocked())
                    return;
                notice.textContent = data.status === 'pending_human_confirmation' ? t('已准备为只读引用，等待人工确认；脚本和依赖不会自动执行。') + ' · ' + t('提案') + ' ' + data.proposalId : t('此 Skill 已存在于工作空间。');
                button.textContent = data.status === 'pending_human_confirmation' ? t('等待人工确认') : t('已在工作空间');
                if (data.status === 'pending_human_confirmation') {
                    await window.AideManagement?.refresh();
                    document.getElementById('management-proposals')?.scrollIntoView?.({ behavior: 'smooth', block: 'nearest' });
                }
            }
            catch (e) {
                notice.textContent = e.message || t('Skill 准备失败');
                button.disabled = false;
            }
            finally {
                prepareBusy.delete(key);
            }
        }
        async function searchSkills(force) {
            const query = skillSearch.value.trim();
            if (!query) {
                skillMarketController?.abort();
                skillMarketEpoch++;
                skillMarketQuery = '';
                skillMarketData = null;
                skillStatus.textContent = t('输入关键词搜索已配置的公开仓库');
                skillSyncStatus.textContent = t('只显示技能目录信息；Skill 内容按需准备为待确认的只读引用。');
                skillList.replaceChildren();
                pluginCount.textContent = '';
                return;
            }
            if (blocked()) {
                skillStatus.textContent = t('请解锁后搜索公开 Skills');
                skillSyncStatus.textContent = t('Aide 内置系统 Skills 仍可在已安装页查看。');
                skillList.replaceChildren();
                pluginCount.textContent = '';
                return;
            }
            if (!force && query === skillMarketQuery && skillMarketData) {
                paintSkillResults();
                return;
            }
            skillMarketController?.abort();
            const controller = new AbortController();
            skillMarketController = controller;
            const captured = ++skillMarketEpoch;
            skillStatus.textContent = t('正在搜索公开 Skill 仓库…');
            skillList.replaceChildren();
            try {
                const data = await api('/skill-library/search', { method: 'POST', body: JSON.stringify({ query }), signal: controller.signal });
                if (captured !== skillMarketEpoch || blocked())
                    return;
                skillMarketQuery = query;
                skillMarketData = data;
                skillStatus.textContent = Array.isArray(data.warnings) && data.warnings.length ? t('搜索完成，部分仓库不可用：') + data.warnings.join(' · ') : t('搜索完成') + ' · ' + Number(data.indexed || 0) + ' ' + t('个目录项');
                skillSyncStatus.textContent = t('来源为已配置的公开 GitHub 仓库；简介未经审核。准备添加会先缓存固定版本并创建待确认的只读引用，不执行脚本或安装依赖。');
                paintSkillResults();
            }
            catch (e) {
                if (captured !== skillMarketEpoch || blocked() || e.name === 'AbortError')
                    return;
                skillMarketData = null;
                skillMarketQuery = query;
                skillStatus.textContent = e.message || t('Skill 市场搜索失败');
                skillList.replaceChildren(node('p', 'muted', t('请检查连接后重试。')));
                pluginCount.textContent = '';
            }
        }
        skillSearchButton.onclick = () => void searchSkills(true);
        skillSearch.onkeydown = (event) => { if (event.key === 'Enter') {
            event.preventDefault();
            if (skillSearchTimer)
                clearTimeout(skillSearchTimer);
            void searchSkills(true);
        } };
        skillSearch.oninput = () => { if (skillSearchTimer)
            clearTimeout(skillSearchTimer); skillSearchTimer = setTimeout(() => { if (mode === 'skill' && panel.dataset.marketView === 'market')
            void searchSkills(false); }, 450); };
        skillSyncStatus.textContent = t('只显示技能目录信息；Skill 内容按需准备为待确认的只读引用。');
        function showSync(data) {
            const stamp = Number(data.fetched);
            syncStatus.textContent = Number.isFinite(stamp) && stamp > 0 ? t('上次成功同步：') + new Date(stamp * 1000).toLocaleString() : t('尚未成功同步，当前显示随 Aide 提供的离线目录。');
            syncStatus.title = t('市场目录独立更新，无需升级 Aide。');
            status.textContent = data.refreshError ? t('刷新失败，保留可用目录：') + data.refreshError : data.stale ? t('当前使用缓存目录；正在检查更新。') : t('官方目录 · 下载前核对权限与兼容性');
        }
        async function load(force, onOpen = false) { if (loading || blocked())
            return; loading = true; let refreshNext = false; const captured = ++epoch; if (!snapshot || force)
            status.textContent = t('正在读取官方目录…'); try {
            const data = await api('/plugin-market' + (force ? '?refresh=1' : ''));
            if (captured !== epoch || blocked())
                return;
            snapshot = data;
            refreshNext = (onOpen || data.stale) && !force && !(Number(data.retryAfter) > 0);
            paint();
            showSync(data);
        }
        catch (e) {
            if (captured !== epoch || blocked())
                return;
            status.textContent = snapshot ? t('刷新失败，保留可用目录：') + (e.message || t('目录加载失败，请刷新重试')) : (e.message || t('目录加载失败，请刷新重试'));
        }
        finally {
            loading = false;
            if (refreshNext && !blocked())
                void load(true);
        } }
        // Reopening and visible-page checks ask the server about freshness. Its bounded
        // cache avoids a GitHub request per tab click; offline failures back off.
        const checkVisible = () => { if (panel.getClientRects && !panel.getClientRects().length)
            return; if (panel.dataset.marketView === 'market' && !document.hidden && !blocked()) {
            if (mode === 'skill')
                void searchSkills(false);
            else
                void load(false);
        } };
        setInterval(checkVisible, 60000);
        document.addEventListener?.('visibilitychange', checkVisible);
        window.addEventListener?.('online', checkVisible);
        function details(p) {
            if (dialog?.open)
                dialog.close();
            const focus = document.activeElement, reviewed = snapshot;
            const modal = node('dialog', 'market-dialog');
            dialog = modal;
            modal.setAttribute('role', 'dialog');
            modal.setAttribute('aria-modal', 'true');
            modal.setAttribute('aria-labelledby', 'market-detail-title');
            const heading = node('div', 'market-detail-head'), title = node('h2', '', p.name), close = node('button', 'icon-button', '×');
            title.id = 'market-detail-title';
            close.type = 'button';
            close.setAttribute('aria-label', t('关闭对话框'));
            close.onclick = () => modal.close();
            let installing = false;
            modal.addEventListener('cancel', (event) => { if (installing)
                event.preventDefault(); });
            heading.append(icon(p.category, node), title, close);
            modal.append(heading, node('p', '', p.description));
            const facts = node('dl', 'market-facts');
            for (const [k, v] of [[t('版本'), p.version], [t('最低 Aide 版本'), p.minAideVersion], [t('运行依赖'), (p.dependencies || []).join('；') || t('使用 Aide 内置运行环境')], [t('适用平台'), p.platforms.join(' / ')], [t('许可证'), p.license], [t('权限说明'), p.permissions], [t(p.distribution === 'private' ? '交付方式' : 'SHA-256'), p.distribution === 'private' ? t('私有交付 · 安装包不公开') : p.sha256]])
                facts.append(node('dt', '', k), node('dd', '', v));
            modal.append(facts, node('p', 'market-trust', p.trustNotice));
            if (p.readme) {
                const d = node('details', 'market-readme');
                d.append(node('summary', '', t('使用说明')), node('pre', '', p.readme));
                modal.append(d);
            }
            modal.append(node('p', 'muted', p.changelog));
            if (['professional-project', 'pp-customer', 'pp-leadership', 'compare'].includes(p.id)) {
                modal.append(node('p', 'market-trust', t('使用 Aide 托管服务时，安装前会自动核验匹配的加密核心。已有有效授权可直接用于兼容更新，首次使用可在授权中心激活。')));
            }
            if (!p.compatible)
                modal.append(node('p', 'task-error', t(p.incompatibility)));
            if (p.compatibilityMode === 'source-capabilities')
                modal.append(node('p', 'muted', t('当前源码构建已满足插件能力要求；正式发行版仍遵守最低版本要求。')));
            if (p.installedVersion)
                modal.append(node('p', 'muted', t('已安装版本') + ' ' + p.installedVersion + ' · ' + t('更新保留设置、启用状态及数据；同版本内容变化不自动覆盖。')));
            if (p.distribution === 'private') {
                const commerce = p.commerce || {}, notice = node('p', 'market-status'), actions = node('div', 'dialog-actions');
                notice.setAttribute('role', 'status');
                const progress = window.AidePluginInstallProgress.view(modal, t);
                progress.element.hidden = true;
                modal.append(node('p', '', t(commerce.priceLabel || '价格待公布')), node('p', 'muted', t('一次购买可永久使用已购版本；大版本升级单独授权。')));
                if (commerce.status === 'available' && commerce.purchaseURL && /^https:\/\//.test(commerce.purchaseURL)) {
                    const link = node('a', 'primary', t('前往购买'));
                    link.href = commerce.purchaseURL;
                    link.target = '_blank';
                    link.rel = 'noopener noreferrer';
                    actions.append(link);
                }
                if (commerce.status === 'available') {
                    const device = node('button', 'quiet', t('显示设备授权码')), code = node('code', 'market-device'), bundle = node('input'), license = node('input'), install = node('button', 'primary', t('核对授权并安装'));
                    install.disabled = !p.compatible || !!p.newerInstalled;
                    device.type = install.type = 'button';
                    bundle.type = license.type = 'file';
                    bundle.accept = '.zip';
                    license.accept = '.json';
                    const bundleLabel = node('label', '', t('私有安装包 ZIP')), licenseLabel = node('label', '', t('签名许可证 JSON'));
                    bundleLabel.append(bundle);
                    licenseLabel.append(license);
                    device.onclick = async () => { try {
                        const d = await api('/plugin-license/device', { method: 'POST', body: '{}' });
                        if (!blocked() && modal.open)
                            code.textContent = d.deviceId;
                    }
                    catch (e) {
                        notice.textContent = e.message;
                    } };
                    install.onclick = async () => {
                        if (busy || blocked())
                            return;
                        const pack = bundle.files?.[0], permit = license.files?.[0];
                        if (!pack || !permit || pack.size > 24 * 1024 * 1024 || permit.size > 16384) {
                            notice.textContent = t('请选择有效私有安装包与许可证');
                            return;
                        }
                        busy = true;
                        installing = true;
                        close.disabled = true;
                        install.disabled = true;
                        notice.textContent = '';
                        progress.reset();
                        const controller = new AbortController(), poll = setInterval(() => { if (blocked())
                            controller.abort(); }, 300);
                        try {
                            const signed = JSON.parse(await permit.text());
                            if (blocked())
                                throw Error(t('工作台已锁定'));
                            const form = new FormData();
                            form.append('review', JSON.stringify({ revision: reviewed.revision, version: p.version, sha256: p.sha256 || '', workspace: reviewed.workspace, workspaceRevision: reviewed.workspaceRevision, license: signed }));
                            form.append('bundle', pack);
                            await window.AidePluginInstallProgress.request(api, '/plugin-market/' + encodeURIComponent(p.id) + '/install', { method: 'POST', body: form, signal: controller.signal }, progress.update);
                            progress.done();
                            try {
                                await refreshInstalled();
                                await load(false);
                                modal.close();
                            }
                            catch (_) {
                                notice.textContent = t('插件已安装，列表刷新失败，请手动刷新');
                            }
                        }
                        catch (e) {
                            progress.fail(e.name === 'AbortError' ? t('请求已中断，请刷新核对安装状态') : e.message);
                        }
                        finally {
                            clearInterval(poll);
                            busy = false;
                            installing = false;
                            close.disabled = false;
                            install.disabled = !p.compatible || !!p.newerInstalled;
                        }
                    };
                    modal.append(bundleLabel, licenseLabel, code);
                    actions.append(device, install);
                }
                else {
                    notice.textContent = t('尚未开放销售或授权安装，价格与购买入口稍后公布。');
                }
                modal.append(notice, actions);
                document.body.append(modal);
                modal.addEventListener('close', () => { modal.remove(); focus?.focus(); }, { once: true });
                modal.showModal();
                return;
            }
            const actions = node('div', 'dialog-actions'), download = node('button', 'quiet', t('下载 ZIP')), install = node('button', 'primary', t(stateOf(p))), notice = node('p', 'market-status');
            notice.setAttribute('role', 'status');
            notice.setAttribute('aria-live', 'polite');
            const progress = window.AidePluginInstallProgress.view(modal, t);
            progress.element.hidden = true;
            const source = node('a', 'market-source', t('查看源码 ↗'));
            if (/^https:\/\/github\.com\/skyelan1999\//.test(p.source)) {
                source.href = p.source;
                source.target = '_blank';
                source.rel = 'noopener noreferrer';
            }
            modal.append(source);
            install.disabled = !p.compatible || !!p.installedVersion && !p.updateAvailable;
            install.type = download.type = 'button';
            install.onclick = async () => { if (busy || blocked())
                return; busy = true; installing = true; close.disabled = true; install.disabled = download.disabled = true; notice.textContent = ''; progress.reset(); const controller = new AbortController(), poll = setInterval(() => { if (blocked())
                controller.abort(); }, 300); try {
                await window.AidePluginInstallProgress.request(api, '/plugin-market/' + encodeURIComponent(p.id) + '/install', { method: 'POST', signal: controller.signal, body: JSON.stringify({ revision: reviewed.revision, version: p.version, sha256: p.sha256, workspace: reviewed.workspace, workspaceRevision: reviewed.workspaceRevision }) }, progress.update);
                progress.done();
                try {
                    await refreshInstalled();
                    await load(false);
                    if (modal.open)
                        modal.close();
                }
                catch (_) {
                    notice.textContent = t('插件已安装，列表刷新失败，请手动刷新');
                }
            }
            catch (e) {
                progress.fail(e.name === 'AbortError' ? t('请求已中断，请刷新核对安装状态') : e.message);
                install.disabled = false;
            }
            finally {
                clearInterval(poll);
                busy = false;
                installing = false;
                close.disabled = false;
                download.disabled = false;
            } };
            download.onclick = async () => { if (busy || blocked())
                return; busy = true; download.disabled = true; notice.textContent = t('正在下载并校验…'); try {
                const query = new URLSearchParams({ revision: reviewed.revision, version: p.version, sha256: p.sha256 });
                const response = await raw('/plugin-market/' + encodeURIComponent(p.id) + '/download?' + query);
                if (!response.ok) {
                    const d = await response.json();
                    throw Error(d.error || t('下载失败'));
                }
                const bytes = await response.arrayBuffer();
                if (bytes.byteLength !== p.bytes)
                    throw Error(t('下载不完整'));
                const digest = Array.from(new Uint8Array(await crypto.subtle.digest('SHA-256', bytes))).map(b => b.toString(16).padStart(2, '0')).join('');
                if (digest !== p.sha256)
                    throw Error(t('下载校验失败'));
                if (blocked())
                    throw Error(t('工作台已锁定'));
                const url = URL.createObjectURL(new Blob([bytes], { type: 'application/zip' })), a = node('a');
                a.href = url;
                a.download = 'aide-pkg-' + p.id + '-v' + p.version + '.zip';
                document.body.append(a);
                a.click();
                a.remove();
                setTimeout(() => URL.revokeObjectURL(url), 60000);
                notice.textContent = t('校验通过，已开始下载');
            }
            catch (e) {
                notice.textContent = e.message;
            }
            finally {
                busy = false;
                download.disabled = false;
            } };
            actions.append(download, install);
            modal.append(notice, actions);
            document.body.append(modal);
            modal.addEventListener('close', () => { modal.remove(); focus?.focus(); }, { once: true });
            modal.showModal();
        }
        const licenseEntry = document.getElementById('plugin-license-center');
        licenseEntry?.addEventListener('click', () => {
            if (blocked() || busy)
                return;
            if (dialog?.open)
                dialog.close();
            const modal = node('dialog', 'market-dialog license-center');
            dialog = modal;
            const heading = node('div', 'market-detail-head'), title = node('h2', '', t('授权中心'));
            title.id = 'license-center-title';
            modal.setAttribute('aria-labelledby', title.id);
            const close = node('button', 'icon-button', '×');
            close.setAttribute('aria-label', t('关闭对话框'));
            close.onclick = () => modal.close();
            heading.append(title, close);
            const service = node('div', 'license-service'), summary = node('span'), refresh = node('button', '', t('重新检测'));
            const note = node('div', 'license-note'), list = node('div', 'license-list');
            note.setAttribute('role', 'status');
            service.append(summary, refresh);
            modal.append(heading, service, note, list);
            const labels = {
                'professional-project': 'ProfessionalProject', 'pp-leadership': 'PPLeaderShip', 'pp-customer': 'PPCustomer', 'compare': 'Compare'
            };
            const states = {
                CHECK_PENDING: t('授权待复查'), ACTIVE: t('已激活'), UNACTIVATED: t('待激活'), EXPIRED: t('已过期'), OFFLINE: t('服务未连接'),
                NOT_YET_VALID: t('尚未生效'), CORE_NOT_INSTALLED: t('待安装核心'), INVALID_PRODUCT: t('产品无效'),
                UPDATE_UNAVAILABLE: t('核心不可用'), BUILD_NOT_LICENSED: t('待匹配核心'), DEVICE_MISMATCH: t('设备不匹配'),
                DEVICE_UNAVAILABLE: t('设备存储不可用'), CLOCK_ROLLBACK: t('请检查系统时间'), LICENSE_DOWNGRADE: t('授权版本过旧')
            };
            let pending = false;
            const current = () => modal.open && !blocked();
            async function run(task) {
                if (pending || !current())
                    return;
                pending = true;
                refresh.disabled = true;
                list.inert = true;
                note.textContent = t('正在核验本机授权…');
                try {
                    await task();
                }
                catch (e) {
                    if (current())
                        note.textContent = e.message || t('授权操作失败');
                }
                finally {
                    pending = false;
                    refresh.disabled = false;
                    list.inert = false;
                }
            }
            function post(action, product, props = {}) {
                return api('/plugin-license/center', { method: 'POST', body: JSON.stringify({ action, product, ...props }) });
            }
            function row(p, connected) {
                const item = node('details', 'license-item'), head = node('summary'), body = node('div', 'license-body');
                const name = node('div', 'license-name'), versions = [];
                name.append(node('strong', '', labels[p.product] || p.product));
                versions.push(p.installed ? t('插件 {0}', p.installed) : t('未安装'));
                if (p.coreVersion)
                    versions.push(t('核心 {0}', p.coreVersion));
                name.append(node('small', '', versions.join('  ·  ')));
                if (p.business && p.installed) {
                    const activity = { IDLE: t('暂无业务调用'), OK: t('上次调用成功'), FAILED: t('上次调用失败'), CANCELED: t('上次调用已取消') };
                    const b = p.business;
                    const label = b.running || b.waiting ? t('执行中 {0} · 等待 {1}', b.running, b.waiting) : activity[b.state] || t('业务状态待复查');
                    name.append(node('small', '', label + (b.finished && !b.running ? ' · ' + new Date(b.finished * 1000).toLocaleTimeString() : '')));
                }
                const status = node('div', 'license-state');
                status.dataset.active = String(p.state === 'ACTIVE');
                status.append(node('strong', '', states[p.state] || t('请重新检测')));
                if (p.validity?.expiresAt)
                    status.append(node('small', '', t('到期 {0}', new Date(p.validity.expiresAt * 1000).toLocaleDateString())));
                else if (p.validity?.kind === 'perpetual')
                    status.append(node('small', '', t('长期有效')));
                head.append(name, status);
                item.append(head, body);
                const controls = node('div', 'license-actions');
                body.append(controls);
                function action(text, handler, enabled = true) {
                    const button = node('button', '', text);
                    button.type = 'button';
                    button.disabled = !enabled;
                    button.onclick = handler;
                    controls.append(button);
                    return button;
                }
                action(p.installed ? t('检查更新') : t('前往安装'), () => void run(async () => {
                    note.textContent = t('正在读取官方目录…');
                    await load(true);
                    if (!current())
                        return;
                    const entry = snapshot?.plugins.find((v) => v.id === p.product);
                    if (!entry)
                        throw Error(t('暂时无法获取插件信息'));
                    if (p.installed && !entry.updateAvailable && !entry.newerInstalled) {
                        note.textContent = t('当前已是最新版本');
                        return;
                    }
                    modal.close();
                    details(entry);
                }));
                const picker = node('input');
                picker.type = 'file';
                picker.accept = '.plicense,.pplicense';
                picker.hidden = true;
                picker.onchange = () => {
                    const file = picker.files?.[0];
                    picker.value = '';
                    if (!file)
                        return;
                    void run(async () => {
                        if (!/\.(?:plicense|pplicense)$/i.test(file.name) || !file.size || file.size > 2097152)
                            throw Error(t('请选用有效的 .plicense 授权文件'));
                        const permitText = await file.text();
                        if (!current())
                            return;
                        const result = await post('import', p.product, { permitText });
                        await read(result.products?.includes(p.product) ? t('授权文件已导入，请核对产品状态。') : t('已导入的授权文件未包含所选产品。'));
                    });
                };
                body.append(picker);
                action(t('导入授权文件'), () => picker.click(), connected);
                const request = node('div', 'license-confirm'), device = node('input'), save = node('button', '', t('下载申请文件'));
                device.placeholder = t('设备名称');
                device.setAttribute('aria-label', device.placeholder);
                device.maxLength = 60;
                request.hidden = true;
                request.append(device, save);
                body.append(request);
                action(t('导出设备申请'), () => { request.hidden = !request.hidden; if (!request.hidden)
                    device.focus(); }, connected);
                save.onclick = () => void run(async () => {
                    const name = device.value.trim();
                    if (!name)
                        throw Error(t('请填写设备名称'));
                    const result = await post('request', p.product, { name });
                    if (!current())
                        return;
                    const url = URL.createObjectURL(new Blob([JSON.stringify(result.request)], { type: 'application/octet-stream' }));
                    const link = node('a');
                    link.href = url;
                    link.download = p.product + '.prequest';
                    body.append(link);
                    link.click();
                    link.remove();
                    setTimeout(() => URL.revokeObjectURL(url), 60000);
                    note.textContent = t('请将设备申请交给发行方，收到授权文件后在这里导入。');
                });
                if (p.managed || p.state === 'UPDATE_UNAVAILABLE')
                    action(t('核验核心'), () => void run(async () => {
                        await post('repair', p.product);
                        await read(t('已核验加密核心。'));
                    }), connected);
                if (p.validity) {
                    const remove = node('div', 'license-confirm'), confirm = node('button', 'license-danger', t('确认撤销')), cancel = node('button', '', t('取消'));
                    remove.hidden = true;
                    remove.append(node('span', '', t('只撤销此插件在本机的授权。再次使用需重新导入授权文件。')), cancel, confirm);
                    body.append(remove);
                    action(t('撤销本机授权'), () => { remove.hidden = false; cancel.focus(); }, connected).classList.add('license-danger');
                    cancel.onclick = () => { remove.hidden = true; };
                    confirm.onclick = () => void run(async () => { await post('deactivate', p.product, { confirm: true }); await read(t('本机授权已撤销。')); });
                }
                return item;
            }
            async function read(message = '') {
                const data = await api('/plugin-license/center');
                if (!current())
                    return;
                summary.textContent = data.connected ? (data.managed ? t('Aide 托管服务 · 已连接 {0}', data.version) : t('已连接旧版服务，请更新 Aide')) : t('本机授权服务未连接');
                service.dataset.connected = String(data.connected);
                note.textContent = message || (!data.connected ? t('未能连接本机授权服务，请稍后重新检测。无需重复导入授权。') : data.incomplete ? t('部分授权检查未完成，请稍后重新检测。业务调用超时后，请先回读保存结果。') : t('在授权有效期内，兼容更新会自动沿用本机授权。'));
                const expanded = list.querySelector('details[open]')?.dataset.product;
                list.replaceChildren();
                for (const p of data.products) {
                    const item = row(p, data.connected && p.state !== 'OFFLINE' && p.state !== 'CHECK_PENDING');
                    item.dataset.product = p.product;
                    if (p.product === expanded)
                        item.setAttribute('open', '');
                    list.append(item);
                }
            }
            refresh.onclick = () => void run(() => read());
            document.body.append(modal);
            modal.addEventListener('close', () => { modal.remove(); if (dialog === modal) {
                dialog = null;
                licenseEntry.focus();
            } }, { once: true });
            modal.showModal();
            void run(() => read());
        });
        window.AidePluginMarket.close = () => dialog?.close();
        window.AidePluginMarket.showInstalled = () => {
            if (blocked())
                return;
            mode = 'plugin';
            panel.dataset.libraryMode = mode;
            panel.dataset.marketView = 'installed';
            visibleView();
        };
        window.AidePluginMarket.refreshInstalled = refreshInstalled;
        window.AidePluginMarket.open = async () => { if (blocked()) {
            if (mode === 'skill' && panel.dataset.marketView === 'installed') {
                void loadSystemSkills();
                renderSkillReferences();
            }
            return;
        } await refreshInstalled(); if (mode === 'skill') {
            if (panel.dataset.marketView === 'market')
                await searchSkills(false);
            else {
                await loadSystemSkills(true);
                await loadSkillReferences(true);
            }
        }
        else
            await load(false, true); };
        window.AidePluginMarket.refresh = () => { if (mode === 'skill')
            return panel.dataset.marketView === 'market' ? searchSkills(true) : Promise.all([loadSystemSkills(true), loadSkillReferences(true)]).then(() => undefined); return panel.dataset.marketView === 'market' ? load(true) : refreshInstalled(); };
        window.AidePluginMarket.syncInstalled = (items) => { if (!snapshot)
            return; const byID = new Map(items.map((p) => [p.id, p])); for (const p of snapshot.plugins) {
            const local = byID.get(p.id);
            p.installedVersion = local?.version || '';
            p.enabled = local?.enabled;
            p.updateAvailable = !!local && versionOlder(local.version, p.version);
            p.newerInstalled = !!local && versionOlder(p.version, local.version);
        } paint(); };
    }
    function versionOlder(a, b) {
        const parse = (v) => { const [core, ...suffix] = String(v || '').trim().replace(/^v/, '').replace(/ /g, '-').split('-'); const numbers = core.split('.').map(Number); if (numbers.length < 2 || numbers.length > 4 || numbers.some(n => !Number.isSafeInteger(n) || n < 0))
            return null; return [numbers, suffix.join('-').toLowerCase().match(/[a-z]+|[0-9]+/g) || []]; };
        const x = parse(a), y = parse(b);
        if (!x || !y)
            return false;
        for (let i = 0; i < 4; i++) {
            if ((x[0][i] || 0) !== (y[0][i] || 0))
                return (x[0][i] || 0) < (y[0][i] || 0);
        }
        const xp = x[1], yp = y[1];
        if (!xp.length)
            return false;
        if (!yp.length)
            return true;
        for (let i = 0; i < Math.min(xp.length, yp.length); i++) {
            if (xp[i] === yp[i])
                continue;
            const xn = /^\d+$/.test(xp[i]), yn = /^\d+$/.test(yp[i]);
            if (xn && yn)
                return Number(xp[i]) < Number(yp[i]);
            if (xn !== yn)
                return xn;
            return xp[i] < yp[i];
        }
        return xp.length < yp.length;
    }
    window.AidePluginMarket = { mount, stateOf, versionOlder };
})();
