package gui

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/veypi/aic-pod/client-bridge"
	"github.com/veypi/aic-pod/client-bridge/provider-icons"
	"github.com/veypi/aic-pod/core/cfg"
	"github.com/veypi/aic-pod/core/creds"
	pod "github.com/veypi/aic-pod/exec/pod"
	"github.com/veypi/aic-pod/mobile/brand"
	"github.com/veypi/vigo/logv"
)

var (
	loginWin atomic.Pointer[mygo.Window]
	loginMu  sync.Mutex
)

// 登录方式分段：密码 / 验证码。
const (
	modePassword = "password"
	modeCode     = "code"
)

// brandFont 与 brandGlyphs 是三方登录徽标用的 Font Awesome 6 Brands 字体与各提供商码点
// （与 iOS 端同一张表）。
const brandFont = "Font Awesome 6 Brands"

var brandGlyphs = map[string]rune{
	"google": 0xf1a0, "github": 0xf09b, "weixin": 0xf1d7, "apple": 0xf179, "microsoft": 0xf3ca,
	"twitter": 0xf099, "x-twitter": 0xe61b, "discord": 0xf392, "qq": 0xf1d6, "weibo": 0xf18a,
	"alipay": 0xf642, "gitlab": 0xf296, "facebook": 0xf39e, "linkedin": 0xf0e1, "amazon": 0xf270,
	"bitbucket": 0xf171, "steam": 0xf1b6, "twitch": 0xf1e8, "reddit": 0xf1a1, "git": 0xf1d3,
	"android": 0xf17b, "linux": 0xf17c, "windows": 0xf17a, "chrome": 0xf268, "edge": 0xf269,
}

// gearSVG 是设置齿轮（Feather icons 的 settings 轮廓，MIT）。
const gearSVG = `<svg viewBox="0 0 24 24" xmlns="http://www.w3.org/2000/svg" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="12" r="3"/><path d="M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 0 1 0 2.83 2 2 0 0 1-2.83 0l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 0 1-2 2 2 2 0 0 1-2-2v-.09A1.65 1.65 0 0 0 9 19.4a1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 0 1-2.83 0 2 2 0 0 1 0-2.83l.06-.06a1.65 1.65 0 0 0 .33-1.82 1.65 1.65 0 0 0-1.51-1H3a2 2 0 0 1-2-2 2 2 0 0 1 2-2h.09A1.65 1.65 0 0 0 4.6 9a1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 0 1 0-2.83 2 2 0 0 1 2.83 0l.06.06a1.65 1.65 0 0 0 1.82.33H9a1.65 1.65 0 0 0 1-1.51V3a2 2 0 0 1 2-2 2 2 0 0 1 2 2v.09a1.65 1.65 0 0 0 1 1.51 1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 0 1 2.83 0 2 2 0 0 1 0 2.83l-.06.06a1.65 1.65 0 0 0-.33 1.82V9a1.65 1.65 0 0 0 1.51 1H21a2 2 0 0 1 2 2 2 2 0 0 1-2 2h-.09a1.65 1.65 0 0 0-1.51 1z"/></svg>`

// loginAssets 是登录窗用到的解码资产（图标 SVG / 位图）。
// 解码要 MyGo 运行时，所以不能在包初始化时做——测试进程没有运行时会卡住；进视图时懒加载。
type loginAssets struct {
	minimise *ui.SVG
	close    *ui.SVG
	up       *ui.SVG
	down     *ui.SVG
	gear     *ui.SVG
	logo     *ui.Bitmap
	icons    map[string]providerIcon
}

var loginAssetsOnce = sync.OnceValue(loadLoginAssets)

func loadLoginAssets() loginAssets {
	a := loginAssets{
		minimise: ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" xmlns="http://www.w3.org/2000/svg"><path d="M3.5 8h9" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" fill="none"/></svg>`)),
		close:    ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" xmlns="http://www.w3.org/2000/svg"><path d="M4.2 4.2l7.6 7.6M11.8 4.2l-7.6 7.6" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" fill="none"/></svg>`)),
		gear:     ui.MustParseSVG([]byte(gearSVG)),
		up:       ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" xmlns="http://www.w3.org/2000/svg"><path d="M4 10l4-4 4 4" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" fill="none"/></svg>`)),
		down:     ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" xmlns="http://www.w3.org/2000/svg"><path d="M4 6l4 4 4-4" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" fill="none"/></svg>`)),
		icons:    map[string]providerIcon{},
	}
	if err := ui.RegisterFont(providericons.FABrands, brandFont); err != nil {
		logv.Warn().Msgf("register brand font: %v", err)
	}
	logo, err := ui.DecodeBitmapScaled(brand.AppIcon, 128)
	if err != nil {
		panic("gui: 应用图标无法解码：" + err.Error())
	}
	a.logo = logo
	for key, file := range map[string]string{
		"wechat": "wechat.svg", "weixin": "wechat.svg", "dingtalk": "dingtalk.svg", "feishu": "feishu.png",
	} {
		b, err := providericons.Files.ReadFile(file)
		if err != nil {
			continue
		}
		var icon providerIcon
		if strings.HasSuffix(file, ".svg") {
			icon.svg, _ = ui.ParseSVG(b)
		} else {
			icon.bmp, _ = ui.DecodeBitmapScaled(b, 64)
		}
		a.icons[key] = icon
	}
	return a
}

// 品牌色与 iOS 端 Theme.swift 同一套：单色系，浅底 #f1f8ff；主操作浅色用品牌黑、深色反相。
var (
	brandField = s.Hex("#f1f8ff")
	brandInk   = s.Hex("#111827")
)

// 表面色对齐平台 global.css：浅色卡片/输入框用第二背景 --bg-color-secondary
// （#f7fcff，浮在主背景 #f1f8ff 之上），hover 与分段控件轨道用第三背景
// （#e0edf3）；深色对应 --bg-color-secondary/tertiary（#1e293b / #334155）。
// MyGo 默认 Surface 是灰白 zinc 色（#f4f4f5），放在淡蓝底上发灰、不通透。
var (
	brandSurface      = s.LightDark(s.Hex("#f7fcff"), s.Hex("#1e293b"))
	brandSurfaceHover = s.LightDark(s.Hex("#e0edf3"), s.Hex("#334155"))
)

// 版式对齐 iOS 端 LoginView：28 横向留白、22 间距、64 图标、46 输入、48 主按钮。
var (
	loginPage  = s.Of(s.Width(s.Fill), s.Height(s.Fill), s.Background(s.LightDark(brandField, s.Hex("#000000"))))
	loginShell = s.Of(s.Width(s.Fill), s.Align(s.Center), s.Gap(22), s.Padding(6, 28, 40, 28))

	loginTop  = s.Of(s.Width(s.Fill), s.Height(36), s.Align(s.Center), s.Justify(s.End), s.Gap(4))
	loginIcon = s.Of(s.Width(30), s.Height(30), s.Radius(15), s.Align(s.Center), s.Justify(s.Center), s.TextColor(s.Palette.TextMuted),
		s.Hover(s.Background(brandSurfaceHover), s.TextColor(s.Palette.Text)))

	loginBrand    = s.Of(s.Align(s.Center), s.Gap(10))
	loginLogoSize = s.Of(s.Width(64), s.Height(64), s.Radius(16))
	loginName     = s.Of(s.FontSize(22), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text))
	loginSub      = s.Of(s.FontSize(13), s.TextColor(s.Palette.TextMuted))

	loginSocial = s.Of(s.Gap(10), s.Justify(s.Center))
	loginBadge  = s.Of(s.Width(44), s.Height(44), s.Radius(22), s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Background(s.Transparent),
		s.Align(s.Center), s.Justify(s.Center), s.Hover(s.BorderColor(s.Palette.Text)))
	loginBadgeLetter = s.Of(s.FontSize(15), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text))
	loginBadgeGlyph  = s.Of(s.Font(brandFont), s.FontSize(20), s.TextColor(s.Palette.Text))

	loginFields = s.Of(s.Width(s.Fill), s.Gap(10))
	loginInput  = s.Of(s.Width(s.Fill), s.Height(46), s.Radius(10), s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Background(brandSurface), s.FontSize(15))

	segmentTrack = s.Of(s.Width(s.Fill), s.Padding(3, 3, 3, 3), s.Radius(9), s.Background(brandSurfaceHover))
	segmentItem  = s.Of(s.Grow(1), s.Height(30), s.Radius(7), s.Align(s.Center), s.Justify(s.Center), s.FontSize(13))

	loginCodeRow   = s.Of(s.Width(s.Fill), s.Gap(8))
	loginCodeInput = s.Of(loginInput, s.Width(s.Auto), s.Grow(1))
	loginSend      = s.Of(s.Height(46), s.Padding(0, 14, 0, 14), s.Radius(10), s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Background(s.Transparent),
		s.FontSize(13), s.TextColor(s.Palette.Text), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center), s.Gap(6), s.Hover(s.BorderColor(s.Palette.Text)))

	loginLinks = s.Of(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween))
	loginLink  = s.Of(s.Background(s.Transparent), s.Padding(0), s.FontSize(13), s.TextColor(s.Palette.TextMuted), s.Hover(s.TextColor(s.Palette.Text)))

	loginConsent     = s.Of(s.Width(s.Fill), s.Gap(8), s.Align(s.Start))
	loginConsentText = s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
	loginConsentLink = s.Of(s.Background(s.Transparent), s.Padding(0), s.FontSize(12), s.TextColor(s.Palette.Text), s.Underline(true))

	loginError   = s.Of(s.Width(s.Fill), s.FontSize(13), s.TextColor(s.Palette.Danger))
	loginPrimary = s.Of(s.Width(s.Fill), s.Height(48), s.Radius(10), s.Align(s.Center), s.Justify(s.Center), s.Gap(8))
)

// openLogin 显示原生登录窗：没有登录态时的入口，也是 aicHost auth_open_login 的落点。
// 关掉即销毁、指针随之清空；下次打开按当时的登录方式与协议重搭。
func openLogin() {
	loginMu.Lock()
	defer loginMu.Unlock()
	if w := loginWin.Load(); w != nil && !w.IsDestroyed() {
		w.Restore()
		w.Show()
		w.Focus()
		return
	}
	win := mygo.NewWindow(mygo.WindowOptions{
		Title:     "ivec ai",
		Frameless: true,
		Width:     400,
		Height:    680,
		MinWidth:  360,
		MinHeight: 560,
		StateKey:  "login",
		Content:   ui.View(loginView),
	})
	win.OnClosed(func() { loginWin.CompareAndSwap(win, nil) })
	loginWin.Store(win)
}

// closeLogin 收起登录窗（登录成功 / 换服务器 / 换语言时）。
func closeLogin() {
	loginMu.Lock()
	defer loginMu.Unlock()
	if w := loginWin.Swap(nil); w != nil && !w.IsDestroyed() {
		w.Destroy()
	}
}

// resetLogin 按当前服务器与语言重搭登录窗（地址或界面语言变了）。
func resetLogin() {
	closeLogin()
	openLogin()
}

// loginView 只在窗口打开时跑一次；变化的值由信号驱动。
func loginView() {
	c := ui.Current()
	assets := loginAssetsOnce()
	lang := loginLang()
	t := func(key string) string { return clientbridge.T(lang, key) }

	conf := ui.NewSignalFunc(authConfig{PasswordLogin: true}, nil)
	mode := ui.NewSignal(modePassword)
	registering := ui.NewSignal(false)
	username := ui.NewSignal("")
	password := ui.NewSignal("")
	confirm := ui.NewSignal("")
	target := ui.NewSignal("")
	code := ui.NewSignal("")
	email := ui.NewSignal("")
	emailCode := ui.NewSignal("")
	phone := ui.NewSignal("")
	phoneCode := ui.NewSignal("")
	showPassword := ui.NewSignal(false)
	busy := ui.NewSignal(false)
	sending := ui.NewSignal(false)
	failure := ui.NewSignal("")
	connErr := ui.NewSignal("")
	loading := ui.NewSignal(false)
	docs := ui.NewSignalFunc([]legalDoc(nil), nil)
	agreed := ui.NewSignal(false)
	providers := ui.NewSignalFunc([]provider(nil), nil)

	// reload 异步刷新登录方式、三方提供商与协议；表单首帧已按默认密码登录渲染，
	// 服务器不可达时在顶部给出网络错误与重连入口，不把用户卡在空白壳上等超时。
	reload := func() {
		if loading.Get() {
			return
		}
		loading.Set(true)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			ac, legal, err := appAuth.fetchConfig(ctx)
			if err != nil {
				c.Post(func() {
					loading.Set(false)
					conf.Set(authConfig{PasswordLogin: true})
					docs.Set(nil)
					providers.Set(nil)
					connErr.Set(t("native.network_error"))
				})
				return
			}
			list, _ := appAuth.providers(ctx)
			c.Post(func() {
				loading.Set(false)
				conf.Set(ac)
				docs.Set(legal)
				agreed.Set(loadConsent().covers(legal))
				providers.Set(list)
				connErr.Set("")
			})
		}()
	}
	reload()

	filled := func(v *ui.Signal[string]) bool { return strings.TrimSpace(v.Get()) != "" }
	canSubmit := func() bool {
		if busy.Get() || (len(docs.Get()) > 0 && !agreed.Get()) {
			return false
		}
		ac := conf.Get()
		switch {
		case registering.Get():
			if !filled(username) || password.Get() == "" || password.Get() != confirm.Get() {
				return false
			}
			if ac.RequireEmail && (!filled(email) || !filled(emailCode)) {
				return false
			}
			return !ac.RequirePhone || (filled(phone) && filled(phoneCode))
		case mode.Get() == modeCode:
			return filled(target) && filled(code)
		default:
			return filled(username) && password.Get() != ""
		}
	}
	submit := func() {
		if !canSubmit() {
			return
		}
		f := loginForm{
			Register: registering.Get(), Code: mode.Get() == modeCode,
			Username: username.Get(), Password: password.Get(), Confirm: confirm.Get(),
			Target: target.Get(), CodeValue: code.Get(),
			Email: email.Get(), EmailCode: emailCode.Get(), Phone: phone.Get(), PhoneCode: phoneCode.Get(),
		}
		busy.Set(true)
		failure.Set("")
		go func() {
			err := authenticate(f, docs.Get(), agreed.Get(), t)
			c.Post(func() {
				busy.Set(false)
				if err != nil {
					failure.Set(authText(err, t))
					return
				}
				password.Set("")
				confirm.Set("")
				code.Set("")
				emailCode.Set("")
				phoneCode.Set("")
				enterWorkspace()
			})
		}()
	}
	send := func(kind, to, purpose string) {
		to = strings.TrimSpace(to)
		if to == "" {
			failure.Set(t("login.target_required"))
			return
		}
		if sending.Get() {
			return
		}
		sending.Set(true)
		failure.Set("")
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			err := appAuth.sendCode(ctx, kind, to, purpose)
			c.Post(func() {
				sending.Set(false)
				if err != nil {
					failure.Set(authText(err, t))
				}
			})
		}()
	}

	passwordField := func(sig *ui.Signal[string], placeholder string) {
		ui.TextInput(sig).Placeholder(placeholder).Password(func() bool { return !showPassword.Get() }).
			Autofill(ui.AutofillPassword).ReturnKey(ui.ReturnGo).OnSubmit(submit).Style(loginInput)
	}
	codeRow := func(sig *ui.Signal[string], kind, to func() string, purpose string) {
		ui.Row().Style(loginCodeRow).Children(func() {
			ui.TextInput(sig).Placeholder(t("login.placeholder_code")).ReturnKey(ui.ReturnGo).OnSubmit(submit).Style(loginCodeInput)
			ui.ButtonBase().Style(loginSend).OnClick(func() { send(kind(), to(), purpose) }).Children(func() {
				ui.Show(sending, func() { ui.Spinner().Style(s.Width(14), s.Height(14)) })
				ui.Text(t("login.send_code"))
			})
		})
	}
	targetPlaceholder := func() string {
		ac := conf.Get()
		switch {
		case ac.EmailCode && ac.SmsCode:
			return t("login.placeholder_email") + " / " + t("login.placeholder_phone")
		case ac.EmailCode:
			return t("login.placeholder_email")
		default:
			return t("login.placeholder_phone")
		}
	}

	ui.ScrollView().Style(loginPage).Children(func() {
		ui.Column().Style(loginShell).Children(func() {
			// 顶栏：整条可拖；右侧圆形图标按钮（设置 / 最小化 / 关闭）。
			ui.Row().DragWindow().Style(loginTop).Children(func() {
				ui.Spacer()
				loginIconButton(assets.gear, openSettings)
				loginIconButton(assets.minimise, func() { mygo.CurrentWindow().Minimize() })
				loginIconButton(assets.close, func() { mygo.CurrentWindow().Close() })
			})
			ui.Column().Style(loginBrand).Children(func() {
				ui.Image(assets.logo).Style(loginLogoSize)
				ui.Text("ivec ai").Style(loginName)
				ui.Text(t("login.subtitle")).Style(loginSub)
			})
			ui.Show(func() bool { return connErr.Get() != "" }, func() {
				ui.Column().Style(s.Of(s.Width(s.Fill), s.Align(s.Center), s.Gap(6))).Children(func() {
					ui.Text(connErr).Style(loginError)
					loginTextButton(t("login.retry"), s.Of(loginLink, s.Align(s.Center)), reload)
				})
			})
			ui.Row().Style(loginSocial).Children(func() {
				ui.For(providers, func(p provider) string { return p.Code }, func(p provider) {
					loginProviderBadge(assets, p, func() {
						thirdParty(p.Code, func(msg string) { c.Post(func() { failure.Set(msg) }) })
					})
				})
			})
			// 表单先用默认配置立即渲染，服务器配置返回后按实际开关更新。
			ui.Column().Style(loginFields).Children(func() {
				ui.Show(func() bool { return !registering.Get() && conf.Get().codeLogin() }, func() {
					segmented(mode, []segment{{modePassword, t("login.password")}, {modeCode, t("login.code")}}, func(v string) {
						mode.Set(v)
						failure.Set("")
					})
				})
				ui.Show(func() bool { return registering.Get() || mode.Get() == modePassword }, func() {
					ui.Column().Style(loginFields).Children(func() {
						ui.TextInput(username).Placeholder(t("login.placeholder_account")).Autofill(ui.AutofillUsername).OnSubmit(submit).Style(loginInput)
						passwordField(password, t("login.password_value"))
						ui.Show(registering, func() { passwordField(confirm, t("login.confirm_password")) })
					})
				})
				ui.Show(func() bool { return !registering.Get() && mode.Get() == modeCode }, func() {
					ui.Column().Style(loginFields).Children(func() {
						ui.TextInput(target).Placeholder(targetPlaceholder).OnSubmit(submit).Style(loginInput)
						codeRow(code, func() string { return codeKind(target.Get()) }, target.Get, "login")
					})
				})
				ui.Show(func() bool { return registering.Get() && conf.Get().RequireEmail }, func() {
					ui.Column().Style(loginFields).Children(func() {
						ui.TextInput(email).Placeholder(t("login.placeholder_email")).OnSubmit(submit).Style(loginInput)
						codeRow(emailCode, func() string { return "email" }, email.Get, "register")
					})
				})
				ui.Show(func() bool { return registering.Get() && conf.Get().RequirePhone }, func() {
					ui.Column().Style(loginFields).Children(func() {
						ui.TextInput(phone).Placeholder(t("login.placeholder_phone")).OnSubmit(submit).Style(loginInput)
						codeRow(phoneCode, func() string { return "sms" }, phone.Get, "register")
					})
				})
				ui.Show(func() bool { return !registering.Get() && mode.Get() == modePassword }, func() {
					ui.Row().Style(loginLinks).Children(func() {
						loginTextButton(func() string {
							if showPassword.Get() {
								return t("login.hide_password")
							}
							return t("login.show_password")
						}, loginLink, func() { showPassword.Update(func(v bool) bool { return !v }) })
						loginTextButton(t("login.forgot"), loginLink, forgotPassword)
					})
				})
				ui.Show(func() bool { return len(docs.Get()) > 0 }, func() {
					ui.Row().Style(loginConsent).Children(func() {
						ui.Checkbox(agreed, "")
						ui.Row().Style(s.Gap(4)).Children(func() {
							ui.Text(t("login.agree")).Style(loginConsentText)
							ui.For(docs, func(d legalDoc) string { return d.Kind }, func(d legalDoc) {
								doc := d
								ui.ButtonBase().Style(loginConsentLink).OnClick(func() { c.OpenURL(doc.URL) }).Children(func() {
									ui.Text(t("login." + doc.Kind))
								})
							})
						})
					})
				})
				ui.ButtonBase().Style(s.Of(loginPrimary, s.Dynamic(func() s.Attr {
					if canSubmit() {
						return s.Of(s.Background(s.LightDark(brandInk, brandField)), s.TextColor(s.LightDark(s.Hex("#ffffff"), brandInk)))
					}
					return s.Of(s.Background(brandSurfaceHover), s.TextColor(s.Palette.TextMuted))
				}))).OnClick(submit).Children(func() {
					ui.Show(busy, func() { ui.Spinner().Style(s.Width(16), s.Height(16)) })
					ui.Text(func() string {
						if registering.Get() {
							return t("login.register")
						}
						return t("login.submit")
					}).Style(s.FontSize(16), s.FontWeight(s.Semibold))
				})
				ui.Show(func() bool { return conf.Get().Registration }, func() {
					loginTextButton(func() string {
						if registering.Get() {
							return t("login.have_account")
						}
						return t("login.no_account")
					}, s.Of(loginLink, s.Justify(s.Center)), func() {
						registering.Update(func(v bool) bool { return !v })
						mode.Set(modePassword)
						failure.Set("")
					})
				})
			})
			ui.Show(func() bool { return failure.Get() != "" }, func() {
				ui.Text(failure).Style(loginError)
			})
		})
	})
}

func loginIconButton(icon *ui.SVG, click func()) {
	ui.ButtonBase().Style(loginIcon).OnClick(click).Children(func() {
		ui.Icon(icon).Style(s.Width(16), s.Height(16))
	})
}

func loginTextButton[V ui.StringValue](label V, style s.Attr, click func()) {
	ui.ButtonBase().Style(style).OnClick(click).Children(func() {
		ui.Text(label)
	})
}

// segment 是分段选择里的一项。
type segment struct {
	Value string
	Label string
}

// segmented 是分段选择控件（iOS 风格）：当前项 surface 底。
func segmented(current *ui.Signal[string], items []segment, pick func(string)) {
	ui.Row().Style(segmentTrack).Children(func() {
		for _, it := range items {
			it := it
			ui.ButtonBase().Style(s.Of(segmentItem, s.Dynamic(func() s.Attr {
				if current.Get() == it.Value {
					return s.Of(s.Background(brandSurface), s.TextColor(s.Palette.Text))
				}
				return s.TextColor(s.Palette.TextMuted)
			}))).OnClick(func() { pick(it.Value) }).Children(func() {
				ui.Text(it.Label)
			})
		}
	})
}

// providerIcon 是一个提供商的本地图标（SVG 或位图）。
type providerIcon struct {
	svg *ui.SVG
	bmp *ui.Bitmap
}

// loginProviderBadge 是三方登录入口：本地图标优先，其次品牌字体字形，最后首字母。
func loginProviderBadge(assets loginAssets, p provider, click func()) {
	ui.ButtonBase().Style(loginBadge).OnClick(click).Children(func() {
		key := strings.ToLower(p.Icon)
		icon := assets.icons[key]
		if icon.svg == nil && icon.bmp == nil {
			key = strings.ToLower(p.Code)
			icon = assets.icons[key]
		}
		switch {
		case icon.svg != nil:
			ui.Image(icon.svg).Style(s.Width(20), s.Height(20))
		case icon.bmp != nil:
			ui.Image(icon.bmp).Style(s.Width(20), s.Height(20))
		case brandGlyphs[key] != 0:
			ui.Text(string(brandGlyphs[key])).Style(loginBadgeGlyph)
		default:
			ui.Text(firstLetter(p.Name)).Style(loginBadgeLetter)
		}
	})
}

func firstLetter(name string) string {
	for _, r := range strings.TrimSpace(name) {
		return string(unicode.ToUpper(r))
	}
	return "?"
}

// loginLang 是界面语言：设备偏好优先，system 跟应用语言（applyLocale）。MyGo 在用户
// 语言里取应用写过的语言中最匹配的，并把它设给 webview 的 navigator.language，两端
// 因此同源；平台页 root.html 的规则同为「以 zh 开头即中文」。
func loginLang() string {
	switch appHost.preference("locale") {
	case localeZhCN:
		return "zh-CN"
	case localeEnUS:
		return "en-US"
	}
	if strings.HasPrefix(strings.ToLower(mygo.App.Locale()), "zh") {
		return "zh-CN"
	}
	return "en-US"
}

func forgotPassword() {
	base, err := platform()
	if err != nil {
		return
	}
	_ = mygo.Shell.OpenExternal(base + "/vb/forgot-password")
}

// codeKind 按目标里有没有 @ 区分邮箱与手机号。
func codeKind(target string) string {
	if strings.Contains(target, "@") {
		return "email"
	}
	return "sms"
}

// loginForm 是登录窗表单的当前值。
type loginForm struct {
	Register  bool
	Code      bool
	Username  string
	Password  string
	Confirm   string
	Target    string
	CodeValue string
	Email     string
	EmailCode string
	Phone     string
	PhoneCode string
}

// authenticate 按模式登录或注册；配置了协议时须先勾选同意。
func authenticate(f loginForm, docs []legalDoc, agreed bool, t func(string) string) error {
	if len(docs) > 0 && !agreed {
		return errors.New(t("login.consent"))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var err error
	switch {
	case f.Register:
		if strings.TrimSpace(f.Username) == "" || f.Password == "" {
			return errors.New(t("login.required"))
		}
		if f.Password != f.Confirm {
			return errors.New(t("login.password_mismatch"))
		}
		err = appAuth.register(ctx, registration{
			Username: strings.TrimSpace(f.Username), Password: f.Password,
			Email: strings.TrimSpace(f.Email), EmailCode: strings.TrimSpace(f.EmailCode),
			Phone: strings.TrimSpace(f.Phone), PhoneCode: strings.TrimSpace(f.PhoneCode),
		})
	case f.Code:
		if strings.TrimSpace(f.Target) == "" || strings.TrimSpace(f.CodeValue) == "" {
			return errors.New(t("login.required"))
		}
		err = appAuth.loginCode(ctx, codeKind(f.Target), strings.TrimSpace(f.Target), strings.TrimSpace(f.CodeValue))
	default:
		if strings.TrimSpace(f.Username) == "" || f.Password == "" {
			return errors.New(t("login.required"))
		}
		err = appAuth.loginPassword(ctx, strings.TrimSpace(f.Username), f.Password)
	}
	if err != nil {
		return err
	}
	if len(docs) > 0 {
		if err := recordConsent(docs); err != nil {
			logv.Warn().Msgf("save consent: %v", err)
		}
	}
	return nil
}

// enterWorkspace 登录成功后进工作区：主窗口加载平台页并显示，保活窗就位，关登录窗。
func enterWorkspace() {
	win := main.Load()
	if win == nil {
		return
	}
	if page := win.Page(); page != nil {
		target, _ := workspaceStart(cfg.Global.HomeURL())
		if page.URL() != target {
			_ = page.LoadURL(target)
		}
	}
	win.Show()
	win.Focus()
	ensureKeepalive()
	closeLogin()
}

// ensureKeepalive 建隐藏的 SharedWorker 保活窗（与平台页同源、同 session）：
// 持有 nc SharedWorker 的端口，使它的 NATS 连接跨平台页刷新 / 隐藏保持存活
// （与旧壳 worker-keep.html 同职责）。
func ensureKeepalive() {
	if keepalive.Swap(true) {
		return
	}
	win := mygo.NewWindow(mygo.WindowOptions{
		Title:  "aic worker",
		Hidden: true,
		URL:    originOf(cfg.Global.HomeURL()) + "/worker-keep.html",
		Page:   mygo.PageOptions{Session: appHost.session(), BackgroundThrottling: mygo.ThrottlingOff},
	})
	// 保活窗的渲染进程崩了就重载（旧壳 render-process-gone 的等价物）。
	win.Page().OnRenderProcessGone(func(reason string) {
		logv.Warn().Msgf("keepalive render process gone (%s) — reloading", reason)
		win.Page().Reload()
	})
	keepaliveWin.Store(win)
}

// keepaliveWin 是保活窗句柄（切换服务器时随工作区一起销毁重建）。
var keepaliveWin atomic.Pointer[mygo.Window]

// closeKeepalive 销毁保活窗并复位标记（restartWorkspace 用）。
func closeKeepalive() {
	keepalive.Store(false)
	if w := keepaliveWin.Swap(nil); w != nil && !w.IsDestroyed() {
		w.Destroy()
	}
}

// signOutAll：会话没了就等于登出——停执行层、清设备凭证、收起工作区、回到登录窗。
func signOutAll() {
	clearLiveTabSession()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	appAuth.signOut(ctx)
	clearTabSession(originOf(cfg.Global.HomeURL()))
	pod.StopHost()
	_ = creds.Clear()
	if w := main.Load(); w != nil {
		w.Hide()
	}
	openLogin()
}

// thirdParty 在主窗口 webview 里完成三方授权：授权成功平台回跳首页，主窗自然落在
// 已登录的平台页，无需独立授权小窗与关窗时机判断。授权期间保留原生登录窗作为取消
// 授权的退路；授权成功后由主窗导航收尾（见 window.go 的 OnDidNavigate）关闭登录窗。
func thirdParty(code string, fail func(string)) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		u, err := appAuth.thirdPartyURL(ctx, code)
		if err != nil {
			fail(err.Error())
			return
		}
		win := main.Load()
		if win == nil || win.Page() == nil {
			fail("主窗口尚未就绪")
			return
		}
		if err := win.Page().LoadURL(u); err != nil {
			fail(err.Error())
			return
		}
		win.Show()
		win.Focus()
	}()
}
