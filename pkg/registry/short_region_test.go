package registry

import (
	"log/slog"
	"strings"
	"testing"

	"github.com/pulumi/pulumi-aws/sdk/v7/go/aws"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestShortRegion(t *testing.T) {
	want := map[string]string{
		// names already given to buckets: these must never change
		"eu-central-1": "euc1", "eu-west-1": "euw1", "eu-north-1": "eun1",

		"af-south-1": "afs1", "ap-east-1": "ape1", "ap-east-2": "ape2",
		"ap-northeast-1": "apne1", "ap-northeast-2": "apne2", "ap-northeast-3": "apne3",
		"ap-south-1": "aps1", "ap-south-2": "aps2",
		"ap-southeast-1": "apse1", "ap-southeast-2": "apse2", "ap-southeast-3": "apse3",
		"ap-southeast-4": "apse4", "ap-southeast-5": "apse5", "ap-southeast-6": "apse6",
		"ap-southeast-7": "apse7", "ca-central-1": "cac1", "ca-west-1": "caw1",
		"cn-north-1": "cnn1", "cn-northwest-1": "cnnw1",
		"eu-central-2": "euc2", "eu-south-1": "eus1", "eu-south-2": "eus2",
		"eu-west-2": "euw2", "eu-west-3": "euw3",
		"il-central-1": "ilc1", "me-central-1": "mec1", "me-south-1": "mes1",
		"mx-central-1": "mxc1", "sa-east-1": "sae1",
		"us-east-1": "use1", "us-east-2": "use2", "us-west-1": "usw1", "us-west-2": "usw2",
		"us-gov-east-1": "usge1", "us-gov-west-1": "usgw1",
	}

	seen := map[string]string{}
	for region, short := range want {
		got, err := ShortRegion(region)
		require.NoError(t, err, region)
		assert.Equal(t, short, got, region)
		assert.Regexp(t, derivedShortRegion, got, "a derived code must be recognized, or a stated one could repeat it")
		assert.Empty(t, seen[got], "%s and %s share a code", region, seen[got])
		seen[got] = region
	}

	for _, region := range []string{
		"", "eu", "eu-central", "eu-central-01", "eu-middle-1", "EU-CENTRAL-1",
		"us-iso-east-1", "us-isob-east-1", "eusc-de-east-1",
	} {
		_, err := ShortRegion(region)
		assert.ErrorContains(t, err, "DeployS3Config.ShortRegion", "region %q", region)
	}
}

func TestVendorBucketNameWithShortRegion(t *testing.T) {
	got, err := VendorBucketNameWithShortRegion("acme", "111122223333", "us-iso-east-1", "usisoe1")
	require.NoError(t, err)
	assert.Equal(t, "acme-artifacts-111122223333-usisoe1", got)

	got, err = VendorBucketNameWithShortRegion("acme", "111122223333", "eu-west-1", "euw1")
	require.NoError(t, err)
	assert.Equal(t, "acme-artifacts-111122223333-euw1", got)

	for name, tc := range map[string]struct{ region, short, want string }{
		"renames a covered region": {"eu-central-1", "fra", "remove ShortRegion"},
		"another region's code":    {"us-iso-east-1", "use1", "another region"},
		"upper case":               {"us-iso-east-1", "ISO", "lower-case"},
		"separator":                {"us-iso-east-1", "iso-e1", "lower-case"},
		"no region":                {"", "iso", "region is empty"},
		"uncovered, none stated":   {"us-iso-east-1", "", "state one"},
		"covered, another code":    {"us-gov-west-1", "usw1", "usgw1"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := VendorBucketNameWithShortRegion("acme", "111122223333", tc.region, tc.short)
			assert.ErrorContains(t, err, tc.want)
		})
	}
}

func TestVendorBucketNameLength(t *testing.T) {
	// 63 characters is the longest name S3 takes: vendor + "-artifacts-" (11) +
	// account (12) + "-" + "euc1" (4) leaves 35 for the vendor.
	got, err := VendorBucketName(strings.Repeat("a", 35), "111122223333", "eu-central-1")
	require.NoError(t, err)
	assert.Len(t, got, 63)

	_, err = VendorBucketName(strings.Repeat("a", 36), "111122223333", "eu-central-1")
	assert.ErrorContains(t, err, "S3 takes 63")
}

func TestDeployS3VendorBucketInAnyRegion(t *testing.T) {
	bucket := func(cfg DeployS3Config) string {
		return deployS3With(t, cfg)[tokenBucket][0]["bucket"].StringValue()
	}

	assert.Equal(t, "acme-artifacts-111122223333-usw2",
		bucket(DeployS3Config{Kind: RepositoryKindPreview, Vendor: "acme", Region: "us-west-2"}))
	assert.Equal(t, "acme-artifacts-111122223333-usisoe1",
		bucket(DeployS3Config{Kind: RepositoryKindPreview, Vendor: "acme", Region: "us-iso-east-1", ShortRegion: "usisoe1"}))
}

func TestDeployS3RefusesShortRegionWithoutVendor(t *testing.T) {
	rec := &inputRecorder{}
	err := pulumi.RunErr(func(c *pulumi.Context) error {
		provider, err := aws.NewProvider(c, "aws", &aws.ProviderArgs{})
		if err != nil {
			return err
		}

		return DeployS3(c, slog.New(slog.DiscardHandler), DeployS3Config{
			Kind: RepositoryKindPreview, Region: "eu-central-1", ShortRegion: "euc1",
			AWSProvider: provider, AccountID: "111122223333",
		})
	}, pulumi.WithMocks("test", "test", rec))

	require.ErrorContains(t, err, "needs Vendor")
	assert.Empty(t, rec.inputs[tokenBucket])
}
