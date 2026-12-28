# Changelog

Entries are written for someone deciding whether to bump: what changed for
them, and for anything breaking, what to do.

## Unreleased

`pkg/registry`: **a vendor bucket (`DeployS3Config.Vendor`) can be in any AWS region.** The short region code was known for `eu-central-1`, `eu-west-1` and `eu-north-1` only; it is now derived from the region name (`ShortRegion`, new: geo, `g` for `-gov`, direction `c n s e w ne nw se sw`, number, so `us-east-1` is `use1` and `ap-southeast-2` is `apse2`), and those three names are unchanged. A region the rule does not cover (for example `us-iso-east-1`) takes `DeployS3Config.ShortRegion` (new, optional; `VendorBucketNameWithShortRegion` for the name alone). A name over S3's 63 characters is now refused before anything is declared. Policy documents still write ARNs of the `aws` partition only. **Upgrade:** none: every bucket name that could be produced before is the same.

## v0.10.1

New helpers for a program that states its publish identities itself (docs/decisions/0002-release-role-helpers.md): `registry.DeployProjectReleaseRole` (a `release-<role>` role from a release override, with optional extra tag families; `ReleaseTagSubjects`, `CheckReleaseExtraTagPatterns` and `ProjectRepositoriesARN` beside it), `registry.DeployArchivePutGrant` and `ArchivePutPolicy` (publish Lambda archives, no delete), `ecrcache.DeployPullThroughGrant` (pull through one cache rule), and `pkg/githubsubject` (new), which looks up GitHub's numeric ids and states the immutable-form `subject_prefix`. The module now requires `github.com/pulumi/pulumi-github/sdk/v6` v6.15.0; only `pkg/githubsubject` imports it. **Upgrade:** none: nothing existing changes.

## v0.10.0

`pkg/registry`: **`DeployS3Config.Vendor` (new, optional) names the Lambda-archive bucket by its vendor**: `<vendor>-artifacts-<account-id>-<short region>`, for example `trustform-artifacts-<account-id>-euc1` (`VendorBucketName`, new; `eu-central-1` is `euc1`, `eu-west-1` `euw1`, `eu-north-1` `eun1`; any other region is refused, not guessed; a vendor must be a lower-case name segment). Until now the bucket was always `artifacts-<account-id>-<region>`, one per account, so a second owner's bucket in a shared account (TrustForm's preview bucket in the shared devel account, beside kernel's) would have collided, and the name did not follow NAME-2 (vendor first) and NAME-8 (short region) of arch's naming rules. The bucket's kind-by-kind behaviour is unchanged (preview lifecycle, stable Object Lock, access by readers). **Upgrade:** none: `Vendor` empty keeps the existing name, so a bucket already deployed does not move.

## v0.9.0

`pkg/registry`: a release role's GitHub-OIDC trust can now also require the `job_workflow_ref` claim. `ReleaseRoleConfig.WorkflowRefPatterns` (new, optional) adds `token.actions.githubusercontent.com:job_workflow_ref` to the CI statement's `StringLike`, and the registry config takes it per project as `release.overrides.<project>.workflow_refs: [..]` (literal patterns, carried on `ReleaseTarget.WorkflowRefs`). Empty or absent adds no condition: the trust policy is byte for byte the one built from `sub` alone, so nothing existing changes and no project sets it yet. For a job in a reusable workflow the claim names the called workflow, not the caller's file, and a value that matches no real token locks the project's releases out; verify one with a real assume from the project's own release workflow in a non-production account before setting it. Entries that are empty or contain whitespace, and a `WorkflowRefPatterns` on a role with no `SubjectPatterns`, are refused. The CodeArtifact reader role is not conditioned by it.

## v0.8.0

`pkg/registry`, stable buckets: **`DeployS3` with the stable kind now turns on S3 Object Lock** (GOVERNANCE, default retention 100 years) as a resource of its own, `<bucket>-object-lock`, ordered after versioning. The bucket resource is unchanged, so a preview of an existing stable bucket shows one create and no replace. (Setting `objectLockEnabled` on the bucket forces a replace, so this change never does that.) The bucket policy gains `DenyGovernanceBypassOutsideBreakGlass`, which denies `s3:BypassGovernanceRetention` to every principal outside the new `DeployS3Config.BreakGlassPrincipalARNs`; with the list empty, nobody may bypass the lock. `DeployS3Config.BreakGlassPermissionSet` names an Identity Center permission set instead, and the library adds the pattern of its role in the bucket's account. Before you bump: Object Lock cannot be turned off once it is on, and every object written afterwards is retained for 100 years. Preview buckets are unchanged.

`pkg/registry`, preview ECR: `ECRLifecyclePolicy` gains `MaxAgeDays` and `PinTagPrefix`, and `PinnedPreviewECRLifecycle()` expires images 14 days after push unless they carry a `pin-` tag. That tag comes from a pinner, whose contract is in the field's doc. It is opt-in through the new `DeployECRConfig.Lifecycle`, which a stable repository refuses. The default stays "keep the last 750", so nothing changes until a deployment opts in, which it should do only once its pinner runs.

- `go.opentelemetry.io/otel` and its SDK, exporters and log modules move to v1.47.0 (indirect), which fixes GO-2026-6974. No API change.

## v0.7.1

- `github.com/klauspost/compress` v1.20.3, which fixes GO-2026-6865 (a panic decoding two-block frames).

## v0.7.0

**Breaking (`pkg/ecrcache`): `Options.LegacyTopLevel` is removed.** It set truvity/k8s pullthroughcache's `LegacyTopLevel`, an alias from the URN each rule, secret and version had directly under the stack before it was wrapped in the component. A stack applied with the component holds the component URNs, so the alias resolves to nothing. Apply every stack that sets it with your current version, then drop the field: a preview shows no create or delete.

## v0.6.0

`pkg/registry`: `CodeArtifactReadStatements` and `ECRPreviewStatements` (new) are the IAM statements of the CodeArtifact read surface and of the preview-ECR surface (registry auth, pull through the caches, snapshot push); the account, region and push prefixes are parameters. `CheckReleaseSubjects` and `SubjectFetcher` (new) check every release role's OIDC subject against the `sub_claim_prefix` GitHub signs, asking once per repository, with the fetch left to the caller. `pkg/ecrcache`: `PullThroughPolicy` (new) is the consumer policy document for a pull-through prefix, next to the rules. Additive, nothing existing changes.

## v0.5.0

Security: `github.com/go-git/go-git/v6` v6.0.0-alpha.5 (indirect, through the Pulumi SDK; `go-billy/v6` follows to v6.0.0-alpha.2), which closes GHSA-hc8v-wwc9-vgxm (worktree operations may follow symlinks, high) and GHSA-qgq7-7hm3-q39j (malicious reference names may write outside the reference storage, moderate).

Security: the Go toolchain is now go1.27.2 and `golang.org/x/net` v0.60.0, which close govulncheck findings GO-2026-6610, -6611, -6612, -6613 and -6617 (`net/http` and HTTP/2 in the standard library and in x/net). No API change.

`pkg/registryspec` (new): the repository naming rules (`ChartRepositoryPrefix`, `ChartRepository`, `ProjectComponents`) in a package that imports the standard library only, so a config layer that only names a project's repositories no longer links Pulumi, `pulumi-aws` and the AWS SDK. `pkg/registry` re-exports all three unchanged; a test fails if `pkg/registryspec` ever gains a non-standard-library import. Additive, nothing existing changes.

## v0.4.0

`pkg/codeartifact` (new): `Deploy` declares a CodeArtifact domain and its repositories (upstreams in lookup order, at most one external connection each, the caller's KMS key or the AWS-managed one, optional tags). `Config.Adopt` imports a domain and repositories that already exist by their ARNs, so the first deploy imports them and changes nothing. The domain and repositories are protected unless `Config.Protect` points at false. Resource names: `codeartifact-<domain>` and `codeartifact-<domain>-<repository>`. Nothing existing changes.

## v0.3.0

`pkg/registry`: `DeployRelease` splits into `DeployReleaseShared` (the GitHub
OIDC provider, the warm BuildKit cache, the CodeArtifact reader roles; returns
the provider's ARN) and `DeployReleaseRoles` (the release role of the named
projects, or of all), so a deployment can keep each project's release role in a
stack of the project's own. `GitHubOIDCProviderARN` names the provider when it
lives in another stack. `DeployRelease` is unchanged: the same resources with
the same names. Not breaking.

## v0.2.0

`pkg/registry`: `ChartRepository` and `ProjectComponents` (new) name the repositories of a project: its Helm charts under `charts/` first, then its images. A deployment no longer restates the `charts/<chart>` rule. No existing name changes.

## v0.1.0

First release. Moved from a company deployment repository with no change to a
single Pulumi resource name or property: the deployment's URN and property
goldens are byte-identical before and after.

- `pkg/registry`: ECR repositories per project and tier (`DeployECR`),
  lifecycle (`ECRLifecyclePolicy`; preview keeps the last 750 images, stable is
  append-only), repository policies with cross-account readers, the Lambda
  archive bucket (`DeployS3`), the GitHub OIDC provider and one release role per
  project (`DeployRelease`), the subject derivation and its drift check
  (`ReleaseTargets`, `CompareSubjects`), the warm BuildKit cache repository and
  the read-only CodeArtifact reader roles (`DeployCodeArtifactReaderRoles`).
  The read-policy and permissions-boundary ARNs are inputs.
- `pkg/ecrcache`: the standard pull-through cache rules (Docker Hub, GHCR,
  Quay, registry.k8s.io) over `truvity/k8s`'s `pullthroughcache`, with the
  credential source injected.
- `docs/kinds.md`: which artifact kind goes where, public or private, who may
  write, naming and versioning rules. `docs/contract.md`: the resource-name
  contract.
