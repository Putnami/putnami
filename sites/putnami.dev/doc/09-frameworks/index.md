# Frameworks

Putnami ships multiple frameworks that share the same architectural principles but use language-native implementations.

| Surface | Start here | Use it for |
|---------|------------|------------|
| [TypeScript](/docs/frameworks/typescript) | [Getting Started](/docs/frameworks/typescript/getting-started) | React SSR apps, API services, TypeScript libraries |
| [Go](/docs/frameworks/go) | [Getting Started](/docs/frameworks/go/getting-started) | Backend services, workers, Go libraries |
| [Python (experimental)](/docs/frameworks/python) | [Getting Started](/docs/frameworks/python/getting-started) | Explicit opt-in FastAPI services, Python packages, and data experiments; no Go/TypeScript parity |

Go build, test, and lint cache keys also include the exact bytes selected by
`//go:embed`. See [Go extension caching and dependencies](/docs/frameworks/go/extension/caching-and-dependencies)
for the source and asset inputs that make an asset-only change rerun a job.
They also include the Go settings that change what `go` produces, such as
`GOFLAGS` or `GOEXPERIMENT`, which a workspace writes in
`options["@putnami/go"].environment` rather than exports from a shell:
changing `GOFLAGS` there to `-tags=sometag` builds again, and the next run
under the same value restores. A shell that sets one of them to another value
stops the run with the line to write, and a value written with `go env -w`
no longer applies, since every cached Go task runs with `GOENV=off`.
`putnami doctor --environment` lists what the Go extension makes of your
shell's environment.

The Python surface is the extension and its templates. No Putnami Python
framework package family ships today, it is never enabled by default, and it
carries no parity promise with Go or TypeScript. The reviewed status of every
package on this page is on [Support status](/docs/support).

Rust, Java and Kotlin, Swift, Dart, .NET, Ruby and PHP have no Putnami
framework: a stack extension runs each of them with the tools its repository
already uses. [Languages and monorepo tools](/docs/labs/languages) lists every
language Putnami runs, each with its reference.

Within the TypeScript framework, data is split by shape:

- [Persistence](/docs/frameworks/typescript/persistence) for relational PostgreSQL data
- [Document storage](/docs/frameworks/typescript/document) for document collections and NoSQL-style repositories
- [Storage](/docs/frameworks/typescript/storage) for files, blobs, and signed URLs
