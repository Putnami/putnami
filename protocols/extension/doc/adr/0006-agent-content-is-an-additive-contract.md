# ADR 0006 — Agent content rides its extension under an additive contract

## Decision

An extension carries its agent instructions (skills, worker profiles,
references, helper scripts) in its own manifest under `agentContent`, and the
hooks it asks agent hosts to run under `hostHooks`. The lock pins the extension
manifest's digest, `manifestSha256` pins the built content manifest, and the
content manifest pins every file; the content takes the extension's identity
and version, and the CLI refuses a tree that names anything else. Only the
workspace's `extension:<name>` opt-in installs the content, and only that
opt-in enables the hooks, which the CLI writes when the workspace also binds
the collaboration contract they name.

A manifest is stamped with the lowest CLI contract that covers its vocabulary
(`RequiredCLIContract`). `CurrentContract` stays 4: it is the base stamp of
every published extension and the contract every runtime handshake reports. A
vocabulary an older reader must not drop is an additive rung above it, such as
5 for agent content and 17 for host hooks: only a manifest that uses it is
stamped there, a loader accepts any stamp from the manifest's floor up to the
latest contract it reads, and a reader below the floor refuses the manifest
with "requires a newer putnami" instead of loading it without the member. A
member takes no rung when its silent drop leaves the behavior the manifest had
without it, or when only CLIs the workspace lock pins together with the
extension read it.

## Why

The CLI loader decodes permissively, so a reader that predates a member drops
it without a word, and `cliContract` is the only member every reader
negotiates; for agent content and hooks the silent drop is the failure itself.
Raising the base contract would refuse every published extension and break
every runtime handshake. Instructions shipped apart from their tool drift from
it, and hooks run commands in a person's agent host, so both are bound to the
extension's digest and enabled only by an explicit opt-in.

## What would reopen it

A manifest reader that every supported CLI runs strictly, or a negotiation
member besides `cliContract` that older readers honor; or a need to ship agent
content apart from the release of the extension it describes.
