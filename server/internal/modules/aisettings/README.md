# AI Settings

## Agent catalog

`GET /v1/aiAgents` returns ARTEX's built-in `goals`, `planner`, `mainagent`, `worker`, `auto`, and `pentest` Agents plus tenant custom Agents. The legacy `assistant` key resolves to `mainagent` for existing conversations. New conversations select an Agent key and store it on `ai_conversation`.

The built-in `code_audit` Agent is also listed and configured here. It uses
source-bound workbench conversations, its own prompt/LLM/budgets, the immutable
CodeAudit bundle and a fixed static tool policy. Its editor exposes those
capabilities directly; arbitrary MCP/Skill bindings, web search and shell
activation are not configuration options for that execution profile.

Custom Agents are administrator-managed rows in `ai_custom_agent`. They carry a key, display name, description, system prompt, enabled state, turn limit, and run-time limit. They use the active LLM profile and inherit the assistant platform-tool settings. Skill and MCP visibility is bound to the Agent key.

New preset conversation Agents default to no turn limit (`max_turns=0`). On upgrade, the old one-turn credential preset is changed only if it is still untouched; administrator edits are retained. The background credential extractor remains a single structured model call without tools, separately from its conversation Agent.

New Reporter presets process automatic jobs serially, without merging finding
events, so report generation does not consume every model slot while an audit
is running. Existing saved trigger settings remain authoritative; operators
can select serial mode in the Reporter editor without restarting the server.

Tool bindings do not supply a task context. Independent conversations hide
graph-only tools such as `report_finding` and `list_findings`, including when
they are enabled in the catalog. They retain explicit-ID tools such as
`list_task_findings` and `add_task_hint` according to their normal bindings.
Task runners retain their real graph-backed handlers; global fallback metadata
must not replace them.

OAST tools include `oast_status`, `oast_create`, `oast_list`, `oast_poll`, and
`oast_revoke`. Native tool `Prompt` guidance survives catalog description
overrides and supplies the autonomous probe lifecycle to the model. Stored
Agent prompts, descriptions, disabled flags and bindings remain authoritative;
the new status tool is seeded once using the usual catalog policy. Reporter
defaults include only status/list/poll, while test roles receive the full set.

## Built-in Skills

`resources/skills` is copied from ARTEX and mounted in the Server image at `/usr/local/share/lunafox/skills`. `resources/skills/manifest.json` is the shipped catalog and default Agent-visibility map. Startup inserts each skill once by `builtin_key`; later startup preserves administrators' enabled and visibility changes. Built-in skills are initially imported once. Administrators can edit or delete them, and subsequent startups preserve those changes; custom skills remain user-managed.

The information-gathering coverage fix upgrades its shipped script group only when every existing script matches either the original or the already-updated version. A conflicting edit or deletion skips the complete script upgrade and logs the conflicting path. The skill document, visibility, enabled state, and all unrelated files are never changed by this compatibility update.

The information-gathering Agent can invoke Skill phases separately and decide between them. The phase adapter is added only when the installed pipeline still matches the compatible shipped version; otherwise the existing package is preserved. The default Agent prompt is upgraded only when it exactly matches the old shipped prompt, and its previous version remains in prompt history.

The resumable phase update likewise changes the adapter only when the installed phase scripts match the previous shipped version. A customized package remains untouched.

The information-gathering risk contract update accepts DNS and cloud-storage risk candidates. It updates only the unchanged shipped schema file; administrators' customized Skill documents and files are preserved.

Agent dictionaries share the Tools → Dictionaries catalog. `list_agent_wordlists`
returns default and uploaded dictionary metadata; `prepare_agent_wordlist` copies
one selected `wordlists/{id}` into the current conversation/task workspace and
verifies its size and SHA-256. Session cleanup removes these copies. Managed
information-gathering phases automatically select the default subdomain,
resolver and directory dictionaries, and accept optional explicit resource
names for uploaded dictionaries. Paths come from configured application storage,
not from operating-system wordlist packages. The bundled DNS enumerator uses
the packaged dnsx, retaining wildcard-ambiguous answers as evidence.

The dictionary script update preserves customized packages and Skill documents.
Existing phase-tool schemas gain the two optional dictionary inputs without
changing administrators' descriptions, enabled flags or Agent bindings.

`api-recon` is visible to `auto`, `pentest`, and `worker`; `playwright-cli` begins with no Agent bindings. ScopeSentry is no longer shipped as a default skill. Migration 000113 removes its previously seeded package and cascades to its files and bindings; user-created skills with the same name are preserved. Its catalog entry and resource directory are removed so subsequent startups do not recreate it.

## Default MCP servers

The disabled `browser` (Playwright) and `afrog_readonly` MCP entries are seeded
once, with no Agent bindings. The afrog entry reads existing results through the
separately installed observation gateway; it does not expose scanning or PoC
execution. `./afrog.sh install` manages its independent Docker service, and
`./afrog.sh connect` verifies its four-tool catalog and saves an encrypted
connection through the bounded, stdin-only `server afrog-mcp-configure` command.
Configuration preserves existing enabled state and Agent visibility. Gateway
public names use underscores for model API compatibility. Updates retain the
connection and previous data volume; see `docs/20-afrog接入与更新.md`.

ScopeSentry
is no longer preinstalled, including in ARTEX's embedded schema. Migration
000114 removes the untouched ScopeSentry placeholder created by the original
seed transaction. Its seed marker is retained so an older binary also respects
the deletion. Configured, edited or independently created MCP servers remain
administrator-managed; matching a name alone is not enough to delete a row.

## LLM defaults

The LLM page reuses ARTEX's cards, profile drawer and five-layer retry editor. Profiles retain existing UUIDs and encrypted API keys; per-profile proxies are encrypted too. Draft profiles may be saved without a key and remain unrunnable. Activation is explicit and an active profile cannot be deleted. Editing a profile preserves activation and an empty key retains its credential.

Existing profiles support editing the provider format, base URL, model, API key
and model options together. Updates bind encrypted credentials as named binary
parameters so GORM does not expand a replacement key into individual bytes.
The PostgreSQL edit regression covers active and inactive profiles, credential
rotation/retention, proxy updates and loading the updated configuration at runtime.

Profile options include shared RPS/RPM limits, context window, thinking type and effort, streaming mode, output cap and field, session header, priority, pool exclusion and retry overrides. The runtime keeps a provider and limiter per configuration, reuses ARTEX's failover/circuit-breaker implementation and persists breaker state. Agent binding remains above conversation/task selection and the global profile. A configured system proxy overrides the profile proxy when enabled.

Execution progress distinguishes task admission, model-call admission, and
tool-runner admission. Planner/Worker model waits are recorded against the
waiting Agent; other work may continue. Waiting still consumes the configured
wall-clock run limit. If a planner exhausts its model idle-response retries,
the task pauses with its saved progress available for an explicit resume.
Draining sibling Workers records the task outcome instead of a server shutdown.

The environment fallback delegates to ARTEX's provider defaults (Anthropic `claude-opus-4-8`, OpenAI `gpt-4o`, Responses `gpt-5`). No credentials are seeded.

All built-in and newly seeded/custom Agents default to unlimited tool turns and
run time (zero). Migration 000099 intentionally resets existing saved Agent and
task limits, including administrator values, while retaining prompts, enabled
flags, bindings and outcomes. Zero wrap-up turns now means unlimited as well.
Positive values remain an explicit administrator opt-in for subsequent runs.
