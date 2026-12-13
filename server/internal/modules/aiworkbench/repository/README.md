# Conversation storage

## Workspace files

`GET /v1/aiConversations/:conversation/files` and
`GET /v1/aiTasks/:task/files` list one directory; `path` is a canonical relative
path (empty for root), `cursor` defaults to 0 and `pageSize` defaults to 50 (1–100).
Responses contain `items` and an optional `nextCursor`. Each item has
`displayName`, `path`, `kind`, `size` and `modifiedAt`; no absolute host paths are
returned. Paging uses directory offsets, so changes during execution may alter
page boundaries. Refresh after generation finishes for the final directory.

Append `/download?path=...` to stream a regular file as an attachment, with range
request support, `no-store` and `nosniff`. Downloads preserve the original bytes,
independently of vulnerability evidence snapshot limits. Successful downloads
clear the server's normal 30-second write deadline and disable proxy buffering;
disconnects still cancel the request. The existing attachment
scope authorization checks active account/tenant membership and resource owner
before filesystem access. Staging is excluded. On Ubuntu/Linux, directory-fd
traversal with `O_NOFOLLOW` rejects symlinks in all scope ancestors and artifact
paths; special files are not listed or downloaded. Missing new workspaces list
as empty without creating directories. Workbench chats share task files; ordinary
chats use their own session directory, separate from tasks created by Auto.

Use `DELETE` on the same `/files` endpoint with the listed `path` and
`kind=file` or `kind=directory`. Directory deletion includes all descendants.
The root cannot be deleted. A mismatched kind returns 409 so that a file
selection cannot delete a replacement folder. Symlinks inside a deleted folder
are unlinked without following their targets. Deleting an upload removes its
attachment record in the same owner and scope. Conversation history is retained.

## Execution and transcripts

Task execution failures pause the task for explicit recovery. The resume
control also accepts historical failed tasks, retaining their exploration,
source revision, findings, completed intents, and execution transcripts.
Each resumed execution receives a new fenced run token. Paused time is stored
in `ai_task.budget_paused_at`; `StampTaskStart` restores only the remaining
wall-clock budget and clears the suspension once. Queueing or stamping again
does not replenish the configured limit. Migration 98 backfills historical
pauses/failures from their saved completion/update timestamps.

The authenticated exploration endpoint also accepts `view=timeline`. Its overview covers the selected run, while `from` pages the merged call/result cards in durable call order. Only an opened source drawer fetches full activity detail. User checklist items and asset mentions come from the saved user message. A completed Todo item represents the recorded checklist status.

For a pinned run, `anchor` identifies the first call by its activity ID. The
response reports the resolved `from` ordinal and flags a missing anchor or an
out-of-range position with `positionAdjusted`. The first 16 receipts form a
stable `mapFindings` preview independent of `afterFinding`. Successful terminal
answers populate `conclusion`. Other endings can expose a `terminalRecord` or
`lastProgress` separately. The scoped
`GET /v1/aiConversations/:conversation/runs/:run/receipts/:receipt/evidence`
returns just the selected receipt's snapshot.

Multi-page calls reuse parsed metadata for up to two minutes across at most
eight runs and 16,000 calls per store. Each read rechecks ownership, the event
count, highest ID and number of recorded starts in its own transaction.
Registration links, review states and page details are read from that snapshot.

Each section includes a task purpose and its source activity IDs. A successful checklist update with one active item or a public task declaration establishes a boundary. Older runs can present localized topics inferred from several recorded steps. The response labels the source and keeps the chronological ordinals for paging and evidence links. An unsupported purpose is reported as unknown.

Migration 84 adds optional observation fields for interactive chat. Actual start and finish timestamps surround the tool implementation after admission. A fresh occurrence ID pairs each returned record even if the provider repeats its tool ID. Overlap requires intersecting measured intervals. An older ambiguous pair stays unresolved. A registered finding can link to its originating call and earlier successful reads of the same saved evidence through scoped activity IDs.

- `ReadConversationExploration` is a read-only, owner/tenant-fenced projection of
  saved chat runs, tool-call/result pairs and vulnerability registration receipts.
  It paginates runs and calls independently of the chat's loaded transcript window.
  Execution order is not a causal claim; a tool result is not a confirmed finding.
  Missing results remain running only while the run lease is live, otherwise unknown.
  Finding nodes require an actual `ai_conversation_vulnerability_report` row.
  Full inputs, outputs and HTTP evidence are fetched only on explicit selection
  through the existing authenticated detail/evidence endpoints.

- Activity rows are a readable projection. PostgreSQL text cannot store NUL:
  `printableActivityText` renders it as `\x00` and replaces invalid UTF-8 for
  display. Raw session transcripts and workspace artifacts remain unchanged.
- Side-question snapshots contain protocol data, including reasoning and tool
  arguments. Never sanitize or remove characters from these structures. A
  document containing escaped NUL uses the `json-string-v1` envelope so JSONB
  can store it losslessly. Other documents retain their existing shape.
- All snapshot, exchange, and memory readers must use `unmarshalSideDocument`.
  Snapshot ordering metadata remains at the envelope root; cancellation and
  expiry status/error overrides remain authoritative when decoding exchanges.
- Side-question admission reads the latest conversation run and its lease in
  the authorized transaction. The application supplies that checked status to
  the side answer independently of the potentially older context snapshot.
- Deleting an owned conversation locks against trigger-job dispatch and
  cancels its queued, starting, or running trigger jobs in the same transaction.
  Completed jobs and unrelated conversations remain intact; review and retest
  projections retain their existing stop/audit behavior. A waiting job must not
  recreate a conversation after its owner deletes it.
- Automatically triggered Reporter event/interval jobs use internal conversation
  records for execution and audit, but are excluded from the interactive chat
  list before its 200-item limit. A prior automatic conversation that contains
  an explicitly started user run remains visible, as do manual Reporter chats,
  historical finding reviews, retests, and other agents' conversations.
  Filtering never removes records or changes report generation.

- Historical finding review creation is retired. The dispatcher excludes its
  jobs and reconciliation cancels queued/starting reviews or requests a
  cooperative stop for running reviews. Historical records and read/cancel
  access remain available for audit; automatic Reporter jobs and retests are
  unaffected.

Code audit MainAgent admission also checks workbench_run.chat_deleted_at while
holding the task row lock. Its conversation entry can be removed independently
of the audit task and project evidence. Deletion marks an active reply lease as
stopping; heartbeat and task_run_live reject it. This does not alter ordinary
conversation deletion or cancel the separately controlled automatic audit task.

MainAgent transcript deduplication suppresses an assistant message only when a
preceding result in the same execution and segment has identical full text and
error state. A workflow's final saved report or terminal error must remain visible
when earlier model results contain partial progress, a different summary, or no
answer. A result's truncated display summary is not its full answer.

Code-audit graph reads also project explicit legacy evidence lineage through
`task_audit_lineage.go`, after task owner/tenant admission. Only the bound source
revision and saved checkpoint/track metadata are used. Restored intents and
source facts are read-only, use negative view IDs, and never become persisted
worker jobs. Unknown or unrelated observations stay unlinked; other workbench
graphs are unaffected. The projection is independently verified inside a SQL
READ ONLY transaction by the optional lineage diagnostic.


## Resource deletion

Migration 110 adds owner-scoped deletion receipts and retained conversation
vulnerability evidence. Conversation and task deletion accept
`deleteVulnerabilities` (default false). The choice and database changes commit
together. File cleanup waits for revoked execution leases and local transcript
writers, uses root-confined paths, and retries from receipts after restart.
Ordinary conversations reclaim their workspace, transcripts and traffic cache.
Tasks reclaim worker/MainAgent transcripts, workspace, attachments, traffic and
firmware extraction files. Immutable finding proofs required by retained
vulnerabilities remain readable in vulnerability management. Task tombstones and
finding provenance remain in PostgreSQL; deleted tasks cannot be executed.
Workbench chat deletion reclaims MainAgent history and transcripts; its workspace
is shared with the separately controlled task and is reclaimed with that task.

`aiToolExecutionDeletions`, `aiTaskToolExecutionDeletions` and
`aiApprovalDeletions` accept selected IDs and return per-item results. Active
execution records remain until their run ends. Completed tool records remove
only the selected call and its correlated results, including repeated tool IDs.
Recording writes lock their resource before committing, preventing a late model
response from recreating payloads after deletion. Deployment does not purge
historical resources automatically.

Migration 112 fixes the resource-deletion trigger helper's ambiguous `kind`
reference. Its resource parameter has a distinct alias from the receipt table's
`kind` column. Deleting populated task/chat history must exercise the real
database fences: chat receipts allow only MainAgent history, task receipts allow
their task's history, and receipts from other scopes or transactions cannot
authorize writes. Regression coverage includes code audit chats/tasks with both
vulnerability choices, retained worker files, repeat deletion and foreign owners.
