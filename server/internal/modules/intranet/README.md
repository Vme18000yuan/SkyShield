# Intranet workbench

Run requests default to background tasks. Shared AI chat creation explicitly
sets `conversation: true`; migration 000097 persists it as `chat_enabled`.
Conversation list/detail/delete exclude task-only runs before pagination, while
task control, reports and transcripts retain their existing behavior. Legacy
chat-only operator histories are retained using the migration's execution checks.

Organization-bound projects own editable IP and port scopes, leased local scans,
evidence, private-address identities and task-backed AI conversations. The
application validates scope and owns lifecycle; repository transactions enforce
ownership, membership, leases, idempotency and inventory attribution. Infrastructure
adapts pinned network scanners. No arbitrary shell arguments enter these adapters. UI uses the shared AI chat and tools.
Impacket SMB inventory uses bounded, unauthenticated protocol negotiation and
persists signing and dialect evidence through the existing leased scan queue.
NetExec SMB inventory uses a fixed upstream version and fixed arguments; the
project and scan must include its additional RPC and directory probe ports.

Project owners with an analyst or admin role can edit addresses, ports, notes
from the project list. Both project
forms use one multiline target editor with one IP, CIDR or DNS name per line.
`target_inputs` preserves the configured targets in input order. DNS names are
resolved through the server's resolver when the target list changes, and `cidrs`
stores the resulting IP scope. Unchanged target lists reuse the saved IP scope.
Resolution failures leave the project intact. Legacy projects display `cidrs`.
Concurrent edits compare the original target list as well as its IP scope.
Both project
forms accept individual ports and inclusive ranges across the full TCP port
space from 1 through 65535 for manual discovery. Leaving ports empty on creation selects 2,029 TCP ports,
including every port from 8000 through 10000. Existing projects retain their
stored ports. The extra discovery ports do not grant assessment or agent access.
Saves compare the original settings under the project lock. Queued or active
work holds the network scope fixed. Notes remain editable.
Completed
scans retain their recorded targets, ports and observations.

The project toolbar and deletion dialog expose project-scoped scan cancellation;
the scan list also supports cancelling queued work and retrying a pending stop.
These requests require the project owner with analyst/admin rights. Queued or
expired scans become cancelled immediately. A live scan remains cancelling until
the executor acknowledges the stop, and cannot renew its lease or publish new
results. Project deletion waits for live work to stop. A separate ten-second
maintenance loop reconciles expired/missing leases even while the serial scanner
is busy; deletion also reconciles abandoned scans under the project lock.
Cancellation preserves successful inventory and historical evidence. The UI
prevents repeated starts while that project still has active scans.

Network observations are saved after the scanner returns, so an empty evidence
list during execution is not a zero-result finding. Evidence dialogs refresh the
scan status and diagnostics, with distinct messages for queued, running,
cancelling and terminal empty results.

Migration 000118 retires BloodHound CE. The UI, import/query API, AI directory tool,
adapter and bundled deployment are removed. It cancels outstanding directory scans
and rejects new active directory work. Installed MCP adapters are disabled by their
executable path, preserving user-managed connections, encrypted configuration,
legacy project bindings and directory history. Migration 000119 subsequently
removes those installed MCP rows from AI Settings and clears their obsolete
project references. User-managed connections and directory/scan history survive;
removed configuration remains recoverable from the deployment backup.
Rollback never recreates connections or resumes work.
The separate retirement script removes only the known CE containers, keeping volumes.

Project target entry and address counts have no fixed application or database
maximum. Large scan scopes are saved as CIDRs and traversed in cancellable
execution batches. The scanner validates each batch and persists observations
against the complete immutable scope. The fscan adapter passes ports through a
private temporary file using `-pf`, supporting large and sparse port selections.

AI tools `network_scan` and `network_scan_status` return compact lifecycle
summaries with scope counts, result counts and timestamps, rather than expanded
target/port lists or option payloads. Diagnostics retain at most 1,024 Unicode
characters, preserving both ends and setting `diagnosticTruncated` when shortened.
The full scan remains in storage and HTTP responses; `network_evidence` provides
paginated observations. This keeps polling JSON intact under the model's tool
output limit even for large project scopes.

Assessment scans persist immutable `options` for service selection, credential
testing, Web PoCs and explicit Redis file-write operations. Each capability is
independent and selected by the AI per task; discovery rejects these
options. The engine manifest advertises supported features and a built-in PoC
catalog. Adapter patches and recovery/evidence behavior live in
`scripts/intranet-fscan/`; operation failures must not become successful findings.

Private host/service identities include the network project ID. Discovery updates
the existing asset registry and organization observations. Findings retain source
evidence and use the existing vulnerability inventory; code audit isolation is
unchanged. Topology membership edges are logical, not physical network links.

Current inventory comes exclusively from the newest successfully completed
network scan (`discovery` or `assessment`, ordered by request creation time and
ID). Migration 000117 adds per-scan host/service snapshots and reconstructs the
latest successful snapshot for existing projects from their immutable evidence.
Hosts, services, fingerprints and overview/project counts all use that snapshot;
missing or unidentified fields never fall back to a previous scan. A successful
empty scan clears the displayed inventory. A narrower scan displays only its
own results. Running, cancelled, failed and partial scans retain their evidence
without replacing the last successful inventory. Historical directory scans do not replace network inventory. A late-finishing older request cannot roll it
back. Canonical asset identities, finding attribution and historical observations
remain intact. Topology and each paginated inventory response use a read-only
repeatable-read transaction so counts and rows cannot mix scan generations.

Overview totals, severity shares and the complete type distribution use the same
owner/tenant/organization/project scope in one read-only repeatable-read
transaction. Registered findings already deduplicate by project and fingerprint;
repeated observations are not additional findings. Trimmed, blank type names are
grouped as `未分类`. The response includes information/unknown severity buckets
and an empty `types` array for scopes without findings. Deleted projects,
unavailable organizations and other owners are excluded from every aggregate.
The page follows the code audit overview's count/share presentation and retains
host, service and scan metrics. These are cumulative registered findings, not a
live-risk or remediation-status calculation.

`./scripts/test-intranet-postgres.sh` covers distribution totals, deduplication,
type normalization, empty responses and project/organization/owner isolation in
an isolated PostgreSQL database, alongside the existing intranet regressions.

Read `docs/18-内网工作台设计与实现.md` for schema, execution and validation details.
