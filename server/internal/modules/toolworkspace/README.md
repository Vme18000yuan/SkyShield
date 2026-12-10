# Personal tool workspaces

`GET` / `PUT /v1/toolWorkspaces/{repeater|notebook}` access the authenticated
user's workspace in the active tenant. These are saved editor documents; saving
or restoring a workspace never executes a request or renders HTML on the server.

Both methods require `X-Workspace-Owner` to match the authenticated user. This
binds pending browser writes to the original editing account across a sign-in
change; the header never grants access to another user's document.

Writes include the last `revision` and a UUID `mutationId`. Stale writes return
409; a retry of the last identical mutation is idempotent. The storage key always
includes tenant and owner. Documents are validated JSON stored as text so escaped
NUL characters and original pasted request line endings survive a round trip.
Each document is bounded to 32 MiB; oversized writes return 413 without changing
the stored document. No expiration or background cleanup applies.

The browser keeps an account-scoped recovery copy while saving, serializes writes
and retains failed changes for retry. Cross-window conflicts require an explicit
choice before replacing either version. Request drafts and settings are durable;
received responses and send history remain in the mounted repeater workspace.
