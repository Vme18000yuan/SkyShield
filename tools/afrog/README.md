# afrog results integration

This directory packages afrog's existing result-reading MCP tools as an
independent service. It does not add scan execution to SkyShield Agents.

The gateway exposes exactly `server_status`, `observe_findings`,
`observe_evidence` and `observe_observations`, mapped to afrog's dotted names for
model API compatibility. Other methods/tools are rejected
before reaching afrog. The upstream process also uses an immutable, explicit
read-only policy. A release adding new tools cannot expand this allowlist.

`scripts/afrog-manager.py` owns installation and updates from the official
`zan8in/afrog` GitHub releases. It resolves a concrete stable version, verifies
SHA-256, builds the image, and checks the real MCP handshake in a container with
no network access. Activation uses a cloned data volume. The prior image and
volume remain available for rollback; rollback never downgrades a live SQLite
database in place. Credentials and the connection address survive an update.

The public listener is bound to host loopback, requires a generated bearer
token, and accepts only MCP POSTs from native clients. It is not a public web
console. The afrog process uses a private Docker network without external
egress. A separate relay joins the ingress network and forwards only to this
gateway; it does not start afrog or mount its database. The Server can use the loopback URL in a host-network/native deployment;
a bridge-network Server must explicitly join that private network and use its
service name. See `docs/20-afrog接入与更新.md` for operator instructions.

Tests use protocol fixtures and empty databases, never scan targets. Changes
must retain the allowlist, offline compatibility check, checksum validation,
atomic state writes, update lock and old data volume until explicit cleanup.
