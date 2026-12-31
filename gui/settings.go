package gui

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/veypi/aic-pod/client-bridge"
	"github.com/veypi/aic-pod/core/cfg"
)

// sourceURL 是开源地址。
const sourceURL = "https://github.com/veypi/aic-pod"

var (
	settingsWin atomic.Pointer[mygo.Window]
	settingsMu  sync.Mutex
)

var (
	settingsPage   = s.Of(s.Width(s.Fill), s.Height(s.Fill), s.Background(s.LightDark(brandField, s.Hex("#000000"))))
	settingsShell  = s.Of(s.Width(s.Fill), s.Gap(18), s.Padding(6, 22, 32, 22))
	settingsTop    = s.Of(s.Width(s.Fill), s.Height(40), s.Align(s.Center), s.Gap(8))
	settingsTitle  = s.Of(s.FontSize(16), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text))
	settingsHead   = s.Of(s.FontSize(13), s.TextColor(s.Palette.TextMuted), s.Padding(0, 4, 0, 4))
	settingsCard   = s.Of(s.Width(s.Fill), s.Radius(10), s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Background(brandSurface))
	settingsLine   = s.Of(s.Width(s.Fill), s.MinHeight(44), s.Padding(10, 14, 10, 14), s.Align(s.Center), s.Gap(12))
	settingsBody   = s.Of(s.Width(s.Fill), s.Padding(12, 14, 12, 14), s.Gap(10))
	settingsLabel  = s.Of(s.FontSize(14), s.TextColor(s.Palette.Text), s.NoShrink(true))
	settingsValue  = s.Of(s.FontSize(14), s.TextColor(s.Palette.TextMuted))
	settingsNote   = s.Of(s.Width(s.Fill), s.FontSize(13), s.TextColor(s.Palette.Danger))
	settingsHint   = s.Of(s.Width(s.Fill), s.FontSize(12), s.TextColor(s.Palette.TextMuted))
	settingsInput  = s.Of(loginInput, s.Height(40))
	settingsAction = s.Of(s.Height(40), s.Padding(0, 16, 0, 16), s.Radius(10), s.Align(s.Center), s.Justify(s.Center), s.Gap(8),
		s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Background(s.Transparent), s.FontSize(14), s.TextColor(s.Palette.Text), s.Hover(s.BorderColor(s.Palette.Text)))
	settingsDanger = s.Of(settingsAction, s.Width(s.Fill), s.TextColor(s.Palette.Danger))
)

// openSettings 显示原生设置窗：登录窗的齿轮、托盘与平台页 aicHost settings_open 都进这里
// （与登录窗同级）。关掉即销毁、指针随之清空；下次打开按当时的登录态与服务器重搭。
func openSettings() {
	settingsMu.Lock()
	defer settingsMu.Unlock()
	if w := settingsWin.Load(); w != nil && !w.IsDestroyed() {
		w.Restore()
		w.Show()
		w.Focus()
		return
	}
	win := mygo.NewWindow(mygo.WindowOptions{
		Title:     "ivec ai",
		Frameless: true,
		Width:     420,
		Height:    620,
		MinWidth:  360,
		MinHeight: 480,
		StateKey:  "settings",
		Content:   ui.View(settingsView),
	})
	win.OnClosed(func() { settingsWin.CompareAndSwap(win, nil) })
	settingsWin.Store(win)
}

func closeSettings() {
	settingsMu.Lock()
	defer settingsMu.Unlock()
	if w := settingsWin.Swap(nil); w != nil && !w.IsDestroyed() {
		w.Destroy()
	}
}

// setPreference 改一项设备偏好：与平台页 aicHost theme_* / locale_* 同一入口（校验、落盘、广播）。
func setPreference(kind, value string) error {
	_, err := appHost.setPreference(kind, json.RawMessage(`{"value":`+strconv.Quote(value)+`}`))
	return err
}

// reconnect 切到新的平台地址：分层配置切换（各服务器身份与授权各自保留，不串权限），
// 重启执行层并按新服务器重建 web 会话；地址没变返回 false。
func reconnect(raw string, t func(string) string) (bool, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return false, errors.New(t("settings.invalid_server"))
	}
	before := cfg.Global.Host
	next, err := cfg.SwitchServer(raw)
	if err != nil {
		return false, errors.New(t("settings.invalid_server"))
	}
	if next.Host == before {
		return false, nil // 地址没变
	}
	*cfg.Global = *next
	restartWorkspace()
	return true, nil
}

// settingsView 只在窗口打开时跑一次；变化的值由信号驱动。
func settingsView() {
	c := ui.Current()
	assets := loginAssetsOnce()
	lang := loginLang()
	t := func(key string) string { return clientbridge.T(lang, key) }

	server := ui.NewSignal(cfg.Global.Host)
	theme := ui.NewSignal(appHost.preference("theme"))
	locale := ui.NewSignal(appHost.preference("locale"))
	signedIn := ui.NewSignal(appAuth.signedIn())
	busy := ui.NewSignal(false)
	failure := ui.NewSignal("")
	docs := ui.NewSignalFunc([]legalDoc(nil), nil)
	// 历史服务器（servers/ 存档）：地址栏下方的可点列表，点击即填入并切换。
	history := ui.NewSignalFunc([]cfg.ServerInfo(nil), nil)

	// 本机配置：运行三项 + 四张访问授权表（规则行带稳定 ID，重排 / 删除时输入框不重建）。
	snap := cfg.SettingsSnapshot()
	workDir := ui.NewSignal(snap.WorkDir)
	execTimeout := ui.NewSignal(snap.ExecTimeout)
	homePath := ui.NewSignal(snap.HomePath)
	saved := ui.NewSignal(false)
	nextID := 0
	policy := map[string]*ui.Signal[string]{}
	rules := map[string]*ui.Signal[[]grantRule]{}
	rowText := map[int]*ui.Signal[string]{}
	for kind, p := range map[string]string{"exec": snap.ExecPolicy, "fs": snap.FsPolicy, "net": snap.NetPolicy, "ssh": snap.SshPolicy} {
		policy[kind] = ui.NewSignal(p)
	}
	for kind, list := range map[string][]string{"exec": snap.ExecRules, "fs": snap.FsRules, "net": snap.NetRules, "ssh": snap.SshRules} {
		rows := make([]grantRule, 0, len(list))
		for _, text := range list {
			nextID++
			rows = append(rows, grantRule{ID: nextID, Text: text})
		}
		rules[kind] = ui.NewSignalFunc(rows, nil)
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_, legal, _ := appAuth.fetchConfig(ctx)
		c.Post(func() { docs.Set(legal) })
	}()
	go func() {
		list, _ := cfg.ListServers()
		c.Post(func() { history.Set(list) })
	}()

	open := func(url string) { c.OpenURL(url) }
	save := func() {
		if busy.Get() {
			return
		}
		busy.Set(true)
		failure.Set("")
		go func() {
			switched, err := reconnect(server.Get(), t)
			c.Post(func() {
				busy.Set(false)
				switch {
				case err != nil:
					failure.Set(err.Error())
				case switched:
					// 换了服务器：restartWorkspace 已按新地址重建工作区与登录窗，设置窗收起即可。
					closeSettings()
				default:
					signedIn.Set(appAuth.signedIn())
				}
			})
		}()
	}
	pick := func(kind string, sig *ui.Signal[string], apply func(string)) func(string) {
		return func(v string) {
			if err := setPreference(kind, v); err != nil {
				failure.Set(t("settings.operation_failed"))
				return
			}
			sig.Set(v)
			apply(v)
		}
	}
	// rebuild：界面语言变了，原生窗口按新语言重搭（文案在搭视图时取）。
	rebuild := func() {
		hadLogin := loginWin.Load() != nil && !loginWin.Load().IsDestroyed()
		closeSettings()
		if hadLogin {
			resetLogin()
		}
		openSettings()
	}
	status := func(yes, no string) func() string {
		return func() string {
			if signedIn.Get() {
				return t(yes)
			}
			return t(no)
		}
	}

	// ruleSig 取一行的输入框信号；行被重建时沿用，已输入的文本不丢。
	ruleSig := func(r grantRule) *ui.Signal[string] {
		sig, ok := rowText[r.ID]
		if !ok {
			sig = ui.NewSignal(r.Text)
			rowText[r.ID] = sig
		}
		return sig
	}
	changeRules := func(kind string, f func([]grantRule) []grantRule) {
		rules[kind].Set(f(append([]grantRule(nil), rules[kind].Get()...)))
	}
	indexOf := func(list []grantRule, id int) int {
		for i, r := range list {
			if r.ID == id {
				return i
			}
		}
		return -1
	}
	addRule := func(kind string) {
		nextID++
		changeRules(kind, func(l []grantRule) []grantRule {
			return append([]grantRule{{ID: nextID}}, l...) // 新行插表头：优先级最高
		})
	}
	collect := func() cfg.SettingsUpdate {
		grants := map[string]grantForm{}
		for _, kind := range grantKinds {
			list := rules[kind].Get()
			texts := make([]string, 0, len(list))
			for _, r := range list {
				texts = append(texts, ruleSig(r).Get())
			}
			grants[kind] = grantForm{Policy: policy[kind].Get(), Rules: texts}
		}
		return settingsUpdate(workDir.Get(), execTimeout.Get(), homePath.Get(), grants)
	}
	saveLocal := func() {
		if busy.Get() {
			return
		}
		busy.Set(true)
		failure.Set("")
		saved.Set(false)
		upd := collect()
		go func() {
			err := applySettings(upd)
			c.Post(func() {
				busy.Set(false)
				if err != nil {
					failure.Set(t("settings.save_failed") + "：" + err.Error())
					return
				}
				saved.Set(true)
			})
		}()
	}
	ruleRow := func(kind string, r grantRule) {
		ui.Row().Style(s.Of(s.Width(s.Fill), s.Gap(4), s.Align(s.Center))).Children(func() {
			ui.TextInput(ruleSig(r)).Placeholder(t("settings.rule_ph_" + kind)).Style(s.Of(settingsInput, s.Width(s.Auto), s.Grow(1)))
			loginIconButton(assets.up, func() {
				changeRules(kind, func(l []grantRule) []grantRule {
					if i := indexOf(l, r.ID); i > 0 {
						l[i], l[i-1] = l[i-1], l[i]
					}
					return l
				})
			})
			loginIconButton(assets.down, func() {
				changeRules(kind, func(l []grantRule) []grantRule {
					if i := indexOf(l, r.ID); i >= 0 && i < len(l)-1 {
						l[i], l[i+1] = l[i+1], l[i]
					}
					return l
				})
			})
			loginIconButton(assets.close, func() {
				changeRules(kind, func(l []grantRule) []grantRule {
					if i := indexOf(l, r.ID); i >= 0 {
						l = append(l[:i:i], l[i+1:]...)
					}
					return l
				})
				delete(rowText, r.ID)
			})
		})
	}

	ui.ScrollView().Style(settingsPage).Children(func() {
		ui.Column().Style(settingsShell).Children(func() {
			ui.Row().DragWindow().Style(settingsTop).Children(func() {
				ui.Text(t("settings.title")).Style(settingsTitle)
				ui.Spacer()
				loginIconButton(assets.close, func() { mygo.CurrentWindow().Close() })
			})
			settingsSection(t("settings.server"),
				func() {
					ui.Column().Style(settingsBody).Children(func() {
						ui.Text(t("settings.server_address")).Style(settingsLabel)
						ui.TextInput(server).Placeholder("https://ivec-ai.com").Style(loginInput)
						ui.For(history, func(sv cfg.ServerInfo) string { return sv.Key }, func(sv cfg.ServerInfo) {
							loginTextButton(sv.Host, loginLink, func() {
								server.Set(sv.Host)
								save()
							})
						})
						ui.ButtonBase().Style(settingsAction).OnClick(save).Children(func() {
							ui.Show(busy, func() { ui.Spinner().Style(s.Width(14), s.Height(14)) })
							ui.Text(t("settings.save_reconnect"))
						})
					})
				},
				settingsRow(t("settings.connection"), func() {
					ui.Text(status("settings.connected", "settings.not_signed_in")).Style(settingsValue)
				}),
			)
			settingsSection(t("settings.appearance"),
				settingsPicker(t("settings.theme"), theme, []segment{
					{themeAuto, t("settings.follow_system")}, {themeLight, t("settings.light")}, {themeDark, t("settings.dark")},
				}, pick("theme", theme, applyTheme)),
				settingsPicker(t("settings.language"), locale, []segment{
					{localeSystem, t("settings.follow_system")}, {localeZhCN, t("settings.chinese")}, {localeEnUS, t("settings.english")},
				}, pick("locale", locale, func(string) { c.Post(rebuild) })),
			)
			settingsSection(t("settings.account"),
				settingsRow(t("settings.account"), func() {
					ui.Text(status("settings.signed_in", "settings.not_signed_in")).Style(settingsValue)
				}),
			)
			ui.Show(signedIn, func() {
				ui.ButtonBase().Style(settingsDanger).OnClick(func() {
					c.Post(func() {
						closeSettings()
						signOutAll()
					})
				}).Children(func() {
					ui.Text(t("settings.sign_out"))
				})
			})
			settingsSection(t("settings.runtime"), func() {
				ui.Column().Style(settingsBody).Children(func() {
					settingsField(t("settings.work_dir"), workDir, t("settings.work_dir_ph"))
					settingsField(t("settings.exec_timeout"), execTimeout, t("settings.exec_timeout_ph"))
					settingsField(t("settings.home_path"), homePath, t("settings.home_path_ph"))
				})
			})
			if permRows := settingsPermissionRows(c, t, failure); len(permRows) > 0 {
				settingsSection(t("settings.permissions"), permRows...)
			}
			settingsSection(t("settings.grants"), func() {
				ui.Column().Style(settingsBody).Children(func() {
					ui.Text(t("settings.grants_hint")).Style(settingsHint)
					for _, kind := range grantKinds {
						kind := kind
						ui.Column().Style(s.Of(s.Width(s.Fill), s.Gap(8))).Children(func() {
							ui.Row().Style(s.Of(s.Width(s.Fill), s.Align(s.Center), s.Gap(8))).Children(func() {
								ui.Text(t("settings.grant_" + kind)).Style(settingsLabel)
								ui.Spacer()
								loginTextButton(t("settings.add"), loginLink, func() { addRule(kind) })
								ui.Row().Style(s.Width(168)).Children(func() {
									segmented(policy[kind], []segment{{cfg.PolicyDeny, t("settings.policy_deny")}, {cfg.PolicyOpen, t("settings.policy_open")}}, func(v string) { policy[kind].Set(v) })
								})
							})
							ui.For(rules[kind], func(r grantRule) int { return r.ID }, func(r grantRule) { ruleRow(kind, r) })
						})
					}
					ui.ButtonBase().Style(s.Of(settingsAction, s.Width(s.Fill))).OnClick(saveLocal).Children(func() {
						ui.Show(busy, func() { ui.Spinner().Style(s.Width(14), s.Height(14)) })
						ui.Text(t("settings.save"))
					})
					ui.Show(saved, func() { ui.Text(t("settings.saved")).Style(settingsValue) })
				})
			})
			ui.Show(func() bool { return len(docs.Get()) > 0 }, func() {
				settingsSection(t("settings.privacy"), func() {
					ui.For(docs, func(d legalDoc) string { return d.Kind }, func(d legalDoc) {
						doc := d
						settingsLinkRow(t("login."+doc.Kind), func() { open(doc.URL) })()
					})
				})
			})
			settingsSection(t("settings.about"),
				settingsRow(t("settings.version"), func() { ui.Text(cfg.Version).Style(settingsValue) }),
				settingsRow(t("settings.license"), func() { ui.Text("MIT").Style(settingsValue) }),
				settingsLinkRow(t("settings.open_source"), func() { open(sourceURL) }),
			)
			ui.Show(func() bool { return failure.Get() != "" }, func() {
				ui.Text(failure).Style(settingsNote)
			})
		})
	})
}

// settingsSection 是一段设置：标题 + 卡片里的若干行。
func settingsSection(title string, rows ...func()) {
	ui.Column().Style(s.Of(s.Width(s.Fill), s.Gap(8))).Children(func() {
		ui.Text(title).Style(settingsHead)
		ui.Column().Style(settingsCard).Children(func() {
			for i, row := range rows {
				if i > 0 {
					ui.Divider()
				}
				row()
			}
		})
	})
}

// settingsRow 是「标签 —— 值」一行；value 搭右侧内容。
func settingsRow[V ui.StringValue](label V, value func()) func() {
	return func() {
		ui.Row().Style(settingsLine).Children(func() {
			ui.Text(label).Style(settingsLabel)
			ui.Spacer()
			value()
		})
	}
}

// settingsLinkRow 是整行可点、点了开外部链接的一行。
func settingsLinkRow(label string, open func()) func() {
	return func() {
		ui.ButtonBase().Style(settingsLine).OnClick(open).Children(func() {
			ui.Text(label).Style(settingsLabel)
			ui.Spacer()
			ui.Text("›").Style(settingsValue)
		})
	}
}

// settingsPicker 是「标签 + 分段选择」一行。
func settingsPicker(label string, current *ui.Signal[string], items []segment, pick func(string)) func() {
	return func() {
		ui.Column().Style(settingsBody).Children(func() {
			ui.Text(label).Style(settingsLabel)
			segmented(current, items, pick)
		})
	}
}

// settingsField 是「标签 + 输入框」一组。
func settingsField(label string, sig *ui.Signal[string], placeholder string) {
	ui.Column().Style(s.Of(s.Width(s.Fill), s.Gap(6))).Children(func() {
		ui.Text(label).Style(settingsLabel)
		ui.TextInput(sig).Placeholder(placeholder).Style(settingsInput)
	})
}
