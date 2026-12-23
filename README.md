# zeroo-web-server

**智能物联（AIoT）云端控制面**

![zeroo-web-server 在整体架构中的位置（云端控制层）](docs/assets/zeroo-web-server.jpeg)

## 是什么

设备接入、管理、业务承载平台，也是设备、通道、能力模型的归一化物联中台。

支持 GB28181、ONVIF 标准协议；私有 SDK 协议通过插件接入，设备/通道/能力模型统一归一。
平台菜单、页面与对应代码见 [docs/zeroo-web-server功能清单.md](docs/zeroo-web-server功能清单.md)。

## 编译（Windows / Linux / ARM）

后端 Go，前端 Node + Vite，分开编；协议访问插件（`-tags plugaccess`）随仓库 `bin/agent/` 提供 Windows 运行时。

### Windows

```powershell
# 后端
$env:CGO_ENABLED="0"
go build -tags plugaccess -o bin\zws-server.exe .\cmd\server

# 前端
cd frontend; npm install; npm run build    # 产物在 frontend/dist/
```

### Linux x64

```bash
# 后端（静态链接，无 CGO）
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -tags plugaccess -o bin/zws-server ./cmd/server

# 前端
cd frontend && npm install && npm run build
```

### Linux arm64 / ARM

```bash
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -tags plugaccess -o bin/zws-server ./cmd/server
# 前端同 Linux x64：npm run build
```

> 说明：仓库自带设备代理 `bin/agent/zws-agent.exe` 及插件为 Windows 版；Linux/ARM 部署时若无同平台 agent，请把 `agent.mode` 设为 `off`（仅用 ONVIF/GB28181 接入）或单独部署对应平台的 agent。媒体引擎 zmedia-fusion 需按目标平台单独构建（见其 README）。不含插件能力可不带 `-tags plugaccess`（`go build ./...` 仍通过）。

## 配置

只有 `configs/` 下两个文件，首次复制模板后按实际环境改 CHANGE_ME 处即可：

```bash
cp configs/config.example.yaml configs/config.yaml   # 真实配置不入库
```

- **configs/config.yaml** —— 服务端口（默认 80）、对外基址 public_url、MySQL/Redis（默认本机）、播放签名、GB28181 默认段等
- **configs/agent.yaml** —— 设备代理配置，本地托管时一般不用改

参考模板：[zdesign/templates/zedge-config.yaml](../zdesign/templates/zedge-config.yaml)。

## 运行

```bash
# 首次先建库
mysql -uroot -p < sql/init_zws_mysql.sql

# 起后端（默认读 configs/config.yaml，默认监听 0.0.0.0:80）
./bin/zws-server.exe

# 前端另开一个终端（开发服务器监听 18092）
cd frontend && npm run dev
```

开发时浏览器打开 **http://127.0.0.1:18092**（`/api` 已代理到后端）；生产直接访问后端 80（或 Nginx 443）。直接打开后端 80 得到 `404 page not found` 是正常的（API 入口，无页面）。

server 启动时会自动拉起并守护设备代理 `bin/agent/zws-agent.exe`，插件也一起起来，不需要单独启动。
agent 和插件运行时（含海康插件及 DLL）已随仓库放在 `bin/agent/`，不需要额外构建或下载。

生产部署：把前端 `npm run build` 的 `dist/` 交给 nginx 静态托管，`/api` 反代到 zedge（Nginx 模式下 `server.port=8081`，对外 443）；媒体路径 `/live`、`/hls`、`/whep`、`/index/api` 反代到同机 zmedia-fusion 的 8080。端口规划见 [zdesign/03-端口与配置规范.md](../zdesign/03-端口与配置规范.md)。
