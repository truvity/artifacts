package githubsubject_test

import (
	"fmt"
	"sync"
	"testing"

	"github.com/pulumi/pulumi/sdk/v3/go/common/resource"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/truvity/artifacts/pkg/githubsubject"
	"github.com/truvity/artifacts/pkg/registry"
)

// github answers the two data sources from made-up ids and records the asks.
type github struct {
	mu    sync.Mutex
	asked []string
}

func (g *github) NewResource(a pulumi.MockResourceArgs) (string, resource.PropertyMap, error) {
	return "", nil, fmt.Errorf("a lookup declared a resource: %s %s", a.TypeToken, a.Name)
}

func (g *github) Call(a pulumi.MockCallArgs) (resource.PropertyMap, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	args := a.Args.Mappable()

	switch a.Token {
	case "github:index/getUser:getUser":
		login, _ := args["username"].(string)
		g.asked = append(g.asked, "user "+login)

		return resource.PropertyMap{"id": resource.NewProperty("100")}, nil
	case "github:index/getRepository:getRepository":
		name, _ := args["fullName"].(string)
		g.asked = append(g.asked, "repository "+name)

		id := map[string]float64{"acme/mono": 200, "acme/app": 300}[name]

		return resource.PropertyMap{"repoId": resource.NewProperty(id)}, nil
	}

	return nil, fmt.Errorf("unexpected call %s", a.Token)
}

func resolve(release *registry.ReleaseConfig) ([]string, error) {
	g := &github{}

	err := pulumi.RunErr(func(c *pulumi.Context) error {
		return githubsubject.Resolve(c, release)
	}, pulumi.WithMocks("test", "test", g))

	return g.asked, err
}

func TestResolve(t *testing.T) {
	release := &registry.ReleaseConfig{
		SourceRepo:    "acme/mono",
		SubjectPrefix: "stale",
		Overrides: map[string]registry.ReleaseOverride{
			"app":    {SourceRepo: "acme/app", TagPattern: "v*"},
			"web":    {SourceRepo: "acme/app", TagPattern: "web/v*"},
			"inline": {TagPattern: "inline-v*"},
		},
	}

	asked, err := resolve(release)
	require.NoError(t, err)

	assert.Equal(t, []string{"user acme", "repository acme/app", "repository acme/mono"}, asked, "each repository once")
	assert.Equal(t, "repo:acme@100/mono@200", release.SubjectPrefix)
	assert.Equal(t, registry.ReleaseOverride{SourceRepo: "acme/app", TagPattern: "v*", SubjectPrefix: "repo:acme@100/app@300"},
		release.Overrides["app"])
	assert.Equal(t, "repo:acme@100/app@300", release.Overrides["web"].SubjectPrefix)
	assert.Empty(t, release.Overrides["inline"].SubjectPrefix, "an override with no repository keeps what it states")
}

func TestResolveNilReleaseAsksNothing(t *testing.T) {
	asked, err := resolve(nil)
	require.NoError(t, err)
	assert.Empty(t, asked)
}

func TestResolveRefuses(t *testing.T) {
	for name, release := range map[string]*registry.ReleaseConfig{
		"no source repository": {},
		"no repository name":   {SourceRepo: "acme/"},
		// A namesake under another owner must not answer for acme/app.
		"another owner": {
			SourceRepo: "acme/mono",
			Overrides:  map[string]registry.ReleaseOverride{"app": {SourceRepo: "other/app"}},
		},
		"unknown repository": {SourceRepo: "acme/missing"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := resolve(release)
			assert.Error(t, err)
		})
	}
}

// Ids from somewhere else than a lookup are applied the same way.
func TestPrefixFromStatedIDs(t *testing.T) {
	ids := githubsubject.IDs{Owner: "acme", OwnerID: 100, Repositories: map[string]int64{"app": 300}}

	got, err := ids.Prefix("acme/app")
	require.NoError(t, err)
	assert.Equal(t, "repo:acme@100/app@300", got)

	for _, repo := range []string{"acme/other", "other/app", "app", ""} {
		_, err := ids.Prefix(repo)
		assert.Error(t, err, repo)
	}

	ids.OwnerID = 0
	_, err = ids.Prefix("acme/app")
	assert.Error(t, err, "no owner id")
}
