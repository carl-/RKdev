package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

type setupTestTransport func(*http.Request) (*http.Response, error)

func (f setupTestTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func setupTestResponse(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}
}

func setupTestUI(t *testing.T) *setupUI {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	return newSetupUI(ctx, nil)
}

func completeSetupUntil(t *testing.T, u *setupUI, ready func() bool) {
	t.Helper()
	for !ready() {
		select {
		case done := <-u.completed:
			done()
		case <-u.ctx.Done():
			t.Fatal("display work did not complete")
		}
	}
}

func TestSetupWaitsForOverview(t *testing.T) {
	u := setupTestUI(t)
	first, release := make(chan struct{}), make(chan struct{})
	n := 0
	u.client.Transport = setupTestTransport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/api/profile":
			n++
			if n == 1 {
				close(first)
				return setupTestResponse(503, `{"error":"starting"}`), nil
			}
			select {
			case <-release:
				return setupTestResponse(200, `{"board":"Test board"}`), nil
			case <-r.Context().Done():
				return nil, r.Context().Err()
			}
		case "/api/cpu", "/api/network":
			return setupTestResponse(200, "{}"), nil
		case "/api/emmc":
			return setupTestResponse(500, `{"error":"unavailable"}`), nil
		default:
			return nil, fmt.Errorf("unexpected request %s", r.URL.Path)
		}
	})
	type result struct {
		overview setupOverview
		err      error
	}
	ready := make(chan result, 1)
	go func() {
		v, err := u.awaitOverview()
		ready <- result{v, err}
	}()
	select {
	case <-first:
	case <-u.ctx.Done():
		t.Fatal("overview was not requested")
	}
	select {
	case <-ready:
		t.Fatal("overview returned before recovery was ready")
	case <-time.After(300 * time.Millisecond):
	}
	close(release)
	select {
	case v := <-ready:
		if v.err != nil || v.overview.profile.Board != "Test board" || v.overview.emmcErr == nil {
			t.Fatalf("unexpected overview: %+v", v)
		}
	case <-u.ctx.Done():
		t.Fatal("overview was not ready after the service started")
	}
}

func TestSetupOverviewShowsProcessorTemperatureInItsOwnRow(t *testing.T) {
	u := setupTestUI(t)
	u.showOverview(setupOverview{
		profile: setupProfile{Board: "Test board", Profile: "emmc"},
		cpu:     CpuInfo{Model: "ARMv8 Processor", Cores: 8, Temp: "45.3°C"},
	})
	var processor, temperature string
	for _, row := range u.rows {
		switch row.label {
		case "处理器":
			processor = row.detail
		case "处理器温度":
			temperature = row.detail
		}
	}
	if processor != "ARMv8 Processor  /  8 核" {
		t.Fatalf("processor row includes unrelated data: %q", processor)
	}
	if temperature != "45.3°C" {
		t.Fatalf("processor temperature is incomplete: %q", temperature)
	}
}

func TestSetupNetworkSlowPollStillAllowsKeys(t *testing.T) {
	u := setupTestUI(t)
	started, release := make(chan struct{}), make(chan struct{})
	u.client.Transport = setupTestTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/api/network/config" {
			close(started)
			select {
			case <-release:
				return setupTestResponse(200, `{"ready":true,"supported":true,"config":{"wan":{"mode":"off"}}}`), nil
			case <-r.Context().Done():
				return nil, r.Context().Err()
			}
		}
		return setupTestResponse(200, "{}"), nil
	})
	u.enter(setupPageNetwork)
	select {
	case <-started:
	case <-u.ctx.Done():
		t.Fatal("network status was not requested")
	}
	u.updateNetwork()
	u.key("Down")
	if u.selected != 1 {
		t.Fatal("network selection did not move during the status read")
	}
	u.key("Right")
	if u.page != setupPageManagement {
		t.Fatal("could not leave the network page during the status read")
	}
	u.key("Right")
	if u.page != setupPageFlash {
		t.Fatal("could not switch to firmware flash")
	}
	close(release)
	completeSetupUntil(t, u, func() bool {
		return !u.network.io.reading && !u.management.io.reading && !u.mediaListIO.reading && !u.mediaJobIO.reading
	})
	if u.page != setupPageFlash {
		t.Fatal("an earlier status result changed the current page")
	}
}

func TestSetupBootDraftRanksSurviveReloadAndCanBeDiscarded(t *testing.T) {
	u := setupTestUI(t)
	base := []string{"emmc", "usb", "nvme"}
	u.client.Transport = setupTestTransport(func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodGet {
			t.Error("editing sent a write request")
			return setupTestResponse(500, "{}"), nil
		}
		if r.URL.Path == "/api/setup/boot" {
			return setupTestResponse(200, `{"Revision":"test", "Order":["emmc","usb","nvme"],"Available":["emmc","usb","nvme","recovery"]}`), nil
		}
		return setupTestResponse(200, "{}"), nil
	})
	u.enter(setupPageBoot)
	completeSetupUntil(t, u, func() bool { return !u.bootIO.reading })
	u.key("Down")
	u.key("+")
	if u.selected != 0 || !slices.Equal(u.boot.edit.Order, []string{"usb", "emmc", "nvme"}) {
		t.Fatalf("plus did not move USB up: %v (selected %d)", u.boot.edit.Order, u.selected)
	}
	u.key("-")
	if u.selected != 1 || !slices.Equal(u.boot.edit.Order, base) {
		t.Fatalf("minus did not move USB back down: %v", u.boot.edit.Order)
	}
	u.key("Down")
	u.key("Enter")
	u.key("Home")
	u.key("Enter")
	want := []string{"nvme", "emmc", "usb"}
	u.key("Right")
	u.key("Left")
	u.key("F5")
	completeSetupUntil(t, u, func() bool { return !u.bootIO.reading && !u.network.io.reading })
	if !slices.Equal(u.boot.edit.Order, want) || !slices.Equal(u.boot.base.Order, base) {
		t.Fatalf("rank dialog or reload lost the draft: %v, saved %v", u.boot.edit.Order, u.boot.base.Order)
	}
	u.key("Escape")
	u.key("End")
	u.key("Enter")
	u.key("Enter")
	if u.page != setupPageExit || len(u.changes()) != 0 || !slices.Equal(u.boot.edit.Order, base) {
		t.Fatal("discard did not restore the saved boot order")
	}
}

func TestSetupSaveAndRevert(t *testing.T) {
	for _, revert := range []bool{false, true} {
		t.Run(fmt.Sprintf("revert=%t", revert), func(t *testing.T) {
			u := setupTestUI(t)
			writes := make(chan string, 8)
			deadline := time.Now().Add(time.Minute).UTC().Format(time.RFC3339Nano)
			var networkReverted bool
			u.client.Transport = setupTestTransport(func(r *http.Request) (*http.Response, error) {
				p := r.URL.Path
				switch {
				case r.Method == http.MethodGet:
					switch p {
					case "/api/network/config":
						if networkReverted {
							return setupTestResponse(200, `{"persistent":true,"message":"restored"}`), nil
						}
						return setupTestResponse(200, fmt.Sprintf(`{"persistent":true,"trial":{"id":"net","status":"ready","deadline":%q}}`, deadline)), nil
					case "/api/setup/firewall":
						return setupTestResponse(200, fmt.Sprintf(`{"persistent":true,"trial":{"id":"fw","status":"ready","deadline":%q}}`, deadline)), nil
					}
				case p == "/api/network/config":
					var req struct{ Action string }
					_ = json.NewDecoder(r.Body).Decode(&req)
					writes <- "net:" + req.Action
					if req.Action == "apply" {
						return setupTestResponse(200, fmt.Sprintf(`{"id":"net","status":"applying","deadline":%q}`, deadline)), nil
					}
					networkReverted = req.Action == "revert"
				case p == "/api/setup/firewall":
					var req setupFirewallEdit
					_ = json.NewDecoder(r.Body).Decode(&req)
					if !req.Config.Enabled || len(req.Config.Rules) != 2 {
						t.Error("firewall draft was not sent as a batch")
					}
					writes <- "firewall:start"
					return setupTestResponse(200, fmt.Sprintf(`{"id":"fw","status":"applying","deadline":%q}`, deadline)), nil
				case p == "/api/firewall/trial":
					writes <- "firewall:confirm"
				case p == "/api/management":
					var req managementEdit
					_ = json.NewDecoder(r.Body).Decode(&req)
					if req.SSH == nil || req.SSH.Port != 2222 || req.Account == nil || req.Account.Username != "operator" {
						t.Error("SSH and account were not saved together")
					}
					writes <- "management:save"
					return setupTestResponse(200, `{"persistent":true,"username":"operator","ssh":{"port":2222,"enabled":true,"password":true}}`), nil
				case p == "/api/setup/boot":
					var req setupBootEdit
					_ = json.NewDecoder(r.Body).Decode(&req)
					if !slices.Equal(req.Order, []string{"usb", "emmc"}) || req.Vars["console"] != "serial" {
						t.Error("boot order and environment changes were not sent together")
					}
					writes <- "boot:save"
				default:
					t.Errorf("unexpected request: %s %s", r.Method, p)
				}
				return setupTestResponse(200, `{"message":"ok"}`), nil
			})
			u.page = setupPageExit
			u.network.draft.WAN.Mode = "dhcp"
			u.firewall.draft = firewallSave{true, []firewallRule{{Chain: "input", Action: "ACCEPT"}, {Chain: "forward", Action: "REJECT"}}}
			u.management.reset(managementState{Persistent: true, Username: "root", SSH: &sshConfig{Port: 22, Enabled: true, Password: true}})
			u.management.ssh.Port = 2222
			u.management.account = accountEdit{Username: "operator", Password: "test password"}
			u.boot.edit = setupBootEdit{Order: []string{"usb", "emmc"}, Vars: map[string]string{"console": "serial"}}
			u.showExit()
			u.key("F10")
			u.key("Escape")
			u.key("Down")
			u.key("Enter")
			if len(writes) != 0 || u.save != nil {
				t.Fatal("settings were written without accepting the save dialog")
			}
			u.key("Enter")
			completeSetupUntil(t, u, func() bool { return u.save != nil && u.save.trial.Status == "ready" })
			if revert {
				u.key("Escape")
				completeSetupUntil(t, u, func() bool { return !u.save.busy })
				u.update()
				completeSetupUntil(t, u, func() bool { return u.save == nil })
				if len(u.changes()) != 4 || !strings.Contains(u.message, "restored") {
					t.Fatal("revert did not retain all drafts")
				}
			} else {
				u.finishSetupTrial(true)
				completeSetupUntil(t, u, func() bool {
					return u.save != nil && u.save.step == setupSaveFirewall && u.save.trial.Status == "ready"
				})
				u.finishSetupTrial(true)
				completeSetupUntil(t, u, func() bool { return u.save == nil })
				if len(u.changes()) != 0 {
					t.Fatal("save left confirmed values marked as unsaved")
				}
			}
			var got []string
			for len(writes) > 0 {
				got = append(got, <-writes)
			}
			want := []string{"net:apply", "net:revert"}
			if !revert {
				want = []string{"net:apply", "net:confirm", "firewall:start", "firewall:confirm", "management:save", "boot:save"}
			}
			if !slices.Equal(got, want) {
				t.Fatalf("write sequence = %v, want %v", got, want)
			}
		})
	}
}

func TestSetupDiscardAccount(t *testing.T) {
	u := setupTestUI(t)
	u.page = setupPageExit
	u.management.reset(managementState{Username: "root"})
	u.management.account = accountEdit{Username: "operator", Password: "test password"}
	u.discardPrompt(false)
	u.key("Enter")
	if u.management.changed() || u.management.account != (accountEdit{Username: "root"}) {
		t.Fatal("discard left the account draft in memory")
	}
}

func TestSetupConsoleKeys(t *testing.T) {
	for sequence, want := range map[string]string{
		"\x1b[1~": "Home", "\x1b[4~": "End", "\x1b[21~": "F10",
		"\x1bOk": "+", "\x1bOm": "-", "\x1bOM": "Enter",
		"\x1b[Z": "ShiftTab",
	} {
		if got, size := setupKey([]byte(sequence), false); got != want || size != len(sequence) {
			t.Fatalf("setupKey(%q) = %q, %d", sequence, got, size)
		}
	}
}

func TestSetupSubpageLeftReturnsInsteadOfSwitchingTab(t *testing.T) {
	u := setupTestUI(t)
	u.trial = setupNetState{
		Supported: true,
		Ready:     true,
		Config: networkConfig{
			WAN: wanConfig{Mode: "dhcp", Port: "eth0"},
			LAN: lanConfig{Address: "192.168.88.1/24"},
		},
	}
	u.network.base = u.trial.Config
	u.network.draft = u.trial.Config
	u.network.loaded = true
	u.page = setupPageNetwork
	u.showNetwork()

	// Enter WAN subpage with Enter
	u.key("Enter")
	if u.page != setupPageNetwork || u.group != "WAN" {
		t.Fatalf("Enter on WAN row did not enter WAN subpage: page=%d group=%q", u.page, u.group)
	}
	// Left inside subpage returns to top-level Network, NOT Boot tab
	u.key("Left")
	if u.page != setupPageNetwork || u.group != "" {
		t.Fatalf("Left inside subpage did not return to top-level Network: page=%d group=%q", u.page, u.group)
	}
	// ShiftTab switches to previous top-level tab
	u.key("ShiftTab")
	if u.page != setupPageBoot {
		t.Fatalf("ShiftTab did not switch to Boot tab: page=%d", u.page)
	}
}

func TestSetupBootSpaceTogglesItem(t *testing.T) {
	u := setupTestUI(t)
	u.boot.base = setupBootSnapshot{Order: []string{"emmc", "usb"}, Available: []string{"emmc", "usb"}}
	u.boot.edit = setupBootEdit{Order: []string{"emmc", "usb"}}
	u.page = setupPageBoot
	u.showBoot()

	u.key(" ")
	if !slices.Equal(u.boot.edit.Order, []string{"usb"}) {
		t.Fatalf("Space did not disable selected boot item: %v", u.boot.edit.Order)
	}
	// Select the now-disabled item (second row) and press Space to re-enable
	u.selected = 1
	u.key(" ")
	if !slices.Equal(u.boot.edit.Order, []string{"usb", "emmc"}) {
		t.Fatalf("Space did not re-enable boot item: %v", u.boot.edit.Order)
	}
}

func TestSetupManagementPortValidation(t *testing.T) {
	u := setupTestUI(t)
	u.management.reset(managementState{
		Persistent: true,
		Username:   "root",
		SSH:        &sshConfig{Port: 22, Enabled: true, Password: true},
	})
	u.management.loaded = true
	u.page = setupPageManagement
	u.showManagement()

	// Find SSH port row
	portIdx := -1
	for i, row := range u.rows {
		if row.label == "SSH 监听端口" {
			portIdx = i
			break
		}
	}
	if portIdx < 0 {
		t.Fatal("SSH 监听端口 row not found")
	}
	u.selected = portIdx
	u.key("Enter")
	if u.dialog == nil {
		t.Fatal("Enter on SSH port did not open input dialog")
	}
	u.dialog.value = "70000"
	u.key("Enter")
	if u.management.ssh.Port != 22 || u.message == "" {
		t.Fatalf("invalid port was accepted: port=%d msg=%q", u.management.ssh.Port, u.message)
	}
	u.key("Enter")
	u.dialog.value = "2222"
	u.key("Enter")
	if u.management.ssh.Port != 2222 {
		t.Fatalf("valid port was not applied: port=%d", u.management.ssh.Port)
	}
}

func TestSetupLogoAreaScale(t *testing.T) {
	p, err := newSetupPainter()
	if err != nil {
		t.Fatal(err)
	}
	if p.logo == nil {
		t.Fatal("newSetupPainter did not load res/boot-mark.png")
	}
	scaled := scaleImageArea(p.logo, 72, 72)
	if scaled == nil || scaled.Bounds().Dx() != 72 || scaled.Bounds().Dy() != 72 {
		t.Fatalf("unexpected scaled logo bounds: %v", scaled)
	}
	nonZero := 0
	for i := 3; i < len(scaled.Pix); i += 4 {
		if scaled.Pix[i] > 128 {
			nonZero++
		}
	}
	if nonZero < 500 {
		t.Fatalf("scaled logo has too few opaque pixels: %d", nonZero)
	}
}

func TestFramebufferOffscreenCompositeAndDim(t *testing.T) {
	p, err := newSetupPainter()
	if err != nil {
		t.Fatal(err)
	}
	u := setupTestUI(t)
	u.showOverview(setupOverview{profile: setupProfile{Board: "CTF3588", Profile: "emmc"}})
	u.paint(p)

	const w, h = 1920, 1080
	fb := &framebuffer{
		mem: make([]byte, w*h*4),
		v: fbVar{
			w: w, h: h, bpp: 32,
			red: fbField{16, 8, 0}, green: fbField{8, 8, 0}, blue: fbField{0, 8, 0}, alpha: fbField{24, 8, 0},
		},
		f: fbFix{line: w * 4, len: w * h * 4},
	}
	if err := fb.paint(p.image, p.logo, p.logoRect, false); err != nil {
		t.Fatal(err)
	}
	roiMean := func() float64 {
		var sum int
		const x0, y0, x1, y1 = 36, 18, 108, 90
		for y := y0; y < y1; y++ {
			for x := x0; x < x1; x++ {
				o := (y*w + x) * 4
				sum += int(fb.mem[o]) + int(fb.mem[o+1]) + int(fb.mem[o+2])
			}
		}
		return float64(sum) / float64((x1-x0)*(y1-y0)*3)
	}
	brightMean := roiMean()
	if brightMean < 60 {
		t.Fatalf("expected bright logo ROI mean, got %.2f", brightMean)
	}
	// Paint again with modal open -> logo must dim uniformly with backdrop
	u.confirm("Test", "Body", func() {})
	u.paint(p)
	if !p.logoDimmed {
		t.Fatal("expected p.logoDimmed=true when dialog is open")
	}
	if err := fb.paint(p.image, p.logo, p.logoRect, p.logoDimmed); err != nil {
		t.Fatal(err)
	}
	dimMean := roiMean()
	if dimMean >= brightMean*0.55 {
		t.Fatalf("expected dimmed logo ROI when modal open: bright=%.2f dim=%.2f", brightMean, dimMean)
	}
}
