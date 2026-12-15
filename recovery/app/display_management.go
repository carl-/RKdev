package main

import (
	"fmt"
	"strconv"
	"strings"
)

type setupManagementModel struct {
	base    managementState
	ssh     sshConfig
	account accountEdit
	io      setupSettingIO
	loaded  bool
}

func (m *setupManagementModel) reset(state managementState) {
	m.base, m.account = state, accountEdit{Username: state.Username}
	if state.SSH != nil {
		m.ssh = *state.SSH
	}
}

func (m *setupManagementModel) changed() bool {
	return m.account.Username != m.base.Username || m.account.Password != "" ||
		(m.base.SSH != nil && m.ssh != *m.base.SSH)
}

func (m *setupManagementModel) edit() managementEdit {
	var e managementEdit
	if m.account.Username != m.base.Username || m.account.Password != "" {
		account := m.account
		e.Account = &account
	}
	if m.base.SSH != nil && m.ssh != *m.base.SSH {
		ssh := m.ssh
		e.SSH = &ssh
	}
	return e
}

func (u *setupUI) loadManagement() {
	u.showManagement()
	var state managementState
	m := &u.management
	m.io.read(u, "management", &state, func(err error) {
		if err == nil && !m.changed() && u.dialog == nil {
			m.reset(state)
			m.loaded = true
		}
		if u.page == setupPageManagement {
			u.showManagement()
			u.fail(err)
		}
	})
}

func (u *setupUI) showManagement() {
	m := &u.management
	if !m.loaded {
		u.define("正在读取管理设置…")
		return
	}
	var rows []setupRow
	if m.base.Username != "" {
		rUser := editSetupString(u, "恢复系统账号", &m.account.Username, u.showManagement)
		rUser.help = "网页登录与 SSH 登录共用的恢复系统账号名称（1–32 位字母/数字/下划线/短横线）。"
		rUser.modified = m.account.Username != m.base.Username
		rows = append(rows, rUser)
		detail := "未更改"
		if m.account.Password != "" {
			detail = "已暂存新密码"
		}
		rows = append(rows, setupRow{
			label:    "恢复系统密码",
			detail:   detail,
			help:     "按 Enter 两次输入新密码进行修改；留空则取消暂存并保留当前密码。",
			kind:     rowAction,
			modified: m.account.Password != "",
			run: func() {
				u.change("新密码（留空保留现有密码）", "", true, func(password string) {
					if password == "" {
						m.account.Password = ""
						u.message = ""
						u.showManagement()
						return
					}
					if !validAccountPassword(password) {
						u.message = "密码最多 128 字节，且不能含控制字符"
						return
					}
					u.change("确认新密码", "", true, func(confirmation string) {
						if password != confirmation {
							u.message = "两次输入的密码不一致"
							return
						}
						m.account.Password = password
						u.message = ""
						u.showManagement()
					})
				})
			},
		})
	}
	if m.base.SSH != nil {
		c := &m.ssh
		baseSSH := m.base.SSH
		keyLines := strings.FieldsFunc(c.Keys, func(r rune) bool { return r == '\n' })

		rEnable := setupToggle("SSH 监听服务", &c.Enabled, u.showManagement)
		rEnable.help = "开启或关闭恢复系统的 OpenSSH 远程访问服务。"
		rEnable.modified = c.Enabled != baseSSH.Enabled

		rPort := setupRow{
			label:    "SSH 监听端口",
			detail:   strconv.Itoa(c.Port),
			help:     "设置 SSH 服务监听端口（1–65535，默认 22）。",
			kind:     rowAction,
			modified: c.Port != baseSSH.Port,
			run: func() {
				u.change("SSH 监听端口 (1-65535)", strconv.Itoa(c.Port), false, func(p string) {
					port, err := strconv.Atoi(strings.TrimSpace(p))
					if err != nil || port < 1 || port > 65535 {
						u.message = "SSH 端口必须是 1–65535 之间的整数"
						return
					}
					u.message = ""
					c.Port = port
					u.showManagement()
				})
			},
		}

		rPw := setupToggle("SSH 密码登录", &c.Password, u.showManagement)
		rPw.help = "允许使用账号密码通过 SSH 登录；关闭后仅允许已配置的公钥登录。"
		rPw.modified = c.Password != baseSSH.Password

		rAddKey := setupRow{
			label:    "添加 SSH 公钥",
			detail:   fmt.Sprintf("已配置 %d 条", len(keyLines)),
			help:     "追加一条 OpenSSH 公钥（如 ssh-ed25519 ...），保存后立即生效。",
			kind:     rowAction,
			modified: c.Keys != baseSSH.Keys,
			run: func() {
				u.change("输入一条 OpenSSH 公钥", "", false, func(key string) {
					if key = strings.TrimSpace(key); key != "" {
						c.Keys = strings.Join(append(keyLines, key), "\n")
					}
					u.showManagement()
				})
			},
		}

		rClearKey := setupRow{
			label:  "清空 SSH 公钥",
			detail: "当前无公钥",
			help:   "当前没有已配置的 SSH 公钥。",
			kind:   rowInfo,
		}
		if len(keyLines) > 0 {
			rClearKey = setupRow{
				label:  "清空 SSH 公钥",
				detail: fmt.Sprintf("移除全部 %d 条公钥", len(keyLines)),
				help:   "移除当前已配置的全部 SSH 公钥（保存后生效）。",
				kind:   rowDanger,
				run: func() {
					u.confirm("清空 SSH 公钥", fmt.Sprintf("保存后将从恢复系统移除全部 %d 条已配置公钥。", len(keyLines)), func() {
						c.Keys = ""
						u.showManagement()
					})
				},
			}
		}

		rows = append(rows, rEnable, rPort, rPw, rAddKey, rClearKey)
	}
	if len(rows) == 0 {
		rows = append(rows, setupRow{label: "管理设置不可用", kind: rowInfo})
	}
	hint := m.base.Message
	if hint == "" {
		if m.base.Persistent {
			hint = "修改暂存为草稿，按 F10 保存并持久化写入配置区。"
		} else {
			hint = "当前介质未配置持久区，管理设置仅在本次启动中生效。"
		}
	}
	u.define(hint, rows...)
}
