# ADR 0002 — One contract stamp, and a migration or a refusal for every format change

## Decision

An extension manifest carries a `cliContract` stamp, and that stamp is the only gate between the CLI and the extension's runtime half. The CLI loads an extension only when its stamp lies between the contract the manifest's vocabulary requires and the latest contract the CLI speaks; any other stamp is refused with a message naming the side that must move. A non-additive contract change, like a change of the committed lock format, ships an explicit migration or a refusal that names the remedy, never a silent adaptation of the older artifact. The way back to an older wire is pinning an older CLI, not a compatibility switch.

## Why

The stamp is the only evidence the CLI has about how an extension's SDK reads its job context, stages its outputs and emits runtime events, and none of that can be inferred from the manifest's declarations. Adapting an older manifest by dropping what the CLI disagrees with fails silently at run time. Published extensions and committed locks cannot be recalled, so every reader must know exactly what a stamp or a format version promises.

## What would reopen it

A way to verify an extension's runtime behavior from the artifact itself, or a third-party extension ecosystem large enough that re-packaging on every non-additive change costs more than the silent failures it prevents.
