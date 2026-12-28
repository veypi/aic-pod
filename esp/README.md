# aic-pod/esp — AIC 嵌入式边缘客户端库与固件

纯 C11 实现的 AIC 平台边缘设备客户端库 + ESP32-S3 参考固件，不依赖 vsh/vbox，也不连接任何第三方云（不接小智云）。

本目录只包含 C / CMake / Kconfig / Markdown（无 `.go` 文件），不影响 `aic-pod` 的 Go 构建与工作区。所有产物（`build/`、`managed_components/`、`sdkconfig`）均已在本目录 `.gitignore` 忽略。

## 目录结构

```text
esp/
├── components/
│   ├── aic_core/              # 零外部依赖纯 C11 协议核心（可独立在 macOS/Linux 编译单测）
│   │   ├── include/           # aic_base64 / aic_sha256 / aic_json / aic_creds / aic_protocol / aic_dispatch / aic_nats_wire
│   │   └── src/
│   ├── aic_client/            # ESP-IDF 设备执行通道组件（NATS over WSS，hosts_nats/3）
│   │   ├── include/aic_client.h
│   │   ├── Kconfig
│   │   └── idf_component.yml  # 声明 espressif/esp_websocket_client（IDF v5.5 已将其移出内核源码树）
│   ├── aic_realtime/          # AIC native 实时语音组件（HTTP 建会话 + WSS 事件流，PCM16 上下行）
│   ├── aic_nearby/            # NimBLE 近场发现+配置、设备挑战证明与独立凭证写回
│   ├── webp_dec/              # libwebp 1.3.2 纯 C 解码组件（decoder-only，用于拉取并解码 Agent 头像）
│   └── smartring_plus/        # 本地 vendor 的 VIEWE SmartRing Plus BSP v1.1.2（覆盖 managed_components 同名组件）
├── main/                      # 参考固件入口：NVS + 串口 REPL + LVGL 圆屏 UI + 头像 + 音频重采样 + 客户端自动拉起
│   ├── lv_font_cjk_14.c       # NotoSansSC 14px/4bpp 简体中文字库（GB2312 6763 汉字+符号+ASCII，OFL）
│   └── licenses/              # NotoSansSC SIL OFL 许可证
├── partitions.csv             # 16MB Flash 双 OTA 分区表（2×5MB OTA + ~5.9MB 资源区）
├── sdkconfig.defaults*        # esp32s3 / 16MB QIO / 8MB Octal PSRAM 80MHz / USB-Serial-JTAG 控制台 / TLS 证书包
└── tests/                     # 主机原生单测（Go 向量字节级对比 + ASan/UBSan）与字形覆盖检查
```

## 已对齐的线协议契约（来自 aic-pod `core/protocol` 与 aic `libs/host` / `libs/natsauth`）

- **WSS 端点**：`{server_url}/api/nc`（`http`→`ws`、`https`→`wss`，支持路径前缀）；TLS 默认挂 `esp_crt_bundle_attach` 校验服务器证书（支持自定义 CA）。
- **NATS 认证**：`CONNECT` 的 **`auth_token`**（注意不是 `token`——NATS `jwt.ConnectOptions.Token` 的 json tag 是 `auth_token`）= 复合凭证去掉 `<36位host_id>.` 前缀后的前三段 JWT；第 4 段 `client_secret` 永不上 wire。auth callout 的用户 nkey 由服务端生成，客户端无需 nkey 密钥对。
- **订阅 / 发布白名单**（与 host JWT 权限一致）：
  - 唯一订阅：`u.{uid}.h.host_{host_id}.>`（sid=1）
  - 发布 caps：`u.{uid}.h.{host_id}.{ver}.caps`（`tool_protocols:["hosts_nats/3"]`、`fs.actions:[]` 显式不支持 fs、`device_type:"esp32"`、`device_info:{os:"freertos",arch:"xtensa",num_cpu:2}`）
  - 发布 presence 心跳：`u.{uid}.h.{host_id}.{ver}.presence`，默认 20s 一次（平台 40s 判离线）
  - 回包：`PUB <msg.reply> ...`（走 JWT `Resp` 响应权限；响应发布串行在 `tx_mutex` 下）
- **K_tool 派生**：`HKDF-SHA256(secret=client_secret, salt=host_id, info="aic/host/tool-request/v1")` 得 32 字节 → **base64url 无填充字符串**（43 字符）→ 该字符串的 ASCII 字节才是 HMAC-SHA256 密钥。
- **签名 preimage**：与 Go `json.Marshal(NatsRequest{Signature:""})` **字节级一致**：
  - 按 struct 声明字段顺序输出（而非输入 JSON 键序），遵守 `omitempty`（`origin/scope/grant_approved/cancel_id/timeout_ms/workdir/stdin/nosandbox/wait_ms`）；
  - 字符串按 Go 默认 HTML 转义（`<`→`\u003c`、`>`→`\u003e`、`&`→`\u0026`、控制字符、U+2028/U+2029）；
  - HMAC 前缀 `"hosts_nats/3\n"`。
- **请求校验**：`DisallowUnknownFields` 等价严格键检查、目的地/caller/nonce 合法性、`NatsVerify` 时效窗口（2min 时钟容差、32min 授权窗口、15min deadline 上限）、固定槽位 nonce 防重放（拷贝进槽位，无 arena 悬垂指针）、`Request.Validate` 全套 action/载荷互斥规则。
- **响应严格形状**：`Response{protocol, request_id, result|error}`；`exec` 的 `result` 只含 `content` 与 `attrs`，`attrs` 值全为字符串（`exit_code` 为字符串，截断时带 `"truncated":"true"`），普通命令非零退出以正常 `Output` 返回供模型按 `exit_code` 判断，协议/鉴权错误返回 `Fault`。
- **对时**：连接前请求平台公开接口 `GET {http_base}/api/time`，按往返中点计算单调时钟偏移（30 分钟周期刷新），不依赖 ESP 本地 RTC 是否已同步。
- **重连与 24h 断连**：平台 NATS user JWT 24h 到期会被服务端断开，客户端按正常断线指数退避重连并重新 auth callout、重发 SUB/caps/presence。连续 ≥3 次鉴权失败上报 `CREDENTIAL_INVALID` 状态并降频重连。

## 命令模型（`exec` script 在嵌入式端的语义）

- 每次 `exec` 执行**单条命令**（支持单/双引号与反斜杠转义；`ExecPayload.stdin` 通过 `ctx->stdin_data` 传给命令）。
- 管道 `|`、重定向 `< >`、多语句 `;`、多行、后台 `&`、命令替换 `$()` 明确返回 `unsupported` Fault，不假装执行。
- 内置 `commands` / `commands list` / `commands info <name>` 与 `<cmd> --help`，与平台 `exec` 工具描述教模型的发现方式一致。
- 参数辅助：`aic_cmd_flag`（`--flag value` / `--flag=value`）、`aic_cmd_has_flag`、`aic_cmd_pos`；已知布尔开关（`--json`、`--help` 等）不会吞掉后面的位置参数。
- 一期 `fs` 动作声明 `actions:[]`，收到返回 `unsupported` Fault；`cancel` 按 `request_id` + `origin` 匹配设置取消标志（命令处理函数内用 `aic_cmd_is_cancelled(ctx)` 轮询长循环退出）。

## 主机单测（无需 ESP-IDF 或开发板）

脚本会依次跑普通 `-O2 -Wall -Wextra -Werror` 测试和一轮 **AddressSanitizer + UndefinedBehaviorSanitizer** 回归（用于抓栈越界与未初始化读取）。

在 mbp 或 Linux 上直接执行：

```bash
/bin/bash aic-pod/esp/tests/run_host_tests.sh
```

覆盖：NIST/RFC4231 HMAC/SHA-256 向量、HKDF 派生 K_tool、Go `core/protocol` 生成的 8 个复合凭证用例（含负例）与 6 个签名/篡改/超窗验签向量（含 preimage 逐字节 `memcmp`）、命令 tokenizer / `--flag` 解析 / 管道拒绝、NATS 流解析器逐字节喂入（半包、含 NUL 二进制 payload、粘连帧）与严格响应 JSON。

`tests/testdata_vectors.h` 由 Go `core/protocol` 真实生成（生成器用于生成精确向量，不进固件编译）。

## 固件构建与近场/串口配网

本工程面向 `esp32s3`、16MB Flash、8MB Octal PSRAM 验证通过（参考硬件 VIEWE SmartRing Plus B V2）。

构建（需先安装 ESP-IDF v5.5.x 工具链，并确保 `cmake` 与 `ninja` 在 PATH）：

```bash
cd aic-pod/esp
idf.py set-target esp32s3 build
```

刷写与打开监视器（**刷写会覆盖原固件，操作前先完整备份 16MB Flash**）：

```bash
idf.py -p /dev/cu.usbmodem1101 flash monitor
```

启动后同时开启 `hosts_nearby/1` NimBLE 配置服务。iOS/Desktop `aicHost.nearby.scan/configure` 在同一 BLE 通道完成发现和 Wi-Fi/服务器/设备静态 Key 写回；顶级直连设备由配置方调 `/api/nc/ensure` + `/api/nc/issue`（`ttl_seconds=0` 客户端默认 10 年）续期同一 Host 的独立 Key 后 apply 给 ESP，ESP 自己持 Key 直连 NATS。设备 UUID 由 EFUSE MAC 与固定命名空间经 SHA-256 派生为 UUIDv8，并持久化校验；同一芯片清空 NVS 后仍恢复相同身份，不同芯片刷入同一 factory 镜像也不会共享 Host。主广播只放 flags + Service UUID，完整设备名放 Scan Response，避免 32 字节超载导致不广播。GATT UUID、8 字节分片头与安全边界见 `../docs/reference/nearby.md`。当前 ESP 配置为直接 NATS Host，附属 `relay` 明确返回 unsupported。制作通用 factory 镜像有两条已验证路径：①在擦除整个 NVS 后保持 ROM bootloader、不启动应用，立即 `read_flash` 导出；②用 `esptool merge_bin --fill-flash-size 16MB` 组合当前 bootloader、分区表、全 `0xFF` NVS、初始 OTA data 和应用，其余区域填充 `0xFF`，避免为导出镜像再次破坏当前配对。两种方式都必须逐段比对并确认 NVS 全为 `0xFF`，不得携带连接配置、BLE 配对、射频校准或 `local_irk`。

空配置启动时屏幕立即显示“请打开 ivec.ai / 设备页添加并连接”，不等待 Wi-Fi/IP 事件；未配置时点击不会进入语音状态，未在线时也不会被自动时钟页覆盖。Nearby 在每次 BLE 连接成功后主动发起 Security Request，确保已配对中心重连时先恢复加密，再进行加密写入；对重复配对事件只接受不降低密钥长度、认证和 Secure Connections 等级的新绑定，删除冲突旧 bond 后重试，避免中心端已忘记而设备仍保留旧配对时永久卡在 Write/Notify。若设备重置或刷入空 factory 后，中心端报 `Peer removed pairing information` / GATT discovery 前断连，必须先在系统蓝牙设置中忽略/忘记旧的 AIC ESP32 配对再重试；该操作只清理电脑上的旧配对，不删除平台 Host。

也可通过 USB-Serial-JTAG 串口 REPL（提示符 `aic> `）下发配置并持久化到 NVS（namespace `aic_cfg`，写后自动重启干净生效）：

```text
set_wifi <ssid> <password>
set_server http://192.168.31.3:4002
set_key <host_id>.<jwt>.<client_secret>
set_rt_model qwen3.8-omni-flash-realtime
set_rt_agent aic
show_cfg
```

配置齐全且拿到 IP 后自动启动 `aic_client`（NATS 执行通道）与 `aic_realtime`（native PCM16 实时语音）并拉取核心 Agent 头像显示到圆屏；圆屏只显示核心 Agent 头像与名称、在线状态、用户转写、助手字幕和底部 host 短码/电量。

平台 `exec`（`_host` 为设备 ID）可调用的内置工具：
- `sysinfo`：固件/堆/PSRAM/`dma_free`/`dma_largest`、IP/RSSI、`rt_model`/`rt_agent`/`rt_state`；
- `board battery|info|volume|screen ...`：AXP2101 电量、音量、屏幕亮度与文字消息；
- `voice status|mute|interrupt|ask --text "..."`：语音状态、麦克风静音、打断、发送文本触发 native 语音回复。

### 本地 BSP 覆盖与中文字体

- `components/smartring_plus` 由官方 BSP v1.1.2 vendor 而来（已从 `main/idf_component.yml` 移除 `viewesmart/smartring_plus` 避免重复链接）。改动：LVGL draw buffer 改为**内部 RAM 20 行双缓冲**（`SPI_WITHOUT_PSRAM_DEFAULT_CONFIG` + `buffer_height=20`），让 SPI 直接零拷贝发送，免掉每次 flush 在内部 RAM 临时申请 28KB bounce buffer 导致的 `ESP_ERR_NO_MEM`；LVGL worker 栈放 PSRAM（`stack_in_psram=true`）。
- 中文字体：`lv_font_cjk_14.c` 由 NotoSansSC-Regular + `lv_font_conv`（`--size 14 --bpp 4 --format lvgl --no-compress --no-prefilter -r 0x20-0x7e --symbols <GB2312字符集>`）生成。**不要使用 LVGL 自带 `lv_font_source_han_sans_sc_16_cjk`**——它只是约 800 字的日/繁/简混合演示子集，大量简体字会显示方框。修改 UI 中文文案后跑 `python3 tests/check_font_coverage.py` 检查字形覆盖；生成工具与源字体在 mbp `/Users/veypi/workspace/esp/font-tools/`。

### sdkconfig 内存关键配置（勿回退）

- `CONFIG_SPIRAM_MALLOC_ALWAYSINTERNAL=2048`：>2KB 的普通 malloc 优先走 PSRAM。
- `CONFIG_MBEDTLS_EXTERNAL_MEM_ALLOC=y`（关闭 `MBEDTLS_INTERNAL_MEM_ALLOC`）+ `CONFIG_MBEDTLS_DYNAMIC_BUFFER=y`：IDF 默认强制把每条 TLS 约 20KB+ 缓冲分配在内部 SRAM，几条并发 TLS 就会吃光内部 RAM，必须挪到 PSRAM。
- 内部栈只留给会碰 flash/NVS 擦写或 `vTaskDelete(NULL)` 自删路径的任务；纯网络/外设循环任务（`housekeeping`、`mic_task`、`speaker_task`、`avatar_fetch`）用 `xTaskCreateWithCaps(..., MALLOC_CAP_SPIRAM | MALLOC_CAP_8BIT)` 分配 PSRAM 栈。
- Nearby/NimBLE 用 `CONFIG_BT_NIMBLE_MEM_ALLOC_MODE_EXTERNAL=y` 把 host 分配放 PSRAM，任务 TCB 仍留内部 RAM。NATS supervisor 与 Realtime manager/callback 使用 PSRAM 栈，执行 flash/NVS 命令的 NATS worker 保持内部栈；任务退出后挂起并由父生命周期删除/复收，禁止 PSRAM 栈自删；`aic_client_start` 错误必须显式处理。Realtime 的 EventGroup、信号量、上下行队列与 32 条 `cb_msg` 队列全部使用静态 PSRAM 控制块/存储，避免 BLE + NATS 同时上线后内部 RAM 只剩几百字节。Nearby 配置后的 2 秒延时重启复用内部栈 `housekeeping_task`，不再临时创建重启任务。

### 真机验证补充（2026-12-27 M2）

- Realtime：`POST /api/ai/realtime`（只传 `model`、`agent_id`、`auto_tts`）→ `GET /api/ai/sessions/{id}/realtime` WSS（`Authorization: Bearer <前三段JWT>`）→ `session.ready driver=native in=16000 out=24000`；`voice ask` 实测 `speaker_samples_played` 增长、扬声器正常播放 native 回复；麦克风采样 I2S 48k 立体声转 16k 单声道持续上行。
- 关键修复与教训：
  1. `aic_realtime_init` 曾在 `free(cbuf)` 后才 `snprintf` 拼 `dc.auth_token`（指向 `cbuf` 内部）→ use-after-free 让 `Authorization: Bearer` 只剩堆元数据字节 `0x14`，Go HTTP 解析层直接回裸 `400 Bad Request`；务必先拼完再 `free(cbuf)`；
  2. `esp_http_client` 的 Bearer 请求头缓冲受 `buffer_size_tx` 限制（默认 512 太小），带 JWT 的 HTTP 需 ≥4096/4096；
  3. 头像 WebP 是 RGBA 且透明区藏有粉紫残色，必须**预乘 alpha 插值并与屏幕底色合成**，只读 RGB 会背景发粉、白衣服过曝；
  4. 电池供电下拔插 USB / RTS 硬复位会让 Octal PSRAM 未掉电而卡死在应用启动 `mspi_init`（`cpu_start` 日志前无任何输出、NATS 不上线）——**必须长按电源键 4–5s 彻底断电冷启动一次**恢复；
  5. macOS 上 pyserial 显式 `dtr=False` 会导致 USB-Serial-JTAG 收不到数据；读日志用默认 `DTR=1`，避免跨复位长期持有串口句柄。
  6. `esp_websocket_client` 的 `d->fin` 是**整个 WS 帧的 FIN 位**（跨多个 TCP 块的大帧每一小块回调里 `fin` 都是 true），不能单独拿 `d->fin` 当消息完整判断——必须 `d->payload_len <= end_off`（当前帧收满）才交付 `handle_rt_json`，否则大 JSON 解析失败且按非零 `payload_offset` 错位拼接；同理 `xEventGroupWaitBits` 等待位掩码里含 `EV_WS_DISCONNECT`/`EV_STOP` 时严禁 `xWaitForAllBits=pdTRUE`（否则必等满超时）。
- 回声抑制（无硬件 AEC 参考信号）：`audio_io` 采用半双工麦克风门控——扬声器未静音播放期间及静音后 `ECHO_TAIL_MS`（900ms 房间混响保护期）内，麦克风照常读取 I2S 但**不向云端上行**音频块，避免 server_vad 听到自身 TTS 回声造成自问自答循环。代价是扬声器发声期间及刚停约 1 秒内不支持语音插话打断（播完约 1 秒后正常拾音）。

### 产品 UI/UX（「深渊光环」方案，2026-12-28）

- 视觉：纯黑 `#05080F`（清除 LVGL 默认主题渐变），**最外层 336px 整屏外框光环**（`lv_arc` 动画，40ms LVGL 定时器驱动：待机呼吸、聆听随麦克风电平跳动、思考旋转弧、说话随输出电平紫青律动、静音暗灰、异常琥珀橙）+ 中央 156px 圆形头像（libwebp `WebPDecoderConfig.use_scaling` 直接缩放解码 + 预乘 alpha 与圆形抗锯齿遮罩合成到屏幕底色）。头像有 **PSRAM 缓存池（16 槽）**：agents 列表拉取后按列表自带 `ico` URL（版本 URL 变化自动失效）后台预拉全部头像进缓存；横滑命中缓存时同毫秒秒切头像（不重复发 JSON 或图片请求），未命中插队优先拉当前选中项；名字 + 底部单焦点 2 行字幕（用户青色 / 助手白色，超时回落到状态词，不再常驻 `0009 BAT` 工程串）；顶部仅显示充电闪电 / 低电 / 静音微图标。
- 字体：中文统一用 `lv_font_cjk_16`（GB2312 全量），`lv_font_cjk_14` 仅用于时钟页小名字；时钟大数字用内置 `montserrat_48`（`sdkconfig` 已开启）。
- 空配置引导：启动后立即显示“请打开 ivec.ai / 设备页添加并连接”；不依赖永远不会到来的 IP 事件，未配置点对话按钮也不进入语音，只有 NATS 在线时才允许 3 分钟无操作后切到时钟页。
- 手势（`ui.c` 在 `PRESSED`/`RELEASED` 按起点位置与位移阈值判定，不依赖未开启的 `LV_USE_GESTURE_RECOGNITION`）：
  - **仅底部「开始对话」按钮 = 对话模式开关（2026-12-29 用户改定，废弃全屏轻点开关）**：头像/名字下方固定一个 `152×40` 胶囊按钮（y 中心 298），待机显示「开始对话」，对话中显示「结束对话」。开机或切换 Agent 后进入待机（不自动建会话/不连语音 WS，不消耗模型资源，字幕提示“点下方按钮开始对话”），点该按钮才进入对话；对话中再点它退出对话（关 WS 并调用 `DELETE /api/ai/sessions/{id}` 释放云端上游会话，回待机）。**全屏背景轻点不再触发任何对话动作**，避免横滑切头像、竖滑调音量时手势未满阈值被误判为轻点而误开对话。按钮 label 状态由 `enter_conversation`/`exit_conversation` 经 `ui_set_conversation_active` 同步。**连续 5 分钟没有真实用户语音输入**（以 `user.speech.started`/`user.transcript.final` 计时，环境底噪和助手说话不续期）自动退出对话回待机。静音控制保留在 `voice mute` 工具/命令；
  - **左半区上下滑**：音量 ±10（弹数字+进度条，1s 防抖后写 NVS）；**右半区上下滑**：亮度 ±15（下限 10%，同样防抖持久化 `bright`）；
  - **左右横滑**：循环切换 agents 列表中的下一个/上一个 Agent（只换当前头像与名字，不显示列表；`agent_ctrl` 后台拉取 `/api/ai/agents` 列表并调 `aic_realtime_set_agent` 重建会话、通知头像任务拉新头像，选中 `rt_agent` 持久化）；
  - **长按 2 秒**（外圈进度环）：请求安全软关机。插着 USB 充电时不执行假断电而是提示“请先拔掉 USB”；电池供电下拉高 GPIO47 保持 **5.5s**（本地 BSP 将 `BOARD_PW_OFF_HOLD_MS` 从 3500 调到 5500，3.5s 在部分电源键芯片批次上偏临界不触发断电）模拟长按电源键；若仍返回（断电未生效）自动恢复主界面并提示“关机未生效，请重试”，绝不把 housekeeping 永久挂起卡死屏幕。
  - 无操作 30s 自动降背光到 20%（触摸或语音活动恢复），无操作 3 分钟且空闲在线自动切到**时钟表盘页**（UTC+8 由 `/api/time` 偏移计算，秒进度外环；触摸即回主界面）。
- NVS 单写者纪律：`housekeeping_task` 保持**内部 RAM 栈**并独占所有用户偏好 NVS 落盘；UI 回调在 LVGL worker（PSRAM 栈）上运行，禁止在 LVGL 回调或 PSRAM 栈任务里做 NVS 写入。
- 内部 RAM 栈预算：WS 任务栈必须开 `CONFIG_ESP_WS_CLIENT_TASK_STACK_IN_EXT_RAM=y`（两个 WS 任务省 16KB 内部栈，否则云端 HTTPS/WSS 并发时出现 `Error create websocket task`）；LVGL worker 栈放 PSRAM 且大小为 16KB（`adapter_cfg.task_stack_size`）；头像解码任务钉在 CPU1 避免抢 Wi-Fi/LVGL 所在 CPU0。
- 串口调试手势模拟：`swipe <l|r|tap|vu_l|vd_l|vu_r|vd_r>`（直接调用与触摸相同的 `ui_action_handler`；其中 `tap` 模拟底部对话按钮点击）。配网二维码暂未实现，后续纳入 `aic-pod` 统一设备发现流程设计。

## 真机验证记录（2026-12-27）

已在 VIEWE SmartRing Plus B V2（ESP32-S3 N16R8）上刷机并直连本地 **4002** 平台实测通过：

- 设备记录名 `esp-smartring-plus`，平台 Host ID `2e0720b76a9d2696577e5f55d74ae2f40009`（短码 `0009`），`caps` 上报 `device_type="esp32"`、`device_info={os:"freertos",arch:"xtensa",num_cpu:2}`。
- 平台 `last_seen` 心跳正常刷新，NATS 连接在线稳定。
- 平台 AI `exec` 工具端到端实测：
  - `sysinfo` 返回板子真实状态（固件版本、堆/PSRAM/Flash 大小、IP、RSSI），带 `stdin` 参数也完整传到；
  - `commands` 返回内置命令清单；
  - `sysinfo | grep chip` 返回 `unsupported` Fault（明确不支持 shell 管道）。
- 实测踩坑修复记录：
  1. NATS `CONNECT` 字段名必须是 **`auth_token`**（不是 `token`）；
  2. HKDF 展开循环内 HMAC 密钥块从 32 字节 `prk` 读满 64 字节造成越界读栈——macOS 栈零页掩盖了问题，真机 Xtensa 暴露；已改为 32 字节后补零并将 ASan/UBSan 纳入常驻测试脚本；
  3. 硬重启后平台首次 `Authorization Violation` 是平台 `probeHostExclusive` 对旧连接的探活互斥窗口，指数退避第二次重连即恢复在线。

## 当前边界与下一步

- 串口 REPL 明文下发凭证仅用于开发联调；`aic_nearby` 已提供 BLE 加密配置通道，可写回 Wi-Fi + server_origin + credential。长期凭证持久化到 NVS，重复 Nearby 配置复用 Host 并续期，不执行 Reset。
- 语音对话走独立的 `aic_realtime` 组件直连 AIC Realtime WS（`driver` 由云端按 `model` kind 派生为 `native`，流式 PCM16），不在 `aic_client` 内耦合音频或 UI。
- 协议与版本字段：CONNECT `name` 固定上报 `aic/1/<host_id>`（协议版本 `1`），caps 上报 `client_version`（默认 `CONFIG_AIC_CLIENT_DEFAULT_VERSION`，纯展示原样上报），以 `device_type="esp32"` 标识设备形态。
- 原始 16MB 小智固件完整备份保留在 `/Users/veypi/workspace/esp/backup/smartring-plus-full-16MB.bin`，可随时刷回。
