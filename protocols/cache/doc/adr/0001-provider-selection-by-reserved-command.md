# ADR 0001 — A reserved command name is the whole cache-provider selection rule

## Decision

An extension serves the remote cache by declaring the command `cache-provider`
(`cache.ProviderCommandName`). Any extension may declare it: there is no
allowlist and no privileged implementation. Exactly one declarer may be loaded;
two is an error. Core adds no version rule of its own: the extension contract
version is checked at discovery, and the provider RPC version is negotiated at
`initialize`.

## Why

The name is public vocabulary that every provider, first-party or not,
implements in another repository; renaming it breaks every provider.
Recognizing a product name would encode a vendor in the wire and make a
third-party provider untestable. An extension-version floor would reject
SHA-stamped prereleases, which do not order. First declarer wins would let a
second extension silently change which cache a workspace talks to.

## What would reopen it

A workspace that needs several cache providers at once, which needs a selection
rule beyond the reserved name.
