# SkyShield

[![License: AGPL-3.0](https://img.shields.io/badge/License-AGPL--3.0-blue.svg)](LICENSE)

天穹（SkyShield）把组织资产、传统扫描结果、AI 对话与任务、漏洞证据和通知记录汇集到同一平台。从组织定位到根域名后，可以查看关联资产，再追溯一条发现来自哪次运行、哪份证据，以及是否已经复核。项目基于 LunaFox，并集成 ARTEX 和 Norma 运行时。请仅对明确授权的目标使用扫描和测试功能。

项目即可以使用传统利用既定程序/脚本的方式进行信息收集(子域名爆破，端口扫描，漏洞扫描)，又可以利用当下流行的AI Agent框架进行渗透测试，代码审计，固件分析等功能，覆盖企业日常资产管理，漏洞发现等需求。

不会部署的，让AI给你部署就行了。



## 部署环境与建议配置

部署环境为 **Ubuntu**，建议单机配置如下：

| 项目 | 建议配置 |
| --- | --- |
| CPU | 4 核 |
| 内存 | 16 GB |
| 存储 | 250 GB |

本地部署和 Docker 部署均按此配置规划。存储用于程序、容器镜像、数据库、固件样本、证据及备份；增加并发任务或长期保留大量数据时，应相应扩容。

## 部署后从哪里访问

| 部署方式 | 本机浏览器 | 同一局域网 | 默认监听 |
| --- | --- | --- | --- |
| 本地单机 | `http://127.0.0.1:3000` | `http://服务器IP:3000` | `0.0.0.0:3000` |
| Docker | `https://127.0.0.1:8443` | `https://服务器IP:8443` | `0.0.0.0:8443` |

上表为默认端口，实际以部署时的 `PUBLIC_PORT` 为准。例如设置 `PUBLIC_PORT=3443` 后，访问 `https://服务器IP:3443`。便携入口 `deploy.sh` 从 shell 环境读取该值；源码入口 `docker.sh` 读取项目 `.env`。

本地部署如需 HTTPS，可运行 `./local.sh https --host 服务器IP` 增加 `https://服务器IP:3443` 入口，并在访问电脑上信任本地 CA；详见[本地 HTTPS 配置](docs/08-本地单机部署.md#本地-https-入口)。

**全新部署**的管理员账号和初始密码均为 `admin`。首次登录后请修改密码。升级或重启已有实例时，请使用该实例当前的账号密码。



## 常用功能

| 页面入口 | 可以做什么 |
| --- | --- |
| 资产 → 选择组织 | 查看根域名、子域名、IP 数量和资产明细。根域名详情提供层级树和可折叠拓扑，默认隐藏已识别的 CDN 节点，可按需显示。 |
| AI 对话 → 探索链路 | 按任务阅读一次运行，查看每段的目的、来源、实际步骤及登记的发现。 |
| AI 对话 → 会话文件 | 浏览文件夹，下载或删除报告、生成文件和上传附件，也可删除整个文件夹。 |
| 固件安全工作台 → 项目概况 / AI 任务 / 固件项目 / 固件漏洞 | 上传镜像，通过独立固件 Agent 使用 REA/Ghidra 等工具开展静态安全与合规检查，查看证据并导出六章测试报告；Markdown/PDF 漏洞详情包含 AI 任务中最新保存的完整报告，历史项目可直接重新导出。[部署与范围](docs/19-固件安全工作台.md) |
| AI 对话 / AI 任务 → 反连监控 | 为 SSRF 等授权测试分配独立 HTTP/HTTPS、可选 DNS 地址，查看回连证据；AI 可自动申请、等待和停止探针。 |
| 漏洞管理 → 漏洞详情 | 分别查看漏洞名称、类型、来源和复核状态。已保存的 HTTP 请求和响应可按 Raw 格式核对。 |
| AI 设置 → AI 通知推送 | 配置漏洞通知渠道，查看投递记录和失败原因。 |
| 工具 → 数据包重放 | 手动查看和发送 HTTP Raw 报文；未发送的请求草稿、标签和设置也会按账号自动保存。 |
| 工具 → 记事本 | 创建多篇 Markdown 笔记，支持编辑、预览、复制粘贴和按账号自动保存。 |
| AI 设置 → MCP → afrog_readonly | 查询 afrog 已有发现、证据和观测记录，支持独立版本检查、更新和回退。[接入与更新](docs/20-afrog接入与更新.md) |
| 页面右上角 MCP → 客户端授权与连接诊断 | 为外部客户端选择组织和工具，签发、轮换或撤销密钥，验证实际地址、鉴权和工具发现。 |

系统总览

![image-20261213155758929](images/image-20261213155758929.png)

监控大屏

![image-20261213155850619](images/image-20261213155850619.png)



## 本地一键部署

Ubuntu 本地部署需安装 Go 1.26.10、Node.js 22、pnpm、Python 3、PostgreSQL 和 Redis。在项目根目录运行对应命令。

```bash
./local.sh start       # 首次部署或按当前源码重新构建
./local-start.sh       # 启动已部署的本地服务
./local-restart.sh     # 重启已部署的本地服务
./local.sh status      # 查看服务状态
./local.sh stop        # 停止本地服务
```

如 3000 端口被其他程序占用，首次部署可执行 `SKYSHIELD_LOCAL_FRONTEND_PORT=3300 ./local.sh start`。已有实例可执行 `SKYSHIELD_LOCAL_FRONTEND_PORT=3300 ./local-restart.sh` 切换端口。脚本会保存成功启动的端口。日常启动和重启复用已有构建。[本地部署与依赖说明](docs/08-本地单机部署.md)

## Docker 一键部署

支持 **Linux amd64（Ubuntu / Debian / Kali / CentOS / RHEL / Rocky / AlmaLinux / Fedora）、Docker Engine 24+（使用固件安全工作台需 Docker 26+）**。全新机器只需 Docker；Compose、证书生成、数据库初始化、默认字典和工具均由镜像提供，不需要本机 Go、Node、Python 或 OpenSSL。脚本会自动兼容 CentOS/RHEL/Rocky/Alma 的 SELinux（`label=disable`）以及未启用 Landlock 内核的 AI 工具兼容模式。

### 下载并部署

使用本仓库最新的 [deploy.sh](https://raw.githubusercontent.com/Vme18000yuan/SkyShield/main/deploy.sh)，单独下载脚本即可，无需克隆源码。将下面的 `服务器IP` 替换为客户端可以访问的 IP 或域名：

```bash
curl -fL https://raw.githubusercontent.com/Vme18000yuan/SkyShield/main/deploy.sh -o deploy.sh
chmod +x deploy.sh
PUBLIC_HOST=服务器IP PUBLIC_PORT=8443 ./deploy.sh up
或
./deploy.sh up
```

不带参数的 `./deploy.sh` 等价于 `./deploy.sh up`。脚本从当前 shell 读取配置，**不读取宿主 `.env`**；访问地址为 `localhost:8443`。修改端口时设置 `PUBLIC_PORT`，后续再次运行 `up` 时保留原来的 `PUBLIC_HOST`、`PUBLIC_PORT` 等参数。



### 初始化代理与运行网络

很多国内用户无法访问docker hub导致无法下载镜像，或配置代理下载镜像后没有即使关掉代理，导致docker服务走代理网络，有时候连不上LLM供应商或目标。提供docker网络设置的功能脚本

镜像下载使用 **Docker daemon 的网络和代理设置**。`SKYSHIELD_HTTP_PROXY` / `SKYSHIELD_HTTPS_PROXY` 配置的是初始化代理，不能代替 daemon 代理；daemon 的配置方法见 [Docker 官方说明](https://docs.docker.com/engine/daemon/proxy/)。

在使用 systemd 的 Linux 主机上，可用独立脚本 [docker-proxy.sh](docker-proxy.sh) 切换本机 Docker Engine 的镜像代理。脚本需要 Python 3，修改配置时会调用 sudo。**实际切换会重启 Docker，可能中断该主机上的所有容器。** 可先用 `--dry-run` 预览。

```bash
./docker-proxy.sh status          # 查看 Docker 当前生效的代理
./docker-proxy.sh on --dry-run    # 预览自动选择的地址
./docker-proxy.sh on              # 使用已启动的本机代理
./docker-proxy.sh on 7897         # 或指定本机 HTTP 代理端口
./docker-proxy.sh off             # 切换为直连
./docker-proxy.sh restore         # 恢复首次切换前的代理配置
```

以上命令按需选择。该开关只管理 Docker 守护进程，不会启动或关闭 Clash 等代理软件。代理选择顺序、备份和更新排障见[系统更新说明](docs/16-系统更新.md#docker-镜像代理)。

`up` 的初始化代理按每个变量依次选择：`SKYSHIELD_HTTP_PROXY` / `SKYSHIELD_HTTPS_PROXY`、标准 `HTTP_PROXY` / `HTTPS_PROXY`、对应小写变量。均未设置时，会尝试读取 GNOME 桌面的手动无认证代理。已配置标准环境变量或桌面代理时，可以直接执行上面的部署命令；也可显式指定本机 Clash 等 HTTP 代理（按实际端口修改）：

```bash
SKYSHIELD_HTTP_PROXY=http://127.0.0.1:7897 \
SKYSHIELD_HTTPS_PROXY=http://127.0.0.1:7897 \
PUBLIC_HOST=服务器IP PUBLIC_PORT=8443 ./deploy.sh up
```

在同机 Linux Docker 上，脚本识别到 `127.0.0.1`、`localhost` 或 IPv6 回环代理后，会先等待数据库健康，再仅让一次性的 **Bootstrap 使用宿主机网络**完成初始化。数据库不新增对外端口。外部代理继续通过容器网桥访问，需要允许容器连接。

**部署完成后，Server、Frontend、Agent 等常驻服务保持原有网络，代理环境变量为空，默认直连。** 平台界面中明确配置的业务代理独立生效。若要关闭桌面代理自动发现，设置 `SKYSHIELD_AUTO_PROXY=0`；若要让初始化也直连，显式将两个 `SKYSHIELD_*_PROXY` 变量置空。

### 日常管理与排障

| 命令 | 用途 |
| --- | --- |
| `./deploy.sh up` | 部署或重新应用配置，执行初始化并等待服务就绪 |
| `./deploy.sh pull` | 仅下载核心镜像，不启动服务 |
| `./deploy.sh status` | 查看服务状态 |
| `./deploy.sh logs bootstrap` | 查看引擎包校验、默认资源初始化的日志 |
| `./deploy.sh logs server` | 查看后端日志；也可替换为其他服务名 |
| `./deploy.sh pull-logs` | 查看最近一次镜像下载日志 |
| `./deploy.sh stop` | 停止容器，保留数据卷 |
| `./deploy.sh start` | 启动已有容器 |
| `./deploy.sh restart` | 重启已有容器 |

修改代理或其他容器环境后，需要运行 `up` 更新容器配置；`start` / `restart` 不会更新环境变量。正式版本升级使用 `update.sh`，见[系统更新](#系统更新)。

部署失败时，脚本会输出容器状态、服务日志，并在末尾再次显示 Bootstrap 最新日志。`Hints (not additional errors...)` 是排查建议，不是实际错误。若出现 `bootstrap ... exit 1`，重点查看 `./deploy.sh logs bootstrap` 中的具体原因。

所有核心镜像显示 `cached` 只说明本地已有镜像；首次初始化仍需访问镜像仓库及 Sigstore 信任服务。若日志包含 `EOF`、TLS、DNS 解析错误或超时，检查初始化代理和网络。修复后重新运行 `up` 会复用现有数据，无需删除数据库或跳过签名校验。[完整部署与排障说明](docs/15-Docker一键部署.md)

### 固件镜像与下载设置

首次交互式部署会询问**「是否同时预下载固件安全分析镜像？[y/N]」**，默认回车（N）跳过以缩短安装耗时；非交互/自动化部署默认跳过。可按需下载，或在部署时一并拉取：

```bash
./deploy.sh pull-firmware        # 按需拉取固件 Worker 镜像
./deploy.sh sync-firmware-db     # 同步离线 CVE 库到持久卷
PUBLIC_HOST=服务器IP ./deploy.sh up --with-firmware
```

`sync-firmware-db` 是显式下载任务，可以使用部署代理；回环代理的自动宿主网络适配仅用于 Bootstrap，固件数据库下载需使用该任务容器可达的代理地址。

镜像下载实时展示已下载/总字节、百分比、速率、ETA 和解压层数，自动跳过已缓存镜像。默认并发度为 2，连续 300 秒无下载进展才中断，单个失败镜像最多尝试 3 次。完整下载日志保存在 `tianqiong_deploy_logs` 卷。`SKYSHIELD_PULL_PROGRESS=plain` 可用于日志收集，`raw` 可显示原始逐层日志。

支持通过环境变量控制下载并发度、镜像加速源与超时：

```bash
# 使用自定义镜像仓库/加速前缀并调整并发与超时
SKYSHIELD_IMAGE_REGISTRY=mirror.example.com/skyshield \
SKYSHIELD_PULL_CONCURRENCY=3 \
SKYSHIELD_PULL_IDLE_TIMEOUT=600 SKYSHIELD_PULL_ATTEMPTS=4 \
PUBLIC_HOST=服务器IP ./deploy.sh
```

### 数据与部署范围

数据库、JWT、AI 加密密钥在新机器首次启动时随机生成，存入 `tianqiong_secrets` 数据卷；模型、FOFA/Hunter/Shodan 等 API Key 需在界面配置。发布镜像不包含开发机配置或业务数据。备份时应同时保存数据库、密钥和相关持久数据卷。

五个应用镜像为 `solder110/skyshield-{server,frontend,bootstrap,nginx,firmware-worker}:v0.1.5`。8 个扫描引擎使用公开的 `solder110/skyshield-engine-*` 镜像，按 digest 固定并验证 GitHub OIDC 签名；闭源 Agent 仍从其上游仓库直接拉取。当前完整应用发布仅验证 Linux amd64。

常驻服务使用 Docker 网桥和命名数据卷，仅 Docker socket 需要宿主挂载。宿主的 VPN/DNS/PAC 不会作为镜像配置复制到新机器。需要源码部署的宿主网络适配或从源码构建时，使用 `./docker.sh`。已有本地/源码部署应先备份并手动迁移密钥与数据，不要直接覆盖。[部署与迁移说明](docs/15-Docker一键部署.md)

## 快速上手

### 新建组织添加目标

这一步是必须的，需要给要测试的目标新建一个对应组织，以便将测试过程中的资产和漏洞归集

![image-20261213161423922](images/image-20261213161423922.png)

![image-20261213161612974](images/image-20261213161612974.png)

### 传统扫描功能

对于不想用花费token的用户可使用传统的扫描

那些是传统扫描功能？

扫描，工具即为传统功能。AI功能统一以工作台，AI任务命名

直接在组织这边点击扫描

![image-20261213161655224](images/image-20261213161655224.png)

![image-20261213161920159](images/image-20261213161920159.png)



传统扫描配置流程较长，而且很慢，可自定义扫描流程，比如只做子域名，端口扫描

![image-20261213162042182](images/image-20261213162042182.png)

扫描中需要用到 Nuclei POC，需要提前配置下载

![image-20261213162148191](images/image-20261213162148191.png)

### AI功能测试

AI测试其实是个很无脑的功能，配置AI后即可使用，不再过多介绍，有些人不要天天破甲，破限挂在嘴上。用国产模型基本上就是直接干，想用国外模型就花钱买红队或蓝队版的。如果国产模型还不行，就用国产的无审查模型：https://coding101.site/pricing?group=%E5%9B%BD%E4%BA%A7%E6%A8%A1%E5%9E%8B-cyber

模型配置：

![image-20261213162532917](images/image-20261213162532917.png)

也可以上传自己的skills或配置自定义mcp，通过新建Agent调用

![image-20261213162617473](images/image-20261213162617473.png)



## 开发与测试

前端位于 `frontend/`，Go 后端位于 `server/`，扫描引擎位于 `extensions/engines/`。其中的工具、测试和 `resources/skills/` 脚本是构建、验证或产品功能所需的内部依赖；项目根目录提供部署及日常启动、重启入口。

```bash
(cd frontend && pnpm install --frozen-lockfile && pnpm test)
(cd server && go test ./...)
python3 scripts/test_server_image_tools.py solder110/skyshield-server:latest
```

真实模型密钥通过运行时配置提供，不应提交至仓库或写入构建参数。`.local/`、`.env`、本机数据库、日志和编译产物不属于源码。

## 系统更新

便携部署的 `update.sh` 以 GitHub 最新正式版为准。开头的 `skyshield-bootstrap:latest` 是更新工具，拉取成功后还需检查应用版本。若提示“本次未切换版本”，当前运行的应用镜像会保持原样。

源码 Docker 和本地编译部署，在原项目目录运行 `./update.sh --mode docker` 或
`./update.sh --mode local`。通过 `deploy.sh` 安装的便携 Docker 部署，可单独下载最新版
`update.sh` 后运行 `sh update.sh --mode docker`，不需要在宿主机克隆源码或安装 Python。
更新前备份数据库与密钥，Docker 镜像准备完成后再切换服务；已有相同摘要的镜像直接复用。
[系统更新说明](docs/16-系统更新.md)包含下载命令、配置保留范围和恢复步骤。

## 来源与许可

SkyShield 采用 **[GNU AGPL-3.0](LICENSE)**（SPDX：`AGPL-3.0-only`）。该声明适用于 SkyShield 自有代码及修改，并保留各部分原有的授权条件。

LunaFox 衍生源码继续遵循 `GPL-3.0-only`，原许可证和声明分别保存在 [GPLv3 原文](LICENSES/GPL-3.0-only.txt)及 [LunaFox 原始声明](LICENSES/LunaFox-NOTICE.txt)。GPLv3 与 AGPLv3 的组合遵循各自第 13 条，包括适用于组合作品的网络源码提供要求。`third_party/artex` 使用 `AGPL-3.0-only`，`third_party/norma` 使用 `Apache-2.0`，`third_party/go-mitmproxy` 使用 `MIT`；其他依赖和素材保留各自许可。完整范围见 [NOTICE](NOTICE)。闭源 Agent 继续受[独立条款](NOTICE-CLOSED-ARTIFACTS.md)约束。原有上游发行清单仅用于记录来源，不代表 SkyShield 已发布相同镜像或版本。
