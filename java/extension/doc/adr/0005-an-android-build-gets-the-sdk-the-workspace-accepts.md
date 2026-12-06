# ADR 0005 — The extension accepts the Android SDK licenses only when the workspace's owner opts in

## Decision

`@putnami/java` installs the Android SDK, and with it accepts its licenses,
only when the workspace's owner sets
`"options": {"@putnami/java": {"android": {"acceptSdkLicenses": true}}}` in
`putnami.workspace.json`. Without the option, an Android component with no SDK
fails with `stacks.toolchain_missing`, and the message names the option. An
SDK the machine names through `ANDROID_HOME`, `ANDROID_SDK_ROOT` or `sdk.dir`
is used as it is, with or without the option.

With the option, the extension installs the Android SDK command-line tools
22.0 (build 15859902), checked against a SHA-256 the extension ships, and
accepts the licenses with their own `sdkmanager --licenses`. It never writes
license files itself, and never runs the `android` binary those tools ship.

## Why

Installing the SDK accepts Google's license terms on the team's behalf: a
legal commitment that binds the team, not one project, and that a tool cannot
make by default. Accepting through `sdkmanager` accepts the terms the tools
state, where written license hashes would accept terms no one read. From 23.0
the command-line tools hand over to an Android CLI that downloads itself with
no digest the extension can check, collects usage metrics, and accepts no
license through `--licenses`.

## What would reopen it

A release of the command-line tools that accepts the licenses through a tool
the extension can check, with no unverified download and no usage collection,
or a change in how the Android Gradle plugin reads accepted licenses.
