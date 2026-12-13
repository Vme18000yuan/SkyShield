# AI conversation exploration

`conversation-files.tsx` adds the shared file browser to ordinary chat and task
MainAgent conversations. Fetches start when its dialog opens. Conversation UUIDs
use session scope; workbench conversation/segment IDs resolve to their task ID.
The browser supports directory navigation, cursor pagination, refresh and binary
downloads through the authenticated API client. Closing it aborts an active
download, and changing scope remounts directory state. No evidence-preview
truncation is applied to downloads. Files must already exist in the workspace;
chat text alone is not an artifact. Task and conversation workspaces are separate.
Focused tests cover navigation, scope changes, paging, failure/retry and download
cancellation; the service tests check binary transport and path query parameters.

The conversation exploration view follows the graph canvas and card composition
in `CodeScan-Artex/web/src/components/exploration-graph.tsx` (revision `74d34c7`,
AGPL-3.0). The layering algorithm is adapted in `conversation-graph-layout.ts`.
The conversation API remains the source of all titles, occurrence IDs and links.

- The ordered timeline is the default. Graph view shares the selected run and
  step. Both views show the title source even when the subject is available.
  Open outcome details follow the selected run through completion.
- Step, checklist and finding collections open in a shared `Sheet`. The evidence
  tab starts with one receipt. Switching to history requests the aggregate.
- `contains` means a recorded section belongs to this run. Section numbers and
  step ranges carry chronology. `registration` and `citation` require saved
  evidence links. Do not turn chronology into an inferred causal edge.
- Six sections are shown per graph window in chronological order. A stable
  preview and the first registration in each visible section keep the graph
  independent of drawer pagination. Unknown sources stay disconnected.
- Nodes have a draggable header and a keyboard-operable shared `Button` body.
  Polling preserves dragged positions and viewport. Changing graph windows
  resets layout; the explicit reset button restores computed positions.
- Typography uses `textRole`, controls use `Button`, `Select`, `Tabs`, `Sheet`,
  and glyphs come through the shared icon registry. Canvas colors resolve from
  theme tokens. No theme tokens or shared primitive behavior are changed.
- The local CSS owns canvas height and fixed renderer geometry (244 × 140 nodes,
  360 × 168 layout spacing). The single `button-conversation-graph-node` ledger
  exception covers the shared Button's node-body layout, not ordinary controls.

Verification: graph layout tests cover overlap/cycles and all receipt links;
component tests cover panel navigation, historical position, on-demand records
and live-result updates. Run focused Vitest, TypeScript, ESLint and UI foundation
checks. Browser review should include a long run, several receipts from one
section, dark mode, narrow screens, drag followed by polling, and reset layout.

The ARTEX task/workbench graph always renders every loaded branch and shared
fact. Stage columns represent roles, not a single chain; do not automatically
filter to one finding as the graph grows. Each relation has separate source and
target ports. Hover/selection highlights all ancestors and descendants while
retaining other branches. Overview/readable zoom change the viewport only;
polling and incoming findings preserve the user's zoom. Historical recovery
remains explicitly labeled and never creates unsupported relationships.

Workbench role columns are start → goal → intent → fact → finding/hint → end.
Scope/end links are explicitly presentation-only; success requires proof. An
active/paused run has a pending end, and failed/stopped executions also end.
The graph API reports independent main-chat execution state as well as task
state. Hover never changes topology, positions, handle geometry or edge z-index;
noninteractive edges remain below cards so they cannot oscillate pointer focus.
