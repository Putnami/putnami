package distributioncli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"

	ociserverclient "go.putnami.dev/cloud/clients/oci-server/go"
	clicore "go.putnami.dev/cloud/extension/internal/clicore"
)

// Capability strings the Putnami OCI registry advertises on
// GET /v2/_putnami/capabilities. They mirror the server-side constants of the
// OCI registry (oci-server). copy, retag and revert each require their
// capability: a registry that does not advertise it is refused, never driven
// through the standard distribution API.
const (
	ociCapabilityTagDigestV1 = "tag-digest/v1"
	ociCapabilityCopyV1      = "copy/v1"
	ociCapabilityRevertV1    = "revert/v1"
)

// ociSourceRefHeader carries the caller-supplied opaque provenance ref (a CI run
// id, a commit SHA) that the registry records on every channel/tag move these
// verbs perform. It mirrors channel.SourceRefHeader on the server; the constant
// is duplicated rather than imported so the CLI keeps no dependency on the
// registry's core module.
const ociSourceRefHeader = "X-Putnami-Source-Ref"

// ociManifestAcceptHeader is the Accept list sent when resolving a manifest,
// covering the OCI and Docker single-image and index media types.
const ociManifestAcceptHeader = "application/vnd.oci.image.manifest.v1+json, " +
	"application/vnd.docker.distribution.manifest.v2+json, " +
	"application/vnd.oci.image.index.v1+json, " +
	"application/vnd.docker.distribution.manifest.list.v2+json"

// ociRef is a registry-relative image reference: "ns/name", "ns/name:tag", or
// "ns/name@sha256:<64 hex>". The registry host is not part of the ref — these
// verbs always target the Putnami OCI registry resolved through the registry
// token seam (defaultRegistryURL[RegistryOCI], PUTNAMI_REGISTRY_OCI_URL, or a
// stored `cloud login` endpoint).
type ociRef struct {
	Repo   string
	Tag    string
	Digest string
}

// reference is the manifest reference used to resolve the ref: the digest when
// pinned, the tag when named, "latest" otherwise (the OCI client default).
func (r ociRef) reference() string {
	if r.Digest != "" {
		return r.Digest
	}
	if r.Tag != "" {
		return r.Tag
	}
	return "latest"
}

func (r ociRef) String() string {
	if r.Digest != "" {
		return r.Repo + "@" + r.Digest
	}
	if r.Tag != "" {
		return r.Repo + ":" + r.Tag
	}
	return r.Repo
}

// OCICopyResult is the reference the copy command reports.
type OCICopyResult struct {
	Source      string   `json:"source"`
	Digest      string   `json:"digest"`
	Destination string   `json:"destination"`
	Tags        []string `json:"tags,omitempty"`
	// FastPath is always true: the server-side copy endpoint handles every copy
	// (zero blob bytes moved). The field is kept for output compatibility.
	FastPath bool `json:"fast_path"`
}

// OCIRetagResult is the reference the retag command reports.
type OCIRetagResult struct {
	Repository string   `json:"repository"`
	Digest     string   `json:"digest"`
	Tags       []string `json:"tags"`
	FastPath   bool     `json:"fast_path"`
}

// OCIRevertResult is the restored reference the revert command reports.
type OCIRevertResult struct {
	Repository string `json:"repository"`
	Tag        string `json:"tag"`
	// Digest is the manifest the tag was restored to — the target recorded
	// before the move being undone.
	Digest string `json:"digest"`
	// Reverted is the manifest the tag carried before the revert.
	Reverted string `json:"reverted"`
}

// OCI backs `putnami cloud packages copy|retag|revert`: server-side image copy,
// retag, and tag rollback against the Putnami OCI registry.
//
//	putnami cloud packages copy <src-ref> <dst-ref>
//	putnami cloud packages retag <ref> <tag...>
//	putnami cloud packages revert <repo>:<tag>
//
// Each verb probes GET /v2/_putnami/capabilities and uses the advertised fast
// path (POST /v2/_putnami/copy, /v2/_putnami/tag-digest, /v2/_putnami/revert); a
// registry that does not advertise the capability is refused, and nothing is
// written to it. Credentials come exclusively from the registry token seam
// (`cloud login` / `cloud registries setup`); provider credentials are never
// consulted.
//
// Every verb accepts --source-ref: an opaque provenance string (a CI run id, a
// commit SHA) the registry records verbatim on each move it performs.
func OCI(params map[string]any, args []string, workspaceRoot string, env map[string]string, ioctx clicore.IO) error {
	pos := commandPositionals(args)
	sub := ""
	if len(pos) > 0 {
		sub = pos[0]
	}
	switch sub {
	case "copy":
		return ociRunCopy(params, pos[1:], env, ioctx)
	case "retag":
		return ociRunRetag(params, pos[1:], env, ioctx)
	case "revert":
		return ociRunRevert(params, pos[1:], env, ioctx)
	default:
		return clicore.NewError(
			"unknown cloud packages command: "+sub+`; expected "copy <src-ref> <dst-ref>", "retag <ref> <tag...>", or "revert <repo>:<tag>"`,
			clicore.ExitUsage)
	}
}

// ociSourceRef reads the caller-supplied provenance ref from --source-ref.
func ociSourceRef(params map[string]any) string {
	return strings.TrimSpace(clicore.StringParam(params, "source-ref", "sourceRef"))
}

func ociRunCopy(params map[string]any, rest []string, env map[string]string, ioctx clicore.IO) error {
	if len(rest) != 2 {
		return clicore.NewError(
			"cloud packages copy requires <src-ref> <dst-ref> (e.g. putnami cloud packages copy ns/app:latest ns/app-mirror:latest)",
			clicore.ExitUsage)
	}
	src, err := parseOCIRef(rest[0])
	if err != nil {
		return err
	}
	dst, err := parseOCIRef(rest[1])
	if err != nil {
		return err
	}
	if dst.Digest != "" {
		return clicore.NewError("cloud packages copy destination must be <repo>[:tag] — the copied manifest keeps its digest", clicore.ExitUsage)
	}

	baseURL, token, err := resolveOCICredentials(params, env, ioctx)
	if err != nil {
		return err
	}
	res, err := ociCopyImage(commandContext(ioctx), ioctx.Client, baseURL, token, src, dst, ociSourceRef(params))
	if err != nil {
		return err
	}

	clicore.WriteResult(res, params, ioctx,
		fmt.Sprintf("Copied %s@%s to %s server-side (metadata only) on %s.", res.Source, clicore.ShortDigest(res.Digest), res.Destination, baseURL))
	return nil
}

func ociRunRetag(params map[string]any, rest []string, env map[string]string, ioctx clicore.IO) error {
	if len(rest) < 2 {
		return clicore.NewError(
			"cloud packages retag requires <ref> <tag...> (e.g. putnami cloud packages retag ns/app@sha256:... stable v2)",
			clicore.ExitUsage)
	}
	ref, err := parseOCIRef(rest[0])
	if err != nil {
		return err
	}
	tags := rest[1:]

	baseURL, token, err := resolveOCICredentials(params, env, ioctx)
	if err != nil {
		return err
	}
	res, err := ociRetagImage(commandContext(ioctx), ioctx.Client, baseURL, token, ref, tags, ociSourceRef(params))
	if err != nil {
		return err
	}
	clicore.WriteResult(res, params, ioctx,
		fmt.Sprintf("Tagged %s@%s as [%s] on %s.", res.Repository, clicore.ShortDigest(res.Digest), strings.Join(res.Tags, ", "), baseURL))
	return nil
}

// ociRunRevert backs `putnami cloud packages revert <repo>:<tag>`: restore a tag to
// the target recorded before its last move.
func ociRunRevert(params map[string]any, rest []string, env map[string]string, ioctx clicore.IO) error {
	if len(rest) != 1 {
		return clicore.NewError(
			"cloud packages revert requires <repo>:<tag> (e.g. putnami cloud packages revert ns/app:stable)",
			clicore.ExitUsage)
	}
	ref, err := parseOCIRef(rest[0])
	if err != nil {
		return err
	}
	if ref.Digest != "" {
		return clicore.NewError("cloud packages revert takes <repo>:<tag> — a digest reference is immutable and cannot be reverted", clicore.ExitUsage)
	}
	if ref.Tag == "" {
		return clicore.NewError("cloud packages revert requires an explicit tag: <repo>:<tag>", clicore.ExitUsage)
	}

	baseURL, token, err := resolveOCICredentials(params, env, ioctx)
	if err != nil {
		return err
	}
	res, err := ociRevertTag(commandContext(ioctx), ioctx.Client, baseURL, token, ref, ociSourceRef(params))
	if err != nil {
		return err
	}
	clicore.WriteResult(res, params, ioctx,
		fmt.Sprintf("Reverted %s:%s from %s to %s on %s.",
			res.Repository, res.Tag, clicore.ShortDigest(res.Reverted), clicore.ShortDigest(res.Digest), baseURL))
	return nil
}

// ociRevertTag restores a tag to the target the registry recorded before its
// last move. The prior target lives in the registry's append-only move log, so a
// registry that does not advertise revert/v1 cannot do this — say so rather than
// pretend.
func ociRevertTag(ctx context.Context, client *http.Client, baseURL, token string, ref ociRef, sourceRef string) (OCIRevertResult, error) {
	if !ociServerAdvertises(ctx, client, baseURL, ociCapabilityRevertV1) {
		return OCIRevertResult{}, ociCapabilityRefusal(ociCapabilityRevertV1,
			"reverting a tag needs the registry's recorded channel-move history, which the standard distribution API does not expose",
			"retag the intended digest explicitly instead")
	}
	body := map[string]any{"repository": ref.Repo, "tag": ref.Tag}
	raw, err := postOCIFastPathJSON(ctx, client, baseURL, token, "revert", body, sourceRef)
	if err != nil {
		return OCIRevertResult{}, err
	}
	var decoded OCIRevertResult
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return OCIRevertResult{}, clicore.NewError("cloud packages revert: invalid response body: "+err.Error(), clicore.ExitAPI)
	}
	if decoded.Repository == "" {
		decoded.Repository = ref.Repo
	}
	if decoded.Tag == "" {
		decoded.Tag = ref.Tag
	}
	return decoded, nil
}

// ociCopyImage copies src to dst within one Putnami OCI registry through the
// copy/v1 server-side call. A registry that does not advertise copy/v1 is
// refused before anything is read or written: there is no standard-distribution-
// API fallback. Copying between two different registries is out of scope: both
// refs resolve against the single configured Putnami OCI endpoint.
func ociCopyImage(ctx context.Context, client *http.Client, baseURL, token string, src, dst ociRef, sourceRef string) (OCICopyResult, error) {
	if !ociServerAdvertises(ctx, client, baseURL, ociCapabilityCopyV1) {
		return OCICopyResult{}, ociCapabilityRefusal(ociCapabilityCopyV1,
			"copying an image needs the registry's server-side copy, which the standard distribution API does not offer "+
				"(it cannot copy a multi-arch index's child manifests)",
			"copy the image with an OCI client such as crane or skopeo instead")
	}
	digest := src.Digest
	if digest == "" {
		var err error
		digest, err = resolveOCIDigest(ctx, client, baseURL, token, src.Repo, src.reference())
		if err != nil {
			return OCICopyResult{}, err
		}
	}
	tags := []string{}
	if dst.Tag != "" {
		tags = append(tags, dst.Tag)
	}
	body := map[string]any{
		"source":      src.Repo,
		"digest":      digest,
		"destination": dst.Repo,
		"tags":        tags,
	}
	if err := postOCIFastPath(ctx, client, baseURL, token, "copy", body, sourceRef); err != nil {
		return OCICopyResult{}, err
	}
	return OCICopyResult{Source: src.Repo, Digest: digest, Destination: dst.Repo, Tags: tags, FastPath: true}, nil
}

// ociRetagImage assigns tags to the digest ref resolves to, all in one
// digest-addressed tag-digest/v1 call. A registry that does not advertise
// tag-digest/v1 is refused before anything is read or written.
func ociRetagImage(ctx context.Context, client *http.Client, baseURL, token string, ref ociRef, tags []string, sourceRef string) (OCIRetagResult, error) {
	if !ociServerAdvertises(ctx, client, baseURL, ociCapabilityTagDigestV1) {
		return OCIRetagResult{}, ociCapabilityRefusal(ociCapabilityTagDigestV1,
			"retagging needs the registry's server-side digest tagging, which the standard distribution API does not offer "+
				"(it can only re-push manifest bytes tag by tag)",
			"tag the image with an OCI client such as crane or skopeo instead")
	}
	digest := ref.Digest
	if digest == "" {
		var err error
		digest, err = resolveOCIDigest(ctx, client, baseURL, token, ref.Repo, ref.reference())
		if err != nil {
			return OCIRetagResult{}, err
		}
	}
	body := map[string]any{
		"repository": ref.Repo,
		"digest":     digest,
		"tags":       tags,
	}
	if err := postOCIFastPath(ctx, client, baseURL, token, "tag-digest", body, sourceRef); err != nil {
		return OCIRetagResult{}, err
	}
	return OCIRetagResult{Repository: ref.Repo, Digest: digest, Tags: tags, FastPath: true}, nil
}

// ociCapabilityRefusal is the error a verb returns when the registry does not
// advertise the capability it needs: it names the missing capability, why the
// standard distribution API cannot stand in, and what to do instead.
func ociCapabilityRefusal(capability, why, instead string) error {
	return clicore.NewError(
		"this registry does not advertise "+capability+": "+why+" — "+instead,
		clicore.ExitAPI)
}

// resolveOCICredentials returns the Putnami OCI registry base URL and bearer
// through the EXISTING registry token seam. A stored short-lived Distribution
// lease JWT — e.g. one written into Docker config by `cloud token --for oci
// --owner-workspace <id> --package <pkg> --materialize` — is used directly as
// the bearer; only an already-persisted legacy opaque pkt_* api key still goes
// through the compatibility api-key exchange (like the retired
// `cloud token --for oci`). Provider credentials (docker config for other
// registries, cloud provider auth) are never used. The endpoint defaults to
// defaultRegistryURL[RegistryOCI] (https://oci.putnami.dev) and honors
// PUTNAMI_REGISTRY_OCI_URL / --registry-oci-url via resolveRegistryEndpoints.
func resolveOCICredentials(params map[string]any, env map[string]string, ioctx clicore.IO) (baseURL, token string, err error) {
	resolved, err := resolveRegistryTokenForRegistry(params, env, RegistryOCI)
	if err != nil {
		return "", "", err
	}
	token = resolved.Token
	if !isDistributionLeaseBearer(token) {
		token, err = exchangeRegistryTokenJWT(params, env, ioctx, resolved.Endpoint, resolved.Token)
		if err != nil {
			return "", "", err
		}
	}
	baseURL = resolved.Endpoint.URL
	if baseURL == "" {
		baseURL = defaultRegistryURL[RegistryOCI]
	}
	return baseURL, token, nil
}

// ociServerAdvertises probes the unauthenticated capabilities route through
// oci-server's generated client. Any failure — a transport error, a refusal, an
// older registry without the route, an answer outside the provider contract —
// means the capability is not advertised, and the caller refuses the verb. The probe stays credential-free: the binding declares no credential, so
// this request cannot carry the registry bearer the fast-path calls it gates
// use.
func ociServerAdvertises(ctx context.Context, httpClient *http.Client, baseURL, capability string) bool {
	probe, err := ociCapabilitiesClient(httpClient, baseURL)
	if err != nil {
		return false
	}
	answer, err := probe.ListV2PutnamiCapabilities(ctx, ociserverclient.ListV2PutnamiCapabilitiesInput{})
	if err != nil || answer == nil {
		return false
	}
	return slices.Contains(clicore.Deref(answer.Apis), capability)
}

// postOCIFastPath posts a JSON body to /v2/_putnami/<api>. Unlike the probe,
// a fast-path rejection is surfaced as an error: the registry advertised the
// capability, so a 4xx here is a real validation/authorization verdict.
func postOCIFastPath(ctx context.Context, client *http.Client, baseURL, token, api string, body map[string]any, sourceRef string) error {
	_, err := postOCIFastPathJSON(ctx, client, baseURL, token, api, body, sourceRef)
	return err
}

// postOCIFastPathJSON is postOCIFastPath returning the response body, for the
// verbs whose result the registry computes (revert resolves the restored digest
// server-side from its move history).
func postOCIFastPathJSON(ctx context.Context, client *http.Client, baseURL, token, api string, body map[string]any, sourceRef string) ([]byte, error) {
	data, err := json.Marshal(body)
	if err != nil {
		return nil, clicore.NewError("marshal "+api+" request: "+err.Error(), clicore.ExitAPI)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		strings.TrimRight(baseURL, "/")+"/v2/_putnami/"+api, bytes.NewReader(data))
	if err != nil {
		return nil, clicore.NewError("build "+api+" request: "+err.Error(), clicore.ExitAPI)
	}
	setBearer(req, token)
	req.Header.Set("Content-Type", "application/json")
	setSourceRef(req, sourceRef)
	resp, respBody, err := doJSON(client, req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		return nil, clicore.NewError(fmt.Sprintf("oci %s: %s: %s", api, resp.Status, string(respBody)), clicore.ExitAPI)
	}
	return respBody, nil
}

// setSourceRef attaches the caller-supplied provenance ref when one was given.
// An absent ref is not an error: the registry still records the move, just
// without an origin.
func setSourceRef(req *http.Request, sourceRef string) {
	if sourceRef != "" {
		req.Header.Set(ociSourceRefHeader, sourceRef)
	}
}

// resolveOCIDigest resolves a manifest reference (tag or digest) to its content
// digest.
func resolveOCIDigest(ctx context.Context, client *http.Client, baseURL, token, repo, reference string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		strings.TrimRight(baseURL, "/")+"/v2/"+repo+"/manifests/"+clicore.URLPathEscape(reference), nil)
	if err != nil {
		return "", clicore.NewError("build manifest request: "+err.Error(), clicore.ExitAPI)
	}
	setBearer(req, token)
	req.Header.Set("Accept", ociManifestAcceptHeader)
	resp, body, err := doJSON(client, req)
	if err != nil {
		return "", err
	}
	if resp.StatusCode >= 400 {
		return "", clicore.NewError(
			fmt.Sprintf("resolve manifest %s/%s: %s: %s", repo, reference, resp.Status, string(body)), clicore.ExitAPI)
	}
	if digest := resp.Header.Get("Docker-Content-Digest"); digest != "" {
		return digest, nil
	}
	sum := sha256.Sum256(body)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}

// parseOCIRef parses a registry-relative reference: "repo", "repo:tag", or
// "repo@sha256:<64 hex>" where repo is "ns/name" or "name".
func parseOCIRef(raw string) (ociRef, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ociRef{}, clicore.NewError("empty image reference", clicore.ExitUsage)
	}
	if repo, digest, ok := strings.Cut(raw, "@"); ok {
		if repo == "" || !isOCISHA256Digest(digest) {
			return ociRef{}, clicore.NewError("invalid image reference "+raw+" (want repo@sha256:<64 hex>)", clicore.ExitUsage)
		}
		return ociRef{Repo: repo, Digest: digest}, nil
	}
	if repo, tag, ok := strings.Cut(raw, ":"); ok {
		if repo == "" || tag == "" {
			return ociRef{}, clicore.NewError("invalid image reference "+raw+" (want repo:tag)", clicore.ExitUsage)
		}
		return ociRef{Repo: repo, Tag: tag}, nil
	}
	return ociRef{Repo: raw}, nil
}

func isOCISHA256Digest(d string) bool {
	rest, ok := strings.CutPrefix(d, "sha256:")
	if !ok || len(rest) != 64 {
		return false
	}
	for _, c := range rest {
		isHex := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
		if !isHex {
			return false
		}
	}
	return true
}

// commandPositionals collects the non-flag arguments, skipping the parent
// CLI's --putnamiContext token and the values consumed by string flags (the
// same walk clicore.FirstPositional performs, kept local because the oci and
// distribution verbs take multiple positionals).
func commandPositionals(args []string) []string {
	out := []string{}
	skipNext := false
	for i, raw := range args {
		if skipNext {
			skipNext = false
			continue
		}
		if raw == "--putnamiContext" {
			skipNext = true
			continue
		}
		if strings.HasPrefix(raw, "--") {
			name := strings.TrimPrefix(raw, "--")
			if strings.Contains(name, "=") || strings.HasPrefix(name, "no-") || clicore.IsBooleanFlag(name) {
				continue
			}
			if i+1 < len(args) && !strings.HasPrefix(args[i+1], "--") {
				skipNext = true
			}
			continue
		}
		out = append(out, raw)
	}
	return out
}
