package main

import (
	"fmt"
	"maps"
	"net/url"
	"path"
	"slices"
	"strings"
)

type setupBootState struct {
	base setupBootSnapshot
	edit setupBootEdit
}

func (b *setupBootState) changed() bool {
	return b.edit.Defaults || len(b.edit.Vars) != 0 || !slices.Equal(b.edit.Order, b.base.Order)
}

func (b *setupBootState) reset() {
	b.edit = setupBootEdit{Order: slices.Clone(b.base.Order), Revision: b.base.Revision}
}

func (u *setupUI) loadBoot() {
	u.showBoot()
	var v setupBootSnapshot
	u.bootIO.read(u, "setup/boot", &v, func(err error) {
		if err == nil && !u.boot.changed() && u.dialog == nil {
			u.boot.base = v
			u.boot.reset()
		}
		if u.page == setupPageBoot {
			u.fail(err)
			u.showBoot()
		}
	})
}

const setupEnvGroup = "U-Boot 环境变量"

func (u *setupUI) bootDefaults() {
	b := &u.boot
	if len(b.base.Defaults) == 0 {
		u.message = "未找到板包默认引导设置"
		return
	}
	u.confirm("载入默认引导设置", "将以板包默认值替换当前引导顺序与 U-Boot 环境变量草稿。", func() {
		b.reset()
		b.edit.Defaults = true
		b.edit.Order = slices.Clone(b.base.DefaultOrder)
		u.selected, u.scrolled = 0, 0
		u.showBoot()
	})
}

func (u *setupUI) showBoot() {
	b := &u.boot
	defaults := setupRow{
		label:  "载入默认引导设置",
		detail: "恢复板包初始顺序与环境变量",
		help:   "将引导顺序和 U-Boot 环境变量草稿重置为板包默认值，按 F10 后写入。",
		kind:   rowDanger,
		run:    u.bootDefaults,
	}
	if b.base.Revision == "" {
		u.define("正在读取引导设置…")
		return
	}
	if b.base.Problem != "" && !b.edit.Defaults {
		u.define(b.base.Problem, defaults)
		return
	}
	if u.group == setupEnvGroup {
		rows := []setupRow{{
			label:  "添加环境变量",
			detail: "新建或覆写变量",
			help:   "按 Enter 输入变量名与变量值；受系统保护的核心变量不可修改。",
			kind:   rowAction,
			run: func() {
				u.change("变量名称", "", false, func(name string) {
					name = strings.TrimSpace(name)
					u.editBootVar(name, u.bootVarValue(name))
				})
			},
		}}
		vars := b.visibleVars()
		for _, name := range slices.Sorted(maps.Keys(vars)) {
			n, v := name, vars[name]
			_, edited := b.edit.Vars[n]
			row := setupRow{
				label:    n,
				detail:   v.Value,
				modified: edited,
			}
			if !v.Protected {
				row.kind = rowAction
				row.help = "按 Enter 修改此变量值（留空可清空）。修改将在按 F10 保存后写入环境变量区。"
				row.run = func() { u.editBootVar(n, v.Value) }
			} else {
				row.kind = rowInfo
				row.detail = "[只读] " + v.Value
				row.help = "系统核心只读变量，由 RKdev 自动维护，不可直接编辑。"
			}
			rows = append(rows, row)
		}
		u.define("按 ← 或 Esc 返回引导顺序主页。", rows...)
		return
	}
	var rows []setupRow
	for i, d := range b.edit.Order {
		dev := d
		wasAt := slices.Index(b.base.Order, dev)
		rows = append(rows, setupRow{
			label:    fmt.Sprintf("启动项 #%d", i+1),
			detail:   setupBootLabel(dev),
			help:     "按 + / - 快速上下调整优先级；按 Space 快速禁用；按 Enter 直接指定顺位。",
			kind:     rowAction,
			modified: wasAt != i,
			run:      func() { u.chooseBootRank(dev) },
		})
	}
	for _, d := range b.base.Available {
		if slices.Contains(b.edit.Order, d) {
			continue
		}
		dev := d
		wasEnabled := slices.Contains(b.base.Order, dev)
		rows = append(rows, setupRow{
			label:    "已禁用",
			detail:   setupBootLabel(dev),
			help:     "当前未加入自动引导顺序。按 Space 立即启用，或按 Enter 指定顺位。",
			kind:     rowAction,
			modified: wasEnabled,
			run:      func() { u.chooseBootRank(dev) },
		})
	}
	rows = append(rows, setupRow{
		label:    setupEnvGroup,
		detail:   fmt.Sprintf("%d 项", len(b.visibleVars())),
		help:     "查看和修改 U-Boot 环境变量。按 Enter 进入管理。",
		kind:     rowSubmenu,
		modified: len(b.edit.Vars) > 0 || b.edit.Defaults,
		run: func() {
			u.group = setupEnvGroup
			u.selected, u.scrolled = 0, 0
			u.showBoot()
		},
	}, defaults)
	hint := "按 + / - 调整启动项顺序，Space 快捷启停，修改后按 F10 保存。"
	if b.base.Installing {
		hint = "提示：eMMC 安装尚未完成，U-Boot 将自动跳过系统空间。"
	}
	u.define(hint, rows...)
}

func setupBootLabel(target string) string {
	switch target {
	case "emmc":
		return "eMMC"
	case "sd":
		return "SD"
	case "usb":
		return "USB"
	case "nvme":
		return "NVMe"
	case "sata":
		return "SATA"
	case "recovery":
		return "恢复系统"
	}
	return target
}

func (u *setupUI) chooseBootRank(device string) {
	order := u.boot.edit.Order
	cur := slices.Index(order, device)
	count := len(order)
	if cur < 0 {
		count++
	}
	var choices []setupOption
	for i := range count {
		choices = append(choices, setupOption{fmt.Sprint(i), fmt.Sprintf("启动项 #%d", i+1)})
	}
	if cur < 0 || len(order) > 1 {
		choices = append(choices, setupOption{"-1", "禁用"})
	}
	if cur < 0 {
		cur = len(choices) - 1
	}
	u.choose("设置 "+setupBootLabel(device)+" 顺位", choices, cur, func(value string) {
		for i, option := range choices {
			if option.key == value {
				if value == "-1" {
					i = -1
				}
				u.setBootRank(device, i)
				return
			}
		}
	})
}

func (u *setupUI) setBootRank(device string, rank int) {
	edit := &u.boot.edit
	if i := slices.Index(edit.Order, device); i >= 0 {
		if rank < 0 && len(edit.Order) == 1 {
			u.message = "至少需保留 1 个启用的启动项"
			return
		}
		edit.Order = slices.Delete(edit.Order, i, i+1)
	}
	if rank >= 0 {
		rank = min(rank, len(edit.Order))
		edit.Order = slices.Insert(edit.Order, rank, device)
		u.selected = rank
	}
	u.message = ""
	u.showBoot()
}

func (u *setupUI) moveBoot(delta int) {
	pos := u.selected
	order := u.boot.edit.Order
	if pos >= len(order) || pos+delta < 0 || pos+delta >= len(order) {
		return
	}
	u.setBootRank(order[pos], pos+delta)
}

func (u *setupUI) toggleBootItem() {
	b := &u.boot
	if u.selected < len(b.edit.Order) {
		u.setBootRank(b.edit.Order[u.selected], -1)
		return
	}
	var disabled []string
	for _, d := range b.base.Available {
		if !slices.Contains(b.edit.Order, d) {
			disabled = append(disabled, d)
		}
	}
	idx := u.selected - len(b.edit.Order)
	if idx >= 0 && idx < len(disabled) {
		u.setBootRank(disabled[idx], len(b.edit.Order))
		return
	}
	u.runSelection()
}

func (b *setupBootState) sourceVars() []UbootVar {
	if b.edit.Defaults {
		return b.base.Defaults
	}
	return b.base.Vars
}

func (b *setupBootState) visibleVars() map[string]UbootVar {
	vars := make(map[string]UbootVar)
	for _, v := range b.sourceVars() {
		vars[v.Name] = v
	}
	for name, value := range b.edit.Vars {
		vars[name] = UbootVar{Name: name, Value: value}
	}
	vars["rkdev_targets"] = UbootVar{"rkdev_targets", strings.Join(b.edit.Order, " "), true}
	return vars
}

func (u *setupUI) bootVarValue(name string) string {
	return u.boot.visibleVars()[name].Value
}

func (u *setupUI) editBootVar(name, old string) {
	if !envName.MatchString(name) || protectedEnv(name) {
		u.message = "环境变量名称无效或受保护"
		return
	}
	u.change(name, old, false, func(value string) {
		b := &u.boot
		for _, v := range b.sourceVars() {
			if name == v.Name && value == v.Value {
				delete(b.edit.Vars, name)
				u.showBoot()
				return
			}
		}
		if b.edit.Vars == nil {
			b.edit.Vars = make(map[string]string)
		}
		b.edit.Vars[name] = value
		u.showBoot()
	})
}

type setupOnlineUpdateState struct {
	checking bool
	checked  bool
	version  string
	image    releaseImage
	progress updateStatus
	polling  bool
}

func (o setupOnlineUpdateState) active() bool {
	switch o.progress.Stage {
	case "checking", "downloading", "verifying", "writing":
		return true
	}
	return false
}

type setupMediaState struct {
	volumes              []mediaVolume
	source               mediaRef
	dir, image, manifest string
	files                []mediaFile
	targets              []mediaTarget
	target               mediaTarget
	job                  mediaJobState
	jobDetail            string
	jobWritten, jobTotal int64
	upgradeBlocked       string
	loading              bool
}

func (u *setupUI) upgradePage() bool { return u.page == setupPageUpdate }

func (u *setupUI) mediaPage() bool { return u.page == setupPageFlash || u.upgradePage() }

func (u *setupUI) loadMediaPage() {
	u.mediaRevision++
	u.media = setupMediaState{}
	u.define("正在读取存储设备…")
	var volumes []mediaVolume
	u.mediaListIO.read(u, "media", &volumes, func(err error) {
		if u.mediaPage() {
			u.fail(err)
			u.media.volumes = volumes
			u.showMedia()
		}
	})
	u.updateMedia()
	if u.upgradePage() {
		u.updateOnlineProgress()
	}
}

func (u *setupUI) checkOnlineUpdate() {
	if u.onlineUpdate.checking || u.onlineUpdate.active() {
		return
	}
	u.onlineUpdate.checking = true
	u.message = ""
	u.showMedia()
	var resp struct {
		Version string       `json:"version"`
		Image   releaseImage `json:"image"`
		Current string       `json:"current"`
	}
	u.async(func() error { return u.api("update_check", nil, &resp) }, func(err error) {
		u.onlineUpdate.checking = false
		if err != nil {
			u.fail(err)
		} else {
			u.onlineUpdate.checked = true
			u.onlineUpdate.version = resp.Version
			u.onlineUpdate.image = resp.Image
			if resp.Version == buildTime {
				u.message = "当前已是最新正式版 v" + buildTime + "（仍可重新下载覆盖校验）"
			} else {
				u.message = "发现云端版本 v" + resp.Version + "，可选择下方「在线下载并升级」"
			}
		}
		if u.upgradePage() {
			u.showMedia()
		}
	})
}

func (u *setupUI) startOnlineUpdate() {
	o := &u.onlineUpdate
	if !o.checked || o.image.SHA256 == "" || o.active() {
		return
	}
	u.confirm("确认在线升级至 v"+o.version,
		fmt.Sprintf("将下载 %s (%s)，校验后更新引导与恢复区，保留原系统和环境变量。", o.image.Name, formatBytes(o.image.Bytes)),
		func() {
			u.message = ""
			o.progress = updateStatus{Stage: "checking"}
			u.showMedia()
			u.async(func() error {
				return u.api("update_download", map[string]string{"sha256": o.image.SHA256}, nil)
			}, func(err error) {
				if err != nil {
					o.progress = updateStatus{}
					u.fail(err)
				} else {
					u.updateOnlineProgress()
				}
				if u.upgradePage() {
					u.showMedia()
				}
			})
		})
}

func (u *setupUI) cancelOnlineUpdate() {
	u.async(func() error { return u.api("update_cancel", struct{}{}, nil) }, func(err error) {
		u.fail(err)
		u.updateOnlineProgress()
	})
}

func (u *setupUI) updateOnlineProgress() {
	if !u.profile.OnlineUpdate || u.onlineUpdate.polling {
		return
	}
	u.onlineUpdate.polling = true
	var st updateStatus
	u.async(func() error { return u.api("update_progress", nil, &st) }, func(err error) {
		u.onlineUpdate.polling = false
		if err != nil || !u.upgradePage() {
			return
		}
		prev := u.onlineUpdate.progress
		u.onlineUpdate.progress = st
		if st.Stage == "done" && prev.Stage != "done" {
			u.message = "在线升级完成，读回校验通过！可按 F10 重启生效"
		} else if (st.Stage == "error" || st.Stage == "cancelled") && prev.Stage != st.Stage && st.Message != "" {
			u.message = st.Message
		}
		if prev != st {
			u.showMedia()
		}
	})
}

func (u *setupUI) updateMedia() {
	if u.mediaJobIO.reading || u.mediaStarting {
		return
	}
	u.mediaJobIO.reading = true
	revision := u.mediaJobIO.revision
	var j mediaJobState
	detail := ""
	var written, total int64
	u.async(func() error {
		if err := u.api("media/job", nil, &j); err != nil {
			return err
		}
		if j.TaskID != "" && j.Stage != "done" && j.Stage != "error" {
			var p uploadState
			if u.api("upload_status", nil, &p) == nil && p.TaskID == j.TaskID && p.Written > 0 {
				written, total = p.Written, p.ExpandedTotal
				detail = " · " + formatBytes(p.Written)
				if p.ExpandedTotal > 0 {
					detail += " / " + formatBytes(p.ExpandedTotal)
				}
			}
		}
		return nil
	}, func(err error) {
		u.mediaJobIO.reading = false
		if err != nil || revision != u.mediaJobIO.revision || !u.mediaPage() ||
			(u.upgradePage() && j.Kind != "upgrade") || (!u.upgradePage() && j.Kind != "flash") {
			return
		}
		m := &u.media
		if m.job != j || m.jobDetail != detail || m.jobWritten != written || m.jobTotal != total {
			m.job, m.jobDetail, m.jobWritten, m.jobTotal = j, detail, written, total
			u.showMedia()
		}
	})
}

func (u *setupUI) showMedia() {
	m := &u.media
	var rows []setupRow
	var hint string
	if m.source.ID == "" {
		if u.upgradePage() && u.profile.OnlineUpdate {
			o := &u.onlineUpdate
			if o.active() {
				stageName := map[string]string{
					"checking":    "正在连接发布源…",
					"downloading": "正在下载固件包…",
					"verifying":   "正在校验镜像…",
					"writing":     "正在写入并读回校验…",
				}[o.progress.Stage]
				detail := stageName
				if o.progress.Stage == "downloading" && o.progress.Total > 0 {
					detail = fmt.Sprintf("%s / %s", formatBytes(o.progress.Bytes), formatBytes(o.progress.Total))
				}
				rows = append(rows, setupRow{
					label:  "在线升级进度",
					detail: detail,
					help:   "正在执行在线固件升级，请保持设备供电与网络连接。",
					kind:   rowInfo,
				})
				if o.progress.Stage == "downloading" || o.progress.Stage == "checking" {
					rows = append(rows, setupRow{
						label:  "取消在线下载",
						detail: "中止当前下载",
						help:   "下载阶段可安全取消；进入写入阶段后不可中止。",
						kind:   rowDanger,
						run:    u.cancelOnlineUpdate,
					})
				}
			} else {
				chkDetail := "当前 v" + buildTime
				if o.checking {
					chkDetail = "正在查询 GitHub Releases…"
				} else if o.checked {
					chkDetail = fmt.Sprintf("云端 v%s · 当前 v%s", o.version, buildTime)
				}
				rows = append(rows, setupRow{
					label:  "在线检查更新",
					detail: chkDetail,
					help:   "连接配置的 HTTPS 发布源检查最新正式版固件。需要 WAN 已联网。",
					kind:   rowAction,
					run:    u.checkOnlineUpdate,
				})
				if o.checked && o.image.SHA256 != "" {
					rows = append(rows, setupRow{
						label:  "在线下载并升级",
						detail: fmt.Sprintf("v%s · %s", o.version, formatBytes(o.image.Bytes)),
						help:   "自动下载官方 ZIP、校验 SHA-256 并更新引导与恢复区，保留原系统与环境变量。",
						kind:   rowAction,
						run:    u.startOnlineUpdate,
					})
				}
			}
		}

		if u.upgradePage() {
			hint = "支持在线更新或从 U 盘/SD/硬盘离线升级（ZIP 需先解压为 .img 与 .json）。"
		} else {
			hint = "先选择存放系统镜像的 U 盘或外部存储分区，再选取镜像与目标磁盘。"
		}
		for _, v := range m.volumes {
			vol := v
			rows = append(rows, setupRow{
				label:  "本地存储 · /dev/" + vol.Name,
				detail: vol.Size,
				help:   "按 Enter 浏览此分区内的镜像文件。",
				kind:   rowSubmenu,
				run: func() {
					m.source = vol.mediaRef
					m.dir = "."
					m.targets = nil
					m.target = mediaTarget{}
					m.image, m.manifest, m.upgradeBlocked = "", "", ""
					u.group = "设备文件"
					u.browseMedia(".", true)
				},
			})
		}
		if len(m.volumes) == 0 {
			rows = append(rows, setupRow{
				label:  "未发现外部存储分区",
				detail: "插入 U 盘/SD 卡后按 F5 刷新",
				help:   "未检测到可读取的本地存储分区；也可通过网页端上传镜像进行刷写或升级。",
				kind:   rowInfo,
			})
		}
	} else if u.group == "写入目标" {
		hint = "为避免覆盖源文件，镜像所在的整块磁盘已自动排除；请选择另一块目标盘。"
		for _, t := range m.targets {
			tgt := t
			label := tgt.Path
			if tgt.Path == m.target.Path {
				label = "✓ " + label
			}
			rows = append(rows, setupRow{
				label:  label,
				detail: tgt.Type + " · " + tgt.Size,
				help:   "按 Enter 将此设备设为刷写目标，随后返回文件浏览器。",
				kind:   rowAction,
				run: func() {
					m.target = tgt
					u.group = "设备文件"
					u.selected = 0
					u.scrolled = 0
					u.showMedia()
				},
			})
		}
		if len(rows) == 0 {
			rows = append(rows, setupRow{
				label:  "没有可用的异盘目标",
				detail: "按 ← 或 Esc 返回",
				help:   "当前没有除来源盘之外的可写目标磁盘。",
				kind:   rowInfo,
			})
		}
	} else {
		dir := m.dir
		if dir == "." {
			dir = ""
		}
		hint = "当前位置：/dev/" + m.source.Name + "  /" + dir

		// Fixed top control block (indices 0..3 never shift when choosing files!)
		if u.upgradePage() {
			imgName := "未选择（请在下方列表选取 .img）"
			if m.image != "" {
				imgName = path.Base(m.image)
			}
			metaName := "未选择（选 .img 时自动匹配同名 .json）"
			if m.manifest != "" {
				metaName = path.Base(m.manifest)
			}
			switch {
			case m.upgradeBlocked != "":
				rows = append(rows, setupRow{label: "无法从此设备升级", detail: m.upgradeBlocked, help: m.upgradeBlocked, kind: rowInfo})
			case m.image != "" && m.manifest != "" && !u.mediaStarting:
				rows = append(rows, setupRow{
					label:  "开始离线升级",
					detail: "保留原系统与环境变量",
					help:   "按 Enter 确认并开始校验写入引导区与恢复区，升级期间请勿断电。",
					kind:   rowAction,
					run:    u.startMedia,
				})
			default:
				rows = append(rows, setupRow{
					label:  "开始离线升级",
					detail: "请先在下方选取 .img 与 .json",
					help:   "在下方目录列表中选择配套的 .img 镜像与 .json 清单后即可启用升级。",
					kind:   rowInfo,
				})
			}
			rows = append(rows,
				setupRow{label: "已选镜像 (.img)", detail: imgName, help: "从下方目录列表中选择升级用 .img 文件。", kind: rowInfo},
				setupRow{label: "配套清单 (.json)", detail: metaName, help: "选择 .img 时会自动配对同目录同名 .json，也可手动指定。", kind: rowInfo},
			)
		} else {
			imgName := "未选择（请在下方列表选取）"
			if m.image != "" {
				imgName = path.Base(m.image)
			}
			tgtName := "未选择（按 Enter 选取目标盘）"
			if m.target.Path != "" {
				tgtName = m.target.Path + " · " + m.target.Size
			}
			if m.image != "" && m.target.Ref.ID != "" && !u.mediaStarting {
				rows = append(rows, setupRow{
					label:  "开始刷写镜像",
					detail: "写入 → " + m.target.Path,
					help:   "按 Enter 确认并将所选镜像直接写入目标磁盘（目标原数据将被覆盖）。",
					kind:   rowDanger,
					run:    u.startMedia,
				})
			} else {
				rows = append(rows, setupRow{
					label:  "开始刷写镜像",
					detail: "请先选择写入目标与镜像文件",
					help:   "选好写入目标与下方镜像文件后，回到本行按 Enter 开始刷写。",
					kind:   rowInfo,
				})
			}
			rows = append(rows,
				setupRow{
					label:  "写入目标",
					detail: tgtName,
					help:   "按 Enter 选择要写入的目标磁盘（已排除当前镜像所在盘）。",
					kind:   rowSubmenu,
					run: func() {
						u.group = "写入目标"
						u.selected = 0
						u.scrolled = 0
						u.showMedia()
					},
				},
				setupRow{label: "已选镜像", detail: imgName, help: "从下方目录列表中按 Enter 选定待刷写镜像。", kind: rowInfo},
			)
		}

		backLabel := "返回设备列表"
		if m.dir != "." {
			backLabel = "返回上一级目录"
		}
		rows = append(rows, setupRow{
			label:  backLabel,
			detail: "← / Esc",
			help:   "返回上一级目录或重新选择外部存储分区。",
			kind:   rowAction,
			run:    u.mediaBack,
		})

		if m.loading {
			rows = append(rows, setupRow{label: "正在读取目录…", kind: rowInfo})
		}
		fileCount := 0
		for _, f := range m.files {
			file := f
			ext := strings.ToLower(path.Ext(file.Name))
			if !file.Dir && (u.upgradePage() && ext != ".img" && ext != ".json" || !u.upgradePage() && ext == ".json") {
				continue
			}
			fileCount++
			full := path.Join(m.dir, file.Name)
			name := file.Name
			kind := rowAction
			detail := "文件"
			help := "按 Enter 选中此文件。"
			if file.Dir {
				name += "/"
				kind = rowSubmenu
				detail = "目录"
				help = "按 Enter 或 → 进入此目录。"
			} else if full == m.image || full == m.manifest {
				name = "✓ " + name
				detail = "已选中"
				help = "当前已选中此文件。选齐后可按 Home 回到顶部「开始」行执行。"
			} else if u.upgradePage() && ext == ".img" {
				detail = "升级镜像"
				help = "按 Enter 选中此镜像，并自动尝试配对同目录同名 .json 清单。"
			} else if u.upgradePage() && ext == ".json" {
				detail = "校验清单"
			}
			rows = append(rows, setupRow{
				label:  name,
				detail: detail,
				help:   help,
				kind:   kind,
				run: func() {
					switch {
					case file.Dir:
						u.browseMedia(full, false)
					case ext == ".json":
						m.manifest = full
					default:
						m.image = full
						if u.upgradePage() {
							meta := strings.TrimSuffix(file.Name, path.Ext(file.Name)) + ".json"
							if slices.Contains(m.files, mediaFile{Name: meta}) {
								m.manifest = path.Join(m.dir, meta)
							}
						}
					}
					u.showMedia()
				},
			})
		}
		if !m.loading && fileCount == 0 {
			emptyHelp := "此目录中没有可选的镜像文件或子目录。"
			if u.upgradePage() {
				emptyHelp = "此目录没有 .img / .json 文件（若下载了 .zip 请先在电脑解压后再拷入）。"
			}
			rows = append(rows, setupRow{label: "当前目录无可选项", detail: "无匹配文件", help: emptyHelp, kind: rowInfo})
		}
	}
	if m.job.ID != "" {
		phase := map[string]string{
			"preparing": "正在打开镜像",
			"checking":  "正在校验升级包",
			"writing":   "正在写入并读回校验",
			"done":      "操作已完成",
			"error":     "操作未完成",
		}[m.job.Stage]
		rows = append([]setupRow{{
			label:  phase + m.jobDetail,
			detail: m.job.Image,
			help:   "当前本地介质任务的执行状态，写入期间请勿断电。",
			kind:   rowInfo,
		}}, rows...)
		if m.job.Message != "" && u.message == "" {
			u.message = m.job.Message
		}
	}
	u.define(hint, rows...)
}

func (u *setupUI) browseMedia(dir string, checkTargets bool) {
	m := &u.media
	ref, upgrade := m.source, u.upgradePage()
	u.mediaRevision++
	rev, visit := u.mediaRevision, u.visit
	m.dir, m.files, m.loading = dir, nil, true
	u.selected, u.scrolled = 0, 0
	u.showMedia()
	var files []mediaFile
	var targets []mediaTarget
	var targetErr error
	u.async(func() error {
		q := url.Values{"name": {ref.Name}, "id": {ref.ID}}
		if checkTargets {
			var dst any = &targets
			if upgrade {
				q.Set("kind", "upgrade")
				dst = nil
			}
			targetErr = u.api("media/targets?"+q.Encode(), nil, dst)
			q.Del("kind")
		}
		q.Set("dir", dir)
		return u.api("media/files?"+q.Encode(), nil, &files)
	}, func(err error) {
		if visit != u.visit || rev != u.mediaRevision {
			return
		}
		m.loading, m.files = false, files
		u.fail(err)
		if checkTargets {
			m.targets = targets
			if targetErr != nil {
				if upgrade {
					m.upgradeBlocked = targetErr.Error()
				} else {
					u.fail(targetErr)
				}
			}
		}
		u.showMedia()
	})
}

func (u *setupUI) mediaBack() {
	m := &u.media
	u.message = ""
	if u.group == "写入目标" {
		u.group = "设备文件"
		u.selected, u.scrolled = 0, 0
		u.showMedia()
	} else if m.source.ID != "" && m.dir != "." {
		u.browseMedia(path.Dir(m.dir), false)
	} else {
		u.group = ""
		u.selected, u.scrolled = 0, 0
		u.loadMediaPage()
	}
}

func (u *setupUI) startMedia() {
	m := &u.media
	if u.mediaStarting || (m.job.ID != "" && m.job.Stage != "done" && m.job.Stage != "error") {
		return
	}
	job := mediaJob{Volume: m.source, Image: m.image, Manifest: m.manifest, Target: m.target.Ref}
	op, title, body := "flash", "确认写入 "+m.target.Path, "目标设备上的所有系统与数据将被覆盖，确认继续？"
	if u.upgradePage() {
		op, title, body = "upgrade", "确认从本地设备升级", "将更新引导程序与恢复区，保留原系统和环境变量，确认继续？"
	}
	u.confirm(title, body, func() {
		u.message, u.mediaStarting = "", true
		u.mediaJobIO.revision++
		var result mediaJobState
		u.showMedia()
		u.async(func() error { return u.api("media/"+op, job, &result) }, func(err error) {
			u.mediaStarting = false
			if u.mediaPage() && u.upgradePage() == (op == "upgrade") {
				u.fail(err)
				if err == nil {
					m.job = result
				}
				u.showMedia()
			}
		})
	})
}
