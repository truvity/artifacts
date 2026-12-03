package registry

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestVendorBucketName(t *testing.T) {
	got, err := VendorBucketName("trustform", "111122223333", "eu-central-1")
	require.NoError(t, err)
	assert.Equal(t, "trustform-artifacts-111122223333-euc1", got)

	_, err = VendorBucketName("trustform", "111122223333", "us-east-1")
	assert.Error(t, err, "a region without a short code is refused, not guessed")

	for _, bad := range []string{"", "Trust", "a_b", "a.b", "a/b", "a b"} {
		_, err = VendorBucketName(bad, "111122223333", "eu-central-1")
		assert.Error(t, err, "vendor %q", bad)
	}

	// the legacy name is unchanged
	assert.Equal(t, "artifacts-111122223333-eu-central-1", ArtifactsBucketName("111122223333", "eu-central-1"))
}

func TestDeployS3NamesTheBucketByVendor(t *testing.T) {
	names := func(cfg DeployS3Config) []string {
		var out []string
		for _, in := range deployS3With(t, cfg)[tokenBucket] {
			out = append(out, in["bucket"].StringValue())
		}
		return out
	}

	assert.Equal(t, []string{"artifacts-111122223333-eu-central-1"}, names(DeployS3Config{Kind: RepositoryKindPreview}),
		"no vendor: the existing name, so a deployed bucket does not move")
	assert.Equal(t, []string{"trustform-artifacts-111122223333-euc1"}, names(DeployS3Config{Kind: RepositoryKindPreview, Vendor: "trustform"}))
	assert.Equal(t, []string{"trustform-artifacts-111122223333-euc1"}, names(DeployS3Config{Kind: RepositoryKindStable, Vendor: "trustform"}),
		"a stable bucket takes the same form, and still takes Object Lock")
}

func TestDeployS3VendorBucketKeepsItsLockAndLifecycleByKind(t *testing.T) {
	stable := deployS3With(t, DeployS3Config{Kind: RepositoryKindStable, Vendor: "trustform"})
	assert.Len(t, stable[tokenObjectLock], 1, "stable: Object Lock")
	preview := deployS3With(t, DeployS3Config{Kind: RepositoryKindPreview, Vendor: "trustform"})
	assert.Empty(t, preview[tokenObjectLock], "preview: no Object Lock")
	assert.NotEmpty(t, preview[tokenLifecycle], "preview: its lifecycle")
}
