# Docker 一键部署

## 部署环境与建议配置

部署环境为 **Ubuntu amd64**，建议配置 **4 核 CPU、16 GB 内存、250 GB 存储**。磁盘用于容器镜像、数据库、固件样本、证据和备份；应根据并发任务与数据保留量扩容。

## v0.1.4 便携镜像部署（全新机器，跨 Linux 发行版）

支持 **Ubuntu、Debian、Kali、CentOS、RHEL、Rocky、AlmaLinux、Fedora** 等主流 `linux/amd64` 发行版，只需安装 **Docker Engine 24+**（启用固件安全工作台需要 **Docker Engine 26+**），无需安装 Compose 插件、Python、OpenSSL 或宿主扫描工具。脚本会自动处理：

- **SELinux Enforcing 兼容**（CentOS / RHEL / Rocky / AlmaLinux / Fedora）：自动对挂载 `/var/run/docker.sock` 的容器附加 `--security-opt label=disable`，无需关闭宿主机 SELinux。
- **跨内核 Landlock 兼容**：支持 Linux 5.13+（Ubuntu 22.04 ABI 1 / Debian 12 ABI 2 / Kali & Ubuntu 24.04 ABI 3+）动态协商；对于 CentOS / Rocky / Alma 8/9 等内核未开启 Landlock 的环境，脚本会自动探测并开启 AI 工具沙箱兼容模式（`SKYSHIELD_AI_SANDBOX_FALLBACK=compat`）。
- **首次部署交互式确认固件 Worker 镜像**：在交互终端首次运行 `./deploy.sh` 且本机未缓存固件镜像时，会询问 `是否同时预下载固件安全分析镜像？[y/N]`（默认 `N` 跳过以提速首次部署；输入 `y` 则本次一并下载；非交互/自动化场景默认跳过，可通过 `--with-firmware` 或 `SKYSHIELD_PREPULL_FIRMWARE=1` 显式开启）。跳过后随时可执行 `./deploy.sh pull-firmware` 和 `./deploy.sh sync-firmware-db` 按需启用。

镜像内的部署器使用 `compose.release.yaml`；运行命令见 [README](../README.md#docker-一键部署)。需要可访问 Docker Hub（或通过 `SKYSHIELD_IMAGE_REGISTRY` / `ENGINE_INSTALL_REGISTRY` 指定镜像仓库前缀）和 Sigstore 信任服务。受限网络可为 Docker daemon 配置镜像代理，并通过 `SKYSHIELD_HTTP_PROXY` / `SKYSHIELD_HTTPS_PROXY` 指定初始化代理。代理凭据仅在部署时传入，不写入镜像。默认 HTTPS 8443，反连监听 8899；初始管理员 admin/admin，首次登录后修改。

初始化代理按每个变量依次选择 `SKYSHIELD_HTTP_PROXY` / `SKYSHIELD_HTTPS_PROXY`、标准 `HTTP_PROXY` / `HTTPS_PROXY` 和小写变量。均未设置时，`up` 会尝试读取 GNOME 桌面的手动、无认证代理配置，便于复用 Clash 等桌面代理；`SKYSHIELD_AUTO_PROXY=0` 可关闭桌面代理发现，显式设置空代理变量也会阻止自动发现。脚本不会修改桌面代理或 Docker daemon 设置。

支持同机 Linux Docker 上的 `http://127.0.0.1:7897`、`localhost` 和 IPv6 回环代理。脚本识别回环代理后，先等待 PostgreSQL 健康，再仅让一次性的 `bootstrap` 使用宿主机网络，并将其数据库地址设为当前数据库容器的网桥 IP。数据库不发布新端口，常驻服务保留原有网络。外部代理继续使用容器网桥，需要允许容器连接该代理。

部署代理仅用于 `bootstrap` 获取、校验引擎包，以及显式执行 `sync-firmware-db` 时下载离线数据库。Server、Frontend、Agent 等常驻服务从创建时即清空大小写形式的 `HTTP_PROXY`、`HTTPS_PROXY`、`ALL_PROXY`、`NO_PROXY` 环境变量，运行阶段默认直连，无需部署完成后再次重建容器。最新版 `deploy.sh` 同样会修正缓存 Bootstrap 镜像内和已有升级状态中的 Compose 配置，因此只更新脚本即可应用这一策略。已有服务需要执行一次 `./deploy.sh up` 来更新容器环境，单独 `restart` 不会改变环境变量。平台界面中明确设置的业务代理独立于部署代理；Docker daemon 的镜像下载代理也独立配置。

若出现 `service "bootstrap" didn't complete successfully: exit 1`，最新版 `deploy.sh` 会自动输出容器状态和每个服务最近 80 行日志，并在末尾再次显示 Bootstrap 最新一条日志；也可执行 `./deploy.sh logs bootstrap` 单独查看初始化错误。`Hints (not additional errors...)` 是排查建议，实际原因以服务日志为准。`init`、`migrate` 等一次性容器以状态码 0 退出属于正常情况。

若日志在获取引擎包签名或 Sigstore 信任根时出现 `EOF`、TLS 错误、DNS 解析错误或超时，请检查容器访问 `auth.docker.io`、`registry-1.docker.io` 和 `tuf-repo-cdn.sigstore.dev` 的网络。核心应用镜像全部显示 `cached` 只说明镜像已在本地；初始化仍需联网获取引擎包和签名资料。关闭运行阶段的代理不能解决初始化阶段的网络失败。Docker daemon 的代理不会自动传入 `bootstrap`。需要代理时，可使用以下命令重试（先替换示例地址，并保留原部署的 `PUBLIC_HOST`、`PUBLIC_PORT` 等参数）：

```bash
SKYSHIELD_HTTP_PROXY=http://代理服务器IP:端口 \
SKYSHIELD_HTTPS_PROXY=http://代理服务器IP:端口 \
./deploy.sh
```

本机回环代理由上述初始化网络适配处理；外部代理必须允许容器连接。便携脚本从 shell 环境读取代理变量，不读取宿主 `.env`；仅更换镜像仓库也不能替代对 Sigstore 信任服务的访问。修复网络后重跑部署会复用已有数据卷，无需删除数据库或跳过签名校验。

持久数据使用 Docker 命名卷；`tianqiong_secrets` 保存首次启动生成的数据库/JWT/AI 密钥，`tianqiong_firmware_data` 保存固件、产物和按需同步的离线 CVE 库，`lunafox_data` 保存字典及 AI 文件。备份必须包含数据库和这些卷。重启不重新生成密钥。API Key 仅通过运行时界面配置。

`deploy.sh` 从 shell 环境读取 `PUBLIC_HOST`、`PUBLIC_PORT`、`OAST_PUBLIC_URL`、`SKYSHIELD_IMAGE_TAG`、`SKYSHIELD_IMAGE_REGISTRY`、`SKYSHIELD_PULL_CONCURRENCY`、`SKYSHIELD_PREPULL_FIRMWARE`，不读取宿主 `.env`。默认标签为 v0.1.4。部署命令会拉取核心应用镜像，初始化时下载并校验八个扫描引擎的元数据（带 `[i/8]` 进度日志），扫描时按需拉取引擎运行镜像。v0.1.4 已移除 BloodHound CE 集成；从 v0.1.3 及更早版本升级后，请按[移除说明](18-内网工作台设计与实现.md#bloodhound-ce-功能移除)停用旧服务。

默认端口是 8443。例如 `PUBLIC_HOST=服务器IP PUBLIC_PORT=3443 sh deploy.sh`，对应访问地址为 `https://服务器IP:3443`。已有便携实例请使用最新版 `update.sh --mode docker` 升级，它会保留现有端口、访问地址、`TIANQIONG_AI_SANDBOX_FALLBACK` 与 `ENGINE_INSTALL_REGISTRY`。新版便携更新器单独保存 Bootstrap 的初始化代理；旧版保存在 Server 上的部署代理只用于初始化，不再传给常驻服务。通过 `update.sh` 升级后，后续再执行 `./deploy.sh up` / `restart` / `status` / `pull-firmware` / `sync-firmware-db` 会自动识别 `tianqiong_update_state` 卷中的 `compose.runtime.json` 并沿用已升级版本，不会静默回退到旧版。

镜像下载直接调用 Docker Engine Socket API，在交互终端实时显示每个镜像的进度条、已下载/总字节、百分比、实时速率（MB/s）、ETA 和解压层数；重定向到日志时每 10 秒输出简洁摘要（无 ANSI 控制字符）。使用 `SKYSHIELD_PULL_PROGRESS=plain` 可强制简洁文本，`raw` 可显示原始逐层日志；通过 `SKYSHIELD_PULL_CONCURRENCY=1..6` 可调整并行拉取数（默认 2）。完整下载日志保存在 `tianqiong_deploy_logs` 卷，`./deploy.sh pull-logs` 查看最近一次日志。停滞检测按真实字节/状态变化计算，失败仅针对单个镜像重试。构建发布镜像时推荐使用 `python3 scripts/build-release-images.py --compression zstd` 进行干净的多阶段 `zstd` 构建，避免增量叠加旧镜像层并显著降低下载和解压耗时。

全新部署不挂载源码目录、不调用宿主 Python/OpenSSL，不使用 127.0.0.1:5001 开发镜像仓库。固件 Worker 仅挂载当前样本和当前任务输出的卷子路径，离线执行。

已有安装请先备份数据库、固件、共享文件和 `.local/secrets`，再按原配置启动或规划手动迁移。便携入口检测到旧数据但缺少新密钥卷时会停止，防止生成不同密钥覆盖已有实例。v0.1.3 的 `update.sh` 同时支持源码 Docker 和标准便携 Docker 部署，按现有方式升级，不自动迁移两种部署的数据挂载。升级数据库只执行向前迁移，不执行 migrate down。

## 既有源码部署入口

以下内容适用于 `compose.tianqiong.yaml` 和 `./docker.sh`，不是上述便携发行入口。

SkyShield 的 Docker 入口为项目根目录的 `./docker.sh`，它使用
`compose.tianqiong.yaml` 从本仓库构建 Server、Frontend 和 Bootstrap。
根目录的 `compose.yaml` 是上游 LunaFox 历史发布配置，不是此入口。

## 前置条件

- Linux 上可用的 Docker Engine、Docker Compose 插件、Python 3 和 OpenSSL。
- 能访问构建依赖的镜像仓库、Go 模块源和 npm 源。
- 使用独立 Docker daemon：上游 Agent 要求固定的 `lunafox_data`、
  `lunafox_engine_execution` 和 `lunafox_agent_state` 卷名。若同名卷
  已属于其他部署，预检会拒绝启动，不会删除或重新归属这些卷。
- Docker 配置引用上游分发的闭源 Agent 镜像，其使用条件见
  [闭源 Agent 说明](../NOTICE-CLOSED-ARTIFACTS.md)。

## 启动和停止

```bash
./docker.sh                 # 从本地源码构建并启动
./docker.sh pull            # 拉取 Docker Hub 镜像并启动
./docker-start.sh           # 启动已经部署的容器
./docker-restart.sh         # 重启已经部署的容器
./docker.sh status          # 查看容器状态
./docker.sh logs            # 查看日志；可在后面指定服务名
./docker.sh stop            # 停止容器并保留数据卷
```

日常启动和重启分别等价于 `./docker.sh run` 和 `./docker.sh restart`。
它们复用当前部署的容器、镜像与数据卷，不重新构建、拉取镜像或执行初始化容器；
需要先通过 `./docker.sh` 或 `./docker.sh pull` 完成部署。重启会中断正在执行的任务。
正式版本通过 `./update.sh --mode docker` 升级，[系统更新说明](16-系统更新.md)包含备份位置和恢复步骤。

电脑重启后，Docker 会恢复此前运行的常驻容器。`./docker-start.sh` 遇到 `restarting` 时会等待
Docker 自动恢复，并按依赖顺序等待健康检查；超过等待时间会提示具体服务和日志命令。
Server 日常启动从本地读取已安装的引擎包，Sigstore 信任资料只在新安装或更新引擎的
签名校验阶段加载。代理或外部签名服务暂时不可用时，安装操作会报错，已有系统仍可启动；
签名校验要求保持不变。

默认在 `0.0.0.0:8443` 监听，本机可访问 `https://127.0.0.1:8443`，
其他设备可访问 `https://服务器IP:8443`；首次证书为自签名证书。
需要调整地址时，可复制 `.env.example` 为 `.env`，将 `PUBLIC_HOST` 设置为
客户端使用的域名或 IP，并按需修改 `PUBLIC_PORT`。`0.0.0.0` 是监听地址，
不应作为浏览器地址或 `PUBLIC_HOST`；请根据实际访问范围配置主机防火墙。
首次启动的默认管理员账号为 `admin`，初始密码
为 `admin`；请在首次登录后立即修改密码。

首次启动在 `.local/secrets` 中生成数据库密码、JWT 密钥和 AI 加密密钥，
并以文件方式提供给需要的服务。再次启动会复用已有文件，不会自动轮换或
删除它们；请安全备份，尤其是 AI 加密密钥，丢失后已有加密模型凭据无法
解密。本机 `.env`、运行数据、密钥与构建缓存不会进入 Docker 构建上下文
或 Git 仓库。模型 API 密钥在登录后的模型配置中设置。

从源码构建的 Server 镜像包含与本地部署相同的固定版本 fscan、Impacket、NetExec
适配器。Python 环境在镜像内构建，不复用宿主机虚拟环境。
常驻容器设置 `unless-stopped` 重启策略，JSON 日志按每份 10 MB、最多 3 份轮转。

### 本机数据挂载与迁移

需要保留本机自定义数据目录时，可将 Compose 补充配置保存到
`.local/compose.local.yaml`。`docker.sh` 的构建、启动、重启与系统更新都会加载它；
该文件不进入源码或镜像。固件工作目录必须在 Server 容器内和 Docker 主机上使用
相同绝对路径，并按 `deploy/compose.firmware.example.yaml` 提供 Docker socket。

从本地单机迁移时，先备份数据库、AI/固件文件与 `.local/dev-runtime/secrets`，
再停止原服务并导出最终数据库快照。Docker 的 `.local/secrets` 必须复用原密钥，
否则原模型、代理和 MCP 凭据无法解密。数据库恢复后，还需迁移 Compose Agent
绑定与凭据文件、字典文件路径以及引用本机工具路径的 MCP 命令；不要通过新建空库
替代迁移。恢复成功前保留原数据库和已验证的前端构建，避免两套 Server 同时写同一业务库。

本机源码修改过扫描引擎时，迁移不能直接换回上游运行镜像。本次本地部署使用
`.local/local-engines/base-runtime-images.json` 保存已验证的上游运行镜像摘要，
`scripts/build-local-docker-engines.py` 编译当前引擎源码，复用这些镜像中的工具依赖，
并发布到仅监听 `127.0.0.1:5001` 的本地 `engine-registry` 服务。生成的包清单与
构建记录保存在 `.local/local-engines`，镜像仓库数据保存在项目专用 Docker 卷。
私有 Compose 配置仅为初始化服务启用已有的本地引擎开发模式；默认生产部署的签名
策略保持原样。不要将该本地仓库发布到外网，也不要删除其数据卷。

保留这份本地配置后，`./docker.sh` 会按源码指纹重新构建有变化的引擎；日常启动和
重启只启动已有仓库与服务。手动检查或重建引擎可运行
`python3 scripts/build-local-docker-engines.py`。本机当前架构之外的运行平台需要单独构建。

`docker compose config` 可以验证配置，但不等同于完整容器部署验收；遇到
预检或构建失败时，应先检查 `./docker.sh logs` 和 Docker 环境，不要删除
其他项目的数据卷。

`pull` 使用 `compose.hub.yaml` 中的 `solder110/skyshield-*` 镜像，默认
使用 `latest`，可通过 `.env` 的 `SKYSHIELD_IMAGE_TAG` 指定已发布的
`sha-<提交号>` 标签。当前发布平台为 `linux/amd64`。扫描 Agent 和引擎
继续使用上游镜像；它们不包含在 `solder110/skyshield-*` 镜像中。

## 部署机网络继承

`./update.sh --mode docker` 将安装的镜像摘要保存至 `.local/updater/compose.release.json`，
日常部署继续使用已安装版本。

验证范围：已完成脚本回归、配置生成和隔离容器的 DNS/hosts、TCP、动态 Engine 创建验证。
本机还已完成原数据库 212 张表的迁移指纹核对、源码 Docker 部署，以及官方 Agent 对
自有回环测试服务的单端口发现、HTTP 服务识别和结果回传；其他引擎的完整扫描流程
仍需按各自场景验收。共享容器合规测试中的旧命令断言尚未适配默认浏览器 User-Agent，
不能将已完成的本机验证视作该完整测试套件通过。
升级时须同时更新部署脚本与配套 Server、Bootstrap 镜像。旧版 Bootstrap 镜像不包含新增
网络适配器；使用旧镜像时，可设置 `SKYSHIELD_INHERIT_HOST_NETWORK=0` 沿用原部署行为。

默认 `SKYSHIELD_INHERIT_HOST_NETWORK=1`、`SKYSHIELD_NETWORK_MODE=host`。
应用组件、初始化组件、Agent 和动态扫描引擎共享运行 Docker 的 Linux 主机网络空间，
从而使用相同的网卡、路由和 VPN。PostgreSQL、Redis、Loki 继续留在项目网桥，数据库和
缓存没有新增宿主机发布端口；Nginx 直接监听 `PUBLIC_PORT`，HTTPS 浏览器入口仍为 `8443`。
Frontend `3000`、Server HTTP `8080` 和 gRPC `9090` 也会占用并监听宿主机端口，应按实际访问范围配置防火墙。
脚本在重建服务前检查端口冲突，不会停止占用端口的其他程序。

网络适配器使用同一版本的 SkyShield Bootstrap 镜像，从宿主网络读取 DNS 和 hosts。
活动的 systemd-resolved stub 优先于其上游列表，以保留 VPN 的 split DNS；不会自动补入
Google、Cloudflare 等公网 DNS。执行组件通过适配器解析内部服务名称，动态扫描容器通过
Agent 的项目专用 Docker API 连接取得相同的网络默认值；上游 Agent 镜像和二进制保持原样。
Docker daemon 配置、宿主机 DNS、路由和 hosts 文件均不会被改写。

内置 `resolvers.txt` 若仍为原始默认内容，会迁移为当前部署环境的 DNS；之后只更新本项目
生成且未被人工编辑的内容，并同步目录中的文件统计。用户修改过的列表及其他自定义
解析器资源保持原样。`SKYSHIELD_SYSTEM_DNS=0` 可在本地部署中关闭这项默认资源同步。

需要优先保持容器网桥隔离时，在 `.env` 设置 `SKYSHIELD_NETWORK_MODE=bridge`。
网桥模式同样传入 DNS、hosts 和代理，但能否访问内网还取决于宿主机是否允许网桥/NAT
流量进入 VPN。新建项目网桥会避开已知的本机和 VPN 路由；也可设置
`SKYSHIELD_DOCKER_SUBNET=172.30.240.0/24`。已有网络不会被自动删除，发现网段冲突时
会明确报告；处理冲突时应保留数据卷和密钥。

代理默认读取部署 shell 或 `.env` 中的 `HTTP_PROXY`、`HTTPS_PROXY`、`ALL_PROXY`、
`NO_PROXY`（含小写版本）。代理凭据只保存在 `.local/network/` 的私有配置中，传给工具的是
经过认证的本机中继地址；已有明确代理设置的工具配置优先保留。平台内显式配置的系统代理
继续遵守平台设置。使用 sudo 时，shell 的代理变量可能被 sudo 清除；可在 `.env` 配置，
或按 sudo 策略保留所需变量。改变 DNS、hosts 或代理配置后，重新执行 `./docker.sh pull`
（源码部署用 `./docker.sh`）同步；systemd-resolved 已有 stub 后的分域 DNS 变化由其自身处理。

诊断示例：

```bash
./docker.sh network-check
./docker.sh network-check intranet.example
./docker.sh network-check 10.20.30.40:443
./docker.sh network-check https://intranet.example/
```

指定端口或 URL 时还会比较部署机和 Server 的 TCP 连通性。DNS/TCP 成功不等于应用认证
或 TLS 证书验证通过。部署在虚拟机中时，虚拟机本身必须先能访问目标；Windows/macOS
物理电脑上的 VPN、PAC 和 DNS 不会自动透传到虚拟机。该适配器面向同机 Linux Docker
Engine，不适用于远程 Docker daemon；Docker Desktop 的宿主网络功能也有独立限制。

`SKYSHIELD_INHERIT_HOST_NETWORK=0` 可关闭项目网络适配；此后解析器列表由用户维护。
切换网络模式会重建执行组件并中断任务，应等待扫描和 AI 任务结束后执行。选择旧镜像标签
时须配套旧源码，或明确关闭新适配器；缺少适配器二进制的 Bootstrap 镜像会在预检时报错。
