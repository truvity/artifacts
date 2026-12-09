package registry

import (
	"encoding/json"
	"log/slog"
	"testing"

	"github.com/pulumi/pulumi-aws/sdk/v7/go/aws"
	"github.com/pulumi/pulumi/sdk/v3/go/common/resource"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const tokenECRLifecycle = "aws:ecr/lifecyclePolicy:LifecyclePolicy"

// documentEcho answers the policy document data source with its own arguments
// as JSON, so each LifecyclePolicy's input shows the rules it was built from.
type documentEcho struct{ inputRecorder }

func (e *documentEcho) NewResource(args pulumi.MockResourceArgs) (string, resource.PropertyMap, error) {
	if args.TypeToken == tokenECRLifecycle {
		args.Inputs = args.Inputs.Copy()
		args.Inputs["logicalName"] = resource.NewProperty(args.Name)
	}

	return e.inputRecorder.NewResource(args)
}

func (e *documentEcho) Call(args pulumi.MockCallArgs) (resource.PropertyMap, error) {
	raw, err := json.Marshal(args.Args.Mappable())
	if err != nil {
		return nil, err
	}

	return resource.PropertyMap{"json": resource.NewProperty(string(raw))}, nil
}

// lifecyclePolicies deploys a project of two repositories and returns each
// lifecycle policy by resource name.
func lifecyclePolicies(t *testing.T, kind RepositoryKind, rules map[string]ECRLifecycleRules) (map[string]string, error) {
	t.Helper()

	rec := &documentEcho{}
	logger := slog.New(slog.DiscardHandler)

	err := pulumi.RunErr(func(c *pulumi.Context) error {
		provider, err := aws.NewProvider(c, "aws", &aws.ProviderArgs{})
		if err != nil {
			return err
		}

		return DeployECR(c, logger, DeployECRConfig{
			Project:         &ProjectConfig{Name: "shop", ECR: []string{"api", "web"}},
			Region:          "eu-central-1",
			Kind:            kind,
			AWSProvider:     provider,
			AccountID:       "111122223333",
			RepositoryRules: rules,
		})
	}, pulumi.WithMocks("test", "test", rec))

	if err != nil {
		assert.Empty(t, rec.inputs["aws:ecr/repository:Repository"], "a refused config must declare nothing")
	}

	out := map[string]string{}
	for _, in := range rec.inputs[tokenECRLifecycle] {
		out[in["logicalName"].StringValue()] = in["policy"].StringValue()
	}

	return out, err
}

// defaultDocument is what every preview repository declares without rules.
const defaultDocument = `{"rules":[{"action":{"type":"expire"},` +
	`"description":"Keep the last 750 images (any tag status)","priority":1,` +
	`"selection":{"countNumber":750,"countType":"imageCountMoreThan","tagStatus":"any"}}]}`

func exampleRules() ECRLifecycleRules {
	return ECRLifecycleRules{
		{
			Priority: 1, Description: "Branch builds", TagStatus: "tagged",
			TagPatterns: []string{"main-*"}, CountType: "imageCountMoreThan", CountNumber: 100,
		},
		{Priority: 2, TagStatus: "untagged", CountType: "sinceImagePushed", CountNumber: 14},
		{Priority: 3, TagStatus: "any", CountType: "imageCountMoreThan", CountNumber: 750},
	}
}

func TestNoRepositoryRulesDeclaresTheDefaultPolicy(t *testing.T) {
	for name, rules := range map[string]map[string]ECRLifecycleRules{
		"nil":   nil,
		"empty": {},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := lifecyclePolicies(t, RepositoryKindPreview, rules)
			require.NoError(t, err)

			assert.Equal(t, map[string]string{
				"shop/api/lifecycle/eu-central-1": defaultDocument,
				"shop/web/lifecycle/eu-central-1": defaultDocument,
			}, got)
		})
	}
}

func TestRepositoryRulesReplaceOnlyTheNamedRepository(t *testing.T) {
	got, err := lifecyclePolicies(t, RepositoryKindPreview, map[string]ECRLifecycleRules{"api": exampleRules()})
	require.NoError(t, err)

	require.Len(t, got, 2)
	assert.Equal(t, defaultDocument, got["shop/web/lifecycle/eu-central-1"])
	assert.JSONEq(t, `{"rules":[
		{"priority":1,"description":"Branch builds","action":{"type":"expire"},
		 "selection":{"tagStatus":"tagged","tagPatternLists":["main-*"],"countType":"imageCountMoreThan","countNumber":100}},
		{"priority":2,"action":{"type":"expire"},
		 "selection":{"tagStatus":"untagged","countType":"sinceImagePushed","countUnit":"days","countNumber":14}},
		{"priority":3,"action":{"type":"expire"},
		 "selection":{"tagStatus":"any","countType":"imageCountMoreThan","countNumber":750}}
	]}`, got["shop/api/lifecycle/eu-central-1"])
}

func TestRepositoryRulesAreRefused(t *testing.T) {
	for name, tc := range map[string]struct {
		kind  RepositoryKind
		rules map[string]ECRLifecycleRules
		want  string
	}{
		"stable":            {RepositoryKindStable, map[string]ECRLifecycleRules{"api": exampleRules()}, "append-only"},
		"unknown component": {RepositoryKindPreview, map[string]ECRLifecycleRules{"apl": exampleRules()}, "not one of"},
		"no rules":          {RepositoryKindPreview, map[string]ECRLifecycleRules{"api": nil}, "at least one rule"},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := lifecyclePolicies(t, tc.kind, tc.rules)
			require.ErrorContains(t, err, tc.want)
			assert.Empty(t, got)
		})
	}
}

func TestLifecycleRulesValidate(t *testing.T) {
	require.NoError(t, exampleRules().Validate())

	for name, tc := range map[string]struct {
		mutate func(ECRLifecycleRules)
		want   string
	}{
		"priority zero":           {func(r ECRLifecycleRules) { r[0].Priority = 0 }, "priority must be"},
		"priority twice":          {func(r ECRLifecycleRules) { r[1].Priority = 1 }, "used twice"},
		"any not last":            {func(r ECRLifecycleRules) { r[2].Priority, r[1].Priority = 2, 3 }, "highest priority number"},
		"tagged without a list":   {func(r ECRLifecycleRules) { r[0].TagPatterns = nil }, "needs tag patterns or tag prefixes"},
		"tagged with both lists":  {func(r ECRLifecycleRules) { r[0].TagPrefixes = []string{"v"} }, "not both"},
		"untagged with a pattern": {func(r ECRLifecycleRules) { r[1].TagPatterns = []string{"x*"} }, "takes no tag"},
		"any with a prefix":       {func(r ECRLifecycleRules) { r[2].TagPrefixes = []string{"v"} }, "takes no tag"},
		"two untagged":            {func(r ECRLifecycleRules) { r[0].TagStatus, r[0].TagPatterns = "untagged", nil }, "only one"},
		"unknown tag status":      {func(r ECRLifecycleRules) { r[1].TagStatus = "none" }, "tag status"},
		"unknown count type":      {func(r ECRLifecycleRules) { r[1].CountType = "age" }, "count type"},
		"count zero":              {func(r ECRLifecycleRules) { r[1].CountNumber = 0 }, "count number"},
		"empty pattern":           {func(r ECRLifecycleRules) { r[0].TagPatterns = []string{""} }, "empty or has more"},
		"five wildcards":          {func(r ECRLifecycleRules) { r[0].TagPatterns = []string{"*a*b*c*d*"} }, "empty or has more"},
		"empty prefix": {func(r ECRLifecycleRules) {
			r[0].TagPatterns, r[0].TagPrefixes = nil, []string{""}
		}, "empty tag prefix"},
	} {
		t.Run(name, func(t *testing.T) {
			rules := exampleRules()
			tc.mutate(rules)
			require.ErrorContains(t, rules.Validate(), tc.want)
		})
	}
}
