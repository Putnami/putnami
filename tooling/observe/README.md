# Observe

`@putnami/observe` reads what a CI job already produced, in a repository that
keeps its own CI and has no Putnami workspace. Its `putnami observe` command
runs at the end of the job, after the build and the tests, and changes nothing
in the pipeline.

It answers six questions:

- Which CI ran the job, and which repository and commit it built. The
  repository key is the code host and its numeric project id, which survive a
  rename or a transfer.
- Which commit the change is measured against, even on a shallow clone.
- Which files the change touches, which components they belong to, and which
  components depend on those.
- Which tests passed or failed and which lines they covered, per component,
  and how much of the changed lines they covered.
- Which specs the repository keeps in Spec Kit, OpenSpec, Kiro or Gherkin,
  their requirements, and whether the change touches them.
- Which dependency versions the lockfiles moved and, from the software bills
  of materials (SBOM) the CI wrote, their licences and the known
  vulnerabilities each change fixes or introduces.
- Which MADR decision records govern the files the change touches, and which
  records it adds, edits or deletes; deleting an accepted decision is flagged.

A missing or malformed report, or a base it cannot reach, is a diagnostic:
`putnami observe` exits 0 whatever it observes, 2 on a usage error, and 1 when
it cannot read its job context or write its output. It needs Git 2.29 or
later.

## Use it

On GitHub Actions, add one step after your tests:

```yaml
- uses: Putnami/observe-action@v1
  if: ${{ !cancelled() }}
```

The action's source is [`action/`](action/README.md); each release copies it to
[Putnami/observe-action](https://github.com/Putnami/observe-action).

On GitLab CI, include the catalog component after your tests:

```yaml
include:
  - component: gitlab.com/putnami/observe/observe@1
    inputs:
      organization: <organization-id>
```

The component's source is [`gitlab/`](gitlab/README.md); each release copies it
to the gitlab.com catalog project `putnami/observe`, as
[Release the GitLab component](#release-the-gitlab-component) says.

In another CI, install the extension in the user scope, then run it in the job:

```bash
putnami extensions install --user @putnami/observe
putnami observe
```

See [Observe a change in your CI](https://putnami.dev/docs/labs/observe/observe-a-change-in-your-ci)
for the GitHub Actions step, the GitLab CI component and the steps of Jenkins,
CircleCI, Buildkite, Azure Pipelines and Bitbucket Pipelines that install the
CLI and the extension, run `putnami observe`, and keep the evidence document as an
artifact. The release of the action is the workflow
`.github/workflows/observe-action-release.yml`.

On GitHub Actions and GitLab CI, nothing else is needed. In another CI, name
the base:

```bash
putnami observe --base origin/main
```

`--output=json` prints one JSON document instead of the summary.
`--evidence <path>` also writes the change evidence document, a CI artifact a
reporter can upload. `--upload --publish` uploads it, then posts a commit
status and one summary note that link to the report on the pull or merge
request, which the next run updates in place. A pull request from a fork
cannot upload or post: `--from-evidence <path> --upload --publish`, in a
`workflow_run` job of the base repository, relays the document its run kept.

See [doc/01-observe.md](doc/01-observe.md) for what each CI provides, how the
base is found and how reports are discovered.
See [doc/03-nx.md](doc/03-nx.md) for how it reads the projects of an Nx
workspace.
See [doc/10-moon.md](doc/10-moon.md) for how it reads the projects and
edges of a moon workspace, from a graph export or the moon configuration.
See [doc/04-node-workspaces.md](doc/04-node-workspaces.md) for how it reads the
packages of an npm, pnpm or yarn workspace.
See [doc/05-go-modules.md](doc/05-go-modules.md) for how it reads the modules,
edges and dependency versions of a Go repository.
See [doc/07-python.md](doc/07-python.md) for how it reads the projects and
edges of a Python repository, from a uv workspace or `pyproject.toml` files.
See [doc/08-pants.md](doc/08-pants.md) for how it reads the components and
the inferred edges of a Pants repository, from a `pants peek` export.
See [doc/09-bazel.md](doc/09-bazel.md) for how it reads the packages of a
Bazel repository and their edges, from a `bazel query` export.
See [doc/11-rush.md](doc/11-rush.md) for how it reads the projects, edges and
lockfiles of a Rush monorepo.
See [doc/12-jvm.md](doc/12-jvm.md) for how it reads the projects, modules and
edges of a Gradle or Maven repository, Android included, its JaCoCo
coverage, and the versions its Gradle lockfiles and Maven POMs pin or declare.
See [doc/13-swift.md](doc/13-swift.md) for how it reads the Swift packages,
their targets and the Xcode projects of an iOS or Swift repository.
See [doc/14-dart.md](doc/14-dart.md) for how it reads the packages and
edges of a Dart or Flutter repository, from a pub workspace, melos or
`pubspec.yaml` files.
See [doc/15-dotnet.md](doc/15-dotnet.md) for how it reads the projects,
references, test assemblies and NuGet lock files of a .NET repository.
See [doc/16-ruby.md](doc/16-ruby.md) for how it reads the packs, gems and
edges of a Ruby or Rails repository, and its `Gemfile.lock`.
See [doc/17-rust.md](doc/17-rust.md) for how it reads the crates and edges
of a Rust repository, from a Cargo workspace or `Cargo.toml` files.
See [doc/index.md](doc/index.md) for what it answers and every tool, report
format, lockfile and SBOM format it reads.
See [doc/06-change-analyses.md](doc/06-change-analyses.md) for how it maps a
change to components, tests, coverage and dependencies.
See [doc/18-reports.md](doc/18-reports.md) for what each test, coverage and
SBOM format gives, and when a report is rejected.
See [doc/19-architecture.md](doc/19-architecture.md) for how it reads the
ArchUnit, deptrac and import-linter results and places each violation.

## Support

`@putnami/observe` is `preview` in the
[support catalog](../../putnami.support.json). The change evidence document it
writes follows [`protocol/evidence`](../../protocols/evidence/README.md#support-status)
version 1, which changes only by addition: a document that validates today
keeps validating. Its flags, its text summary and its note may still change in
a minor release whose notes say so. The language extensions and monorepo
integrations of this repository build on its detectors, and the observe action
runs it. Missing for `stable`: adopters outside this repository who rely on it,
and a version gate that fails a release on an undeclared break of its flags.

## Release the GitLab component

The GitLab CI/CD catalog lists a component only from a gitlab.com project,
and only for a release that project's own pipeline creates, so no workflow of
this repository pushes it ([ADR the-gitlab-component-releases-by-copy](doc/adr/the-gitlab-component-releases-by-copy.md)).
An owner of the gitlab.com group `putnami` releases it from `main`.

Once, before the first release:

1. Create the public project `putnami/observe` on gitlab.com with the
   description `Explain each change from the test and coverage reports your
   pipeline already wrote.`
2. In **Settings > General > Visibility, project features, permissions**,
   turn on **CI/CD Catalog project**.
3. Protect the tags matching `*.*.*` in **Settings > Repository > Protected
   tags**, for Maintainers only.

Each release, from a checkout of `main` in this repository, with a version
`X.Y.Z` that is a major version above the last one when it breaks an input or
a default:

```bash
git clone git@gitlab.com:putnami/observe.git /tmp/observe-component
bash tooling/observe/gitlab/release.sh X.Y.Z /tmp/observe-component "Putnami/putnami@$(git rev-parse HEAD)"
```

`release.sh` replaces the project's root with `templates/observe.yml`, the
component's `README.md`, `project.gitlab-ci.yml` as `.gitlab-ci.yml` and the
licence, tags `X.Y.Z` and pushes the branch and the tag in one atomic push. It
refuses a version that is not `X.Y.Z` or that exists. The tag's pipeline then
runs the `create-release` job, which publishes the version to the catalog:
check that it passed in the project's **Build > Pipelines**, and that the
version shows in the catalog. A pipeline that names `@1` gets it on its next
run.
