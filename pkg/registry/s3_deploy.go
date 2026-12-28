package registry

import (
	"fmt"
	"log/slog"
	"strings"

	"github.com/pulumi/pulumi-aws/sdk/v7/go/aws"
	"github.com/pulumi/pulumi-aws/sdk/v7/go/aws/s3"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"
)

// CreateS3Bucket creates a single S3 bucket for Lambda archives
// This is the "Create" layer - creates the bucket with versioning, encryption, and public access block
func CreateS3Bucket(
	c *pulumi.Context,
	logger *slog.Logger,
	awsProvider *aws.Provider,
	name string,
	accountID string,
	region string,
) (*s3.Bucket, error) {
	bucket, _, err := createS3Bucket(c, logger, awsProvider, name, accountID, region, ArtifactsBucketName(accountID, region))

	return bucket, err
}

// createS3Bucket is CreateS3Bucket that also returns the versioning resource,
// which the Object Lock layer must be ordered after.
func createS3Bucket(
	c *pulumi.Context,
	logger *slog.Logger,
	awsProvider *aws.Provider,
	name string,
	accountID string,
	region string,
	bucketName string,
) (*s3.Bucket, pulumi.Resource, error) {
	ctx := c.Context()

	logger.DebugContext(ctx, "creating S3 bucket",
		slog.String("bucket_name", bucketName),
		slog.String("account_id", accountID),
		slog.String("region", region),
	)

	// Create S3 bucket. objectLockEnabled is deliberately NOT set here: on
	// this resource it forces a replace, which would delete every release in
	// an existing bucket. The lock is its own resource (ConfigureS3ObjectLock).
	bucket, err := s3.NewBucket(c, name, &s3.BucketArgs{
		Bucket: pulumi.String(bucketName),
	}, pulumi.Provider(awsProvider))
	if err != nil {
		return nil, nil, fmt.Errorf("create S3 bucket %s: %w", bucketName, err)
	}

	// Enable versioning (SDK v7: separate resource)
	versioning, err := s3.NewBucketVersioningV2(c, fmt.Sprintf("%s-versioning", name), &s3.BucketVersioningV2Args{
		Bucket: bucket.ID(),
		VersioningConfiguration: &s3.BucketVersioningV2VersioningConfigurationArgs{
			Status: pulumi.String("Enabled"),
		},
	}, pulumi.Provider(awsProvider))
	if err != nil {
		return nil, nil, fmt.Errorf("enable bucket versioning: %w", err)
	}

	// Configure encryption (SDK v7: separate resource)
	_, err = s3.NewBucketServerSideEncryptionConfigurationV2(c, fmt.Sprintf("%s-encryption", name), &s3.BucketServerSideEncryptionConfigurationV2Args{
		Bucket: bucket.ID(),
		Rules: s3.BucketServerSideEncryptionConfigurationV2RuleArray{
			&s3.BucketServerSideEncryptionConfigurationV2RuleArgs{
				ApplyServerSideEncryptionByDefault: &s3.BucketServerSideEncryptionConfigurationV2RuleApplyServerSideEncryptionByDefaultArgs{
					SseAlgorithm: pulumi.String("AES256"),
				},
			},
		},
	}, pulumi.Provider(awsProvider))
	if err != nil {
		return nil, nil, fmt.Errorf("configure bucket encryption: %w", err)
	}

	// Prevent accidental public access (SDK v7: separate resource)
	_, err = s3.NewBucketPublicAccessBlock(c, fmt.Sprintf("%s-public-access", name), &s3.BucketPublicAccessBlockArgs{
		Bucket:                bucket.ID(),
		BlockPublicAcls:       pulumi.Bool(true),
		BlockPublicPolicy:     pulumi.Bool(true),
		IgnorePublicAcls:      pulumi.Bool(true),
		RestrictPublicBuckets: pulumi.Bool(true),
	}, pulumi.Provider(awsProvider))
	if err != nil {
		return nil, nil, fmt.Errorf("configure public access block: %w", err)
	}

	// NOTE: Bucket policy (HTTPS-only + cross-account access) is applied by
	// ConfigureS3Access as a single unified policy. Do NOT create a separate
	// BucketPolicy here — S3 only supports one policy per bucket, so a second
	// BucketPolicy resource would overwrite the access policy.

	logger.InfoContext(ctx, "created S3 bucket",
		slog.String("bucket_name", bucketName),
	)

	return bucket, versioning, nil
}

// ExportS3BucketURL exports the bucket URL with a sanitized name
func ExportS3BucketURL(c *pulumi.Context, bucket *s3.Bucket, exportName string) {
	sanitized := SanitizeExportName(exportName)
	c.Export(fmt.Sprintf("bucket_%s_url", sanitized), bucket.BucketDomainName)
}

// VendorBucketName is the name of a vendor's bucket for its Lambda archives:
// `<vendor>-artifacts-<account-id>-<short region>` (NAME-2, NAME-8: the vendor
// is the first segment of a flat name on a shared account, and a new bucket
// carries the short region code). It is the name DeployS3 gives a bucket when
// DeployS3Config.Vendor is set; without a vendor the bucket keeps
// ArtifactsBucketName's form. The short code is ShortRegion's; for a region it
// does not cover, use VendorBucketNameWithShortRegion.
func VendorBucketName(vendor, accountID, region string) (string, error) {
	return VendorBucketNameWithShortRegion(vendor, accountID, region, "")
}

// VendorBucketNameWithShortRegion is VendorBucketName with the region's short
// code stated (DeployS3Config.ShortRegion), for a region ShortRegion does not
// cover. Empty derives it. For a covered region a stated code must equal the
// derived one; otherwise it is lower-case letters and digits, not of the form
// of a derived code, and the caller keeps it distinct between such regions.
func VendorBucketNameWithShortRegion(vendor, accountID, region, shortRegion string) (string, error) {
	short, err := shortRegionFor(region, shortRegion)
	if err != nil {
		return "", err
	}
	if vendor == "" || strings.ContainsAny(vendor, "_./ ABCDEFGHIJKLMNOPQRSTUVWXYZ") {
		return "", fmt.Errorf("vendor %q is not a lower-case bucket name segment", vendor)
	}

	name := fmt.Sprintf("%s-artifacts-%s-%s", vendor, accountID, short)
	if len(name) > maxBucketNameLength {
		return "", fmt.Errorf("bucket name %q is %d characters, S3 takes %d: shorten vendor %q or the short region", name, len(name), maxBucketNameLength, vendor)
	}

	return name, nil
}

// ArtifactsBucketName constructs the S3 bucket name for artifact storage.
// Pattern: artifacts-{accountID}-{region}.
func ArtifactsBucketName(accountID, region string) string {
	return fmt.Sprintf("artifacts-%s-%s", accountID, region)
}
