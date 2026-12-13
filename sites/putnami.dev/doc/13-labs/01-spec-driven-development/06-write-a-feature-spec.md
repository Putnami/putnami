# Write a feature spec

You will write one small JSON file that says what a feature is for, what it deliberately will not do, the sentences your team agreed to, and where the durable decisions behind them are recorded. It is the artifact a reviewer — or an AI assistant — reads before touching your code, and the one thing no generator can produce for you.

Putnami calls this spec-driven development (SDD), and it keeps the spec deliberately small. Everything a tool can already see — owners, routes, schemas, migrations, current maturity — stays where it is declared. The spec adds only the intent nothing else holds.

## Before you start: declare `@putnami/sdd`

SDD is an optional extension, not part of the CLI. Without it, `putnami features`, `putnami specs`, `putnami architecture`, and `putnami contracts` do not exist, and nothing validates the files below.

Add it to `putnami.workspace.json`, then install:

```json
{
  "extensions": ["@putnami/sdd"]
}
```

```bash
putnami extensions install
putnami context generate   # refreshes the guidance block your AI assistant reads
```

Then name it in each project that authors a feature manifest or a spec, in that project's `putnami.json`:

```json
{
  "extensions": ["@putnami/typescript", "@putnami/sdd"]
}
```

Both steps are required. A project whose files match but that does not name the extension is silently skipped — the run reports nothing to validate, which looks exactly like a clean project.

`@putnami/sdd` is experimental. The architecture files it validates are not: a version 1 manifest, baseline or waivers file stays valid across releases. Finding IDs and detector coverage may still change.

## Declare the feature first

A spec details a feature; it never creates one. If the feature does not exist yet, declare it in `putnami.features.json` at your workspace or project root:

```json
{
  "$schema": "https://putnami.dev/schemas/putnami-features.json",
  "protocolVersion": 1,
  "namespace": "billing",
  "features": [
    {
      "id": "billing/invoice-export",
      "type": "feature",
      "name": "Invoice export",
      "outcome": "Customers can export issued invoices",
      "owner": "billing",
      "target": "coded",
      "requirements": [
        { "id": "implementation", "stage": "coded", "evidenceKinds": ["capability"] }
      ]
    }
  ]
}
```

A project with many features can hold one file per feature instead: `features/invoice-export.json` carries the same `protocolVersion` and `namespace` and the one feature under `feature`, with `"$schema": "https://putnami.dev/schemas/putnami-feature.json"`. Adding a feature then adds a file instead of editing one that every other feature edits. A root holds one form or the other, never both.

No feature declaration, no spec. That is the intended pressure: product intent has exactly one home.

## Write the spec

Specs are direct JSON children of `specs/` at your workspace root or at an exact project root. The filename is yours to choose — identity is the `feature` field, so renaming the file changes nothing.

```json
{
  "$schema": "https://putnami.dev/schemas/putnami-spec.json",
  "protocolVersion": 1,
  "feature": "billing/invoice-export",
  "outcomes": [
    "A customer exports an issued invoice without leaving the billing workspace",
    "An exported invoice stays readable after the issuing revision is superseded"
  ],
  "nonGoals": [
    "Exporting a draft invoice",
    "Exporting invoices owned by another tenant"
  ],
  "requirements": [
    {
      "id": "export-format",
      "text": "An export states its format in the response content type and never guesses it from the file name."
    }
  ],
  "decisions": [
    "billing/doc/adr/invoice-export-format.md"
  ]
}
```

A long requirement `text` may be an array of sentences, `"text": ["An export states its format in the response content type.", "It never guesses the format from the file name."]`, so a diff names the sentence that changed. The statement is the sentences joined by one space, at most 512 bytes.

A spec reads in two minutes: `putnami specs validate` refuses one over 500 words, counted across its outcomes, non-goals and requirement texts, with `features.spec_too_long`. Keep what survives a rewrite of the implementation, the outcomes, acceptance examples and budgets, and leave ports, caches and file names to the code. A workspace that adopts the limit with longer specs lists them in `specs.length-allowance.json` at its root, each with its current word count as a ceiling: a listed spec cannot grow past it, a shortened one lowers its ceiling to its new count, and an entry whose spec fits in 500 words, or no longer exists, fails until it is removed.

That is the whole contract. Six fields:

| Field | What it holds |
|---|---|
| `feature` | the one authored feature ID this spec details |
| `outcomes` | what the feature intends to deliver, in your order |
| `nonGoals` | what it deliberately excludes, in your order |
| `requirements` | stable statements, each with a spec-local `id` and a `text` string or array of sentences |
| `decisions` | workspace-relative links to `doc/adr/*.md` records |
| `protocolVersion` | always the integer `1` |

There is no `status`, no `owner`, no `approvedAt`, no maturity, and no place to paste a route table. Those are either derived facts Putnami already knows, or process state your issue tracker already holds.

## Record the one-way doors

A rule a test can hold belongs in a requirement, not in a record. When a spec depends on a choice that is costly to undo, such as a public wire or data format, a trust model or a licensing commitment, write an architecture decision record next to the code that lives with it, at `<project>/doc/adr/<kebab-title>.md`, named by what it decides and with no number. One decision per file, rewritten in place when it changes: git keeps the history.

Keep it to three short sections:

- **Decision** — what is settled, in the present tense;
- **Why** — what makes the choice a one-way door;
- **What would reopen it** — the condition under which the choice is reconsidered.

Then link it from the spec by workspace-relative path. The spec never embeds the decision: the markdown record explains it, and a value a check can hold also goes in a decision file, below.

## Settle a value a check holds

A choice the team must not re-decide by accident, such as a scaling floor or a flag, goes in a decision file: `decisions/<id>.json` at the workspace root binds every project, and the one in a project directory binds that project. A decision binds through its check: `validate` fails a change that breaks it, naming the decision and the file to edit. The generated `AGENTS.md` says so to every assistant, with no skill installed.

A decision marked `"reviewOnly": true` has no check, so nothing stops a change that breaks it. `validate` passes it with an `sdd.review_only_decision` warning that names the ways out, and a later minor refuses the mark. Pick the check that fits what the decision settles:

| What the decision settles | The check that holds it | Where it runs |
|---|---|---|
| A value declared in a JSON file | a `json-value` check in the decision | `validate` |
| A boundary between projects | an architecture declaration in `putnami.architecture.json` | `validate` |
| A behavior | a spec requirement a test proves | the project's tests |
| A measured objective | a `threshold` requirement | a benchmark run or an environment's telemetry |

A choice none of these can hold is not a decision to keep: delete its file.

## What is checked for you

Specs are a strict, versioned wire contract, so mistakes fail loudly instead of rotting quietly:

- an unknown field — including anything that would let a spec invent a feature, a maturity stage, or evidence — is rejected, not ignored;
- `protocolVersion` must be the exact integer `1`;
- a `null` collection, a duplicate requirement ID, or a duplicate decision link fails;
- a decision link that escapes the workspace, or that is not a `doc/adr/*.md` record, fails;
- a spec that references a feature nobody declared fails, and so does a second spec for a feature that already has one;
- the file is reformatted to canonical bytes — two-space indentation, one trailing newline — so specs never produce whitespace diffs.

Your editor validates the file as you type if you keep the `$schema` line: `https://putnami.dev/schemas/putnami-spec.json`, `https://putnami.dev/schemas/putnami-features.json` and `https://putnami.dev/schemas/putnami-feature.json` are published.

Run the checks yourself, or let CI do it:

```bash
putnami specs validate --projects @acme/billing   # just this project
putnami validate --impacted                       # the job the gate runs
```

`validate` is an ordinary job: it plans, caches, and reports like `build` and `test`, and it belongs in your verification command — `putnami lint,test,build,validate --impacted`. Contract violations fail it. Authoring gaps — a feature with no spec, a publishable project with no support entry — are reported as warnings and never change the exit code, so the reporting can grow without becoming a blocker. The run ends with a summary of at most ten lines in plain words — what passed, what failed, what proof is missing, what needs a person, and what to do next — and `--verbose` prints the detail of each finding.

A spec's requirements can also become executable: a feature declaration (manifest v2) may name acceptance checks per requirement, tests bind themselves to those checks in their runtime's native way — `spectest.Proves` in Go, `specTest` from `@putnami/runtime/spectest` in TypeScript, the `putnami_proves` pytest marker in Python — and every `test` run then records which requirements are verified. `putnami specs verify` replays the recorded verdict, and a project that sets `options.sdd.verification.specs` to `"enforce"` in `putnami.json` turns an unproven requirement into a failing gate — the default `"report"` observes without ever changing an exit code. In Java, .NET, PHP, Ruby, Rust, Swift and Dart, a test proves a check by its name: the `test` task reads its JUnit or TRX report, and a passed case whose name, read as words (camelCase, snake_case, kebab-case or spaces, with a leading `test` dropped, and a leading qualifier such as a TRX method's namespace and class dropped), equals a check of the project's own requirements proves that check. `testIssuesAnInvoice`, `issues_an_invoice` and `issues an invoice` all prove `issues-an-invoice`. A name that is a check of two requirements proves neither, with a `stacks.ambiguous_check_name` warning, and a renamed test leaves its requirement unproven, which the gate shows. A check that a case and another binding both prove is a duplicate, which blocks. Numeric objectives work the same way: a `threshold` criterion authors the target (a KPI over one run, or a rolling SLO with a window, environment, and freshness bound), a test publishes the measured aggregate through its runtime's measured producer — `spectest.ObserveMeasurement` in Go, `observeMeasurement` in TypeScript, the `putnami_observes` marker plus `record_property("putnami_measurement", …)` in Python — and the gate recomputes the verdict from the authored target: a producer can state a number, never its own pass. A measuring test that fails or is skipped publishes nothing, so an unproven objective can never read as green. A measured value that misses its target adds a `features.objective_missed` finding that names the value and the target: the failure of an enforced gate repeats it, and a run that does not enforce prints it as a warning. A Go test that only some hosts compile, such as a Linux job-control test, gets a stand-in whose build constraint negates the test's and calls `spectest.ProvenOnlyOn` with the GOOS or GOOS/GOARCH hosts that run it: outside CI and a hosted run, on any other host, its requirement is reported `unsupported-host` and warned instead of failing the gate, while CI, a hosted run or a run on a named host still has to prove it. Once a project enforces, `putnami specs baseline --update` records that floor in a committed `specs.baseline.json` in the project's directory, and `validate-workspace` fails any later change that weakens it without editing that baseline in the same change. See the [SDD command reference](/docs/labs/spec-driven-development/commands) for the full contract, and [Spec-driven development](/docs/labs/spec-driven-development/why) for how the pieces fit together.

## Why the spec stays this small

A spec that repeated derived facts would be a second inventory with no producer, stale the day after it was written. Putnami keeps one home per fact: the feature declaration owns identity and owner, build-time producers own routes and schemas and migrations, evidence owns what has actually been proven — and the spec owns only the prose none of them can emit. That is what makes it worth reading months later, and what makes it safe to hand to an assistant as context.

You now have a durable, machine-checked statement of what your feature is for, what it will not do, and which decisions it rests on — small enough that people keep it current, and strict enough that it cannot quietly disagree with your code.
