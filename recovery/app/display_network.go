package main

import (
	"fmt"
	"net/netip"
	"reflect"
	"slices"
	"strconv"
	"strings"
)

type setupNetState struct {
	Supported, Ready, Station, Secured, Persistent bool
	Config                                         networkConfig
	Ports                                          []networkPort
	Names, Addresses                               map[string]string
	APBands                                        []string `json:"ap_bands"`
	LANActual                                      string   `json:"lan_actual"`
	Message, Warning                               string
	Trial                                          *networkTrial
}
type setupNetworkModel struct {
	base, draft     networkConfig
	loaded          bool
	loadingDefaults bool
	io              setupSettingIO
}

func (n *setupNetworkModel) changed() bool {
	return !reflect.DeepEqual(n.draft, n.base)
}

func (n *setupNetworkModel) wanChanged() bool {
	return !reflect.DeepEqual(n.draft.WAN, n.base.WAN)
}

func (n *setupNetworkModel) lanChanged() bool {
	return !reflect.DeepEqual(n.draft.LAN, n.base.LAN)
}

func (n *setupNetworkModel) wifiChanged() bool {
	return !reflect.DeepEqual(n.draft.WiFi, n.base.WiFi)
}

type setupSettingIO struct {
	reading  bool
	revision uint64
}

func (op *setupSettingIO) read(u *setupUI, path string, dst any, done func(error)) {
	if op.reading {
		return
	}
	op.reading = true
	rev := op.revision
	u.async(func() error { return u.api(path, nil, dst) }, func(err error) {
		op.reading = false
		if rev == op.revision {
			done(err)
		}
	})
}

type setupFirewallModel struct {
	live        setupFirewallSnapshot
	base, draft firewallSave
	loaded      bool
	newRule     firewallRule
}

func (f *setupFirewallModel) changed() bool {
	return f.draft.Enabled != f.base.Enabled || !slices.Equal(f.draft.Rules, f.base.Rules)
}

func cloneSetupFirewall(c firewallSave) firewallSave {
	c.Rules = slices.Clone(c.Rules)
	return c
}

func setupYes(v bool) string {
	if v {
		return "启用"
	}
	return "关闭"
}

func editSetupString(u *setupUI, label string, text *string, updated func()) setupRow {
	return setupRow{
		label:  label,
		detail: *text,
		help:   "按 Enter 打开输入框修改「" + label + "」。修改暂存为草稿，按 F10 后试用生效。",
		kind:   rowAction,
		run:    func() { u.change(label, *text, false, func(s string) { *text = strings.TrimSpace(s); updated() }) },
	}
}

type setupOption struct{ key, label string }

func (u *setupUI) choice(label string, value *string, options []setupOption, updated func()) setupRow {
	i := slices.IndexFunc(options, func(o setupOption) bool { return o.key == *value })
	desc := *value
	if i >= 0 {
		desc = options[i].label
	}
	if len(options) == 0 {
		return setupRow{label: label, detail: desc, help: "当前没有可选项。", kind: rowInfo}
	}
	return setupRow{
		label:  label,
		detail: desc,
		help:   "按 Enter 从列表中选择「" + label + "」。",
		kind:   rowAction,
		run: func() {
			u.choose(label, options, max(0, i), func(key string) { *value = key; updated() })
		},
	}
}

func setupToggle(label string, value *bool, updated func()) setupRow {
	return setupRow{
		label:  label,
		detail: setupYes(*value),
		help:   "按 Enter 或 Space 切换「" + label + "」开关状态。",
		kind:   rowToggle,
		on:     *value,
		run:    func() { *value = !*value; updated() },
	}
}

func wifiChannelOptions(band string) []setupOption {
	if band == "5" {
		chs := []int{36, 40, 44, 48, 149, 153, 157, 161, 165}
		opts := make([]setupOption, 0, len(chs))
		for _, ch := range chs {
			opts = append(opts, setupOption{strconv.Itoa(ch), fmt.Sprintf("信道 %d (5 GHz)", ch)})
		}
		return opts
	}
	opts := make([]setupOption, 0, 13)
	for ch := 1; ch <= 13; ch++ {
		opts = append(opts, setupOption{strconv.Itoa(ch), fmt.Sprintf("信道 %d (2.4 GHz)", ch)})
	}
	return opts
}

func validWiFiPassword(s string) bool {
	if s == "" {
		return true
	}
	if len(s) < 8 || len(s) > 63 {
		return false
	}
	for i := range len(s) {
		if s[i] < 32 || s[i] > 126 {
			return false
		}
	}
	return true
}

func (u *setupUI) loadNetworkPage() {
	u.showNetwork()
	u.refreshNetwork(true)
	u.loadFirewall(false)
}

func cloneSetupNetwork(c networkConfig) networkConfig {
	c.WAN.DNS = slices.Clone(c.WAN.DNS)
	c.LAN.Ports = slices.Clone(c.LAN.Ports)
	return c
}

func (u *setupUI) resetNetworkDraft() {
	u.network.draft = cloneSetupNetwork(u.network.base)
}

func (u *setupUI) loadFirewall(reportError bool) {
	var fresh setupFirewallSnapshot
	u.firewallIO.read(u, "setup/firewall", &fresh, func(err error) {
		inGroup := u.page == setupPageNetwork && u.group == "防火墙"
		if err != nil {
			if reportError && inGroup {
				u.fail(err)
			}
		} else {
			f := &u.firewall
			f.live = fresh
			if !f.changed() && u.dialog == nil {
				f.loaded, f.base, f.draft = true, fresh.Config, cloneSetupFirewall(fresh.Config)
			}
		}
		if u.page == setupPageNetwork {
			u.showNetwork()
		}
	})
}

func (u *setupUI) updateNetwork() {
	u.refreshNetwork(false)
	u.showNetwork()
}

func (u *setupUI) refreshNetwork(reportError bool) {
	var state setupNetState
	u.network.io.read(u, "network/config", &state, func(err error) {
		if err != nil {
			if reportError && u.page == setupPageNetwork {
				u.fail(err)
			}
		} else {
			u.trial = state
			if state.Trial == nil && !u.network.changed() && u.dialog == nil {
				u.network.loaded, u.network.base = true, state.Config
				u.resetNetworkDraft()
			}
		}
		if u.page == setupPageNetwork {
			u.showNetwork()
		}
	})
	if u.group == "防火墙" {
		u.loadFirewall(reportError)
	}
}

func (u *setupUI) networkDefaults() {
	u.confirm("载入默认网络设置", "将以板包默认值替换当前 WAN、LAN 与 Wi-Fi 草稿（需保存后生效）。", func() {
		var c networkConfig
		visit := u.visit
		u.network.loadingDefaults = true
		u.showNetwork()
		u.async(func() error { return u.api("setup/network_defaults", nil, &c) }, func(err error) {
			u.network.loadingDefaults = false
			if u.visit != visit {
				return
			}
			u.fail(err)
			if err == nil {
				u.network.draft = c
			}
			u.showNetwork()
		})
	})
}

func (u *setupUI) wanSummary() string {
	n := &u.trial
	c := &u.network.draft.WAN
	if !u.network.loaded {
		return "读取中…"
	}
	if c.Mode == "off" {
		return "已关闭"
	}
	mode := "DHCP"
	if c.Mode == "static" {
		mode = "静态"
	}
	addr := n.Addresses[c.Port]
	if c.Mode == "static" && c.Address != "" {
		addr = c.Address
	}
	if addr == "" {
		addr = "未获取地址"
	}
	if c.Port != "" {
		return fmt.Sprintf("%s · %s · %s", c.Port, mode, addr)
	}
	return fmt.Sprintf("%s · %s", mode, addr)
}

func (u *setupUI) lanSummary() string {
	n := &u.trial
	c := &u.network.draft.LAN
	if !u.network.loaded {
		return "读取中…"
	}
	addr := c.Address
	if addr == "" {
		addr = n.LANActual
	}
	var flags []string
	if c.DHCP {
		flags = append(flags, "DHCP")
	}
	if c.NAT {
		flags = append(flags, "NAT")
	}
	if len(flags) > 0 && addr != "" {
		return addr + " · " + strings.Join(flags, "/")
	}
	if addr != "" {
		return addr
	}
	return "未配置"
}

func (u *setupUI) wifiSummary() string {
	c := &u.network.draft.WiFi
	if !u.network.loaded {
		return "读取中…"
	}
	switch c.Mode {
	case "off", "":
		return "已关闭"
	case "ap":
		return fmt.Sprintf("热点 · %s (%sG ch%d)", c.SSID, c.Band, c.Channel)
	case "station":
		if c.SSID != "" {
			return "客户端 · " + c.SSID
		}
		return "无线客户端"
	default:
		return c.Mode
	}
}

func (u *setupUI) firewallSummary() string {
	if !u.firewall.loaded {
		return "点击进入管理"
	}
	state := "已关闭"
	if u.firewall.draft.Enabled {
		state = "已启用"
	}
	return fmt.Sprintf("%s · %d 条规则", state, len(u.firewall.draft.Rules))
}

func (u *setupUI) showNetwork() {
	n := &u.trial
	c := &u.network.draft
	var rows []setupRow
	hint := ""
	if u.network.loadingDefaults {
		u.define("正在读取默认配置…")
		return
	}
	if n.Trial != nil {
		u.define("已有网络配置正在试用，请等待生效或回退。", setupRow{
			label:  "自动回退倒计时",
			detail: fmt.Sprintf("%d 秒", trialSeconds(n.Trial.Deadline)),
			help:   "当前正在执行网络配置试用，结束后自动恢复可编辑状态。",
			kind:   rowInfo,
		})
		return
	}
	if u.group == "" {
		items := []struct {
			name, value, help string
			modified          bool
		}{
			{"WAN", u.wanSummary(), "配置外网接入接口、DHCP / 静态 IPv4、网关与 DNS 服务器。", u.network.wanChanged()},
			{"LAN", u.lanSummary(), "配置本地管理网桥地址、有线 LAN 端口、DHCP 地址池及 NAT 共享。", u.network.lanChanged()},
			{"Wi-Fi", u.wifiSummary(), "配置恢复热点（2.4G / 5G）或无线客户端模式、SSID 与加密密码。", u.network.wifiChanged()},
			{"防火墙", u.firewallSummary(), "启用/关闭防火墙，管理入站、转发与端口映射 (NAT) 规则。", u.firewall.changed()},
		}
		for _, part := range items {
			name := part.name
			rows = append(rows, setupRow{
				label:    name,
				detail:   part.value,
				help:     part.help,
				kind:     rowSubmenu,
				modified: part.modified,
				run: func() {
					u.group = name
					u.selected = 0
					u.scrolled = 0
					if u.group == "防火墙" {
						u.loadFirewall(true)
					}
					u.showNetwork()
				},
			})
		}
		if u.network.loaded && n.Supported && n.Ready {
			rows = append(rows, setupRow{
				label:  "载入默认网络设置",
				detail: "恢复板包初始草稿",
				help:   "将 WAN、LAN 和 Wi-Fi 草稿重置为当前主板的板包默认配置，按 F10 后生效。",
				kind:   rowDanger,
				run:    u.networkDefaults,
			})
		}
		hint = "修改网络与防火墙参数后将暂存为草稿，按 F10 进入试用确认流程。"
		u.define(hint, rows...)
		return
	}
	if u.group == "防火墙" || u.group == "fw-add" {
		u.showFirewall()
		return
	}
	if !u.network.loaded || !n.Supported || !n.Ready {
		desc := n.Message
		if desc == "" {
			desc = "设备网络尚未就绪"
		}
		u.define("", setupRow{label: desc, help: "当前主板未启用可配置网络或服务仍在初始化，请稍后按 F5 刷新。", kind: rowInfo})
		return
	}
	refresh := u.showNetwork
	switch u.group {
	case "WAN":
		var ports []setupOption
		for _, p := range n.Ports {
			if p.Wireless && !n.Station {
				continue
			}
			label := p.Label
			if n.Names[p.ID] != "" {
				label += " (" + n.Names[p.ID] + ")"
			}
			ports = append(ports, setupOption{p.ID, label})
		}
		rPort := u.choice("物理网口", &c.WAN.Port, ports, refresh)
		rPort.modified = c.WAN.Port != u.network.base.WAN.Port
		rMode := u.choice("连接方式", &c.WAN.Mode, []setupOption{{"dhcp", "自动获取 DHCP"}, {"static", "静态 IPv4"}, {"off", "关闭"}}, refresh)
		rMode.modified = c.WAN.Mode != u.network.base.WAN.Mode
		rows = append(rows, rPort, rMode)
		if c.WAN.Mode == "static" {
			rAddr := editSetupString(u, "IPv4 / 前缀", &c.WAN.Address, refresh)
			rAddr.help = "填写带掩码前缀的静态 IPv4，例如 192.168.1.50/24。"
			rAddr.modified = c.WAN.Address != u.network.base.WAN.Address
			rGw := editSetupString(u, "默认网关", &c.WAN.Gateway, refresh)
			rGw.help = "填写上级路由器 IPv4 地址，例如 192.168.1.1。"
			rGw.modified = c.WAN.Gateway != u.network.base.WAN.Gateway
			rows = append(rows, rAddr, rGw)
		}
		dns := strings.Join(c.WAN.DNS, " ")
		dnsDetail := dns
		if dnsDetail == "" {
			if c.WAN.Mode == "dhcp" {
				dnsDetail = "自动获取"
			} else {
				dnsDetail = "未设置"
			}
		}
		rows = append(rows, setupRow{
			label:    "DNS 地址",
			detail:   dnsDetail,
			help:     "自定义 DNS 服务器，多个地址用空格分隔（留空则使用 DHCP 下发 DNS）。",
			kind:     rowAction,
			modified: !slices.Equal(c.WAN.DNS, u.network.base.WAN.DNS),
			run: func() {
				u.change("DNS（空格分隔）", dns, false, func(s string) { c.WAN.DNS = strings.Fields(s); refresh() })
			},
		})
		curWan := n.Addresses[n.Config.WAN.Port]
		if curWan == "" {
			curWan = "未连接"
		}
		hint = "当前生效 WAN 地址：" + curWan
	case "LAN":
		rAddr := editSetupString(u, "管理 IPv4 / 前缀", &c.LAN.Address, refresh)
		rAddr.help = "本地网桥 (br0) 管理地址，例如 192.168.88.1/24。"
		rAddr.modified = c.LAN.Address != u.network.base.LAN.Address
		rows = append(rows, rAddr)
		for _, p := range n.Ports {
			if p.Wireless {
				continue
			}
			port := p
			in := slices.Contains(c.LAN.Ports, port.ID)
			wasIn := slices.Contains(u.network.base.LAN.Ports, port.ID)
			help := "将该有线网口加入 LAN 网桥 (br0)。注意：同一网口不能同时作为 WAN 与 LAN。"
			if c.WAN.Mode != "off" && c.WAN.Port == port.ID {
				help = "提示：此网口当前已选作 WAN 口；若加入 LAN 请先在 WAN 页更改或关闭 WAN。"
			}
			rows = append(rows, setupRow{
				label:    "网桥端口 · " + port.Label,
				detail:   setupYes(in),
				help:     help,
				kind:     rowToggle,
				on:       in,
				modified: in != wasIn,
				run: func() {
					c.LAN.Ports = slices.DeleteFunc(c.LAN.Ports, func(id string) bool { return id == port.ID })
					if !in {
						c.LAN.Ports = append(c.LAN.Ports, port.ID)
					}
					refresh()
				},
			})
		}
		rDHCP := setupToggle("DHCP 服务", &c.LAN.DHCP, refresh)
		rDHCP.help = "为连接到 LAN 网桥或恢复热点的客户端自动分配 IPv4 地址。"
		rDHCP.modified = c.LAN.DHCP != u.network.base.LAN.DHCP
		rNAT := setupToggle("共享 WAN (NAT)", &c.LAN.NAT, refresh)
		rNAT.help = "允许 LAN 与 Wi-Fi 客户端通过 WAN 口访问外部网络。"
		rNAT.modified = c.LAN.NAT != u.network.base.LAN.NAT
		rows = append(rows, rDHCP, rNAT)
		if c.LAN.DHCP {
			rStart := editSetupString(u, "地址池起点", &c.LAN.Start, refresh)
			rStart.modified = c.LAN.Start != u.network.base.LAN.Start
			rEnd := editSetupString(u, "地址池终点", &c.LAN.End, refresh)
			rEnd.modified = c.LAN.End != u.network.base.LAN.End
			rows = append(rows, rStart, rEnd)
		}
		hint = "当前生效 LAN 地址：" + n.LANActual
	case "Wi-Fi":
		modes := []setupOption{{"off", "关闭"}, {"ap", "恢复热点 (AP)"}}
		if n.Station {
			modes = append(modes, setupOption{"station", "无线客户端 (Station)"})
		}
		rMode := u.choice("工作模式", &c.WiFi.Mode, modes, refresh)
		rMode.modified = c.WiFi.Mode != u.network.base.WiFi.Mode
		rows = append(rows, rMode)
		if c.WiFi.Mode != "off" {
			rSSID := editSetupString(u, "无线名称 (SSID)", &c.WiFi.SSID, refresh)
			rSSID.modified = c.WiFi.SSID != u.network.base.WiFi.SSID
			rows = append(rows, rSSID)
			if c.WiFi.Mode == "ap" {
				var options []setupOption
				for _, b := range n.APBands {
					options = append(options, setupOption{b, b + " GHz"})
				}
				rBand := u.choice("无线频段", &c.WiFi.Band, options, func() {
					c.WiFi.Channel = 6
					if c.WiFi.Band == "5" {
						c.WiFi.Channel = 36
					}
					refresh()
				})
				rBand.modified = c.WiFi.Band != u.network.base.WiFi.Band
				chStr := strconv.Itoa(c.WiFi.Channel)
				rCh := u.choice("无线信道", &chStr, wifiChannelOptions(c.WiFi.Band), func() {
					if v, err := strconv.Atoi(chStr); err == nil && v > 0 {
						c.WiFi.Channel = v
					}
					refresh()
				})
				rCh.help = "从当前频段支持的合规信道中选择，避免无效信道导致热点启动失败。"
				rCh.modified = c.WiFi.Channel != u.network.base.WiFi.Channel
				rows = append(rows, rBand, rCh)
			} else {
				hint = "提示：无线客户端模式需同时在 WAN 页将物理网口选为 Wi-Fi。"
			}
			passwordLabel := "开放网络（无密码）"
			if n.Secured {
				passwordLabel = "已加密（保持现有密码）"
			}
			if c.WiFi.Password != nil {
				passwordLabel = "保存后设为开放网络"
				if *c.WiFi.Password != "" {
					passwordLabel = "已暂存新 WPA2 密码"
				}
			}
			rows = append(rows, setupRow{
				label:    "无线密码",
				detail:   passwordLabel,
				help:     "按 Enter 输入 8–63 位 ASCII 字符设置 WPA2 密码；留空直接确认则设为开放网络。",
				kind:     rowAction,
				modified: c.WiFi.Password != nil,
				run: func() {
					u.change("新无线密码（留空设为开放网络）", "", true, func(s string) {
						if !validWiFiPassword(s) {
							u.message = "Wi-Fi 密码须为 8–63 位可见 ASCII 字符，或留空设为开放网络"
							return
						}
						u.message = ""
						c.WiFi.Password = &s
						refresh()
					})
				},
			})
		}
	}
	u.define(hint, rows...)
}

func formatFirewallRuleSummary(r firewallRule) string {
	var parts []string
	if r.Protocol != "" {
		parts = append(parts, strings.ToUpper(r.Protocol))
	}
	if r.SrcIP != "" {
		parts = append(parts, "源 "+r.SrcIP)
	}
	if r.DstIP != "" {
		parts = append(parts, "目标 "+r.DstIP)
	}
	if r.DstPort != "" {
		parts = append(parts, "端口 "+r.DstPort)
	}
	if r.NatTarget != "" {
		parts = append(parts, "→ "+r.NatTarget)
	}
	if len(parts) == 0 {
		return "全部流量"
	}
	return strings.Join(parts, " · ")
}

func (u *setupUI) showFirewall() {
	f := &u.firewall
	if !f.loaded {
		u.define("正在读取防火墙设置…")
		return
	}
	if u.group == "fw-add" {
		u.showFirewallRule()
		return
	}
	if t := f.live.Trial; t != nil {
		u.define("已有防火墙配置正在试用。", setupRow{
			label:  "自动回退倒计时",
			detail: fmt.Sprintf("%d 秒", trialSeconds(t.Deadline)),
			kind:   rowInfo,
		})
		return
	}
	rEnable := setupToggle("启用防火墙", &f.draft.Enabled, u.showFirewall)
	rEnable.modified = f.draft.Enabled != f.base.Enabled
	rows := []setupRow{
		rEnable,
		{
			label:  "添加防火墙规则",
			detail: fmt.Sprintf("当前 %d / 48 条", len(f.draft.Rules)),
			help:   "按 Enter 新建一条入站、转发或端口转发 (NAT) 规则。",
			kind:   rowSubmenu,
			run: func() {
				u.group = "fw-add"
				u.selected = 0
				u.scrolled = 0
				if f.newRule.Chain == "" {
					f.newRule = firewallRule{Chain: "input", Action: "ACCEPT", Protocol: "all"}
				}
				u.showFirewallRule()
			},
		},
	}
	for i, r := range f.draft.Rules {
		idx, rule := i, r
		summary := formatFirewallRuleSummary(rule)
		rows = append(rows, setupRow{
			label:  strings.ToUpper(rule.Chain) + " · " + rule.Action,
			detail: summary,
			help:   "规则详情：" + strings.ToUpper(rule.Chain) + " " + rule.Action + " (" + summary + ")。按 Enter 删除此规则。",
			kind:   rowDanger,
			run: func() {
				u.confirm("删除防火墙规则", strings.ToUpper(rule.Chain)+" · "+rule.Action+" ("+summary+")", func() {
					f.draft.Rules = slices.Delete(f.draft.Rules, idx, idx+1)
					u.showFirewall()
				})
			},
		})
	}
	u.define("规则更改暂存为草稿，按 F10 进入试用确认流程；按 ← 或 Esc 返回网络主页。", rows...)
}

func (u *setupUI) showFirewallRule() {
	r := &u.firewall.newRule
	refresh := u.showFirewallRule
	chains := []setupOption{{"input", "入站 (INPUT)"}, {"forward", "转发 (FORWARD)"}, {"nat", "地址转换 (NAT)"}}
	actions := []setupOption{{"ACCEPT", "允许 (ACCEPT)"}, {"DROP", "丢弃 (DROP)"}, {"REJECT", "拒绝 (REJECT)"}}
	if r.Chain == "nat" {
		actions = []setupOption{{"dnat", "端口转发 (DNAT)"}, {"masquerade", "IP 伪装 (MASQUERADE)"}}
	}
	rows := []setupRow{
		u.choice("规则类型", &r.Chain, chains, func() {
			r.Action, r.Protocol, r.SrcIP, r.DstIP, r.DstPort, r.NatTarget = "ACCEPT", "all", "", "", "", ""
			if r.Chain == "nat" {
				r.Action, r.Protocol = "dnat", "tcp"
			}
			refresh()
		}),
		u.choice("执行动作", &r.Action, actions, func() {
			if r.Action == "masquerade" {
				r.Protocol, r.DstPort, r.NatTarget = "all", "", ""
			}
			refresh()
		}),
	}
	if r.Action != "masquerade" {
		protos := []setupOption{{"tcp", "TCP"}, {"udp", "UDP"}}
		if r.Chain != "nat" {
			protos = append(protos, setupOption{"all", "全部"}, setupOption{"icmp", "ICMP"})
		}
		rows = append(rows, u.choice("匹配协议", &r.Protocol, protos, func() {
			if r.Protocol != "tcp" && r.Protocol != "udp" {
				r.DstPort = ""
			}
			refresh()
		}))
		if r.Protocol == "tcp" || r.Protocol == "udp" {
			rows = append(rows, editSetupString(u, "目标端口", &r.DstPort, refresh))
		}
	}
	rows = append(rows, editSetupString(u, "来源 IPv4 / CIDR", &r.SrcIP, refresh), editSetupString(u, "目标 IPv4 / CIDR", &r.DstIP, refresh))
	if r.Action == "dnat" {
		rows = append(rows, editSetupString(u, "转发至 IPv4:端口", &r.NatTarget, refresh))
	}
	rows = append(rows, setupRow{
		label:  "确认添加此规则",
		detail: formatFirewallRuleSummary(*r),
		help:   "校验规则参数合法性后加入防火墙草稿列表。",
		kind:   rowAction,
		run: func() {
			if _, _, err := ruleArgs(*r); err != nil {
				u.fail(err)
				return
			}
			f := &u.firewall
			if len(f.draft.Rules) >= 48 {
				u.message = "最多可保存 48 条防火墙规则"
				return
			}
			f.draft.Rules = append(f.draft.Rules, *r)
			f.newRule = firewallRule{}
			u.group, u.message = "防火墙", ""
			u.selected = len(f.draft.Rules) + 1
			u.showFirewall()
		},
	})
	u.define("填写完条件后，选择底部「确认添加此规则」；按 Esc 取消并返回。", rows...)
}

func setupAddress(address string) string {
	if p, err := netip.ParsePrefix(address); err == nil {
		return p.Addr().String()
	}
	return address
}
