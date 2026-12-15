(() => {
    'use strict';
    const tag = (name, text, cls) => {
        const e = document.createElement(name);
        e.textContent = text ?? '';
        if (cls) e.className = cls;
        return e;
    };
    const get = id => document.getElementById(id);
    const button = (label, fn, cls = 'btn-boot-refresh') => {
        const b = tag('button', label, cls);
        b.type = 'button';
        b.addEventListener('click', fn);
        return b;
    };
    async function api(path, body) {
        const r = await fetch('/api/' + path, body === undefined ? {} : {
            method: 'POST', headers: {'Content-Type':'application/json'}, body: JSON.stringify(body)
        });
        if (recoveryLoginRequired(r)) reopenLogin();
        const data = await r.json();
        if (!r.ok || data?.error) throw new Error(data?.error || '请求失败 (' + r.status + ')');
        return data;
    }
    function field(label, control, hint) {
        const l = tag('label', '', 'setting-field');
        l.append(tag('span', label), control);
        if (hint) l.append(tag('small', hint, 'setting-hint'));
        return l;
    }
    function input(value, type, onInput) {
        const i = document.createElement('input');
        i.type = type;
        if (type === 'checkbox') i.checked = value;
        else i.value = value ?? '';
        if (onInput) i.addEventListener('input', () => onInput(type === 'checkbox' ? i.checked : i.value));
        return i;
    }
    function passwordField(value, placeholder, autocomplete, onInput) {
        const wrap = tag('div', '', 'rk-pw-wrap');
        const i = input(value, 'password', onInput);
        if (placeholder) i.placeholder = placeholder;
        if (autocomplete) i.autocomplete = autocomplete;
        i.maxLength = 128;
        const eye = tag('button', '显示', 'rk-pw-eye');
        eye.type = 'button';
        eye.title = '显示 / 隐藏密码';
        eye.setAttribute('aria-label', '显示或隐藏密码');
        eye.addEventListener('click', () => {
            const show = i.type === 'password';
            i.type = show ? 'text' : 'password';
            eye.textContent = show ? '隐藏' : '显示';
        });
        wrap.append(i, eye);
        return {wrap, input: i};
    }
    function toggleRow(title, desc, checked, onChange, tagText) {
        const row = tag('label', '', 'rk-toggle-row');
        const text = tag('div', '', 'rk-toggle-text');
        const heading = tag('span', title, 'rk-toggle-title');
        if (tagText) heading.append(tag('span', tagText, 'rk-port-tag'));
        text.append(heading);
        if (desc) text.append(tag('span', desc, 'rk-toggle-desc'));
        const sw = tag('span', '', 'rk-switch');
        const cb = document.createElement('input');
        cb.type = 'checkbox';
        cb.checked = !!checked;
        cb.addEventListener('change', () => onChange(cb.checked));
        sw.append(cb, tag('span', '', 'rk-switch-track'));
        row.append(text, sw);
        return row;
    }
    function select(options, current, onChange) {
        const s = document.createElement('select');
        for (const [key, label] of options) s.add(new Option(label, key));
        s.value = current;
        if (onChange) s.addEventListener('change', () => onChange(s.value));
        return s;
    }
    function status() {
        const p = tag('p', '', 'settings-message');
        p.setAttribute('role', 'status');
        return p;
    }
    function message(p, text, error = false) {
        p.textContent = text;
        p.classList.toggle('settings-error', error);
    }
    function alertBox() {
        const d = tag('div', '', 'rk-alert');
        d.setAttribute('role', 'status');
        return d;
    }
    function setAlert(el, text, tone = '') {
        el.textContent = text || '';
        el.className = 'rk-alert' + (tone ? ' ' + tone : '');
    }
    function statusTile(title, value, sub, dotClass = '') {
        const tile = tag('div', '', 'rk-status-tile');
        const head = tag('div', '', 'rk-status-head');
        head.append(tag('span', '', 'rk-status-dot' + (dotClass ? ' ' + dotClass : '')), tag('span', title));
        tile.append(head, tag('div', value, 'rk-status-val'));
        if (sub) tile.append(tag('div', sub, 'rk-status-sub'));
        return tile;
    }
    function wifiChannelsFor(band) {
        const list = band === '5' ? [36, 40, 44, 48, 149, 153, 157, 161, 165] : [1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13];
        return list.map(ch => [String(ch), `信道 ${ch} (${band === '5' ? '5 GHz' : '2.4 GHz'})`]);
    }
    function validWiFiPwd(s) {
        if (s === '') return true;
        if (s.length < 8 || s.length > 63) return false;
        for (let i = 0; i < s.length; i++) {
            const c = s.charCodeAt(i);
            if (c < 32 || c > 126) return false;
        }
        return true;
    }

    const configs = ['WAN', 'LAN', 'Wi-Fi', '防火墙'];
    const trialClock = t => t && {...t, expires: performance.now() + 1000 * t.remaining_seconds};
    const secondsLeft = t => Math.max(0, Math.ceil((t.expires - performance.now()) / 1000));
    const jsonEq = (a, b) => JSON.stringify(a) === JSON.stringify(b);
    let netPage = 'WAN', netState, draft, wifiPwMode = 'keep', netTrial, netTimer, fwTrial, fwTimer;
    let netForm, netBanner, netStatusGrid, netAlert, netTabs;

    const wanChanged = () => !!(draft && netState?.config && !jsonEq(draft.wan, netState.config.wan));
    const lanChanged = () => !!(draft && netState?.config && !jsonEq(draft.lan, netState.config.lan));
    const wifiChanged = () => !!(draft && netState?.config && (wifiPwMode !== 'keep' || !jsonEq(draft.wifi, netState.config.wifi)));
    const netChangedCount = () => (wanChanged() ? 1 : 0) + (lanChanged() ? 1 : 0) + (wifiChanged() ? 1 : 0);
    const hasNetEdits = () => netChangedCount() > 0;

    function updateNetTabBadges() {
        if (!netTabs) return;
        const dirtyMap = {WAN: wanChanged(), LAN: lanChanged(), 'Wi-Fi': wifiChanged(), '防火墙': false};
        for (const b of netTabs.querySelectorAll('[data-setting]')) {
            const name = b.dataset.setting;
            const dot = b.querySelector('.rk-dirty-dot');
            if (dirtyMap[name]) {
                if (!dot) b.append(tag('span', '', 'rk-dirty-dot'));
            } else if (dot) {
                dot.remove();
            }
        }
    }

    function openNetwork() {
        if (!netForm) {
            const mount = get('network-settings');
            netStatusGrid = tag('div', '', 'rk-status-grid');
            netTabs = tag('div', '', 'rk-seg-tabs');
            for (const name of configs) {
                const b = button(name, () => switchNetwork(name), '');
                b.dataset.setting = name;
                netTabs.append(b);
            }
            netBanner = tag('div', '', 'settings-trial');
            netBanner.hidden = true;
            netAlert = alertBox();
            netForm = tag('div');
            mount.replaceChildren(netStatusGrid, netTabs, netBanner, netAlert, netForm);
            switchNetwork(netPage);
        }
        refreshNetwork(!hasNetEdits());
    }
    function switchNetwork(name) {
        netPage = name;
        for (const b of netTabs.querySelectorAll('[data-setting]')) {
            b.classList.toggle('selected', b.dataset.setting === name);
            b.setAttribute('aria-pressed', b.dataset.setting === name);
        }
        const fw = name === '防火墙';
        get('network-firewall').hidden = !fw;
        netForm.hidden = fw;
        if (fw && netAlert && !netAlert.classList.contains('error') && !netAlert.classList.contains('warn')) {
            setAlert(netAlert, '');
        }
        if (fw) loadFirewallStatus();
        else renderNetworkForm();
    }
    function renderNetworkStatusGrid(state) {
        if (!netStatusGrid) return;
        if (!state?.config) {
            netStatusGrid.replaceChildren();
            return;
        }
        const cfg = state.config;
        const wanIP = state.addresses?.[cfg.wan.port] || '';
        const wanOn = cfg.wan.mode !== 'off' && !!wanIP;
        const wanTitle = cfg.wan.mode === 'off' ? '已关闭' : (wanIP || '等待连接');
        const wanSub = cfg.wan.mode === 'off' ? '未启用外网口' : `${cfg.wan.port || '-'} · ${cfg.wan.mode === 'static' ? '静态 IPv4' : 'DHCP'}`;

        const lanIP = state.lan_actual || cfg.lan.address || '未就绪';
        const lanFlags = [cfg.lan.dhcp && 'DHCP', cfg.lan.nat && 'NAT'].filter(Boolean).join(' / ') || '仅管理';

        const wifiMode = cfg.wifi.mode;
        const wifiVal = wifiMode === 'off' ? '已关闭' : (cfg.wifi.ssid || '未命名');
        const wifiSub = wifiMode === 'ap'
            ? `恢复热点 · ${cfg.wifi.band} GHz ch${cfg.wifi.channel}${state.secured ? ' · WPA2' : ' · 开放'}`
            : (wifiMode === 'station' ? '无线客户端模式' : '无线已禁用');

        netStatusGrid.replaceChildren(
            statusTile('WAN 外网', wanTitle, wanSub, wanOn ? 'on' : (cfg.wan.mode === 'off' ? '' : 'warn')),
            statusTile('LAN 管理网桥', lanIP, lanFlags, state.lan_actual ? 'on' : 'warn'),
            statusTile('Wi-Fi 无线', wifiVal, wifiSub, wifiMode !== 'off' ? 'on' : '')
        );
    }
    async function refreshNetwork(reset) {
        try {
            const state = await api('network/config');
            const wasTrial = !!netTrial;
            netState = state;
            netTrial = trialClock(state.trial);
            if (reset || !draft || (wasTrial && !netTrial)) {
                draft = state.config ? structuredClone(state.config) : null;
                wifiPwMode = 'keep';
                renderNetworkForm();
            } else {
                updateNetTabBadges();
            }
            renderNetworkStatusGrid(state);
            if (state.warning) setAlert(netAlert, state.warning, 'warn');
            else if (state.message) setAlert(netAlert, state.message, '');
            else if (!netAlert.classList.contains('success')) setAlert(netAlert, '');
            showNetworkTrial();
        } catch (e) {
            setAlert(netAlert, '未能联系恢复系统：' + e.message, 'error');
            showNetworkTrial();
        }
    }
    function showNetworkTrial() {
        clearTimeout(netTimer);
        netBanner.hidden = !netTrial;
        const pending = !!netTrial;
        for (const list of netForm.querySelectorAll('fieldset')) list.disabled = pending || !netState?.ready;
        if (!pending) return;
        const t = netTrial, sec = secondsLeft(t);
        const ready = t.status === 'ready' && sec > 0 && !netState?.warning;
        const info = tag('div', '', 'rk-trial-info');
        if (t.status === 'applying') {
            info.append(tag('strong', '正在应用新网络配置…'), tag('span', '如当前页面断开，请切换到新网络地址重新连接。'));
        } else {
            info.append(tag('strong', `试用中（${sec} 秒后自动回退）`), tag('span', '如地址已变更，请访问：'));
            const link = tag('a', t.lan_url, 'rk-trial-link');
            link.href = t.lan_url;
            info.append(link);
        }
        const actions = tag('div', '', 'rk-trial-actions');
        const ok = button('✓ 确认保存', () => finishNetwork(t.id, 'confirm'), 'rk-btn rk-btn-primary');
        const undo = button('↺ 立即回退', () => finishNetwork(t.id, 'revert'), 'rk-btn');
        ok.disabled = !ready;
        undo.disabled = t.status !== 'ready' || sec === 0;
        actions.append(ok, undo);
        netBanner.replaceChildren(info, actions);
        netTimer = setTimeout(() => refreshNetwork(false), 1000);
    }
    async function finishNetwork(id, action) {
        try {
            await api('network/config', {id, action});
            setAlert(netAlert, action === 'confirm' ? '✓ 网络配置已确认并保存' : '已回退至原网络配置', action === 'confirm' ? 'success' : '');
            await refreshNetwork(true);
        } catch (e) { setAlert(netAlert, e.message, 'error'); }
    }
    async function submitNetwork(action) {
        if (action === 'defaults') {
            if (!confirm('确认载入板包默认网络配置并进入试用？当前未保存的修改将被替换。')) return;
        }
        if (action === 'apply' && draft?.wifi?.mode !== 'off' && wifiPwMode === 'set') {
            if (!draft.wifi.password || !validWiFiPwd(draft.wifi.password)) {
                setAlert(netAlert, 'Wi-Fi 密码须为 8–63 位可见 ASCII 字符，或选择开放网络。', 'error');
                return;
            }
        }
        try {
            const t = await api('network/config', action === 'apply' ? {action, config: draft} : {action});
            netTrial = trialClock(t);
            setAlert(netAlert, '');
            showNetworkTrial();
        } catch (e) { setAlert(netAlert, e.message, 'error'); }
    }
    function renderNetworkForm() {
        updateNetTabBadges();
        if (!netState?.supported || !draft) {
            netForm.replaceChildren(tag('p', netState?.message || '正在读取板载网口…', 'settings-message'));
            return;
        }
        const c = draft;
        const card = tag('fieldset', '', 'rk-section-card');
        const head = tag('div', '', 'rk-section-head');
        const grid = tag('div', '', 'settings-fields');
        const refresh = () => renderNetworkForm();
        const sectionTitles = {
            WAN: ['🌍 WAN 外网接入', wanChanged()],
            LAN: ['🔌 LAN 管理网桥与 DHCP', lanChanged()],
            'Wi-Fi': ['📶 Wi-Fi 无线网络', wifiChanged()]
        };
        const [secTitle, secDirty] = sectionTitles[netPage] || [netPage, false];
        head.append(tag('span', secTitle, 'rk-section-title'));
        if (secDirty) head.append(tag('span', '有未应用更改', 'rk-section-badge dirty'));
        else head.append(tag('span', netState.persistent ? '持久化保存' : '仅本次启动有效', 'rk-section-badge'));
        card.append(head, grid);

        const syncControls = () => {
            updateNetTabBadges();
            const dirtyCount = netChangedCount();
            const badge = head.querySelector('.rk-section-badge');
            const curDirty = (netPage === 'WAN' && wanChanged()) || (netPage === 'LAN' && lanChanged()) || (netPage === 'Wi-Fi' && wifiChanged());
            if (badge) {
                badge.textContent = curDirty ? '有未应用更改' : (netState.persistent ? '持久化保存' : '仅本次启动有效');
                badge.classList.toggle('dirty', curDirty);
            }
            if (applyBtn) {
                applyBtn.textContent = dirtyCount > 0 ? `应用并试用（${dirtyCount} 项更改）` : '应用并试用';
                applyBtn.disabled = card.disabled || dirtyCount === 0;
            }
            if (discardBtn) discardBtn.disabled = card.disabled || dirtyCount === 0;
        };

        if (netPage === 'WAN') {
            const ports = netState.ports.filter(p => !p.wireless || netState.station);
            grid.append(
                field('物理网口', select(ports.map(p => [p.id, p.label + (netState.names[p.id] ?
                    ' (' + netState.names[p.id] + ')' : ' (未检测到)')]), c.wan.port, v => { c.wan.port = v; syncControls(); }), '用于连接上级路由器获取外网访问。'),
                field('连接方式', select([['dhcp', '自动获取 DHCP'], ['static', '静态 IPv4'], ['off', '关闭 WAN']], c.wan.mode,
                    v => { c.wan.mode = v; refresh(); }), '关闭后不再主动从外网口获取地址。')
            );
            if (c.wan.mode === 'static') {
                const addrIn = input(c.wan.address, 'text', v => { c.wan.address = v.trim(); syncControls(); });
                addrIn.placeholder = '例如 192.168.1.50/24';
                const gwIn = input(c.wan.gateway, 'text', v => { c.wan.gateway = v.trim(); syncControls(); });
                gwIn.placeholder = '例如 192.168.1.1';
                grid.append(field('IPv4 / 前缀', addrIn), field('默认网关', gwIn));
            }
            const dnsIn = input((c.wan.dns || []).join(' '), 'text', v => {
                c.wan.dns = v.trim().split(/[ ,]+/).filter(Boolean);
                syncControls();
            });
            dnsIn.placeholder = '例如 223.5.5.5 119.29.29.29（留空使用自动 DNS）';
            const dnsField = field('自定义 DNS（空格分隔）', dnsIn);
            dnsField.classList.add('management-wide');
            grid.append(dnsField);
        }

        if (netPage === 'LAN') {
            const lanIn = input(c.lan.address, 'text', v => { c.lan.address = v.trim(); syncControls(); });
            lanIn.placeholder = '例如 192.168.88.1/24';
            const lanField = field('管理网桥 IPv4 / 前缀 (br0)', lanIn, '连接恢复热点或 LAN 口后访问恢复页面的网段地址。');
            lanField.classList.add('management-wide');
            grid.append(lanField);

            const toggles = tag('div', '', 'rk-toggle-list');
            for (const p of netState.ports.filter(x => !x.wireless)) {
                const isWan = c.wan.mode !== 'off' && c.wan.port === p.id;
                const desc = netState.names[p.id] ? `接口 ${netState.names[p.id]}，开启后并入本地 LAN 网桥` : '开启后将该有线网口并入本地 LAN 网桥';
                toggles.append(toggleRow('LAN 网桥端口 · ' + p.label, desc, (c.lan.ports || []).includes(p.id), checked => {
                    c.lan.ports = (c.lan.ports || []).filter(id => id !== p.id);
                    if (checked) c.lan.ports.push(p.id);
                    syncControls();
                }, isWan ? '当前用作 WAN' : ''));
            }
            toggles.append(
                toggleRow('DHCP 服务器', '自动为连接到 LAN 网桥及恢复热点的设备分配 IPv4 地址', c.lan.dhcp, v => { c.lan.dhcp = v; refresh(); }),
                toggleRow('通过 WAN 共享网络 (NAT)', '允许 LAN 与恢复热点下的终端经 WAN 口访问外网', c.lan.nat, v => { c.lan.nat = v; syncControls(); })
            );
            grid.append(toggles);
            if (c.lan.dhcp) {
                const sIn = input(c.lan.start, 'text', v => { c.lan.start = v.trim(); syncControls(); });
                const eIn = input(c.lan.end, 'text', v => { c.lan.end = v.trim(); syncControls(); });
                grid.append(field('DHCP 地址池起点', sIn), field('DHCP 地址池终点', eIn));
            }
        }

        if (netPage === 'Wi-Fi') {
            const modes = [['off', '关闭无线'], ['ap', '恢复热点 (AP)']];
            if (netState.station) modes.push(['station', '无线客户端 (Station)']);
            grid.append(field('工作模式', select(modes, c.wifi.mode, v => { c.wifi.mode = v; refresh(); }),
                c.wifi.mode === 'station' ? '客户端模式需同时在 WAN 页将物理网口设为 Wi-Fi。' : '热点模式默认桥接到 LAN 管理网桥。'));
            if (c.wifi.mode !== 'off') {
                const ssidIn = input(c.wifi.ssid, 'text', v => { c.wifi.ssid = v; syncControls(); });
                ssidIn.placeholder = '输入无线网络名称';
                grid.append(field('无线名称 (SSID)', ssidIn));
                if (c.wifi.mode === 'ap') {
                    const bands = (netState.ap_bands && netState.ap_bands.length ? netState.ap_bands : ['2.4']).map(b => [b, b + ' GHz']);
                    const chOpts = wifiChannelsFor(c.wifi.band);
                    if (!chOpts.some(([k]) => k === String(c.wifi.channel))) {
                        chOpts.unshift([String(c.wifi.channel), `信道 ${c.wifi.channel}`]);
                    }
                    grid.append(
                        field('无线频段', select(bands, c.wifi.band, v => {
                            c.wifi.band = v;
                            c.wifi.channel = v === '5' ? 36 : 6;
                            refresh();
                        })),
                        field('无线信道', select(chOpts, String(c.wifi.channel), v => {
                            c.wifi.channel = Number(v);
                            syncControls();
                        }))
                    );
                }
                const secOptions = netState.secured
                    ? [['keep', '保留现有密码不变'], ['set', '更换为新 WPA2 密码'], ['open', '改为开放网络（无密码）']]
                    : [['keep', '保持开放网络（无密码）'], ['set', '设置 WPA2 加密密码']];
                if (!secOptions.some(([k]) => k === wifiPwMode)) wifiPwMode = 'keep';
                grid.append(field('安全加密', select(secOptions, wifiPwMode, v => {
                    wifiPwMode = v;
                    if (v === 'keep') delete c.wifi.password;
                    else if (v === 'open') c.wifi.password = '';
                    else c.wifi.password = c.wifi.password || '';
                    refresh();
                })));
                if (wifiPwMode === 'set') {
                    const pw = passwordField(c.wifi.password || '', '输入 8–63 位可见 ASCII 字符', 'new-password', v => {
                        c.wifi.password = v;
                        syncControls();
                    });
                    grid.append(field('新 WPA2 密码', pw.wrap, '须为 8–63 位英文/数字/符号；确认试用后生效。'));
                }
            }
        }

        const bar = tag('div', '', 'rk-action-bar');
        const leftBtns = tag('div', '', 'rk-action-group');
        const rightBtns = tag('div', '', 'rk-action-group');
        const defaultsBtn = button('恢复板包默认', () => submitNetwork('defaults'), 'rk-btn');
        const reloadBtn = button('🔄 刷新状态', () => refreshNetwork(false), 'rk-btn');
        const discardBtn = button('放弃更改', () => {
            draft = structuredClone(netState.config);
            wifiPwMode = 'keep';
            setAlert(netAlert, '已撤销未应用的网络草稿');
            renderNetworkForm();
        }, 'rk-btn');
        const applyBtn = button('应用并试用', () => submitNetwork('apply'), 'rk-btn rk-btn-primary');
        leftBtns.append(defaultsBtn, reloadBtn);
        rightBtns.append(discardBtn, applyBtn);
        bar.append(leftBtns, rightBtns);

        card.disabled = !!netTrial || !netState.ready;
        defaultsBtn.disabled = card.disabled;
        netForm.replaceChildren(card, bar);
        syncControls();
    }

    function drawFirewallTrial(data) {
        clearTimeout(fwTimer);
        fwTrial = trialClock(data.trial);
        const box = get('fw-trial');
        box.hidden = !fwTrial && !data.message;
        box.replaceChildren();
        if (!fwTrial) {
            box.textContent = data.message || '';
            return;
        }
        const t = fwTrial;
        const remain = secondsLeft(t);
        const send = async operation => {
            try {
                await api('firewall/trial', {trial: t.id, operation});
                await loadFirewallStatus();
            } catch (e) { alert(e.message); }
        };
        const info = tag('div', '', 'rk-trial-info');
        info.append(tag('strong', t.status === 'applying' ? '正在应用防火墙规则…' : `防火墙规则试用中（${remain} 秒后自动回退）`));
        box.append(info);
        if (t.status === 'ready' && remain > 0) {
            const acts = tag('div', '', 'rk-trial-actions');
            acts.append(
                button('✓ 确认规则', () => send('confirm'), 'rk-btn rk-btn-primary'),
                button('↺ 立即回退', () => send('revert'), 'rk-btn')
            );
            box.append(acts);
        }
        fwTimer = setTimeout(() => {
            if (netPage === '防火墙') loadFirewallStatus();
        }, 1000);
    }

    let managementDraft, managementLoading = false;
    async function openManagement() {
        if (managementLoading || managementDraft?.hasEdits()) return;
        const mount = get('management-settings');
        managementLoading = true;
        try {
            renderManagement(await api('management'));
        } catch (e) {
            const err = alertBox();
            setAlert(err, '读取管理设置失败：' + e.message, 'error');
            mount.replaceChildren(err, button('🔄 重试', openManagement, 'rk-btn'));
        } finally { managementLoading = false; }
    }

    function renderManagement(state, notice = '', noticeTone = '') {
        const mount = get('management-settings');
        const form = tag('form', '', 'management-form');
        const groups = [];
        const msg = alertBox();

        // Live summary tiles
        const sshSummary = !state.ssh ? '未安装' : (state.ssh.enabled ? `运行中 · 端口 ${state.ssh.port}` : '已关闭');
        const sshSub = !state.ssh ? '板包未集成 OpenSSH' : (state.ssh.password ? '允许密码与公钥登录' : '仅允许公钥登录');
        const statusGrid = tag('div', '', 'rk-status-grid');
        statusGrid.append(
            statusTile('恢复系统账号', state.username || '不可用', '网页端与 SSH 共用凭证', state.username ? 'on' : 'warn'),
            statusTile('SSH 远程访问', sshSummary, sshSub, state.ssh?.enabled ? 'on' : ''),
            statusTile('配置持久性', state.persistent ? '持久化保存' : '仅本次启动有效', state.persistent ? '写入设备配置区，重启保留' : '重启后恢复初始配置', state.persistent ? 'on' : 'warn')
        );

        const makeCard = (title, badgeText) => {
            const card = tag('fieldset', '', 'rk-section-card');
            const head = tag('div', '', 'rk-section-head');
            const titleEl = tag('span', title, 'rk-section-title');
            const badge = tag('span', badgeText || '', 'rk-section-badge');
            if (!badgeText) badge.hidden = true;
            head.append(titleEl, badge);
            const grid = tag('div', '', 'settings-fields');
            card.append(head, grid);
            form.append(card);
            groups.push(card);
            return {card, grid, badge};
        };

        const username = input(state.username, 'text');
        username.autocomplete = 'off';
        username.maxLength = 32;
        username.spellcheck = false;
        const pw1 = passwordField('', '留空保留现有密码', 'new-password');
        const pw2 = passwordField('', '再次输入新密码以确认', 'new-password');
        const password = pw1.input, confirmPw = pw2.input;

        let accBadge;
        if (state.username) {
            const acc = makeCard('👤 恢复系统账号', '');
            accBadge = acc.badge;
            const userField = field('登录用户名', username, '1–32 位字母、数字、下划线或短横线；修改后需重新登录。');
            userField.classList.add('management-wide');
            acc.grid.append(userField, field('新密码', pw1.wrap), field('确认新密码', pw2.wrap));
        }

        const c = state.ssh ? {...state.ssh} : null;
        const sshSec = makeCard('🔐 SSH 远程访问', c ? `已配置 ${c.keys ? c.keys.split('\n').filter(Boolean).length : 0} 条公钥` : '未安装');
        let keysArea, clearKeysBtn;
        if (c) {
            const toggles = tag('div', '', 'rk-toggle-list');
            toggles.append(
                toggleRow('启用 SSH 监听服务', '允许通过局域网或热点 SSH 登录到恢复系统命令行', c.enabled, v => { c.enabled = v; controls(); }),
                toggleRow('允许密码登录', '关闭后仅允许下方配置的 OpenSSH 公钥登录，更安全', c.password, v => { c.password = v; controls(); })
            );
            sshSec.grid.append(toggles);

            const port = input(c.port, 'number', v => { c.port = Number(v); controls(); });
            port.min = 1;
            port.max = 65535;
            port.placeholder = '默认 22';
            const portField = field('SSH 监听端口 (1–65535)', port, '更改后新连接请使用新端口，已建立的连接不会立即中断。');
            portField.classList.add('management-wide');

            keysArea = document.createElement('textarea');
            keysArea.rows = 4;
            keysArea.value = c.keys;
            keysArea.maxLength = 4096;
            keysArea.spellcheck = false;
            keysArea.placeholder = 'ssh-ed25519 AAAA... user@host（每行一条公钥）';
            keysArea.addEventListener('input', () => {
                c.keys = keysArea.value.replace(/\r\n/g, '\n');
                controls();
            });
            const keysField = field('OpenSSH 授权公钥（每行一条）', keysArea);
            keysField.classList.add('management-wide');
            clearKeysBtn = button('清空公钥', () => {
                if (!keysArea.value.trim()) return;
                if (!confirm('确认清空全部已填写的 SSH 公钥？（需点击「保存并应用」后生效）')) return;
                keysArea.value = '';
                c.keys = '';
                controls();
            }, 'rk-btn rk-btn-danger rk-btn-sm');
            const keyFoot = tag('div', '', 'rk-action-group');
            keyFoot.style.justifyContent = 'space-between';
            keyFoot.append(tag('small', '支持 ssh-ed25519 / ssh-rsa / ecdsa-sha2-* 公钥格式。', 'setting-hint'), clearKeysBtn);
            keysField.append(keyFoot);

            sshSec.grid.append(portField, keysField);
        } else {
            sshSec.grid.append(tag('p', '当前板包未安装 OpenSSH 服务端。', 'settings-message'));
        }

        if (notice) setAlert(msg, notice, noticeTone);
        else if (state.message) setAlert(msg, state.message, '');
        else setAlert(msg, '');

        if (!state.username) {
            managementDraft = null;
            for (const group of groups) group.disabled = true;
            mount.replaceChildren(statusGrid, msg, form);
            return;
        }

        const accountChanged = () => username.value.trim() !== state.username || !!password.value;
        const sshChanged = () => c && (c.enabled !== state.ssh.enabled || c.port !== state.ssh.port ||
            c.password !== state.ssh.password || c.keys !== state.ssh.keys);
        let saving = false;
        const hasEdits = () => saving || !!(accountChanged() || sshChanged() || confirmPw.value);
        managementDraft = {hasEdits};

        const bar = tag('div', '', 'rk-action-bar');
        const leftBtns = tag('div', '', 'rk-action-group');
        const rightBtns = tag('div', '', 'rk-action-group');
        const reloadBtn = button('🔄 刷新状态', () => { managementDraft = null; openManagement(); }, 'rk-btn');
        const discard = button('放弃更改', () => renderManagement(state, '已撤销未保存的更改'), 'rk-btn');
        const save = tag('button', '保存并应用', 'rk-btn rk-btn-primary');
        save.type = 'submit';
        leftBtns.append(reloadBtn);
        rightBtns.append(discard, save);
        bar.append(leftBtns, rightBtns);

        const controls = () => {
            const accDirty = accountChanged();
            const sshDirty = !!sshChanged();
            if (accBadge) {
                accBadge.hidden = !accDirty;
                accBadge.textContent = '有未保存更改';
                accBadge.classList.toggle('dirty', accDirty);
            }
            if (c) {
                const keyCount = c.keys ? c.keys.split('\n').filter(l => l.trim()).length : 0;
                sshSec.badge.hidden = false;
                sshSec.badge.textContent = sshDirty ? `有未保存更改 · ${keyCount} 条公钥` : `已配置 ${keyCount} 条公钥`;
                sshSec.badge.classList.toggle('dirty', sshDirty);
                if (clearKeysBtn) clearKeysBtn.disabled = saving || keyCount === 0;
            }
            save.disabled = saving || (!accDirty && !sshDirty);
            save.textContent = saving ? '正在保存…' : '保存并应用';
            discard.disabled = saving || !hasEdits();
            reloadBtn.disabled = saving;
            for (const group of groups) group.disabled = saving;
        };

        form.append(bar);
        form.addEventListener('input', controls);
        form.addEventListener('submit', async event => {
            event.preventDefault();
            if (save.disabled) return;
            if (password.value !== confirmPw.value) {
                setAlert(msg, '两次输入的新密码不一致，请核对后重试。', 'error');
                confirmPw.focus();
                return;
            }
            if (sshChanged() && (!Number.isInteger(c.port) || c.port < 1 || c.port > 65535)) {
                setAlert(msg, 'SSH 监听端口必须是 1–65535 之间的整数。', 'error');
                return;
            }
            const edit = {};
            if (accountChanged()) edit.account = {username: username.value.trim(), password: password.value};
            if (sshChanged()) edit.ssh = c;
            saving = true;
            controls();
            try {
                const next = await api('management', edit);
                if (next.login_required) reopenLogin(true);
                else renderManagement(next, '✓ 管理设置已保存并生效', 'success');
            } catch (e) {
                setAlert(msg, e.message, 'error');
            } finally {
                saving = false;
                controls();
            }
        });
        mount.replaceChildren(statusGrid, msg, form);
        controls();
    }

    const mediaIcons = {
        refresh: 'M3 12a9 9 0 0 1 9-9 9.75 9.75 0 0 1 6.74 2.74L21 8M21 3v5h-5M21 12a9 9 0 0 1-9 9 9.75 9.75 0 0 1-6.74-2.74L3 16M8 16H3v5',
        parent: 'M12 19V5m-7 7 7-7 7 7',
        folder: 'M20 20a2 2 0 0 0 2-2V8a2 2 0 0 0-2-2h-7.9a2 2 0 0 1-1.7-1l-.8-1a2 2 0 0 0-1.7-1H4a2 2 0 0 0-2 2v13a2 2 0 0 0 2 2Z',
        file: 'M15 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V7ZM14 2v6h6',
        chevron: 'm9 18 6-6-6-6',
        check: 'm20 6-11 11-5-5'
    };
    function mediaIcon(name) {
        const ns = 'http://www.w3.org/2000/svg';
        const svg = document.createElementNS(ns, 'svg');
        const path = document.createElementNS(ns, 'path');
        for (const [key, value] of Object.entries({viewBox:'0 0 24 24', fill:'none',
            stroke:'currentColor', 'stroke-width':'1.7', 'stroke-linecap':'round',
            'stroke-linejoin':'round', 'aria-hidden':'true'})) svg.setAttribute(key, value);
        path.setAttribute('d', mediaIcons[name]);
        svg.append(path);
        return svg;
    }
    function mediaTool(icon, label, action) {
        const control = button('', action, 'device-media-tool');
        control.title = label;
        control.setAttribute('aria-label', label);
        control.append(mediaIcon(icon));
        return control;
    }

    class DeviceFiles {
        constructor(root, onChange = () => {}) {
            this.root = root;
            this.onChange = onChange;
            this.upgrade = root.dataset.media === 'upgrade';
            const body = root.querySelector('.device-media-body');
            this.msg = status();
            this.vol = select([], '', () => this.selectVolume());
            this.vol.setAttribute('aria-label', '来源分区');
            this.list = tag('div', '', 'device-file-list');
            this.path = tag('span', '/', 'device-directory-path');
            this.refresh = mediaTool('refresh', '刷新存储', () => this.load());
            this.up = mediaTool('parent', '上一级', () => this.parent());
            const source = tag('div', '', 'device-source');
            source.append(field('来源分区', this.vol), this.refresh);
            const path = tag('div', '', 'device-directory');
            path.append(this.up, this.path);
            const files = tag('div', '', 'device-browser');
            files.append(path, this.list);
            body.append(source, files, this.msg);
            if (this.upgrade) {
                this.progress = status();
                this.constraint = status();
                this.image = tag('dd', '未选择文件');
                this.meta = tag('dd', '未选择文件');
                const selections = tag('dl', '', 'device-choices');
                selections.append(tag('dt', '镜像'), this.image, tag('dt', '校验清单'), this.meta);
                const actions = tag('div', '', 'device-actions');
                this.submit = button('升级恢复系统', () => this.startUpgrade(), 'btn-boot-save');
                actions.append(this.submit);
                body.append(selections, actions, this.constraint, this.progress);
                root.addEventListener('toggle', () => { if (root.open) this.ensureLoaded(); });
            }
            this.volumes = [];
            this.dir = '.';
            this.seq = 0;
            this.selection = 0;
            this.emptyList('请选择来源分区');
            this.validate();
        }

        ensureLoaded() {
            if (!this.loaded && !this.loadingVolumes) this.load();
        }

        emptyList(text) {
            this.list.replaceChildren(tag('p', text, 'device-file-empty'));
        }

        showDirectory(dir) {
            this.dir = dir;
            this.path.textContent = dir === '.' ? '/' : '/' + dir;
            this.path.title = this.path.textContent;
        }

        async load() {
            const seq = ++this.seq;
            ++this.selection;
            this.loadingVolumes = true;
            this.volume = null;
            this.volumes = [];
            this.upgradeAllowed = false;
            if (this.upgrade) message(this.constraint, '');
            message(this.msg, '');
            this.setSelected();
            this.vol.replaceChildren(new Option('正在读取…', ''));
            this.emptyList('正在读取存储设备…');
            this.showDirectory('.');
            this.validate();
            try {
                const volumes = await api('media');
                if (seq !== this.seq) return;
                this.loaded = true;
                this.volumes = volumes;
                this.vol.replaceChildren(new Option(volumes.length ? '选择分区' : '没有可读的分区', ''));
                for (const v of volumes) this.vol.add(new Option('/dev/' + v.name + ' · ' + v.size, v.id));
                this.emptyList(volumes.length ? '请选择来源分区' : '未发现可读的分区');
            } catch (e) {
                if (seq !== this.seq) return;
                this.vol.replaceChildren(new Option('读取失败', ''));
                this.emptyList('读取失败');
                message(this.msg, e.message, true);
            } finally {
                if (seq === this.seq) {
                    this.loadingVolumes = false;
                    this.validate();
                }
            }
        }

        async selectVolume() {
            const selection = ++this.selection;
            this.volume = this.volumes.find(v => v.id === this.vol.value);
            this.upgradeAllowed = false;
            if (this.upgrade) message(this.constraint, '');
            this.setSelected();
            if (!this.volume) {
                ++this.seq;
                this.showDirectory('.');
                this.emptyList('请选择来源分区');
                this.validate();
                return;
            }
            const ref = this.volume;
            this.browse('.');
            if (!this.upgrade) return;
            try {
                const q = new URLSearchParams({id:ref.id, name:ref.name, kind:'upgrade'});
                await api('media/targets?' + q);
                if (this.selection !== selection) return;
                this.upgradeAllowed = true;
            } catch (e) {
                if (this.selection !== selection) return;
                message(this.constraint, e.message, true);
            }
            this.validate();
        }

        async browse(dir) {
            if (!this.volume) return;
            this.showDirectory(dir);
            const seq = ++this.seq;
            const q = new URLSearchParams({id:this.volume.id, name:this.volume.name, dir});
            this.emptyList('正在读取目录…');
            this.validate();
            try {
                const files = await api('media/files?' + q);
                if (seq !== this.seq) return;
                this.list.replaceChildren();
                message(this.msg, '');
                const upgrade = this.upgrade;
                for (const f of files) {
                    const img = /\.img$/i.test(f.name), meta = /\.json$/i.test(f.name);
                    if (!f.dir && (upgrade ? !(img || meta) : meta)) continue;
                    const path = dir === '.' ? f.name : dir + '/' + f.name;
                    const b = button('', () => {
                        if (f.dir) this.browse(path);
                        else if (meta) this.setSelected(this.imagePath, path);
                        else {
                            const expected = f.name.replace(/\.img$/i,'.json');
                            const companion = upgrade && files.find(y => !y.dir && y.name === expected);
                            this.setSelected(path, companion ? (dir === '.' ? '' : dir+'/')+companion.name : this.metaPath);
                        }
                    }, 'device-file');
                    b.append(mediaIcon(f.dir ? 'folder' : 'file'), tag('span', f.name),
                        mediaIcon(f.dir ? 'chevron' : 'check'));
                    if (!f.dir) b.dataset.file = path;
                    this.list.append(b);
                }
                if (!this.list.children.length) this.emptyList('此目录没有可选文件');
                this.highlight();
                this.validate();
            } catch (e) {
                if (seq !== this.seq) return;
                this.emptyList('读取目录失败');
                message(this.msg, e.message, true);
            }
        }

        parent() {
            if (this.dir !== '.') this.browse(this.dir.split('/').slice(0,-1).join('/') || '.');
        }

        setSelected(image = '', meta = '') {
            this.imagePath = image;
            this.metaPath = meta;
            if (this.upgrade) {
                this.image.textContent = image ? '/' + image : '未选择文件';
                this.meta.textContent = meta ? '/' + meta : '未选择文件';
            }
            this.highlight();
            this.validate();
        }

        highlight() {
            for (const row of this.list.querySelectorAll('[data-file]')) {
                row.setAttribute('aria-pressed', String(row.dataset.file === this.imagePath || row.dataset.file === this.metaPath));
            }
        }

        selectedImage() {
            if (!this.volume || !this.imagePath) return null;
            const {name, id} = this.volume;
            return {volume:{name, id}, image:this.imagePath};
        }

        validate() {
            const busy = !!mediaActive || !!this.submitting;
            this.refresh.disabled = busy || !!this.loadingVolumes;
            this.vol.disabled = busy || !this.volumes.length;
            this.up.disabled = busy || this.dir === '.';
            for (const row of this.list.querySelectorAll('button')) row.disabled = busy;
            if (this.upgrade) this.submit.disabled = busy || !this.selectedImage() || !this.metaPath || !this.upgradeAllowed;
            this.onChange(busy ? null : this.selectedImage());
        }

        async startUpgrade() {
            if (this.submit.disabled) return;
            if (!confirm('从设备存储更新引导和恢复系统？请保持设备供电。')) return;
            this.submitting = true;
            this.validate();
            message(this.msg, '');
            try {
                acceptMediaJob(await api('media/upgrade', {...this.selectedImage(), manifest:this.metaPath}));
            } catch (e) {
                message(this.msg, e.message, true);
            } finally {
                this.submitting = false;
                this.validate();
            }
        }
    }

    class FlashForm {
        constructor() {
            this.form = get('flash-form');
            this.sources = get('flash-sources');
            this.input = get('firmware-file');
            this.choose = get('flash-choose-file');
            this.target = get('device-select');
            this.refresh = get('flash-refresh-targets');
            this.submit = get('btn-flash');
            this.dialog = get('flash-device-dialog');
            this.use = get('flash-use-file');
            this.picker = new DeviceFiles(this.dialog, selection => { this.use.disabled = !selection; });
            this.targets = new Map();
            this.targetRequest = 0;
            this.refresh.append(mediaIcon('refresh'));
            this.sources.addEventListener('change', () => {
                this.input.value = '';
                this.picker.setSelected();
                this.setFile(null);
            });
            this.choose.addEventListener('click', () => {
                if (this.form.elements['flash-source'].value === 'upload') this.input.click();
                else {
                    this.dialog.showModal();
                    this.picker.ensureLoaded();
                }
            });
            this.input.addEventListener('change', () => {
                const file = this.input.files[0];
                if (file && !fwNameOk(file.name)) {
                    this.input.value = '';
                    this.setFile(null);
                    message(get('flash-file-status'), '不支持的文件类型：' + file.name, true);
                } else {
                    this.setFile(file ? {file, label:file.name + ' · ' + fmtBytes(file.size)} : null);
                }
            });
            get('flash-cancel-file').addEventListener('click', () => this.dialog.close());
            this.use.addEventListener('click', () => {
                const selection = this.picker.selectedImage();
                if (!selection) return;
                this.dialog.close();
                this.setFile({...selection, label:'/dev/' + selection.volume.name + ':/' + selection.image});
            });
            // A cancelled dialog must not replace the file shown on the form.
            this.dialog.addEventListener('close', () => {
                const sameVolume = this.file?.volume?.id === this.picker.volume?.id;
                this.picker.setSelected(sameVolume ? this.file?.image : '');
            });
            this.refresh.addEventListener('click', () => this.loadTargets(this.target.value));
            this.target.addEventListener('change', () => this.validate());
            this.form.addEventListener('submit', e => {
                e.preventDefault();
                this.start();
            });
            this.validate();
        }

        setFile(file) {
            const sameSource = file && this.file && file.volume?.id === this.file.volume?.id;
            const keep = sameSource ? this.target.value : '';
            this.file = file;
            get('flash-file-name').textContent = file?.label || '未选择镜像';
            message(get('flash-file-status'), '');
            this.clearFeedback();
            this.loadTargets(keep);
        }

        async loadTargets(keep = '') {
            const request = ++this.targetRequest;
            const source = this.file?.volume;
            const status = get('flash-target-status');
            this.targets.clear();
            this.target.replaceChildren(new Option(this.file ? '正在读取…' : '请先选择镜像', ''));
            message(status, '');
            this.loadingTargets = !!this.file;
            this.validate();
            if (!this.file) return;
            try {
                const devices = await api(source ? 'media/targets?' + new URLSearchParams(source) : 'devices');
                if (request !== this.targetRequest) return;
                this.target.replaceChildren(new Option(devices?.length ? '请选择写入目标' : '没有可用的写入目标', ''));
                for (const d of devices || []) {
                    const key = d.ref?.id || d.path;
                    this.targets.set(key, d);
                    this.target.add(new Option([d.type, d.path, d.size, d.model].filter(Boolean).join(' · '), key));
                }
                if (this.targets.has(keep)) this.target.value = keep;
                if (!this.targets.size && source) message(status, '镜像所在的整块盘已排除。');
            } catch (e) {
                if (request !== this.targetRequest) return;
                this.target.replaceChildren(new Option('读取失败', ''));
                message(status, e.message, true);
            } finally {
                if (request === this.targetRequest) {
                    this.loadingTargets = false;
                    this.validate();
                }
            }
        }

        validate() {
            const running = this.sending || this.uploadTask || this.mediaJob;
            const busy = running || mediaActive;
            this.sources.disabled = this.choose.disabled = !!busy;
            this.target.disabled = busy || !this.targets.size;
            this.refresh.disabled = busy || !this.file || this.loadingTargets;
            this.submit.disabled = busy || !this.file || !this.targets.has(this.target.value);
            this.submit.textContent = running ? '执行中…' : '开始刷写';
        }

        async start() {
            if (this.submit.disabled) return;
            const selection = this.file;
            const target = this.targets.get(this.target.value);
            if (!confirm('镜像：' + selection.label + '\n写入目标：' + target.path +
                '\n\n目标上的数据会被覆盖。确定开始刷写？')) return;
            this.clearFeedback();
            this.sending = true;
            this.validate();
            appendLog('开始刷写: ' + selection.label + ' → ' + target.path, 'warn');
            try {
                if (selection.file) await this.upload(selection.file, target.path);
                else {
                    showResult('正在打开设备镜像…', 'info');
                    acceptMediaJob(await api('media/flash', {volume:selection.volume, image:selection.image, target:target.ref}));
                }
            } catch (e) {
                this.finish(e.message);
            } finally {
                this.sending = false;
                this.validate();
            }
        }

        async upload(file, target) {
            const body = new FormData();
            body.append('target_device', target);
            body.append('firmware_size', String(file.size));
            body.append('firmware', file);
            showResult('正在接收固件…', 'info');
            startUploadPoll();
            try {
                const resp = await fetch('/upload', {method:'POST', body});
                const data = await resp.json().catch(() => {
                    throw new Error('未收到刷写响应（HTTP ' + resp.status + '）');
                });
                if (!resp.ok || !data.task_id) throw new Error(data.error || '未取得刷写任务');
                this.uploadTask = data.task_id;
                showResult(data.message || '正在写入镜像…', 'info');
                this.watchTask(data.task_id, t => {
                    this.uploadTask = null;
                    this.finish(t.status === 'error' ? t.error || '未知错误' : '');
                    this.validate();
                });
            } finally {
                stopUploadPoll();
            }
        }

        clearFeedback() {
            this.stream?.close();
            this.task = '';
            hideProgress();
            get('result-area').style.display = 'none';
        }

        watchTask(id, onFinish) {
            if (this.task === id) return;
            this.stream?.close();
            this.task = id;
            const stream = this.stream = new EventSource('/api/progress?id=' + encodeURIComponent(id));
            stream.onmessage = e => {
                let t;
                try { t = JSON.parse(e.data); } catch { return; }
                updateProgressUI(t);
                showProgress();
                if (t.status === 'done' || t.status === 'error') {
                    stream.close();
                    onFinish?.(t);
                }
            };
            // EventSource reconnects on temporary connection failures.
            stream.onerror = () => {
                if (stream.readyState === EventSource.CLOSED)
                    onFinish?.({status:'error', error:'进度连接中断，请确认设备上的任务状态。'});
            };
        }

        finish(error, success = '刷写完成！') {
            const result = error ? '刷写失败：' + error : success;
            showResult(result, error ? 'error' : 'success');
            appendLog(result, error ? 'error' : 'success');
        }

        observe(j) {
            if (this.mediaJob && this.mediaJob !== j.id) {
                this.mediaJob = null;
                this.finish('无法确认设备上的任务结果。');
            }
            if (j?.kind === 'flash' && !this.uploadTask && !(this.sending && this.file?.file)) {
                if (mediaActive && this.mediaJob !== j.id) {
                    this.clearFeedback();
                    this.mediaJob = j.id;
                    this.mediaStage = '';
                    if (this.dialog.open) this.dialog.close();
                }
                if (this.mediaJob && this.mediaJob === j.id) {
                    if (j.task_id) this.watchTask(j.task_id);
                    if (!mediaActive) {
                        this.mediaJob = null;
                        this.finish(j.stage === 'error' ? j.message || '未知错误' : '', j.message || '刷写完成！');
                    } else if (this.mediaStage !== j.stage) {
                        showResult(j.stage === 'writing' ? '正在写入和校验镜像…' : '正在打开设备镜像…', 'info');
                        this.mediaStage = j.stage;
                    }
                }
            }
            this.picker.validate();
            this.validate();
        }
    }

    let mediaActive = false, mediaTimer, mediaRevision = 0;
    const flash = new FlashForm();
    const upgrade = new DeviceFiles(document.querySelector('[data-media="upgrade"]'));

    class RecoverySourcePicker {
        constructor(media) {
            this.media = media;
            this.upload = get('recovery-upload-source');
            this.image = get('recovery-image');
            this.manifest = get('recovery-manifest');
            this.result = get('recovery-result');
            this.radios = [...document.querySelectorAll('input[name="recovery-source"]')];
            this.source = '';
            for (const radio of this.radios) radio.addEventListener('change', () => this.set(radio.value, true));
            this.set(this.radios.find(radio => radio.checked)?.value || 'upload', false);
        }

        set(source, clearSelection) {
            const next = source === 'device' ? 'device' : 'upload';
            const changed = this.source !== next;
            this.source = next;
            for (const radio of this.radios) radio.checked = radio.value === next;
            const usingDevice = next === 'device';
            this.upload.hidden = usingDevice;
            this.media.root.hidden = !usingDevice;
            this.media.root.open = usingDevice;
            if (usingDevice) this.media.ensureLoaded();
            if (changed && clearSelection) {
                this.image.value = '';
                this.manifest.value = '';
                this.media.setSelected();
                this.result.className = 'update-status';
                this.result.textContent = '';
            }
            this.validate();
        }

        selectDevice() {
            this.set('device', false);
        }

        validate() {
            for (const radio of this.radios) radio.disabled = mediaActive;
        }
    }

    const updateSources = new RecoverySourcePicker(upgrade);
    function showMediaJob(j) {
        mediaActive = !!j.id && !['done','error'].includes(j.stage);
        flash.observe(j);
        upgrade.validate();
        updateSources.validate();
        if (!j.id || j.kind !== 'upgrade') return;
        if (mediaActive && updateSources.source !== 'device') updateSources.selectDevice();
        const phase = {preparing:'正在打开源卷与镜像', checking:'正在校验升级镜像',
            writing:'正在直接写入并读回校验', done:'完成', error:'未完成'}[j.stage] || j.stage;
        message(upgrade.progress, j.image + '：' + phase + (j.message ? ' — ' + j.message : ''), j.stage === 'error');
    }

    function scheduleMediaPoll() {
        clearTimeout(mediaTimer);
        mediaTimer = setTimeout(pollMedia, mediaActive ? 1000 : 4500);
    }

    function acceptMediaJob(j) {
        ++mediaRevision;
        showMediaJob(j);
        scheduleMediaPoll();
    }

    async function pollMedia() {
        const revision = mediaRevision;
        try {
            const j = await api('media/job');
            if (revision === mediaRevision) showMediaJob(j);
        } catch (e) {
            if (mediaActive && upgrade.root.open) message(upgrade.progress, '暂时无法读取进度。', true);
        } finally {
            if (revision === mediaRevision) scheduleMediaPoll();
        }
    }
    pollMedia();
    window.rkSettings = {openNetwork, openManagement, drawFirewallTrial, firewallTrialActive:() => !!fwTrial};
})();
