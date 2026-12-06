# ADR 0012 — The installer refuses what it cannot verify

## Decision

The public installer compares a local SHA-256 of the downloaded binary with the digest the registry advertises over https, and installs nothing when that digest is absent or differs. `PUTNAMI_UNSAFE_INSTALL=1` is the single override, the same one `putnami upgrade` honors. The installer never escalates privileges: it writes only under the invoking user's home, into `PATH` directories that user can write, and into that user's shell startup file. The command map behind the run form is unsigned, so an entry may only name an extension, which is then installed and digest-checked like any other.

## Why

A person runs the installer before they have anything to audit it with, and with their full write access, so a refusal must come before any write and "verified" must mean a comparison took place. Best-effort verification succeeds exactly when tampering also strips the digest, which is the only case that matters. A piped script that asks for a password asks for consent the person cannot give. Limiting the map to extension names keeps its authority no wider than the origin that already serves the script.

## What would reopen it

Artifact signing, which would let the installer prove where the bytes came from and not only that they match the registry, or a registry that can no longer advertise a digest.
