package cloudcli

import clicore "go.putnami.dev/cloud/extension/internal/clicore"

// init registers the cloud CLI's boolean (value-less) flags with clicore so its
// generic flag parser knows which flags stand alone. This is the cloud CLI's
// declared flag vocabulary — clicore hardcodes none of it.
func init() {
	clicore.RegisterBooleanFlags(
		"json", "open", "replace", "yes", "auto", "cache", "wait", "dry-run", "dryRun", "force",
		"include-secrets", "includeSecrets", "with-secrets", "withSecrets",
		"schema", "secret-keys", "secretKeys", "reveal-secrets", "revealSecrets",
		"from-stdin", "fromStdin", "reveal",
		"stdin", "confirm", "execute", "sign-in", "signIn",
		"auto-iam-authn", "autoIamAuthn", "health-check", "healthCheck", "supervise",
		"for-registry", "forRegistry", "global", "opaque", "materialize", "for-run", "forRun", "include-revoked", "remove", "if-present", "ifPresent",
		"skip-publish-config", "skipPublishConfig",
		"skip-publish-migration", "skipPublishMigration", "stable", "archives",
		"skip-publish-deployment", "skipPublishDeployment",
		// config put --roll-shared opts a shared/overlay-block write into the
		// bounded inline-primary fleet roll.
		"roll-shared", "rollShared",
		// observability/logs: --all follows every page of the paged query; --follow
		// switches `putnami cloud logs` to the live SSE tail.
		"all", "follow",
		// status: --provenance switches the human table to the per-workload deploy
		// provenance chain (commit → release → revision → config version);
		// --health adds the errors, top error, and on-main columns.
		"provenance", "health",
		// env doctor: --strict fails on every row that is not ok. Declared
		// here so `--strict staging` never takes the environment as its value.
		"strict",
		// agency trigger register: --token-stdin reads the routine's token
		// from standard input.
		"token-stdin", "tokenStdin",
		// ci: --cancel-running cancels in-flight runs when pausing the pipeline.
		"cancel-running", "cancelRunning",
		// ci logs: --raw prints the runner's protocol records verbatim instead of the
		// human rendering.
		"raw",
		// image-layers: --check verifies a produced layer set against the
		// workspace pins instead of producing one. ci fmt --check
		// verifies putnami.ci.json is canonical without writing it.
		"check",
		// config show: --declared, --keys and --metadata select the view the
		// retired `config <project>`, `config list` and `config resolve` printed.
		"declared", "keys", "metadata",
	)
}
