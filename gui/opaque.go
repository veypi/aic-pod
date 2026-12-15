package gui

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/veypi/aic-pod/client-bridge/opaque"
)

// opaqueScheme 是 OPAQUE 桥页面的自定义 scheme：应用自有页面，只跑包内 WASM。
const opaqueScheme = "aic-opaque"

const opaqueIndex = `<!DOCTYPE html><html><head><meta charset="utf-8"><title>OPAQUE</title></head>
<body><script src="./wasm_exec.js"></script><script src="./opaque-bridge.js"></script></body></html>`

// opaqueBootstrap 从同源 scheme 取包内 WASM 并装上 vbaseOpaqueBridge
// （等价于旧壳 opaque.cjs 的 vbaseOpaquePrepare，但 WASM 不经 IPC 传）。
const opaqueBootstrap = `(async () => {
  const wasm = await (await fetch("./opaque.wasm")).arrayBuffer()
  globalThis.installOpaqueBridge(globalThis, async () => {
    const go = new globalThis.Go()
    const result = await WebAssembly.instantiate(wasm, go.importObject)
    void go.run(result.instance)
    return globalThis.vbaseOpaque
  })
  return true
})()`

// registerOpaque 注册桥页面的 scheme；必须在建窗口之前调用。
func registerOpaque() {
	mygo.Protocol.Handle(opaqueScheme, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" || r.URL.Path == "/index.html" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(opaqueIndex))
			return
		}
		http.FileServerFS(opaque.Files).ServeHTTP(w, r)
	}))
}

// opaqueBridge 在隐藏窗口里跑 OPAQUE WASM：密码只进这里，本地算出 OPAQUE 消息后回传 Go。
//
// 桥只在密码登录 / 注册的一次仪式里需要（loginInit → loginFinish 成对），仪式外留着它
// 就是白占内存：Go 的 WASM 运行时在 renderer 进程里常驻 160+ MB（实测 mac 163 MB、
// win 165 MB）。所以仪式结束即毁掉窗口，下次用时 load 重新建（懒加载）。
type opaqueBridge struct {
	mu     sync.Mutex
	loaded bool
	win    *mygo.Window
	page   *mygo.Page
}

// call 调 WASM 里的方法（如 loginInit / loginFinish），返回它的 result。
func (o *opaqueBridge) call(method string, args ...any) (json.RawMessage, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if !o.loaded {
		if err := o.load(); err != nil {
			return nil, err
		}
	}
	expr, err := opaqueExpr(method, args)
	if err != nil {
		return nil, err
	}
	out, err := mygo.EvalAs[string](o.page, expr)
	if err != nil {
		return nil, fmt.Errorf("OPAQUE 桥调用失败：%w", err)
	}
	var payload struct {
		OK     bool            `json:"ok"`
		Result json.RawMessage `json:"result"`
		Error  string          `json:"error"`
		Code   int             `json:"code"`
		Status int             `json:"status"`
	}
	if err := json.Unmarshal([]byte(out), &payload); err != nil {
		return nil, fmt.Errorf("OPAQUE 桥返回异常：%w", err)
	}
	if !payload.OK {
		return nil, &authError{Message: payload.Error, Code: payload.Code, Status: payload.Status}
	}
	return payload.Result, nil
}

// opaqueExpr 是调桥的 JS 表达式。桥的第二个入参是 JSON 字符串（它自己 JSON.parse），
// 不是数组：传数组时 JSON.parse 会先把数组转成字符串，数字密码就成了数字，展开时报 Spread 语法错。
func opaqueExpr(method string, args []any) (string, error) {
	argsJSON, err := json.Marshal(args)
	if err != nil {
		return "", err
	}
	methodJSON, _ := json.Marshal(method)
	argsLiteral, _ := json.Marshal(string(argsJSON))
	return "globalThis.vbaseOpaqueBridge.call(" + string(methodJSON) + "," + string(argsLiteral) + ")", nil
}

// release 毁掉桥窗口，释放 WASM 运行时占的内存；下次 call 会重新 load。
func (o *opaqueBridge) release() {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.win != nil {
		o.win.Destroy()
		o.win = nil
	}
	o.page = nil
	o.loaded = false
}

// load 建隐藏窗口、装载 WASM；窗口随这次仪式存活。
func (o *opaqueBridge) load() error {
	win := mygo.NewWindow(mygo.WindowOptions{
		Title:  "aic opaque",
		Hidden: true,
		URL:    opaqueScheme + "://localhost/index.html",
		Page:   mygo.PageOptions{BackgroundThrottling: mygo.ThrottlingOff},
	})
	page := win.Page()
	// 等页面脚本（wasm_exec / bridge）就绪：注册监听可能已经错过，轮询兜底。
	deadline := time.Now().Add(15 * time.Second)
	for {
		ready, err := page.Eval("document.readyState === 'complete' && typeof globalThis.installOpaqueBridge === 'function'")
		if err == nil && ready == true {
			break
		}
		if time.Now().After(deadline) {
			win.Destroy()
			return errors.New("OPAQUE 桥页面加载超时")
		}
		time.Sleep(50 * time.Millisecond)
	}
	if _, err := page.Eval(opaqueBootstrap); err != nil {
		win.Destroy()
		return fmt.Errorf("装载 OPAQUE WASM 失败：%w", err)
	}
	o.win = win
	o.page = page
	o.loaded = true
	return nil
}
