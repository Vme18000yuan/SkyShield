# SkyShield

[![License: AGPL-3.0](https://img.shields.io/badge/License-AGPL--3.0-blue.svg)](LICENSE)

SkyShield is an attack surface management platform combining asset inventory, scan scheduling, vulnerability evidence, HTTP replay and AI agents. It builds on LunaFox and integrates ARTEX and Norma. Use scanning and testing features only on authorized targets.

## Deployment environment and recommended hardware

Deploy on **Ubuntu** with **4 CPU cores, 16 GB RAM and 250 GB storage** for a single-host installation. This recommendation applies to both local and Docker deployment. Allow space for images, databases, firmware samples, evidence and backups; scale resources with concurrent workloads and data retention.

## Local deployment

On Ubuntu, install Go 1.26.10, Node.js 22, pnpm, Python 3, PostgreSQL and Redis, then run:

```bash
./local.sh start
```

The default URL is `http://127.0.0.1:3000`. Use `./local.sh status` and `./local.sh stop` to manage it. See the [local deployment guide](docs/08-本地单机部署.md) for details.

## Docker deployment

The v0.1.5 release supports **Linux amd64 with Docker Engine 24 or newer** (Docker Engine 26+ for firmware analysis). Ubuntu is the recommended deployment environment, with 4 CPU cores, 16 GB RAM and 250 GB storage. Docker is the only host dependency; Compose, initialization tools, dictionaries and security tools are supplied by images.

```bash
docker run --rm -i -v /var/run/docker.sock:/var/run/docker.sock \
  -e PUBLIC_HOST=YOUR_SERVER_IP -e PUBLIC_PORT=8443 \
  --entrypoint /usr/local/bin/skyshield-release \
  solder110/skyshield-bootstrap:v0.1.5 up
```

Alternatively, download `deploy.sh` from the Release and run `PUBLIC_HOST=YOUR_SERVER_IP sh deploy.sh`. Use `status`, `logs server`, `stop` and `start` as script arguments. Open `https://YOUR_SERVER_IP:8443` (self-signed certificate). A fresh installation uses `admin` / `admin`; change the password after login.

The actual HTTPS port follows `PUBLIC_PORT`. For example, `PUBLIC_HOST=YOUR_SERVER_IP PUBLIC_PORT=3443 sh deploy.sh` uses `https://YOUR_SERVER_IP:3443`; 8443 is the default. The portable launcher reads shell variables, while the source deployment reads `.env`.

Firmware Markdown/PDF exports include the full saved report shown in the AI task finding detail. Historical audits can be exported again without rerunning analysis.

Five application images and eight current-source Engine runtimes are published under `solder110/skyshield-*`. Engine packages and runtime indexes use immutable digests and GitHub OIDC signatures. The closed upstream LunaFox Agent is pulled directly from its original repository under [its own terms](NOTICE-CLOSED-ARTIFACTS.md).

Database, JWT and AI encryption secrets are randomly generated on first startup in the `tianqiong_secrets` Docker volume. Images contain no development credentials or user data. Configure model and search-provider API keys after deployment. Firmware analysis uses an isolated worker and a named data volume, without absolute host directories.

The portable release uses bridge networking. Source builds and the existing host-network adapter remain available through `./docker.sh`. Existing installations need backup and manual migration of secrets and data before switching deployment modes. See the [Docker guide](docs/15-Docker一键部署.md).

## Request drafts and notebook

**Tools → HTTP Repeater** automatically saves request tabs, unsent Raw drafts,
selection and settings to your account. Drafts survive navigation and refresh;
deleting a request removes its saved tab. Restoring a draft never sends it.
Received responses and send history remain in the current page only.

**Tools → Notebook** supports multiple titled Markdown notes, editing, GFM
preview, copy/paste and a Copy Markdown button. Deleting a note requires
confirmation. Both tools immediately keep a browser recovery copy and sync
changes to the server automatically. Wait for “Saved to your account” to confirm
server persistence. Failed saves offer retry; conflicts between windows or
devices require a version choice. Each tool workspace supports up to 32 MiB,
with an explicit warning if exceeded. Saved content has no automatic expiration.

## Manage conversation files

Open a conversation and select **Conversation files** to browse directories and download reports, generated files and attachments directly to your computer, including with server and Docker deployments. Auto, built-in and custom agents are supported. Workbench conversations share their task workspace; the task's main conversation has the same entry point. Files from independent tasks created by Auto are available in those tasks' main conversations.

To delete a file or folder, choose **Delete**, review its path and select **Confirm deletion**. Deleting a folder permanently removes every file and subfolder inside it. Deletions in a shared task workspace affect all conversations in that task. Conversation history is preserved.

The list supports pagination, manual refresh and automatic refresh while the conversation runs. Only files saved in the selected conversation or task directory are listed; ask the agent to save a report if it exists only as chat text. Download after generation finishes to avoid incomplete files. Downloads preserve the original bytes and are not subject to the 128 KiB evidence snapshot limit.

## AI conversation evidence

Each `report_vulnerability` call accepts up to **100 file paths and traffic IDs combined**, with a **16 MiB limit on the serialized evidence snapshots**, including report text, HTTP exchanges and metadata. An oversized batch is rejected without saving a partial report. Submit smaller batches and confirm each returned `vulnerability_id`; later calls can append evidence to the same finding.

File snapshots and each captured HTTP request or response retain up to 128 KiB and indicate truncation. Archive complete original files separately. See the [backend evidence documentation](server/README.md#ai-对话漏洞证据).

## System updates

The optional afrog results MCP service has its own version lifecycle. Run
`./afrog.sh install` and `./afrog.sh connect` from a source deployment, then
configure Agent visibility in AI Settings → MCP → `afrog_readonly`.
`./afrog.sh check`, `update` and `rollback` manage the upstream release without
rebuilding SkyShield. Downloads are SHA-256 checked; activation validates MCP
compatibility on a separate data volume and retains the previous image and data.
This integration only reads existing findings, evidence, observations and status;
it does not expose autonomous scans or PoC execution. See the
[afrog integration guide](docs/20-afrog接入与更新.md).

For source Docker and native deployments, run `./update.sh --mode docker` or
`./update.sh --mode local` in the original checkout. Portable installations made
with `deploy.sh` can download the latest `update.sh` release asset and run
`sh update.sh --mode docker`; host Git and Python are not required. Docker updates
prepare images before stopping applications and reuse cached immutable images.
See the [system update guide](docs/16-系统更新.md) for backups, retained settings
and recovery instructions.

## Source and licenses

SkyShield uses the **[GNU AGPL-3.0](LICENSE)** (`AGPL-3.0-only`). This grant covers SkyShield-authored code and modifications, subject to the retained terms for each part.

LunaFox-derived source retains its `GPL-3.0-only` terms; the original [GPLv3 text](LICENSES/GPL-3.0-only.txt) and [upstream notice](LICENSES/LunaFox-NOTICE.txt) are preserved. GPLv3/AGPLv3 combinations follow section 13 of both licenses, including the remote-network source-offer requirements applicable to the combination. `third_party/artex` is `AGPL-3.0-only`, `third_party/norma` is `Apache-2.0` and `third_party/go-mitmproxy` is `MIT`; other dependencies and assets retain their own licenses. See [NOTICE](NOTICE) for scope and the [separate closed Agent terms](NOTICE-CLOSED-ARTIFACTS.md). Historical upstream release manifests do not represent SkyShield releases.
