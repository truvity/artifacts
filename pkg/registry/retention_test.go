package registry

import (
	"encoding/json"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/pulumi/pulumi-aws/sdk/v7/go/aws"
	"github.com/pulumi/pulumi/sdk/v3/go/common/resource"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// inputRecorder keeps every resource's inputs by type token.
type inputRecorder struct {
	mu     sync.Mutex
	inputs map[string][]resource.PropertyMap
}

func (r *inputRecorder) NewResource(args pulumi.MockResourceArgs) (string, resource.PropertyMap, error) {
	r.mu.Lock()
	if r.inputs == nil {
		r.inputs = map[string][]resource.PropertyMap{}
	}
	r.inputs[args.TypeToken] = append(r.inputs[args.TypeToken], args.Inputs.Copy())
	r.mu.Unlock()

	state := args.Inputs.Copy()
	state["arn"] = resource.NewProperty("arn:mock:" + args.Name)

	return args.Name + "-id", state, nil
}

func (r *inputRecorder) Call(args pulumi.MockCallArgs) (resource.PropertyMap, error) {
	return args.Args, nil
}

func deployS3For(t *testing.T, kind RepositoryKind, breakGlass []string) map[string][]resource.PropertyMap {
	t.Helper()

	return deployS3With(t, DeployS3Config{Kind: kind, BreakGlassPrincipalARNs: breakGlass})
}

func deployS3With(t *testing.T, cfg DeployS3Config) map[string][]resource.PropertyMap {
	t.Helper()

	rec := &inputRecorder{}
	logger := slog.New(slog.DiscardHandler)

	require.NoError(t, pulumi.RunErr(func(c *pulumi.Context) error {
		provider, err := aws.NewProvider(c, "aws", &aws.ProviderArgs{})
		if err != nil {
			return err
		}

		if cfg.Region == "" {
			cfg.Region = "eu-central-1"
		}
		cfg.AWSProvider = provider
		cfg.AccountID = "111122223333"

		return DeployS3(c, logger, cfg)
	}, pulumi.WithMocks("test", "test", rec)))

	return rec.inputs
}

const (
	tokenBucket     = "aws:s3/bucket:Bucket"
	tokenObjectLock = "aws:s3/bucketObjectLockConfigurationV2:BucketObjectLockConfigurationV2"
	tokenPolicy     = "aws:s3/bucketPolicy:BucketPolicy"
	tokenLifecycle  = "aws:s3/bucketLifecycleConfigurationV2:BucketLifecycleConfigurationV2"
)

// The lock must never be set on the bucket resource: there objectLockEnabled
// forces a replace, and a replace of a release bucket deletes every release.
func TestStableBucketIsLockedBesideTheBucketNeverThroughIt(t *testing.T) {
	inputs := deployS3For(t, RepositoryKindStable, nil)

	require.Len(t, inputs[tokenBucket], 1)
	_, onBucket := inputs[tokenBucket][0]["objectLockEnabled"]
	assert.False(t, onBucket, "objectLockEnabled on s3.Bucket forces a replace of an existing bucket")

	require.Len(t, inputs[tokenObjectLock], 1, "stable gets one Object Lock configuration")
	lock := inputs[tokenObjectLock][0]
	assert.Equal(t, "Enabled", lock["objectLockEnabled"].StringValue())

	retention := lock["rule"].ObjectValue()["defaultRetention"].ObjectValue()
	assert.Equal(t, "GOVERNANCE", retention["mode"].StringValue())
	assert.InDelta(t, 100, retention["years"].NumberValue(), 0)
}

func TestPreviewBucketIsNotLocked(t *testing.T) {
	inputs := deployS3For(t, RepositoryKindPreview, nil)

	assert.Empty(t, inputs[tokenObjectLock])
	assert.NotContains(t, bucketPolicy(t, inputs), "DenyGovernanceBypassOutsideBreakGlass")
}

// A lock that any s3:* role can bypass is advisory: the bypass is denied to
// everyone outside the break-glass list.
func TestStableBucketDeniesGovernanceBypassOutsideBreakGlass(t *testing.T) {
	breakGlass := []string{"arn:aws:iam::111122223333:role/break-glass"}
	statement := statementBySid(t, bucketPolicy(t, deployS3For(t, RepositoryKindStable, breakGlass)),
		"DenyGovernanceBypassOutsideBreakGlass")

	assert.Equal(t, "Deny", statement["Effect"])
	assert.Equal(t, []any{"s3:BypassGovernanceRetention"}, statement["Action"])
	assert.Contains(t, statement["Condition"].(map[string]any)["ArnNotLike"], "aws:PrincipalArn")
}

func TestStableBucketWithoutBreakGlassDeniesTheBypassToEveryone(t *testing.T) {
	statement := statementBySid(t, bucketPolicy(t, deployS3For(t, RepositoryKindStable, nil)),
		"DenyGovernanceBypassOutsideBreakGlass")

	assert.Equal(t, "Deny", statement["Effect"])
	assert.Nil(t, statement["Condition"], "no break-glass path: no exception")
}

// An expiry rule on a locked bucket fails quietly; stable carries none.
func TestStableBucketLifecycleHasNoExpiry(t *testing.T) {
	inputs := deployS3For(t, RepositoryKindStable, nil)

	for _, lifecycle := range inputs[tokenLifecycle] {
		for _, rule := range lifecycle["rules"].ArrayValue() {
			r := rule.ObjectValue()
			_, current := r["expiration"]
			_, noncurrent := r["noncurrentVersionExpiration"]
			assert.False(t, current || noncurrent, "stable rule %v expires objects", r["id"])
		}
	}
}

func bucketPolicy(t *testing.T, inputs map[string][]resource.PropertyMap) string {
	t.Helper()
	require.Len(t, inputs[tokenPolicy], 1)

	return inputs[tokenPolicy][0]["policy"].StringValue()
}

func statementBySid(t *testing.T, policy, sid string) map[string]any {
	t.Helper()

	var doc struct {
		Statement []map[string]any
	}
	require.NoError(t, json.Unmarshal([]byte(policy), &doc))

	for _, s := range doc.Statement {
		if s["Sid"] == sid {
			return s
		}
	}

	t.Fatalf("no statement %q in %s", sid, policy)

	return nil
}

func TestPinnedPreviewLifecycleProtectsPinsBeforeTheAgeRule(t *testing.T) {
	policy := PinnedPreviewECRLifecycle()
	require.NoError(t, policy.Validate())

	rules := policy.rules()
	require.Len(t, rules, 2)

	assert.Equal(t, 1, rules[0].Priority, "the pin rule must outrank the age rule")
	assert.Equal(t, "tagged", rules[0].Selection.TagStatus)
	assert.Equal(t, []string{"pin-"}, rules[0].Selection.TagPrefixLists)

	assert.Equal(t, 2, rules[1].Priority)
	assert.Equal(t, "any", rules[1].Selection.TagStatus)
	assert.Equal(t, "sinceImagePushed", rules[1].Selection.CountType)
	assert.Equal(t, 14, rules[1].Selection.CountNumber)
}

func TestLifecycleRefusesBothFormsAndAnUnpinnedAgeRule(t *testing.T) {
	require.Error(t, ECRLifecyclePolicy{KeepLast: 750, MaxAgeDays: 14, PinTagPrefix: "pin-"}.Validate())
	require.Error(t, ECRLifecyclePolicy{MaxAgeDays: 14}.Validate())
	require.NoError(t, DefaultPreviewECRLifecycle().Validate())
}

// The default stays the count rule until a deployment opts in.
func TestPreviewDefaultIsStillTheCountRule(t *testing.T) {
	rules := DefaultPreviewECRLifecycle().rules()
	require.Len(t, rules, 1)
	assert.Equal(t, "imageCountMoreThan", rules[0].Selection.CountType)
	assert.Equal(t, 750, rules[0].Selection.CountNumber)
}

func TestDeployECRRefusesALifecycleOnStable(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)
	pinned := PinnedPreviewECRLifecycle()

	err := pulumi.RunErr(func(c *pulumi.Context) error {
		provider, err := aws.NewProvider(c, "aws", &aws.ProviderArgs{})
		if err != nil {
			return err
		}

		return DeployECR(c, logger, DeployECRConfig{
			Project:     &ProjectConfig{Name: "shop", ECR: []string{"api"}},
			Region:      "eu-central-1",
			Kind:        RepositoryKindStable,
			AWSProvider: provider,
			AccountID:   "111122223333",
			Lifecycle:   &pinned,
		})
	}, pulumi.WithMocks("test", "test", &recorder{}))

	require.Error(t, err)
	assert.True(t, strings.Contains(err.Error(), "append-only"), err.Error())
}

// The break-glass permission set becomes the role pattern of its account, and
// it is the ONLY principal the deny exempts: a deployer's role (any other
// permission set, e.g. role-admin) stays refused the bypass. The deny names
// one action, so the policy cannot lock the deployer out of the bucket.
func TestBreakGlassPermissionSetIsTheOnlyExemption(t *testing.T) {
	statement := statementBySid(t, bucketPolicy(t, deployS3With(t, DeployS3Config{
		Kind:                    RepositoryKindStable,
		BreakGlassPermissionSet: "role-breakglass",
	})), "DenyGovernanceBypassOutsideBreakGlass")

	assert.Equal(t, []any{"s3:BypassGovernanceRetention"}, statement["Action"], "the deny must name only the bypass")

	exempt := statement["Condition"].(map[string]any)["ArnNotLike"].(map[string]any)["aws:PrincipalArn"]
	assert.Equal(t,
		[]any{"arn:aws:iam::111122223333:role/aws-reserved/sso.amazonaws.com/*/AWSReservedSSO_role-breakglass_*"},
		exempt)
	assert.NotContains(t, exempt, "role-admin")
}

func TestOnlyTheBypassIsDeniedOnALockedBucket(t *testing.T) {
	policy := bucketPolicy(t, deployS3For(t, RepositoryKindStable, nil))

	var doc struct {
		Statement []map[string]any
	}
	require.NoError(t, json.Unmarshal([]byte(policy), &doc))

	for _, s := range doc.Statement {
		if s["Effect"] != "Deny" || s["Sid"] == "DenyNonHTTPS" {
			continue
		}
		assert.Equal(t, []any{"s3:BypassGovernanceRetention"}, s["Action"], "statement %v", s["Sid"])
	}
}
