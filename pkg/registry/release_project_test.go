package registry_test

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/pulumi/pulumi-aws/sdk/v7/go/aws"
	"github.com/pulumi/pulumi/sdk/v3/go/common/resource"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/truvity/artifacts/pkg/ecrcache"
	"github.com/truvity/artifacts/pkg/registry"
)

// registration is what the program tells Pulumi about one resource.
type registration struct {
	parent, provider string
	dependencies     []string
	aliases          int
	inputs           string
}

type registrations struct {
	mu  sync.Mutex
	got map[string]registration
}

func (r *registrations) NewResource(a pulumi.MockResourceArgs) (string, resource.PropertyMap, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	inputs, err := json.Marshal(a.Inputs.Mappable())
	if err != nil {
		return "", nil, err
	}

	deps := slices.Clone(a.RegisterRPC.GetDependencies())
	sort.Strings(deps)

	r.got[a.TypeToken+" "+a.Name] = registration{
		parent:       a.RegisterRPC.GetParent(),
		provider:     a.RegisterRPC.GetProvider(),
		dependencies: deps,
		aliases:      len(a.RegisterRPC.GetAliases()),
		inputs:       string(inputs),
	}

	return a.Name + "-id", a.Inputs.Copy(), nil
}

func (r *registrations) Call(a pulumi.MockCallArgs) (resource.PropertyMap, error) { return a.Args, nil }

const (
	account  = "111122223333"
	oidcARN  = "arn:aws:iam::111122223333:oidc-provider/token.actions.githubusercontent.com"
	boundary = "arn:aws:iam::111122223333:policy/boundary"
)

func deploy(t *testing.T, program func(c *pulumi.Context, provider *aws.Provider) error) map[string]registration {
	t.Helper()

	rec := &registrations{got: map[string]registration{}}

	require.NoError(t, pulumi.RunErr(func(c *pulumi.Context) error {
		provider, err := aws.NewProvider(c, "aws", &aws.ProviderArgs{})
		if err != nil {
			return err
		}

		return program(c, provider)
	}, pulumi.WithMocks("test", "test", rec)))

	delete(rec.got, "pulumi:providers:aws aws")

	return rec.got
}

// A release role with both grants, as a caller composes them. The names,
// inputs, parent, provider and dependencies are state identity or access, so
// they are held byte for byte: they are what a program that declared these
// resources by hand before these functions existed registers.
func TestProjectReleaseRoleWithGrants(t *testing.T) {
	got := deploy(t, func(c *pulumi.Context, provider *aws.Provider) error {
		role, err := registry.DeployProjectReleaseRole(c, slog.New(slog.DiscardHandler), provider,
			pulumi.String(oidcARN).ToStringOutput(), registry.ProjectReleaseRoleConfig{
				Role: "app",
				Source: registry.ReleaseOverride{
					SourceRepo: "acme/app", TagPattern: "v*", SubjectPrefix: "repo:acme@1/app@2",
				},
				ExtraTagPatterns:       []string{"sdk-v*"},
				RepositoryARNs:         []string{registry.ProjectRepositoriesARN("eu-central-1", account, "acme/app")},
				AccountID:              account,
				HumanSSOPermissionSet:  "admin",
				PermissionsBoundaryARN: boundary,
			})
		if err != nil {
			return err
		}

		after := pulumi.DependsOn([]pulumi.Resource{role})

		bucket, err := registry.VendorBucketName("acme", account, "eu-central-1")
		if err != nil {
			return err
		}

		if err := registry.DeployArchivePutGrant(c, provider, registry.ArchivePutGrant{
			Role: "release-app", Bucket: bucket, Project: "acme/app", Components: []string{"fn", "worker"},
		}, after); err != nil {
			return err
		}

		return ecrcache.DeployPullThroughGrant(c, provider, ecrcache.PullThroughGrant{
			Role: "release-app", Region: "eu-central-1", AccountID: account, Prefix: "docker-hub",
		}, after)
	})

	const (
		stack        = "urn:pulumi:test::test::pulumi:pulumi:Stack::test-test"
		providerRef  = "urn:pulumi:test::test::pulumi:providers:aws::aws::aws-id"
		roleURN      = "urn:pulumi:test::test::aws:iam/role:Role::release-role-app"
		role         = "aws:iam/role:Role release-role-app"
		publish      = "aws:iam/rolePolicy:RolePolicy release-policy-app"
		archives     = "aws:iam/rolePolicy:RolePolicy release-app-lambda-archives-put"
		pullThrough  = "aws:iam/rolePolicy:RolePolicy release-app-pull-through-docker-hub"
		trustSubject = `["repo:acme@1/app@2:ref:refs/tags/v*","repo:acme@1/app@2:ref:refs/tags/sdk-v*"]`
	)

	inputs := map[string]map[string]string{
		role: {
			"name":                "release-app",
			"description":         "Publish identity for app artifacts (GitHub Actions OIDC + SSO admins)",
			"permissionsBoundary": boundary,
			"assumeRolePolicy": `{"Statement":[{"Action":"sts:AssumeRoleWithWebIdentity","Condition":{"StringEquals":` +
				`{"token.actions.githubusercontent.com:aud":"sts.amazonaws.com"},"StringLike":{"token.actions.githubusercontent.com:sub":` +
				trustSubject + `}},"Effect":"Allow","Principal":{"Federated":"` + oidcARN + `"},"Sid":"GitHubActionsOIDC"},` +
				`{"Action":"sts:AssumeRole","Condition":{"StringLike":{"aws:PrincipalArn":` +
				`["arn:aws:iam::111122223333:role/aws-reserved/sso.amazonaws.com/*/AWSReservedSSO_admin_*"]}},"Effect":"Allow",` +
				`"Principal":{"AWS":"arn:aws:iam::111122223333:root"},"Sid":"HumanBreakGlassPublish"}],"Version":"2012-10-17"}`,
		},
		publish: {
			"name": "ecr-publish",
			"role": "release-app",
			"policy": `{"Statement":[{"Action":"ecr:GetAuthorizationToken","Effect":"Allow","Resource":"*","Sid":"EcrLogin"},` +
				`{"Action":["ecr:BatchCheckLayerAvailability","ecr:PutImage","ecr:InitiateLayerUpload","ecr:UploadLayerPart",` +
				`"ecr:CompleteLayerUpload","ecr:GetDownloadUrlForLayer","ecr:BatchGetImage","ecr:DescribeRepositories",` +
				`"ecr:ListImages","ecr:DescribeImages"],"Effect":"Allow",` +
				`"Resource":["arn:aws:ecr:eu-central-1:111122223333:repository/acme/app/*"],"Sid":"EcrPushScopedToProject"}],` +
				`"Version":"2012-10-17"}`,
		},
		archives: {
			"name": "lambda-archives-put",
			"role": "release-app",
			"policy": `{"Statement":[{"Action":["s3:PutObject","s3:AbortMultipartUpload","s3:GetObject"],"Effect":"Allow",` +
				`"Resource":["arn:aws:s3:::acme-artifacts-111122223333-euc1/acme/app/fn/*",` +
				`"arn:aws:s3:::acme-artifacts-111122223333-euc1/acme/app/worker/*"],"Sid":"PutLambdaArchives"},` +
				`{"Action":["s3:ListBucket"],"Condition":{"StringLike":{"s3:prefix":["acme/app/fn/*","acme/app/worker/*"]}},` +
				`"Effect":"Allow","Resource":"arn:aws:s3:::acme-artifacts-111122223333-euc1","Sid":"ListLambdaArchives"}],` +
				`"Version":"2012-10-17"}`,
		},
		pullThrough: {
			"name": "pull-through-docker-hub",
			"role": "release-app",
			"policy": `{"Statement":[{"Action":["ecr:BatchImportUpstreamImage","ecr:CreateRepository","ecr:BatchGetImage",` +
				`"ecr:GetDownloadUrlForLayer","ecr:BatchCheckLayerAvailability"],"Effect":"Allow",` +
				`"Resource":"arn:aws:ecr:eu-central-1:111122223333:repository/docker-hub/*","Sid":"PullThroughCache"}],` +
				`"Version":"2012-10-17"}`,
		},
	}

	require.Len(t, got, len(inputs))

	for name, want := range inputs {
		r, ok := got[name]
		require.True(t, ok, "%s is not registered", name)

		raw, err := json.Marshal(want)
		require.NoError(t, err)
		assert.Equal(t, string(raw), r.inputs, name)

		assert.Equal(t, stack, r.parent, "%s: directly under the stack", name)
		assert.Equal(t, providerRef, r.provider, name)
		assert.Zero(t, r.aliases, name)

		if name == role {
			assert.Empty(t, r.dependencies, name)
		} else {
			assert.Equal(t, []string{roleURN}, r.dependencies, name)
		}
	}
}

// A grant on a role by name adds no dependency of its own: the caller states
// one when it makes the role.
func TestGrantWithoutOptionsHasNoDependency(t *testing.T) {
	got := deploy(t, func(c *pulumi.Context, provider *aws.Provider) error {
		return ecrcache.DeployPullThroughGrant(c, provider, ecrcache.PullThroughGrant{
			Role: "release-shop", Region: "eu-central-1", AccountID: account, Prefix: "docker-hub",
		})
	})

	require.Len(t, got, 1)
	assert.Empty(t, got["aws:iam/rolePolicy:RolePolicy release-shop-pull-through-docker-hub"].dependencies)
}

// The override's workflow_refs narrow this role as they narrow the others.
func TestProjectReleaseRoleKeepsWorkflowRefs(t *testing.T) {
	const ref = "acme/app/.github/workflows/release.yaml@refs/tags/v*"

	got := deploy(t, func(c *pulumi.Context, provider *aws.Provider) error {
		_, err := registry.DeployProjectReleaseRole(c, slog.New(slog.DiscardHandler), provider,
			pulumi.String(oidcARN).ToStringOutput(), registry.ProjectReleaseRoleConfig{
				Role:           "app",
				Source:         registry.ReleaseOverride{TagPattern: "v*", SubjectPrefix: "repo:acme/app", WorkflowRefs: []string{ref}},
				RepositoryARNs: []string{registry.ProjectRepositoriesARN("eu-central-1", account, "app")},
				AccountID:      account,
			})

		return err
	})

	trust := got["aws:iam/role:Role release-role-app"].inputs
	assert.Contains(t, trust, "job_workflow_ref")
	assert.Contains(t, trust, ref)
	assert.NotContains(t, trust, "HumanBreakGlassPublish", "no permission set, no human trust")
}

// Nothing is declared from an incomplete statement of who may publish.
func TestProjectReleaseRoleRefuses(t *testing.T) {
	good := registry.ProjectReleaseRoleConfig{
		Role:           "app",
		Source:         registry.ReleaseOverride{TagPattern: "v*", SubjectPrefix: "repo:acme/app"},
		RepositoryARNs: []string{registry.ProjectRepositoriesARN("eu-central-1", account, "app")},
		AccountID:      account,
	}

	for name, mutate := range map[string]func(*registry.ProjectReleaseRoleConfig){
		"no role":           func(c *registry.ProjectReleaseRoleConfig) { c.Role = "" },
		"no account":        func(c *registry.ProjectReleaseRoleConfig) { c.AccountID = "" },
		"no subject prefix": func(c *registry.ProjectReleaseRoleConfig) { c.Source.SubjectPrefix = "" },
		"no tag pattern":    func(c *registry.ProjectReleaseRoleConfig) { c.Source.TagPattern = "" },
		"no repository":     func(c *registry.ProjectReleaseRoleConfig) { c.RepositoryARNs = nil },
		"bare wildcard":     func(c *registry.ProjectReleaseRoleConfig) { c.ExtraTagPatterns = []string{"*"} },
	} {
		t.Run(name, func(t *testing.T) {
			cfg := good
			mutate(&cfg)

			rec := &registrations{got: map[string]registration{}}

			err := pulumi.RunErr(func(c *pulumi.Context) error {
				provider, err := aws.NewProvider(c, "aws", &aws.ProviderArgs{})
				if err != nil {
					return err
				}

				_, err = registry.DeployProjectReleaseRole(c, slog.New(slog.DiscardHandler), provider,
					pulumi.String(oidcARN).ToStringOutput(), cfg)

				return err
			}, pulumi.WithMocks("test", "test", rec))

			require.Error(t, err)

			for r := range rec.got {
				assert.False(t, strings.HasPrefix(r, "aws:iam/"), "declared %s", r)
			}
		})
	}
}

func TestCheckReleaseExtraTagPatterns(t *testing.T) {
	assert.NoError(t, registry.CheckReleaseExtraTagPatterns("v*", nil))
	assert.NoError(t, registry.CheckReleaseExtraTagPatterns("v*", []string{"sdk-v*", "cli/v?"}))

	for _, bad := range []string{"", "*", "?v", "refs/tags/sdk-v*", "sdk v*", "sdk:v*", "sdk-v1", "v*"} {
		assert.Error(t, registry.CheckReleaseExtraTagPatterns("v*", []string{bad}), fmt.Sprintf("%q", bad))
	}
}

// The unvendored bucket takes the same grant: the bucket is the caller's.
func TestArchivePutGrant(t *testing.T) {
	got := deploy(t, func(c *pulumi.Context, provider *aws.Provider) error {
		if err := registry.DeployArchivePutGrant(c, provider, registry.ArchivePutGrant{Role: "release-none"}); err != nil {
			return err
		}

		return registry.DeployArchivePutGrant(c, provider, registry.ArchivePutGrant{
			Role: "release-shop", Bucket: registry.ArtifactsBucketName(account, "eu-central-1"),
			Project: "shop", Components: []string{"fn"},
		})
	})

	require.Len(t, got, 1, "no components, no grant")

	policy := got["aws:iam/rolePolicy:RolePolicy release-shop-lambda-archives-put"].inputs
	assert.Contains(t, policy, "arn:aws:s3:::artifacts-111122223333-eu-central-1/shop/fn/*")
	assert.NotContains(t, policy, "s3:DeleteObject")

	for name, args := range map[string][3]any{
		"no bucket":       {"", "shop", []string{"fn"}},
		"no project":      {"bucket", "", []string{"fn"}},
		"no component":    {"bucket", "shop", []string(nil)},
		"empty component": {"bucket", "shop", []string{""}},
	} {
		_, err := registry.ArchivePutPolicy(args[0].(string), args[1].(string), args[2].([]string))
		assert.Error(t, err, name)
	}
}
