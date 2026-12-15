package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	setupPageMain = iota
	setupPageBoot
	setupPageNetwork
	setupPageManagement
	setupPageFlash
	setupPageUpdate
	setupPageTerminal
	setupPageExit
)

var setupPages = [...]string{"系统概览", "引导顺序", "网络配置", "管理设置", "安装系统", "更新RKdev", "本地终端", "保存退出"}

type setupRowKind uint8

const (
	rowInfo setupRowKind = iota
	rowAction
	rowSubmenu
	rowToggle
	rowDanger
)

type setupRow struct {
	label, detail, help string
	kind                setupRowKind
	on                  bool
	modified            bool
	run                 func()
}

type setupDialog struct {
	title, body string
	input       bool
	secret      bool
	value       string
	cursor      int
	options     []setupOption
	selected    int
	finish      func(string)
}

type setupProfile struct {
	Board        string
	Profile      string
	Device       string
	OnlineUpdate bool `json:"online_update"`
	Writable     bool
	Message      string
}

type setupOverview struct {
	profile setupProfile
	cpu     CpuInfo
	network NetworkInfo
	emmc    struct{ Devices []EmmcHealth }
	emmcErr error
	lan     string
}

type setupUI struct {
	ctx                      context.Context
	completed                chan func()
	client                   *http.Client
	tty                      *setupTTY
	page, selected, scrolled int
	group                    string
	hint, message            string
	rows                     []setupRow
	dialog                   *setupDialog
	dirty                    bool
	forceRedraw              bool
	visit                    uint64
	lastOverview             time.Time
	overviewPending          bool
	overview                 setupOverview
	boot                     setupBootState
	bootIO                   setupSettingIO
	media                    setupMediaState
	mediaListIO              setupSettingIO
	mediaJobIO               setupSettingIO
	mediaRevision            uint64
	mediaStarting            bool
	onlineUpdate             setupOnlineUpdateState
	trial                    setupNetState
	network                  setupNetworkModel
	firewall                 setupFirewallModel
	firewallIO               setupSettingIO
	management               setupManagementModel
	profile                  setupProfile
	save                     *setupSave
	rebooting                bool
}

func newSetupUI(ctx context.Context, tty *setupTTY) *setupUI {
	return &setupUI{ctx: ctx, tty: tty, completed: make(chan func()), client: &http.Client{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "unix", setupSocket)
			},
			DisableCompression: true, MaxIdleConns: 2, IdleConnTimeout: 10 * time.Second,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

func (u *setupUI) api(path string, req, dst any) error {
	return u.call(u.ctx, path, req, dst)
}

func (u *setupUI) call(ctx context.Context, path string, req, dst any) error {
	url := "http://localhost/api/" + path
	method := http.MethodGet
	var data []byte
	budget := 3500 * time.Millisecond
	if path == "update_check" {
		budget = 35 * time.Second
	}
	if req != nil {
		var err error
		data, err = json.Marshal(req)
		if err != nil {
			return err
		}
		method = http.MethodPost
		budget = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, method, url, bytes.NewReader(data))
	if err != nil {
		return err
	}
	if req != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	r, err := u.client.Do(request)
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return fmt.Errorf("恢复服务请求超时")
		}
		return fmt.Errorf("恢复服务暂未就绪")
	}
	defer r.Body.Close()
	if r.StatusCode < 200 || r.StatusCode >= 300 {
		var status struct{ Error string }
		_ = json.NewDecoder(r.Body).Decode(&status)
		if status.Error == "" {
			status.Error = r.Status
		}
		return errors.New(status.Error)
	}
	if dst == nil {
		return nil
	}
	return json.NewDecoder(r.Body).Decode(dst)
}

// Work reads into private snapshots; only the display loop changes the UI.
func (u *setupUI) async(work func() error, done func(error)) {
	go func() {
		err := work()
		select {
		case u.completed <- func() { done(err) }:
		case <-u.ctx.Done():
		}
	}()
}

func runSetup() error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	frame, err := waitFramebuffer(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return err
	}
	defer frame.close()
	paint, err := newSetupPainter()
	if err != nil {
		return err
	}
	u := newSetupUI(ctx, nil)
	defer u.client.CloseIdleConnections()
	overview, err := u.awaitOverview()
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return err
	}
	tty, err := openSetupTTY()
	if err != nil {
		return err
	}
	defer tty.file.Close()
	defer tty.text()
	u.tty = tty
	u.lastOverview = time.Now()
	u.showOverview(overview)
	poll := time.NewTicker(35 * time.Millisecond)
	defer poll.Stop()
	update := time.NewTicker(time.Second)
	defer update.Stop()
	var input []byte
	var since time.Time
	for {
		if u.dirty && tty.active() {
			if err := frame.refresh(); err != nil {
				return err
			}
			if u.forceRedraw {
				frame.invalidate()
				u.forceRedraw = false
			}
			u.paint(paint)
			if err := frame.paint(paint.image, paint.logo, paint.logoRect, paint.logoDimmed); err != nil {
				return err
			}
			u.dirty = false
		}
		select {
		case <-ctx.Done():
			return nil
		case <-update.C:
			if u.update() {
				u.dirty = true
			}
		case done := <-u.completed:
			done()
			u.dirty = true
		case <-poll.C:
			var buf [256]byte
			n, _ := syscall.Read(int(tty.file.Fd()), buf[:])
			if n > 0 {
				input = append(input, buf[:n]...)
				since = time.Now()
			}
			for len(input) > 0 {
				k, consumed := setupKey(input, time.Since(since) >= 65*time.Millisecond)
				if consumed == 0 {
					break
				}
				input = input[consumed:]
				u.key(k)
				u.dirty = true
			}
		}
	}
}

func waitFramebuffer(ctx context.Context) (*framebuffer, error) {
	retry := time.NewTicker(600 * time.Millisecond)
	defer retry.Stop()
	for {
		frame, err := openFramebuffer()
		if err == nil || !(errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENODEV)) {
			return frame, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-retry.C:
		}
	}
}

func setupKey(b []byte, elapsed bool) (string, int) {
	if b[0] == 27 {
		if len(b) == 1 {
			if !elapsed {
				return "", 0
			}
			return "Escape", 1
		}
		if b[1] != '[' && b[1] != 'O' {
			return "Escape", 1
		}
		for i := 2; i < min(len(b), 16); i++ {
			x := b[i]
			if b[1] == '[' && i == 2 && x == '[' {
				continue
			} // Linux-console F1-F5
			if x >= 0x40 && x <= 0x7e {
				key := map[string]string{
					"[A": "Up", "[B": "Down", "[C": "Right", "[D": "Left", "OA": "Up", "OB": "Down", "OC": "Right", "OD": "Left",
					"[Z": "ShiftTab",
					"[[A": "F1", "[[E": "F5", "[15~": "F5", "[5~": "PageUp", "[6~": "PageDown",
					"[H": "Home", "[1~": "Home", "[7~": "Home", "[F": "End", "[4~": "End", "[8~": "End",
					"[21~": "F10", "[3~": "Delete", "OM": "Enter", "Ok": "+", "Om": "-",
				}[string(b[1:i+1])]
				return key, i + 1
			}
		}
		if elapsed || len(b) >= 16 {
			return "", min(len(b), 16)
		}
		return "", 0
	}
	switch b[0] {
	case '\r', '\n':
		return "Enter", 1
	case 8, 127:
		return "Backspace", 1
	case '\t':
		return "Tab", 1
	case 21:
		return "Clear", 1
	case 3:
		return "Escape", 1
	}
	if !utf8.FullRune(b) && !elapsed {
		return "", 0
	}
	r, n := utf8.DecodeRune(b)
	if unicode.IsPrint(r) && r != utf8.RuneError {
		return string(r), n
	}
	return "", n
}

func (u *setupUI) inSubpage() bool {
	if u.group != "" {
		return true
	}
	return u.mediaPage() && u.media.source.ID != ""
}

func (u *setupUI) key(key string) {
	if u.dialog != nil {
		u.dialogKey(key)
		return
	}
	if u.rebooting {
		return
	}
	if u.save != nil {
		switch key {
		case "Up", "Down", "Home", "End":
			u.moveSelection(key)
		case "Enter", " ":
			u.runSelection()
		case "Escape":
			u.finishSetupTrial(false)
		}
		return
	}
	switch key {
	case "Left":
		if u.inSubpage() {
			u.back()
		} else {
			u.enter((u.page + len(setupPages) - 1) % len(setupPages))
		}
	case "ShiftTab":
		u.enter((u.page + len(setupPages) - 1) % len(setupPages))
	case "Right":
		if u.inSubpage() {
			if u.selected < len(u.rows) && u.rows[u.selected].kind == rowSubmenu {
				u.runSelection()
			}
		} else {
			u.enter((u.page + 1) % len(setupPages))
		}
	case "Tab":
		u.enter((u.page + 1) % len(setupPages))
	case "Backspace":
		if u.inSubpage() {
			u.back()
		}
	case "Up", "Down", "PageUp", "PageDown", "Home", "End":
		u.moveSelection(key)
	case "Enter":
		u.runSelection()
	case " ":
		if u.page == setupPageBoot && u.group == "" {
			u.toggleBootItem()
		} else {
			u.runSelection()
		}
	case "F5":
		u.refresh()
	case "F10":
		u.savePrompt(true)
	case "+", "=", "-":
		if u.page == setupPageBoot && u.group == "" {
			delta := -1
			if key == "-" {
				delta = 1
			}
			u.moveBoot(delta)
		}
	case "Escape":
		u.back()
	}
}

func (u *setupUI) runSelection() {
	if u.selected < len(u.rows) && u.rows[u.selected].run != nil {
		u.rows[u.selected].run()
	}
}

func (u *setupUI) moveSelection(key string) {
	offset := map[string]int{"Up": -1, "Down": 1, "PageUp": -10, "PageDown": 10, "Home": -len(u.rows), "End": len(u.rows)}[key]
	u.selected = min(max(0, u.selected+offset), max(0, len(u.rows)-1))
}

func (u *setupUI) dialogKey(key string) {
	d := u.dialog
	switch key {
	case "Escape":
		u.dialog = nil
		return
	case "Enter":
		u.dialog = nil
		if len(d.options) > 0 {
			d.value = d.options[d.selected].key
		}
		d.finish(d.value)
		return
	}
	if len(d.options) > 0 {
		switch key {
		case "Up":
			d.selected = max(0, d.selected-1)
		case "Down":
			d.selected = min(len(d.options)-1, d.selected+1)
		case "PageUp":
			d.selected = max(0, d.selected-8)
		case "PageDown":
			d.selected = min(len(d.options)-1, d.selected+8)
		case "Home":
			d.selected = 0
		case "End":
			d.selected = len(d.options) - 1
		}
		return
	}
	if !d.input {
		return
	}
	switch key {
	case "Home":
		d.cursor = 0
	case "End":
		d.cursor = len(d.value)
	case "Clear":
		d.value, d.cursor = "", 0
	case "Left", "Backspace":
		_, n := utf8.DecodeLastRuneInString(d.value[:d.cursor])
		d.cursor -= n
		if key == "Backspace" {
			d.value = d.value[:d.cursor] + d.value[d.cursor+n:]
		}
	case "Right", "Delete":
		_, n := utf8.DecodeRuneInString(d.value[d.cursor:])
		if key == "Right" {
			d.cursor += n
		} else {
			d.value = d.value[:d.cursor] + d.value[d.cursor+n:]
		}
	default:
		if utf8.RuneCountInString(key) == 1 && len(d.value)+len(key) <= 8192 {
			d.value = d.value[:d.cursor] + key + d.value[d.cursor:]
			d.cursor += len(key)
		}
	}
}

func (u *setupUI) enter(page int) {
	u.visit++
	u.page, u.group, u.selected, u.scrolled = page, "", 0, 0
	u.define("正在读取…")
	u.message = ""
	u.refresh()
}

func (u *setupUI) define(hint string, rows ...setupRow) {
	u.hint, u.rows = hint, rows
	u.selected = min(u.selected, max(0, len(rows)-1))
	u.dirty = true
}

func (u *setupUI) back() {
	if !u.inSubpage() {
		if u.page == setupPageExit {
			u.enter(setupPageMain)
		} else {
			u.exitPage()
		}
		return
	}
	switch u.page {
	case setupPageBoot:
		u.group = ""
		u.selected, u.scrolled = len(u.boot.base.Available), 0
		u.showBoot()
	case setupPageFlash, setupPageUpdate:
		if u.media.source.ID == "" {
			u.exitPage()
		} else {
			u.mediaBack()
		}
	case setupPageNetwork:
		if u.group == "fw-add" {
			u.group = "防火墙"
			u.selected = 1
		} else {
			u.selected = map[string]int{"WAN": 0, "LAN": 1, "Wi-Fi": 2, "防火墙": 3}[u.group]
			u.group = ""
		}
		u.scrolled = 0
		u.showNetwork()
	}
}

func (u *setupUI) refresh() {
	u.message = ""
	switch u.page {
	case setupPageMain:
		u.loadOverview()
	case setupPageBoot:
		u.loadBoot()
	case setupPageFlash, setupPageUpdate:
		u.loadMediaPage()
	case setupPageNetwork:
		u.loadNetworkPage()
	case setupPageManagement:
		u.loadManagement()
	case setupPageTerminal:
		u.showTerminal()
	case setupPageExit:
		u.showExit()
	}
}

func (u *setupUI) showTerminal() {
	hint := "退出 shell（exit / Ctrl+D）后自动回到本界面。"
	rows := []setupRow{
		{
			label:  "进入本地终端",
			detail: "/dev/tty1",
			help:   "按 Enter 暂时切出图形界面并启动控制台登录。未保存的配置草稿将在返回后保留。",
			kind:   rowAction,
			run:    u.terminal,
		},
		{
			label:  "串口调试提示",
			detail: "UART2 · 1500000 8N1",
			help:   "也可通过串口或网页端「终端」与 SSH 进行命令行维护。",
			kind:   rowInfo,
		},
	}
	if len(u.changes()) > 0 {
		rows = append(rows, setupRow{
			label:  "未保存提醒",
			detail: strings.Join(u.changes(), " · "),
			help:   "当前有尚未保存的更改；若在终端中执行重启会丢失草稿，建议先按 F10 保存。",
			kind:   rowInfo,
		})
	}
	u.define(hint, rows...)
}

func (u *setupUI) update() bool {
	if u.save != nil {
		u.updateSave()
		return true
	}
	switch u.page {
	case setupPageMain:
		if time.Since(u.lastOverview) >= 5*time.Second {
			u.loadOverview()
		}
		return false
	case setupPageFlash, setupPageUpdate:
		u.updateMedia()
		if u.page == setupPageUpdate {
			u.updateOnlineProgress()
		}
		_, _, active := u.activeProgress()
		return active
	case setupPageNetwork:
		u.updateNetwork()
		return u.trial.Trial != nil || u.firewall.live.Trial != nil
	}
	return false
}

func (u *setupUI) change(label, old string, secret bool, fn func(string)) {
	u.dialog = &setupDialog{title: label, value: old, cursor: len(old), input: true, secret: secret, finish: fn}
}
func (u *setupUI) choose(label string, options []setupOption, selected int, fn func(string)) {
	u.dialog = &setupDialog{title: label, options: options, selected: selected, finish: fn}
}
func (u *setupUI) confirm(label, body string, fn func()) {
	u.dialog = &setupDialog{title: label, body: body, finish: func(string) { fn() }}
}
func (u *setupUI) fail(err error) {
	if err != nil {
		u.message = err.Error()
	}
}
func (u *setupUI) terminal() {
	if u.tty == nil {
		return
	}
	u.tty.text()
	fmt.Fprint(os.Stdout, "\x1b[2J\x1b[H")
	cmd := exec.Command("/bin/login")
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	_ = cmd.Run()
	u.fail(u.tty.graphics())
	u.forceRedraw = true
}

func (u *setupUI) readOverview(ctx context.Context, v *setupOverview) error {
	for _, req := range []struct {
		path string
		dst  any
	}{{"profile", &v.profile}, {"cpu", &v.cpu}, {"network", &v.network}} {
		if err := u.call(ctx, req.path, nil, req.dst); err != nil {
			return err
		}
	}
	v.emmcErr = u.call(ctx, "emmc", nil, &v.emmc)
	if carrier, _ := os.ReadFile("/sys/class/net/br0/carrier"); strings.TrimSpace(string(carrier)) == "1" {
		v.lan = setupAddress(runtimeIPv4("br0"))
	}
	return nil
}

func (u *setupUI) awaitOverview() (setupOverview, error) {
	ctx := u.ctx
	retry := time.NewTicker(250 * time.Millisecond)
	defer retry.Stop()
	for {
		var v setupOverview
		if err := u.readOverview(ctx, &v); err == nil && ctx.Err() == nil {
			return v, nil
		}
		select {
		case <-ctx.Done():
			return setupOverview{}, ctx.Err()
		case <-retry.C:
		}
	}
}

func (u *setupUI) loadOverview() {
	if u.overviewPending {
		return
	}
	u.overviewPending = true
	u.lastOverview = time.Now()
	var v setupOverview
	u.async(func() error { return u.readOverview(u.ctx, &v) }, func(err error) {
		u.overviewPending = false
		if u.page != setupPageMain {
			return
		}
		if err != nil {
			u.fail(err)
			return
		}
		u.message = ""
		u.showOverview(v)
	})
}

func (u *setupUI) showOverview(v setupOverview) {
	u.overview = v
	u.profile = v.profile
	cpu := v.cpu
	board := u.profile.Board
	if board == "" {
		board = "RKdev"
	}
	rows := []setupRow{
		{label: "本机", detail: board + "  ·  " + strings.ToUpper(u.profile.Profile), help: "当前主板型号与启动介质模式。可通过左右方向键切换顶部菜单。", kind: rowInfo},
		{label: "处理器", detail: fmt.Sprintf("%s  /  %d 核", cpu.Model, cpu.Cores), help: "处理器架构与逻辑核心数，每 5 秒自动刷新运行状态。", kind: rowInfo},
		{label: "处理器温度", detail: cpu.Temp, help: "SoC 当前核心温度。", kind: rowInfo},
		{label: "运行内存", detail: formatBytes(cpu.MemTotal) + " · 可用 " + formatBytes(cpu.MemFree), help: "板载内存总量与当前可用容量。", kind: rowInfo},
	}
	if v.emmcErr != nil {
		rows = append(rows, setupRow{label: "eMMC 容量", detail: "暂不可用", help: "未能读取板载 eMMC 信息。", kind: rowInfo})
	} else if len(v.emmc.Devices) == 0 {
		rows = append(rows, setupRow{label: "eMMC 容量", detail: "未检测到 eMMC", help: "当前未检测到 eMMC 块设备。", kind: rowInfo})
	}
	for _, disk := range v.emmc.Devices {
		detail := "容量未知"
		if disk.Capacity > 0 {
			detail = fmt.Sprintf("%.2f GiB", float64(disk.Capacity)/(1<<30))
		}
		rows = append(rows, setupRow{label: "eMMC 容量", detail: detail + " · " + disk.Device, help: "板载 eMMC 物理容量及块设备节点。", kind: rowInfo})
	}
	verDetail := "v" + buildTime + "  ·  Linux " + cpu.Kernel
	if cpu.Uptime != "" {
		verDetail += "  ·  " + cpu.Uptime
	}
	rows = append(rows, setupRow{label: "恢复系统", detail: verDetail, help: "当前运行的 RKdev 恢复系统版本与内核版本。", kind: rowInfo})
	if v.lan != "" {
		rows = append(rows, setupRow{label: "LAN / Wi-Fi", detail: "https://" + v.lan + "/", help: "连接板载恢复热点或 LAN 口后，在浏览器访问此地址打开网页管理端。", kind: rowInfo})
	}
	for _, n := range v.network.Interfaces {
		if n.Ip != "" && n.Ip != "-" && n.Name != "lo" && n.Name != "br0" {
			addr, err := netip.ParseAddr(n.Ip)
			if err == nil && addr.IsLinkLocalUnicast() {
				continue
			}
			detail := n.Ip
			if err == nil && addr.Is4() {
				detail = "https://" + addr.String() + "/"
			} else if err == nil && addr.Is6() {
				detail = "https://[" + addr.String() + "]/"
			}
			rows = append(rows, setupRow{label: "网络 · " + n.Name, detail: detail, help: "该接口当前可访问的恢复系统网页管理地址。", kind: rowInfo})
		}
	}
	if u.profile.Message != "" && u.message == "" {
		u.message = u.profile.Message
	}
	u.define("状态每 5 秒自动更新，按 F5 可立即刷新。", rows...)
}

func (u *setupUI) primaryWebURL() string {
	for _, n := range u.overview.network.Interfaces {
		if n.Ip != "" && n.Ip != "-" && n.Name != "lo" && n.Name != "br0" {
			if addr, err := netip.ParseAddr(n.Ip); err == nil && addr.Is4() {
				return "https://" + addr.String() + "/"
			}
		}
	}
	if u.overview.lan != "" {
		return "https://" + u.overview.lan + "/"
	}
	return ""
}

func (u *setupUI) activeProgress() (float64, string, bool) {
	if u.page == setupPageUpdate {
		st := u.onlineUpdate.progress
		switch st.Stage {
		case "checking":
			return 0.08, "正在检查在线固件版本…", true
		case "downloading":
			if st.Total > 0 {
				r := float64(st.Bytes) / float64(st.Total)
				return r, fmt.Sprintf("下载中 %d%% · %s / %s", int(r*100), formatBytes(st.Bytes), formatBytes(st.Total)), true
			}
			return 0.2, "正在下载在线固件…", true
		case "verifying":
			return 0.88, "正在校验镜像与分区完整性…", true
		case "writing":
			return 0.95, "正在写入并读回校验…", true
		}
	}
	if u.mediaPage() && u.media.job.ID != "" {
		switch u.media.job.Stage {
		case "preparing":
			return 0.08, "正在打开镜像文件…", true
		case "checking":
			return 0.25, "正在校验升级包…", true
		case "writing":
			if u.media.jobTotal > 0 {
				r := float64(u.media.jobWritten) / float64(u.media.jobTotal)
				return r, fmt.Sprintf("写入中 %d%% · %s / %s", int(r*100), formatBytes(u.media.jobWritten), formatBytes(u.media.jobTotal)), true
			}
			return 0.5, "正在写入并读回校验…", true
		}
	}
	return 0, "", false
}

func (u *setupUI) messageTone() (bg, border, fg uint32) {
	m := u.message
	if strings.Contains(m, "已保存") || strings.Contains(m, "完成") || strings.Contains(m, "已放弃") || strings.Contains(m, "已是最新") {
		return 0x0d2b20, 0x10b981, 0x86efac
	}
	return 0x36191e, 0xef4444, 0xfca5a5
}

func (u *setupUI) paint(p *setupPainter) {
	// Dark slate-navy modern UEFI / appliance palette
	const (
		bgCanvas     = 0x0b1120
		bgHeader     = 0x0f172a
		bgTabBar     = 0x111b2e
		bgCard       = 0x131e32
		bgRowAlt     = 0x16233a
		bgRowFocus   = 0x1c3f6e
		bgTabIdle    = 0x16233a
		bgTabActive  = 0x1d4375
		borderCard   = 0x24344f
		borderSubtle = 0x1c2b44
		accentSky    = 0x38bdf8
		accentBlue   = 0x2563eb
		textPrimary  = 0xf8fafc
		textBody     = 0xe2e8f0
		textMuted    = 0x94a3b8
		textDim      = 0x64748b
		textLink     = 0x7dd3fc
		amberFg      = 0xfde68a
		amberDot     = 0xf59e0b
		amberBg      = 0x3b2609
		amberBorder  = 0xb45309
		greenFg      = 0x86efac
		greenBg      = 0x0c3326
		greenBorder  = 0x10b981
		dangerFg     = 0xfca5a5
		dangerFocus  = 0x5c2026
		dangerBorder = 0xef4444
	)

	// 1. Canvas & Top Brand Header (y=0..72)
	p.box(0, 0, setupWidth, setupHeight, bgCanvas)
	p.box(0, 0, setupWidth, 72, bgHeader)
	p.box(0, 0, setupWidth, 2, accentSky)
	p.box(0, 71, setupWidth, 1, borderSubtle)

	// Native-res logo slot (48x48 logical = 72x72 physical on 1080p)
	p.mark(image.Rect(24, 12, 72, 60))
	p.logoDimmed = u.dialog != nil
	p.text(86, 13, 760, "RKdev Setup Utility", textPrimary)
	subtitle := u.profile.Board
	if subtitle == "" {
		subtitle = "RK3588"
	}
	if u.profile.Profile != "" {
		subtitle += "  ·  " + strings.ToUpper(u.profile.Profile)
	}
	p.textEllipsis(86, 40, 760, subtitle, textMuted)

	// Right-aligned header pills
	changes := u.changes()
	rx := p.pillRight(1256, 22, "v"+buildTime, textLink, 0x162944, 0x2a4a73)
	if len(changes) > 0 {
		p.pillRight(rx-10, 22, fmt.Sprintf("待保存 %d 项", len(changes)), amberFg, amberBg, amberBorder)
	}

	// 2. Top Navigation Tab Bar (y=72..122)
	p.box(0, 72, setupWidth, 50, bgTabBar)
	p.box(0, 121, setupWidth, 1, borderSubtle)
	const tabW, tabGap = 148, 6
	for i, title := range setupPages {
		x := 24 + i*(tabW+tabGap)
		if i == u.page {
			p.borderBox(x, 80, tabW, 34, 6, bgTabActive, accentSky)
			p.box(x+14, 111, tabW-28, 3, accentSky)
			p.textCenter(x, 85, tabW, title, textPrimary)
		} else {
			p.borderBox(x, 80, tabW, 34, 6, bgTabIdle, borderSubtle)
			p.textCenter(x, 85, tabW, title, textMuted)
		}
		if (i == setupPageBoot && u.boot.changed()) ||
			(i == setupPageNetwork && (u.network.changed() || u.firewall.changed())) ||
			(i == setupPageManagement && u.management.changed()) {
			p.circle(x+tabW-12, 90, 4, amberDot)
		}
	}

	// 3. Left Main Card (x=24..880, y=132..624)
	p.borderBox(24, 132, 856, 492, 8, bgCard, borderCard)
	title := setupPages[u.page]
	if u.group != "" {
		group := u.group
		if group == "fw-add" {
			group = "防火墙  /  添加规则"
		}
		title += "  /  " + group
	}
	titleLimit := 720
	if u.inSubpage() {
		titleLimit = 630
	}
	p.textEllipsis(44, 144, titleLimit, title, textPrimary)
	if u.inSubpage() {
		p.textRight(860, 144, 640, "← / Esc 返回上级", textDim)
	} else if len(u.rows) > 0 {
		p.textRight(860, 144, 760, fmt.Sprintf("%d / %d", u.selected+1, len(u.rows)), textDim)
	}
	p.box(40, 176, 824, 1, borderSubtle)

	const visible = 10
	if u.selected-u.scrolled >= visible {
		u.scrolled = u.selected - visible + 1
	}
	if u.selected < u.scrolled {
		u.scrolled = u.selected
	}

	for i := u.scrolled; i < len(u.rows) && i < u.scrolled+visible; i++ {
		y := 186 + 42*(i-u.scrolled)
		row := u.rows[i]
		focused := i == u.selected
		rowW := 822
		if len(u.rows) > visible {
			rowW = 812
		}

		// Row container background & focus highlight
		if focused {
			bg, brd, bar := uint32(bgRowFocus), uint32(accentSky), uint32(accentSky)
			if row.kind == rowDanger {
				bg, brd, bar = dangerFocus, dangerBorder, dangerBorder
			}
			p.borderBox(38, y, rowW, 38, 6, bg, brd)
			p.roundBox(39, y+5, 4, 28, 2, bar)
		} else if i%2 == 1 {
			p.roundBox(38, y, rowW, 38, 6, bgRowAlt)
		}

		// Modified amber dot on left
		if row.modified {
			p.circle(49, y+19, 3, amberDot)
		}

		// Label color by semantic kind
		fg := uint32(textBody)
		if row.kind == rowInfo && row.run == nil {
			fg = textMuted
		} else if row.kind == rowDanger {
			fg = dangerFg
		}
		if focused {
			fg = textPrimary
		}

		// Right-side affordances (toggle pill, submenu chevron, or detail value)
		rightEdge := 38 + rowW - 12
		labelLimit := rightEdge - 8
		if row.kind == rowToggle {
			pillText := "关闭"
			pfg, pbg, pbrd := uint32(textMuted), uint32(0x1e293b), uint32(0x334155)
			if row.on {
				pillText = "启用"
				pfg, pbg, pbrd = greenFg, greenBg, greenBorder
			}
			px := p.pillRight(rightEdge, y+5, pillText, pfg, pbg, pbrd)
			labelLimit = px - 16
		} else {
			detailRight := rightEdge
			if row.kind == rowSubmenu && row.run != nil {
				p.chevronRight(rightEdge-8, y+19, func() uint32 {
					if focused {
						return accentSky
					}
					return textDim
				}())
				detailRight -= 20
			}
			if row.detail != "" {
				labelLimit = 328
				valFg := uint32(textMuted)
				if strings.HasPrefix(row.detail, "https://") {
					valFg = textLink
				} else if row.kind == rowInfo && row.run == nil {
					valFg = textBody
				}
				if focused {
					valFg = 0xe0f2fe
					if row.kind == rowDanger {
						valFg = 0xfee2e2
					}
				}
				p.textEllipsis(344, y+7, detailRight, row.detail, valFg)
			} else {
				labelLimit = detailRight - 4
			}
		}

		p.textEllipsis(58, y+7, labelLimit, row.label, fg)
	}

	// Scrollbar when rows overflow
	if len(u.rows) > visible {
		const trackX, trackY, trackH = 858, 188, 416
		p.roundBox(trackX, trackY, 4, trackH, 2, borderSubtle)
		thumbH := max(28, trackH*visible/len(u.rows))
		thumbY := trackY + (trackH-thumbH)*u.scrolled/max(1, len(u.rows)-visible)
		p.roundBox(trackX, thumbY, 4, thumbH, 2, 0x475569)
	}

	// 4. Right Inspector Sidebar (x=896..1256)
	// 4a. Top Card: Context Help & Active Progress (y=132..388)
	p.borderBox(896, 132, 360, 256, 8, bgCard, borderCard)
	p.text(916, 144, 1236, "当前说明", textPrimary)
	p.box(912, 176, 328, 1, borderSubtle)
	curY := 188
	var curHelp string
	if u.selected >= 0 && u.selected < len(u.rows) {
		r := u.rows[u.selected]
		p.textEllipsis(916, curY, 1238, r.label, textLink)
		curY += 28
		curHelp = r.help
	}
	if curHelp != "" {
		lines := p.wrap(916, curY, 1236, 4, curHelp, textBody)
		curY += lines*25 + 8
	}
	if ratio, progLabel, ok := u.activeProgress(); ok {
		barY := max(curY+4, 322)
		p.textEllipsis(916, barY, 1238, progLabel, amberFg)
		p.progressBar(916, barY+28, 320, 12, ratio, borderSubtle, accentSky)
	} else if u.hint != "" && curY < 362 {
		maxLines := max(1, (382-curY)/25)
		p.wrap(916, curY, 1236, maxLines, u.hint, textMuted)
	}

	// 4b. Bottom Card: Configuration State & System Heartbeat (y=400..624)
	p.borderBox(896, 400, 360, 224, 8, bgCard, borderCard)
	p.text(916, 412, 1236, "设置状态", textPrimary)
	p.box(912, 444, 328, 1, borderSubtle)
	if len(changes) == 0 {
		p.circle(922, 469, 4, greenBorder)
		p.text(934, 458, 1236, "所有配置已同步", greenFg)
		// Compact live device status instead of empty void
		infoY := 494
		if url := u.primaryWebURL(); url != "" {
			p.text(916, infoY, 980, "网页", textDim)
			p.textEllipsis(982, infoY, 1238, url, textLink)
			infoY += 28
		}
		if u.overview.cpu.Temp != "" {
			p.text(916, infoY, 980, "温度", textDim)
			p.textEllipsis(982, infoY, 1238, u.overview.cpu.Temp, textBody)
			infoY += 28
		}
		if u.overview.cpu.MemTotal > 0 {
			p.text(916, infoY, 980, "内存", textDim)
			p.textEllipsis(982, infoY, 1238, formatBytes(u.overview.cpu.MemFree)+" 可用 / "+formatBytes(u.overview.cpu.MemTotal), textBody)
			infoY += 28
		}
		if u.overview.cpu.Kernel != "" && infoY <= 586 {
			p.text(916, infoY, 980, "内核", textDim)
			p.textEllipsis(982, infoY, 1238, "Linux "+u.overview.cpu.Kernel, textMuted)
		}
	} else {
		p.circle(922, 469, 4, amberDot)
		p.text(934, 458, 1236, fmt.Sprintf("待保存更改（%d 项）", len(changes)), amberFg)
		for i, name := range changes {
			p.circle(924, 502+i*25, 3, amberDot)
			p.text(936, 491+i*25, 1236, name, textBody)
		}
		p.textEllipsis(916, 588, 1238, "F10 保存并重启 · 退出页仅保存", textDim)
	}

	// 5. Status / Toast Message Banner (y=630..664)
	if u.message != "" {
		bg, brd, fg := u.messageTone()
		p.borderBox(24, 630, 1232, 34, 6, bg, brd)
		p.roundBox(25, 634, 4, 26, 2, brd)
		p.textEllipsis(40, 636, 1244, u.message, fg)
	}

	// 6. Context-Sensitive Footer Keycap Bar (y=672..720)
	p.box(0, 672, setupWidth, 48, bgHeader)
	p.box(0, 672, setupWidth, 1, borderSubtle)
	type keyHint struct{ key, desc string }
	var hints []keyHint
	if u.save != nil {
		hints = []keyHint{{"↑ ↓", "选择"}, {"Enter", "执行"}, {"Esc", "回退试用"}}
	} else {
		if u.inSubpage() {
			hints = append(hints, keyHint{"↑ ↓", "选择"})
		} else {
			hints = append(hints, keyHint{"← →", "页面"}, keyHint{"↑ ↓", "选择"})
		}
		if u.selected >= 0 && u.selected < len(u.rows) {
			r := u.rows[u.selected]
			switch {
			case u.page == setupPageBoot && u.group == "" && u.selected < len(u.boot.base.Available):
				hints = append(hints, keyHint{"+ / -", "调序"}, keyHint{"Space", "启停"}, keyHint{"Enter", "顺位"})
			case r.kind == rowToggle && r.run != nil:
				hints = append(hints, keyHint{"Enter / Space", "切换"})
			case r.kind == rowSubmenu && r.run != nil:
				hints = append(hints, keyHint{"Enter", "进入"})
			case r.run != nil:
				hints = append(hints, keyHint{"Enter", "编辑 / 执行"})
			}
		}
		if u.inSubpage() {
			hints = append(hints, keyHint{"Esc / ←", "返回上级"})
		} else if u.page == setupPageExit {
			hints = append(hints, keyHint{"Esc", "回概览"})
		} else {
			hints = append(hints, keyHint{"Esc", "保存退出"})
		}
		hints = append(hints, keyHint{"F5", "刷新"})
	}
	hx := 24
	for _, h := range hints {
		if hx > 1020 {
			break
		}
		kw := p.pill(hx, 682, h.key, textBody, 0x1e293b, 0x334155)
		hx += kw + 6
		dw := p.text(hx, 685, 1060, h.desc, textMuted)
		hx += dw + 16
	}
	if u.save == nil {
		label := "保存并退出"
		if len(changes) == 0 {
			label = "重启设备"
		}
		lw := p.width(label)
		p.text(1256-lw, 685, 1258, label, amberFg)
		p.pillRight(1256-lw-8, 682, "F10", amberFg, amberBg, amberBorder)
	}

	// 7. Modern Modal Dialog with Dimmed Backdrop
	if d := u.dialog; d != nil {
		p.blendBox(0, 0, setupWidth, setupHeight, 0x040812, 165)
		const dlgW = 700
		const dlgX = (setupWidth - dlgW) / 2
		height := 214
		const maxOpts = 9
		if len(d.options) > 0 {
			height = 122 + 38*min(maxOpts, len(d.options))
		}
		y := (setupHeight - height) / 2
		p.roundBox(dlgX+4, y+6, dlgW, height, 10, 0x020610)
		p.borderBox(dlgX, y, dlgW, height, 10, 0x162238, accentSky)
		p.roundBox(dlgX+1, y+1, dlgW-2, 46, 9, 0x1c2d4a)
		p.box(dlgX+1, y+46, dlgW-2, 1, borderCard)
		p.textEllipsis(dlgX+22, y+12, dlgX+dlgW-90, d.title, textPrimary)
		if len(d.options) > maxOpts {
			p.textRight(dlgX+dlgW-22, y+12, dlgX+dlgW-110, fmt.Sprintf("%d / %d", d.selected+1, len(d.options)), textMuted)
		}

		if d.body != "" {
			p.wrap(dlgX+22, y+60, dlgX+dlgW-22, 3, d.body, textBody)
		}
		if len(d.options) > 0 {
			start := max(0, d.selected-(maxOpts-1))
			for i := start; i < min(len(d.options), start+maxOpts); i++ {
				rowY := y + 58 + 38*(i-start)
				fg := uint32(textBody)
				if i == d.selected {
					p.borderBox(dlgX+20, rowY, dlgW-40, 34, 6, bgRowFocus, accentSky)
					fg = textPrimary
					p.text(dlgX+32, rowY+5, dlgX+54, "✓", accentSky)
				}
				p.textEllipsis(dlgX+56, rowY+5, dlgX+dlgW-34, d.options[i].label, fg)
			}
		}
		if d.input {
			inY := y + 68
			p.borderBox(dlgX+22, inY, dlgW-44, 42, 6, 0x0b1120, accentSky)
			left, right := d.value[:d.cursor], d.value[d.cursor:]
			if d.secret {
				left = strings.Repeat("*", utf8.RuneCountInString(left))
				right = strings.Repeat("*", utf8.RuneCountInString(right))
			}
			width := p.width(left)
			for width > dlgW-100 {
				_, n := utf8.DecodeRuneInString(left)
				width -= p.width(left[:n])
				left = left[n:]
			}
			p.text(dlgX+34, inY+9, dlgX+dlgW-32, left+right, textPrimary)
			p.box(dlgX+34+width, inY+10, 2, 22, accentSky)
			p.text(dlgX+24, inY+50, dlgX+dlgW-24, "← → 移动光标   ·   Ctrl+U 清空内容", textDim)
		}

		// Bottom modal action bar
		btnY := y + height - 46
		p.box(dlgX+16, btnY-10, dlgW-32, 1, borderSubtle)
		xCancel := p.pillRight(dlgX+dlgW-22, btnY, "Esc  取消", textBody, 0x1e293b, 0x334155)
		p.pillRight(xCancel-12, btnY, "Enter  确认", textPrimary, accentBlue, accentSky)
	}
}
