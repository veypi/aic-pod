# aic-pod/esp — AIC 嵌入式边缘客户端库与 ESP32-S3 固件

纯 C11 实现的 AIC 平台边缘设备协议核心 + ESP32-S3 参考固件（VIEWE SmartRing Plus B V2 圆屏）。不依赖 vsh/vbox，不连接第三方云。

本目录只含 C / CMake / Kconfig / Markdown，没有 `.go` 文件，不参与根 `go test ./...`。`build/`、`managed_components/`、`sdkconfig` 等产物均已由 `esp/.gitignore` 忽略。

## 目录结构

```text
esp/
├── components/
│   ├── aic_core/              # 零外部依赖纯 C11 协议核心（主机可直接编译单测）
│   │   ├── include/           # base64 / sha256 / hmac / hkdf / json / creds / protocol / dispatch / nats_wire
│   │   └── src/
│   ├── aic_client/            # ESP-IDF 执行通道：NATS over WSS（protocol aic/1）+ 内置命令分发
│   ├── aic_realtime/          # AIC native 实时语音（HTTP 建会话 + WSS 事件流，PCM16 上下行）
│   ├── aic_nearby/            # NimBLE peripheral：aic_nearby/1 外层协议加密配网与独立凭证写回
│   ├── webp_dec/              # libwebp 1.3.2 纯 C 解码（拉取 Agent 头像解码）
│   └── smartring_plus/        # 本地 vendor 的 VIEWE BSP v1.1.2（覆盖 managed_components 同名组件）
├── main/                      # 固件入口：NVS、串口 REPL、LVGL UI、头像缓存、音频门控、生命周期
│   ├── lv_font_cjk_16.c       # NotoSansSC 16px/4bpp GB2312 全量中文字库（主界面中文与字幕）
│   ├── lv_font_cjk_14.c       # NotoSansSC 14px/4bpp 字库（时钟页小名字等小字号）
│   └── licenses/              # NotoSansSC SIL OFL 许可证
├── partitions.csv             # 16MB Flash 双 OTA（2×5MB OTA + 约 5.9MB 资源区）
├── sdkconfig.defaults*        # esp32s3 / 16MB QIO / 8MB Octal PSRAM / USB-Serial-JTAG / TLS 证书包
└── tests/                     # 主机 C 单测（Go 向量字节级对比 + ASan/UBSan）与字形覆盖检查
```

## 线协议与接入契约（与 `core/protocol` 对齐）

- **WSS 端点**：`<server_origin>/api/link`（`http`→`ws`、`https`→`wss`，支持路径前缀）；TLS 挂 `esp_crt_bundle_attach` 校验服务器证书。
- **CONNECT 握手与凭证**：
  - `CONNECT` 的 **`auth_token`**（不是 `token`，对应 NATS `jwt.ConnectOptions.Token` 的 `auth_token` JSON 标签）= composite 去掉 `<36位host_id>.` 前缀后的**前三段 JWT**；第 4 段 `client_secret` 永不上 wire。auth callout 的用户 nkey 由服务端生成。
  - CONNECT `name` 由 `AIC_CONNECT_PROTOCOL_VERSION` 拼 `/<instance>` 生成（宏当前为完整标签 `"aic/1"`，线上即 `aic/1/<host_id>`；未来改为 `"aic/1.1"` 时线上为 `aic/1.1/<host_id>`）。`AIC_CONNECT_PROTOCOL_VERSION` 是**带 `aic/` 前缀的完整版本标签**，服务端剥前缀数值比较 `client >= min`（公开 `GET /api/link/protocol` 返回完整标签 `min_protocol_version`，当前如 `"aic/1"`）——`min="aic/1.1"` 时 `"aic/1"` 旧固件进不来，`"aic/1.1"`/`"aic/1.2"` 放行。caps 上报 `client_version`（纯展示）与 `tool_protocols:["aic/1"]`（族标签 `AIC_PROTOCOL_NAME`），不上报 `agent_version`。固件在 `EV_NATS_ERR` 时按 marker 或查询端点判断：`min_protocol_version` 必须通过 `aic_protocol_version_label_valid` 且本地数值低于它才进入 `AIC_CLIENT_UPGRADE_REQUIRED`（随后 `reconnect_sleep` 60s 低频循环重探，日志打印两个完整标签）；裸数字或坏格式不误判升级。
- **订阅与发布白名单**：
  - 唯一订阅：精确 `u.{uid}.hdn.{host_id}.tools.req`（不再使用 `>` 通配）
  - caps：`u.{uid}.hup.{host_id}.caps`（`tool_protocols:["aic/1"]`、`fs.actions:[]`、`device_type:"esp32"`、`device_info:{os:"freertos",arch:"xtensa",num_cpu:2}`、`client_version` 等）
  - presence：`u.{uid}.hup.{host_id}.presence`（默认约 20s 一次；平台按 `last_seen` 新鲜度判离线，约 40s；subject 不带 `credVer`）
  - 回包：`PUB <msg.reply>`（走 JWT `Resp` 响应权限；发布串行在发送锁内完成）
- **K_tool 派生**：`HKDF-SHA256(secret=client_secret, salt=host_id, info="aic/host/tool-request/v1")` 得 32 字节 → base64url 无填充 43 字符 → 该字符串的 ASCII 字节作为 HMAC-SHA256 密钥。
- **签名 preimage**：与 Go `json.Marshal(NatsRequest{Signature:""})` 字节级一致——按 struct 字段声明顺序、遵守 `omitempty`（`origin/scope/grant_approved/cancel_id/timeout_ms/workdir/stdin/nosandbox/wait_ms` 等可选字段）、Go 默认 HTML 转义（`<`/`>`/`&`、控制字符、U+2028/U+2029），HMAC 输入前缀 `"aic/1\n"`（`AIC_PROTOCOL_HMAC_PREFIX`）。
- **请求与响应严格形状**：等价 `DisallowUnknownFields` 的严格键检查、目标/caller/nonce 合法性、`NatsVerify` 时间窗口（约 2min 时钟容差、32min 授权窗口、15min deadline 上限）与固定槽位 nonce 防重放；`Response{protocol, request_id, result|error}`，`exec` 的 `Output` 只含 `content` 与字符串值 `attrs`（`exit_code` 为字符串，截断带 `"truncated":"true"`）。普通命令非零退出以正常 `Output` 返回，协议/鉴权/不支持错误返回 `Fault`。
- **对时与重连**：连接前调公开 `GET {http_base}/api/time`，按往返中点计算单调时钟偏移（周期刷新，不依赖本地 RTC）；平台 NATS 用户 JWT 到期断连按正常断线指数退避重连并重新 auth callout / SUB / caps / presence；连续鉴权失败进入 `CREDENTIAL_INVALID` 状态并降频重连。平台对同一 Host 凭证做全集群单连接准入，重复实例应退避重试而非疯狂并发抢连。

## 命令模型（嵌入式 `exec`）

- 每次 `exec` 只执行**单条命令**（支持单/双引号与反斜杠转义；`ExecPayload.stdin` 通过命令上下文 `stdin_data` 传给处理函数）。
- 管道 `|`、重定向 `< >`、多语句 `;`、换行多命令、后台 `&`、命令替换 `$()` 明确返回 `unsupported` Fault，不静默拆改脚本。
- 提供 `commands` / `commands list` / `commands info <name>` 与 `<cmd> --help` 供 AI 发现内置命令。
- 参数辅助：`aic_cmd_flag`（支持 `--flag value` / `--flag=value`）、`aic_cmd_has_flag`、`aic_cmd_pos`；已知布尔开关不吞后一个位置参数。
- 一期不声明 `fs`（`actions:[]`），收到 `fs` 请求返回 `unsupported` Fault；`cancel` 按 `request_id` + `origin` 匹配置取消标志，长循环用 `aic_cmd_is_cancelled(ctx)` 检查退出。

当前平台可发现的本机内置命令：

- `sysinfo`：固件版本、内部堆 / PSRAM / DMA 余量（`dma_free` / `dma_largest`）、IP/RSSI、`rt_model`/`rt_agent`/`rt_state` 等。
- `board battery|info|volume|screen ...`：电量、屏幕亮度、音量与提示文字。
- `voice status|mute|interrupt|ask --text "..."`：语音状态、静音、打断、发送文本触发 native 语音回复。

## 主机 C 单测（无需 ESP-IDF 或开发板）

在**仓库根目录**执行：

```bash
bash esp/tests/run_host_tests.sh
```

（若当前目录已在 `esp/`，则运行 `bash tests/run_host_tests.sh`。）

脚本先以 `-O2 -Wall -Wextra -Werror` 构建运行，再跑一轮 **AddressSanitizer + UndefinedBehaviorSanitizer**。覆盖 HMAC/SHA-256/HKDF 标准向量、由 Go `core/protocol` 生成的凭证与签名/篡改/超窗向量（preimage 逐字节 `memcmp`）、命令 tokenizer / flag 解析 / 管道拒绝、NATS 流解析器半包/粘包/含 NUL payload 与严格响应 JSON。

`tests/testdata_vectors.h` 由 Go `core/protocol` 真实生成；C 核心改动涉及线协议后应核对向量再跑本脚本。

## 固件构建与刷写

目标硬件：ESP32-S3（N16R8：16MB Flash + 8MB Octal PSRAM），ESP-IDF v5.5.x，PATH 中有 `cmake` 与 `ninja`。

```bash
cd esp
idf.py set-target esp32s3 build
idf.py -p <串口设备路径> flash monitor    # 刷写会覆盖原固件，操作前先用 esptool 备份整块 16MB Flash
```

**factory 镜像安全规则**：通用出厂镜像不得携带设备专属配置、Wi-Fi 密码、设备凭证、BLE 配对、射频校准或 `local_irk`。可用 `esptool merge_bin --fill-flash-size 16MB` 把 bootloader、分区表、全 `0xFF` NVS、初始 OTA data 和应用合成单文件镜像，并在导出后逐段确认 NVS 区域全为 `0xFF`（或完全擦除 NVS、保持停在 ROM bootloader 不运行应用再导出）。

## BLE 近场配网（外层协议 `aic_nearby/1`）

启动后开启 `aic_nearby` NimBLE 配置服务，完整 GATT UUID、8 字节分片头、配对规则与安全边界见 [../docs/reference/nearby.md](../docs/reference/nearby.md)：

- **身份**：设备 UUID 由 EFUSE MAC 与固定命名空间经 SHA-256 派生为 UUIDv8 并持久化校验——同芯片清 NVS 后仍恢复同一 UUID；不同芯片刷同一 factory 镜像不会共享 Host 身份。
- **配网链路**：Desktop / iOS 页面用 `aicHost.nearby.scan` / `configure`，在同一 BLE 通道跑 `hello → /api/link/ensure → /api/link/issue → apply`。顶级 direct 设备拿到独立 composite credential 后保存服务器/Wi-Fi/凭证，**等最后 BLE 响应发出后延时重启**进入自己的 NATS 连接。发现通道**没有 `prove`/挑战证明**，平台授权只发生在 ensure/issue。
- **配对稳定性**：每次 BLE 连接成功后主动发 Security Request 恢复加密再接受加密写；对重复配对事件只接受不降低密钥长度/认证/Secure Connections 等级的绑定，删除冲突旧 bond 后重试。NimBLE 配置 `ble_hs_cfg.store_status_cb = ble_store_util_status_rr` 且 `CONFIG_BT_NIMBLE_MAX_BONDS=8`、`BT_NIMBLE_NVS_PERSIST=y`，避免满表拒配或重启丢绑定。
- **配对冲突提示**：出厂清空 NVS 会删除设备侧 bond；若中心电脑仍保留旧配对导致写加密特征失败或报 `Peer removed pairing information`，先在电脑系统蓝牙设置里「忽略/忘记此设备」再重新添加。
- 广播主包只放 flags + 128 位 Service UUID，完整名称放 Scan Response，避免超过 31 字节无法广播。

## 串口 REPL 配置（开发联调）

USB-Serial-JTAG 串口 REPL（提示符 `aic> `）配置写入 NVS namespace `aic_cfg` 并自动重启生效：

```text
set_wifi <ssid> <password>
set_server http://192.168.1.100:4000
set_key <host_id>.<三段JWT>.<client_secret>
set_rt_model <realtime 模型 custom_id 或 id>
set_rt_agent aic
show_cfg
```

串口明文下发明文凭证仅用于本地开发联调，生产配网优先走加密 BLE 通道。

## UI/UX、手势与交互规则（当前固件）

- **视觉「深渊光环」**：纯黑 `#05080F` 底；最外层约 336px `lv_arc` 状态光环（40ms LVGL 定时器驱动，待机呼吸、聆听随麦电平、思考旋转弧、说话随输出电平、静音暗灰、异常琥珀）；中央约 156px 圆头像（libwebp 缩放解码 + 预乘 alpha 与圆形抗锯齿遮罩合成底色，避免透明像素残色发白/发粉）；16 槽 PSRAM 头像缓存池按版本化 `ico` URL 缓存预拉。中文字体主用 `lv_font_cjk_16`、时钟小名用 `lv_font_cjk_14`、大数字用 `montserrat_48`。
- **专属对话按钮（唯一对话开关）**：头像/名字下方固定 `152×40` 胶囊按钮（`ui_set_conversation_active` 同步文案：「开始对话」/「结束对话」）。开机或切 Agent 后处于待机，不自动建会话/连语音 WS；点击该按钮进入对话，再点退出（关 WS 并调 `DELETE /api/ai/sessions/{id}` 释放云端会话）。**全屏背景轻点不触发对话**，避免横滑切头像或竖滑调音量误判。**名字下方同一槽位文字/按钮互斥二选一**（`refresh_talk_slot` 统一控制）：无状态/字幕文字时只显示「开始/结束对话」按钮（待机不再显示「点下方按钮开始对话」，在线待机也不常驻「请说话」，而是直接显示「结束对话」）；有连接状态、听音状态、转写/回复字幕或异常文字时只显示文字、隐藏按钮，文字槽位轻点（位移 <25px）同样可结束当前对话。**文字固定单行（`LV_LABEL_LONG_MODE_CLIP`），按 `lv_text_get_size` 像素宽度只保留最新尾部跟随播放滚动**（旧字从前面滚出，后续内容不被截断）。头像未加载时不再显示文字占位，避免与 Agent 名字重复。
- **自动退出与表盘**：连续 5 分钟无真实用户语音输入（以 `user.speech.started`/`user.transcript.final` 计时，环境底噪与助手说话不续期）自动退出对话回待机；30s 无操作降背光到约 20%（触摸/语音恢复）；3 分钟无操作且 NATS 在线才切时钟页（UTC+8 基于 `/api/time` 偏移，触摸回主界面）。
- **其它手势**（基于按下/抬起起点与位移阈值，不依赖 `LV_USE_GESTURE_RECOGNITION`）：左半区上下滑调音量 ±10、右半区上下滑调亮度 ±15（下限 10%，1s 左右防抖经 NVS 单写者落盘）；左右横滑循环切换 Agent 列表项并持久化 `rt_agent`；长按约 2s 请求软关机——插 USB 充电时提示先拔 USB 不做假断电，电池供电时拉高 GPIO47 保持 5.5s 触发硬断电（软关机超时未生效则恢复主界面并提示，绝不挂死 housekeeping）。
- **空配置启动引导**：空 NVS 启动立即显示「请打开 ivec.ai / 设备页添加并连接」，不卡在启动动画或等 IP 事件；未配置点击不进入语音，未在线不自动跳时钟页。
- **NVS 单写者纪律**：`housekeeping_task` 保持**内部 RAM 栈**并独占用户偏好 NVS 写入；LVGL 回调运行在 PSRAM 栈 worker 上，禁止在 LVGL 回调或 PSRAM 栈任务里直接写 NVS/flash。
- 串口手势调试命令：`swipe <l|r|tap|vu_l|vd_l|vu_r|vd_r>`（`tap` 模拟专属对话按钮）。配网二维码尚未实现。

## sdkconfig 与内存关键约束（勿回退）

- `CONFIG_SPIRAM_MALLOC_ALWAYSINTERNAL=2048`：>2KB 普通分配优先 PSRAM。
- `CONFIG_MBEDTLS_EXTERNAL_MEM_ALLOC=y`（关闭 `MBEDTLS_INTERNAL_MEM_ALLOC`）+ `CONFIG_MBEDTLS_DYNAMIC_BUFFER=y`：否则每条 TLS 在内部 SRAM 占约 20KB+ 缓冲，BLE + 多路 WSS 并发会把内部 RAM 耗尽。
- **关闭 `MBEDTLS_HARDWARE_AES`（用软件 AES）**：硬件 AES 的 GCM DMA 每次加解密都要在 `MALLOC_CAP_DMA`（内部 SRAM）申请 DMA 描述符与对齐缓冲；WiFi/BLE/LVGL 内部缓冲叠加后内部 DMA 连续块只剩 ~1.5–2KB，NATS、语音 HTTPS/WSS、头像 HTTPS 并发时报 `esp-aes: Failed to allocate memory` 并陷入「建会话/WS 握手失败 → 重连」循环（连接成功后重试还会逐步挤碎内部堆，伴随 `wifi:m f null`）。ESP32-S3 在 240MHz 下软件 AES 速度与硬件 AES 相当，且完全不占 DMA 堆（2026-12-30 真机验证：改软件 AES 后语音一次握手成功并稳定 ONLINE）。
- **栈分配分工**：纯网络/音频外设/后台 housekeeping 循环任务可用 PSRAM 栈（`MALLOC_CAP_SPIRAM | MALLOC_CAP_8BIT`）；**会擦写 flash/NVS 或调用 `vTaskDelete(NULL)` 自删的任务必须保持内部 RAM 栈**，PSRAM 栈任务退出走「挂起后由父生命周期回收/删除」。
- **WebSocket 任务栈**：开启 `CONFIG_ESP_WS_CLIENT_TASK_STACK_IN_EXT_RAM=y`（同时放两个 WSS 任务时省去约 16KB 内部栈，否则云端并发建连可能 `Error create websocket task`）。LVGL worker 栈放 PSRAM 且约 16KB（`adapter_cfg.task_stack_size`）；头像解码任务钉在 CPU1，减少对 Wi-Fi/LVGL 所在 CPU0 的抢占。
- **PSRAM 栈与 BLE 互斥资源**：NimBLE host 缓冲放外部 RAM（`CONFIG_BT_NIMBLE_MEM_ALLOC_MODE_EXTERNAL=y`）但任务 TCB 留内部 RAM；NATS supervisor 与 Realtime manager/callback 用 PSRAM 栈，Realtime 的 EventGroup/信号量/队列使用静态 PSRAM 存储与控制块；执行 flash/NVS 的 NATS worker 保持内部栈。Nearby 配置后的延时重启用内部栈 `housekeeping_task` 完成，不临时创建新栈任务。
- **本地 BSP 修改**：`components/smartring_plus` 覆盖官方 BSP v1.1.2（已从 `main/idf_component.yml` 移除远端 `viewesmart/smartring_plus` 避免重复链接）：LVGL draw buffer 用内部 RAM 20 行双缓冲（`SPI_WITHOUT_PSRAM_DEFAULT_CONFIG` + `buffer_height=20`）避免 SPI DMA 内部 RAM bounce buffer 分配失败；软关机断电保持时长 `BOARD_PW_OFF_HOLD_MS` 调到 5500ms；LVGL worker 栈 PSRAM。

## 运行时稳定性与硬件注意点

- **半双工回声门控（无硬件 AEC 参考）**：扬声器播放期间及静音后 `ECHO_TAIL_MS`（约 900ms 房间混响保护窗）内，麦克风照常读 I2S 但**不向云端上行**音频块，防 server_vad 听到自身 TTS 自问自答。代价是播放中及刚停约 1 秒内不支持语音插话打断（约 1 秒后恢复拾音）。
- **电池 + USB 热插拔的 Octal PSRAM 假死**：电池供电下拔插 USB 或 RTS 硬复位可能让 PSRAM 未彻底掉电而卡在启动早期（`mspi_init` 前后无应用输出、NATS 不上线）——**长按电源键约 4–5 秒彻底断电再冷启动**恢复。
- **macOS 串口 DTR**：pyserial 显式 `dtr=False` 可能导致 USB-Serial-JTAG 收不到输出；读日志保持默认 DTR（或脚本默认配置），避免长期独占句柄跨复位悬挂。
- **大 JSON / WSS 缓冲**：`esp_http_client` 带 JWT Bearer 请求头需足够 `buffer_size_tx`（默认 512 太小，JWT 场景用 ≥4096）；`esp_websocket_client` 回调里的 `d->fin` 是**整个 WS 帧的 FIN**（分片帧的每个 TCP 小块都可能 `fin=true`），判断消息收满必须同时满足 `d->payload_len <= end_off`（或按累计长度达到帧长判定），不能只看 `fin`；`xEventGroupWaitBits` 等待条件含断开/停止位时**不要**设 `xWaitForAllBits=pdTRUE`（否则断开位无法提前唤醒，必等满超时）。
- **字库维护**：UI 新增中文文案后运行 `python3 esp/tests/check_font_coverage.py`（在 `esp/` 内则 `python3 tests/check_font_coverage.py`）检查字形覆盖。不要换用 LVGL 自带约 800 字演示子集 `lv_font_source_han_sans_sc_16_cjk`（大量简体字会方框）。重新生成字库需在本地准备好 NotoSansSC 与 `lv_font_conv` 工具链（工具链与原始备份镜像属于本机大文件，不入 Git 仓，也不把个人绝对路径写进文档）。

## 验证现状与边界

- 已在 VIEWE SmartRing Plus B V2（ESP32-S3 N16R8）实测通过：NimBLE 配网（macOS/Windows 中心）、独立 Host NATS 连接与心跳、`sysinfo`/`board`/`voice` 经平台 `exec` 调用、native Realtime 语音上下行播放与回声门控、圆屏头像缓存与专属对话按钮交互、BLE 配对重连与 NVS 持久化。
- ESP 固件与平台后端有**接入协议绑定**：线上 CONNECT `name` 形如 `aic/1/<host_id>`（数值版本须满足服务端 `>= min` 门禁），内层工具信封 `protocol` 为 `AIC_PROTOCOL_NAME`（`ToolProtocol` 族标签 `"aic/1"`）、HMAC 前缀 `"aic/1\n"`，而 BLE 近场**外层**配网协议为 `AIC_NEARBY_PROTOCOL`（`"aic_nearby/1"`，`relay` 响应外层 `protocol` 恒为近场值，工具 `Response` 嵌在外层 `response` 字段）。旧固件用旧标签无法连新平台或验签，升级后端前必须先刷入新固件；配置的是同一台平台地址 Wi-Fi 可达的域名或 IP（本机 loopback 地址只作客户端 LAN 建议，可由用户覆盖）。
- `aic_realtime` 与 `aic_client` 解耦：语音走独立 native Realtime 会话（平台按模型 kind 派生 native/chat driver，固件按 native PCM16 处理），不在 NATS 执行通道里传音频。
