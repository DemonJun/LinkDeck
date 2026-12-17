# LinkDeck

LinkDeck 是基于 Go、SQLite、Vue 3 和 Ant Design Vue 的自托管订阅与节点管理工具。Go 服务提供 API 和内嵌的前端静态资源；真实节点探测和中继使用由系统管理的 Mihomo 内核。

## 功能

- **订阅来源**：导入 URL、文本或手动节点，查看流量和到期信息，保留同步快照，并支持节点名称前缀。
- **节点探测**：检测通用连通性、ChatGPT 与 Gemini；可选择在地区检测通过后调用 Gemini Embedding API。支持每日定时探测和手动下载测速。
- **节点中继**：为存活节点分配独立端口，由受管理的 Mihomo 提供 HTTP / SOCKS5 代理，并展示连接状态。
- **实时订阅**：支持 Surge、Loon、sing-box 和 Mihomo，按通用、ChatGPT、Gemini 或双解锁能力生成直连和中继订阅，拉取时使用当前探测结果。
- **内核管理**：可选择 Release、Preview、Smart 渠道，手动或自动更新 Mihomo；可配置 GitHub Token 和中继下载代理。

## 基本使用

1. 启动 LinkDeck，在「订阅来源」中添加来源并同步。
2. 在「节点中继 → 中继设置」中安装 Mihomo 内核，再到「节点探测」执行检测。
3. 在首页或「订阅发布」复制所需客户端及能力分组的订阅链接。如需中继链接，先启动中继并配置客户端可访问的地址和端口。

> 中继节点的下载代理依赖已经运行的 Mihomo；首次安装内核时应使用系统默认网络。更新成功后，正在运行的中继需要重新启动才能使用新内核。

## 获取构建产物

GitHub Actions 在推送到 `main` / `master`、推送 `v*` 标签、提交 PR 和手动触发时构建 Linux、macOS 的 amd64 / arm64 二进制归档；可在对应工作流运行的 Artifacts 中下载 `linkdeck-binaries`。推送 `v*` 标签时，工作流还会创建 GitHub Release，附带归档与 `SHA256SUMS`。

工作流同时构建 Linux amd64 / arm64 容器镜像，非 PR 运行会推送到 Docker Hub 的 `jundemon/linkdeck`。默认分支更新 `latest`，标签推送生成对应版本标签。仓库 Actions 的 Secrets 需配置 `DOCKERHUB_USERNAME` 和具有镜像推送权限的 `DOCKERHUB_TOKEN`。

## 版本与发布

应用版本以 Git 标签为准，采用 `v主版本.次版本.修订版本`，例如 `v1.0.0`；预发布可使用 `v1.1.0-rc.1`。非标签的 CI 构建显示为 `dev-<提交短哈希>`，本地默认显示 `dev`。运行 `linkdeck -version` 或查看系统信息可确认版本；前端包的 `package.json` 版本不作为应用发布版本。

确认变更已提交并推送到目标分支后，创建并推送版本标签：

```bash
git tag -a v1.0.0 -m "v1.0.0"
git push origin v1.0.0
```

标签推送会触发 GitHub Actions，测试并构建四种 Linux / macOS 二进制归档、`SHA256SUMS`，创建附带自动生成说明的 GitHub Release，并发布同标签的多架构 Docker Hub 镜像。带 `-` 的标签会创建为预发布版本。可在仓库 Actions 查看执行状态，在 Releases 下载产物；镜像地址为 `jundemon/linkdeck:v1.0.0`。构建和镜像发布分别执行，应分别检查结果；Release 工作流需有 Contents 写权限。

本地构建可运行 `make build VERSION=v1.0.0`；直接使用 Docker 构建时传入 `--build-arg VERSION=v1.0.0`。

## Docker 运行

将下面的 `v1.0.0` 替换为已发布的版本。以下命令在容器内配置管理员口令，并把数据目录保存在宿主机：

```bash
export LINKDECK_ADMIN_PASSWORD='替换为管理员口令'
docker run -d --name linkdeck --restart unless-stopped \
  -p 8080:8080 \
  -e LINKDECK_ADMIN_PASSWORD \
  -e TZ=Asia/Shanghai \
  -v "$(pwd)/data:/app/data" \
  jundemon/linkdeck:v1.0.0
```

访问 `http://<服务器IP>:8080`。Mihomo 内核由 LinkDeck 管理，保存在挂载数据目录的 `bin/mihomo`。首次使用时请在「节点中继 → 中继设置」中选择渠道并安装；镜像不预装该内核。官方接口不可用时需要先恢复对官方发布服务的正常访问。未安装内核时，真实探测和中继不可用。

中继端口需要额外映射，例如在 `docker run` 中加入 `-p 20000-20019:20000-20019/tcp -p 20000-20019:20000-20019/udp`，并在中继设置中将端口范围设为 `20000–20019`、对外宣告地址设为客户端可访问的宿主机地址。需要更多节点时须同步扩大端口范围和 Docker 端口映射。

## Linux / macOS 独立二进制运行

从 Actions 或 Release 下载适合系统和架构的归档，例如 `linkdeck-linux-amd64.tar.gz` 或 `linkdeck-darwin-arm64.tar.gz`，在目标机器解压并启动：

```bash
tar -xzf linkdeck-linux-amd64.tar.gz
chmod +x linkdeck-linux-amd64
export LINKDECK_ADMIN_PASSWORD='替换为管理员口令'
export LINKDECK_DATA_DIR="$PWD/data"
./linkdeck-linux-amd64 -listen 0.0.0.0:8080
```

macOS 请将上面的文件名替换为 `linkdeck-darwin-arm64`（Apple Silicon）或 `linkdeck-darwin-amd64`（Intel）；Linux ARM64 使用 `linkdeck-linux-arm64`。二进制已内嵌前端，运行时无需 Node.js。Mihomo 由应用安装并管理在数据目录中，首次使用前请通过中继设置安装。

## 仅暴露订阅接口

管理界面和 API 建议保留在可信网络。可通过 `LINKDECK_DIST_LISTEN_ADDR=127.0.0.1:8443` 启用单独的订阅监听，再让 Caddy 反代该端口。该监听只提供 `/s/` 下的订阅接口；设置后管理端口不再提供订阅接口。部署 Caddy 后可设置 `LINKDECK_PUBLIC_BASE_URL=https://你的订阅域名`，以便界面生成正确的复制链接。中继订阅中的主机地址另在中继设置中配置，必须是客户端能够访问的地址。

```caddyfile
sub.example.com {
    reverse_proxy 127.0.0.1:8443
}
```

## 数据与常用设置

- `LINKDECK_LISTEN_ADDR`：管理监听地址，默认 `127.0.0.1:8080`；`-listen` 可覆盖。
- `LINKDECK_DATA_DIR`：数据目录，默认 `./data`，包含 SQLite 数据库和主密钥；备份时应同时保留数据库及主密钥。
- `LINKDECK_ADMIN_PASSWORD`：管理员登录口令；为空时采用现有免登录模式。
- `LINKDECK_DIST_LISTEN_ADDR`：可选的订阅专用监听地址。
- `LINKDECK_PUBLIC_BASE_URL`：复制订阅链接使用的对外 URL。
- `LINKDECK_FRONTEND_PROXY`：开发期 Vite 反向代理地址。
- `LINKDECK_ALLOWED_PRIVATE_HOSTS`：允许抓取的私有上游主机白名单，逗号分隔。

开发时可使用 `LISTEN=0.0.0.0:8080 make dev` 启动 Go 和前端热重载。正式产物由 GitHub Actions 构建，不要求在运行服务器安装 Go 或 Node.js。
