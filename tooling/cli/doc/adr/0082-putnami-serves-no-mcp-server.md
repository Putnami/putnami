# ADR 0082 — Putnami serves no MCP server

## Decision

The core CLI serves no MCP server and registers none with agent hosts. The CLI itself is the agent surface: agents orient with `putnami context map` and `context pack`, query the project graph with `putnami projects describe|owner|deps|why`, and use grep for literal text. Extensions declare no agent tools through Putnami; a collaboration provider is declared under `providers` and reached through `putnami <contract> <operation>`. An explicit `install` or `upgrade` removes the `putnami` entry an earlier release wrote in `.mcp.json` only when it is exactly the one Putnami wrote.

## Why

Agents seldom called the server, and sessions that did spent more tokens without opening fewer pull requests with a red CI run. The CLI already answers every question the server's tools answered, and the server was a large body of code to keep. Removing a public command and the extension tool contract breaks the registrations and extensions built on them, so this is not a choice to flip back and forth.

## What would reopen it

An agent host that cannot run shell commands becoming a target, or a measured gain in agent outcomes from a server over the CLI.
