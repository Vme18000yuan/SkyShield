# afrog 接入与更新

项目提供独立的 afrog 结果查询 MCP 服务。初始固定版本为 **v3.5.12**，后续可检查上游正式版本、手动更新或指定版本，不需要重建 SkyShield 前端或扫描引擎。

当前接入范围为读取 afrog 已有的发现、证据和观测记录，以及查询服务状态。**不提供 Agent 自动扫描、PoC 执行、复现或利用验证**。MCP 网关只公布四个查询工具，上游新增工具不会随更新自动开放。

## 安装与连接

在 Ubuntu 部署主机的项目目录执行。需要 Python 3.11 或更新版本、Docker 和 Docker Compose；SkyShield 本身采用本机部署时，afrog 仍运行在独立容器中。源码版 Server 需要包含本次新增的 `afrog-mcp-configure` 命令。

使用 v0.1.2 或更新版本的便携 Docker 安装时，也可以单独下载同版本的 `afrog.sh`，在部署主机执行相同命令。无需下载源码或在宿主机安装 Python、Go 和 Compose；管理程序由 Bootstrap 镜像提供，状态和安装包缓存保存在 `tianqiong_afrog_management` 卷。首次安装会拉取构建所需的基础镜像，后续更新复用 Docker 缓存。管理容器使用宿主网络查询本机入口，afrog 服务仍使用独立内部网络。

```bash
./afrog.sh install
./afrog.sh connect
./afrog.sh status
```

默认 `connect` 连接当前项目的 `tianqiong-server-1` 容器。自定义名称使用 `--server-container`。本地 Server 可使用 `--server-bin /绝对路径/server`，并沿用其数据库和 AI 加密密钥环境配置。

连接凭据通过标准输入传递，使用项目现有的 AI 加密密钥加密入库，不写入命令参数或控制台输出。已有的启用状态和 Agent 绑定保持原样；首次接入默认禁用、未绑定 Agent。

打开 **AI 设置 → MCP → afrog_readonly**，可以查看、刷新四个查询工具。按需启用并在可见范围中选择需要使用它的 Agent。首次连接已完成工具发现，无需手动复制密钥。

| 工具 | 用途 |
| --- | --- |
| `server_status` | 版本、只读策略与服务状态 |
| `observe_findings` | 已保存的发现列表 |
| `observe_evidence` | 已有发现对应的证据 |
| `observe_observations` | 已有观测记录 |

工具名使用下划线，以兼容模型 API 的函数命名要求；网关负责转换成 afrog 原生的点号名称。

默认只在主机 `127.0.0.1:16870` 提供 MCP，并要求 Bearer 凭据。`install --port 其他端口` 可修改首次安装的监听端口。独立转发容器提供本机入口，afrog 进程保持在没有外网出口的内部网络中；转发容器不挂载结果数据库。它不是公开 Web 控制台。使用 Docker 网桥的 Server 在 `connect` 时加入专用内部网络，使用 `http://afrog-observe:16870/mcp`；如果以后重建了该 Server 容器，需要再执行一次 `connect` 恢复网络连接。

## 版本检查、更新与回退

```bash
./afrog.sh check
./afrog.sh update
./afrog.sh update --version v3.5.12
./afrog.sh rollback
```

- `check` 只查询 GitHub 最新正式版本，不安装或重启服务。
- `update` 将当次最新正式版本解析成固定版本，再下载对应 Linux 架构的安装包。不会定时自动更新，也不会在服务启动时追踪 `latest`。
- 同版本且网关未改变时不重复部署，不改变已有回退点。上游重写同版本的校验和时拒绝替换；默认更新也不会自动降级。
- 安装包需通过官方发布元数据提供的 SHA-256 和大小校验。默认版本另外与仓库锁定的校验和核对；校验失败保留当前服务。
- 首先在断网容器中验证 MCP 握手、工具目录、只读状态和结果数据库读取，再暂停旧 afrog 服务，把其数据复制到新卷，在副本上验证兼容性。验证成功才切换，并检查本机入口是否可访问；失败时恢复旧服务。
- 仅 afrog 在切换期间短暂不可用，SkyShield 前后端不因 afrog 更新而重启。连接地址、凭据和已保存的 Agent 配置保持不变。
- `rollback` 同时恢复前一镜像和升级前的数据卷，避免用旧程序直接打开已升级的数据库。新版本期间产生的数据保留在其独立卷中，不会合并进旧卷。不会自动删除旧卷或旧镜像，请不要对这些卷执行清理或 prune。

当前程序版本不代表扫描库完整性；此接入只读取已有结果，不负责执行或更新 PoC 库。运行网络没有外网出口，因此上游启动时的 PoC 库更新尝试可能显示失败提示，结果查询仍以 MCP 健康检查为准。

## 数据与凭据

afrog 数据使用独立 Docker 卷，包含原生 `~/.config/afrog/afrog.db` 和审计记录。新的安装没有扫描结果，因此查询返回空列表是正常情况。更新通过保留旧数据卷提供恢复点。

已有 afrog 数据库可以导入：

```bash
./afrog.sh import-db --database /绝对路径/afrog.db
```

导入会创建源数据库的一致性快照，检查格式和完整性，并在新卷上验证兼容性；不修改源数据库内容。成功后替换此 MCP 服务的数据集，不合并两个数据库。原数据卷保留，可用 `rollback` 恢复。单次源数据库上限为 2 GiB；兼容性检查失败时恢复原服务。它不会重新扫描或重放导入的证据。

主机 `.local/afrog/` 保存管理状态、校验后的安装包缓存、构建日志及私有连接配置；目录权限为 `0700`，连接文件与凭据为 `0600`。容器从单独的只读凭据卷加载 Token。备份时同时保留该目录、afrog 数据卷以及 SkyShield 数据库和 AI 加密密钥。

管理状态包含更新前后镜像与数据卷。异常断电或操作中断后：

```bash
./afrog.sh status
./afrog.sh recover
```

`recover` 根据持久化操作记录恢复已提交的版本或原服务，不清空数据。其他管理操作在存在未完成更新时会明确提示先恢复。

日常可使用 `./afrog.sh stop` / `./afrog.sh start`。停止不会删除数据和凭据。检查失败时查看 `.local/afrog/build.log`、`compatibility.log` 和 `service.log`，不要公开包含凭据的 `mcp-connection.json`。

## 来源与许可证

afrog 来自 [zan8in/afrog](https://github.com/zan8in/afrog)，采用 MIT 许可证。独立镜像保留上游 LICENSE。原生接口参见 [afrog MCP 文档](https://github.com/zan8in/afrog/blob/main/docs/en/user-guide/10-mcp.md)；SkyShield 的查询网关及管理代码遵循本仓库许可证。
