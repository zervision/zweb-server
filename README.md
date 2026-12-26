# zweb-server

zeroo vision 的边端视频物联平台。把 GB28181、ONVIF 和厂商插件接入的摄像机、通道统一成一套模型来管理，提供 Web 管理页面和客户端 API。

## 做什么的

一批摄像头接进来，管设备、管通道、管目录、管录像计划、管报警，给浏览器和客户端提供统一的预览、回放接口。视频流不经过这个服务：预览时平台向媒体引擎申请流地址，播放器直连 ZMS / ZCS。它不做转码、不转发、不落盘视频。

## 有什么

- 设备接入：GB28181（内置 SIP 服务器，默认 5060 UDP/TCP）、ONVIF、私有 SDK 插件（`-tags plugaccess`，仓库自带 Windows 版设备代理和插件运行时）
- 设备 / 通道 / 能力模型统一，目录归属（行政区划、业务分组）
- 预览与回放 API：通道播放向 ZMS 申请流，返回 FLV 地址；录像支持云端录像（ZCS）和设备本地录像（GB28181 设备存储、ONVIF Profile G）
- 录制计划、云端录像时间轴
- 事件与报警：ZCS 封口回调、插件 MQTT 事件入库，报警投影
- 电子地图、用户 / 角色权限、开放 API Token、数据字典
- 媒体节点（ZMS）、存储节点（ZCS）自注册纳管，媒体会话查看
- Web 前端（Vue + Vite），设备代理 agent（`bin/agent/`，服务启动时自动拉起）

每个菜单页面做什么、对应哪些代码，见 [docs/zeroo-web-server功能清单.md](docs/zeroo-web-server功能清单.md)。

## 优势

- 标准协议接入：GB28181 内置 SIP 服务器，ONVIF 原生支持，海康等私有 SDK 走插件，设备可以混着接
- 只做控制面：不转码、不转发、不落盘视频，视频由播放器直连 ZMS / ZCS，平台压力小
- 设备、通道、能力一套模型，换接入协议不用换上层业务
- 云端录像和设备本地录像统一成一个回放接口，浏览器和客户端不用区分
- 自带 Web 管理台和设备代理，Windows 下建库、改配置就能跑

## 怎么编译

后端 Go（无 CGO），前端 Node + Vite，分开编。设备代理和插件运行时已随仓库放在 `bin/agent/`，不需要自己编。

Windows（PowerShell）：

```powershell
$env:CGO_ENABLED="0"
go build -tags plugaccess -o bin\zws-server.exe .\cmd\server
cd frontend; npm install; npm run build
```

Linux x64：

```bash
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -tags plugaccess -o bin/zws-server ./cmd/server
cd frontend && npm install && npm run build
```

Linux arm64：把 `GOARCH` 换成 `arm64`，前端同上。

说明：

- 不需要插件能力可以不带 `-tags plugaccess`：`CGO_ENABLED=0 go build ./cmd/server`
- `bin/agent/` 里的代理和插件是 Windows 版。Linux / ARM 部署如果没有同平台 agent，把 `configs/config.yaml` 里的 `agent.mode` 设为 `off`，GB28181 / ONVIF 接入不受影响
- 媒体引擎 zmedia-fusion 按目标平台单独准备（见 [zmedia-fusion-pub](https://github.com/zervision/zmedia-fusion-pub) 或源码构建）

## 怎么用

需要 MySQL（Redis 可选）。首次复制模板并建库：

```bash
cp configs/config.example.yaml configs/config.yaml   # 真实配置不入库
mysql -uroot -p < sql/init_zws_mysql.sql
```

- `configs/config.yaml`：服务端口（默认 80）、对外基址 `public_url`、MySQL / Redis、播放签名、GB28181 默认参数等，按环境改 `CHANGE_ME` 处
- `configs/agent.yaml`：设备代理配置，本地托管一般不用改

启动：

```bash
# 后端（默认读 configs/config.yaml）
./bin/zws-server.exe

# 前端开发服务器（18092，/api 已代理到后端）
cd frontend && npm install && npm run dev
```

浏览器打开 `http://127.0.0.1:18092`，默认账号 `admin` / `admin`。后端默认监听 80（API 入口，直接打开是 404 正常）。

平台要接媒体引擎，把 zmedia-fusion 起起来并在它的 `conf/adv_config.ini` 里配好 `[api] secret`，节点会自动注册到平台（媒体节点 / 存储节点页面可见）。播放链路是：平台下发流地址，浏览器 / zclient 直连媒体引擎。

生产部署：`frontend/dist/` 交给 Nginx 静态托管，`/api` 反代到后端，`/live`、`/hls`、`/whep`、`/index/api` 反代到同机 zmedia-fusion 的 8080。

## 目录

- `cmd/server` 入口；`cmd/hashpass` 生成密码哈希
- `internal/` 后端各模块（接入、设备通道、媒体、存储、事件、用户权限、API 等）
- `frontend/` Vue 管理页面
- `configs/` 配置模板；`sql/` 建库脚本；`bin/agent/` 设备代理与插件运行时
- `docs/` 功能清单；`api/openapi.json` 对外 API 定义

## 许可

MIT，见 [LICENSE](LICENSE)。Copyright (c) 2026 chenqianwu (Zeroo Vision)。
