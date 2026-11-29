package registry

import (
	"fmt"
	"log/slog"

	"github.com/pulumi/pulumi-aws/sdk/v7/go/aws"
	"github.com/pulumi/pulumi-aws/sdk/v7/go/aws/s3"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"
)

type (
	// S3ObjectLockPolicy is the default retention of every object written to
	// a bucket.
	//
	// It exists for the stable kind: a released artifact is never deleted or
	// overwritten, and a lifecycle rule or a mistaken script cannot change
	// that. GOVERNANCE, not COMPLIANCE: a release that leaked something (a
	// secret in a zip) can still be removed, but only by the break-glass path
	// that the bucket policy leaves able to use s3:BypassGovernanceRetention.
	S3ObjectLockPolicy struct {
		// Mode is "GOVERNANCE", or empty for no lock.
		Mode string
		// Years is the default retention period. S3 requires at least one
		// day or one year; there is no "forever", so stable takes 100 years.
		Years int
	}
)

const (
	objectLockModeGovernance = "GOVERNANCE"
	objectLockEnabled        = "Enabled"

	// s3BypassGovernance is the one action that lets a principal delete or
	// shorten a GOVERNANCE-locked version. The bucket policy denies it to
	// everyone outside the break-glass list.
	s3BypassGovernance = "s3:BypassGovernanceRetention"
)

// DefaultStableS3ObjectLock is the lock of a release bucket: GOVERNANCE for
// 100 years.
func DefaultStableS3ObjectLock() S3ObjectLockPolicy {
	return S3ObjectLockPolicy{Mode: objectLockModeGovernance, Years: 100}
}

// S3ObjectLockForKind returns the lock for a repository kind. Preview buckets
// are cleaned up, so they are never locked.
func S3ObjectLockForKind(kind RepositoryKind) S3ObjectLockPolicy {
	if kind == RepositoryKindStable {
		return DefaultStableS3ObjectLock()
	}

	return S3ObjectLockPolicy{}
}

// Enabled reports whether the policy locks objects at all.
func (p S3ObjectLockPolicy) Enabled() bool {
	return p.Mode != "" && p.Years > 0
}

// ConfigureS3ObjectLock turns Object Lock on for an EXISTING, versioned
// bucket and sets its default retention.
//
// It is a resource of its own on purpose. Setting objectLockEnabled on the
// s3.Bucket resource forces a replace in the AWS provider, and a replace of
// a release bucket deletes every release in it. S3 accepts Object Lock on an
// existing bucket once versioning is on, so the lock is added beside the
// bucket and never through it; dependsOn orders it after versioning.
func ConfigureS3ObjectLock(
	c *pulumi.Context,
	logger *slog.Logger,
	awsProvider *aws.Provider,
	bucket *s3.Bucket,
	versioning pulumi.Resource,
	resourceName string,
	policy S3ObjectLockPolicy,
) error {
	ctx := c.Context()

	if !policy.Enabled() {
		return nil
	}

	_, err := s3.NewBucketObjectLockConfigurationV2(c, resourceName+"-object-lock", &s3.BucketObjectLockConfigurationV2Args{
		Bucket:            bucket.ID(),
		ObjectLockEnabled: pulumi.String(objectLockEnabled),
		Rule: &s3.BucketObjectLockConfigurationV2RuleArgs{
			DefaultRetention: &s3.BucketObjectLockConfigurationV2RuleDefaultRetentionArgs{
				Mode:  pulumi.String(policy.Mode),
				Years: pulumi.Int(policy.Years),
			},
		},
	}, pulumi.Provider(awsProvider), pulumi.DependsOn([]pulumi.Resource{versioning}))
	if err != nil {
		return fmt.Errorf("configure S3 object lock: %w", err)
	}

	logger.InfoContext(ctx, "S3 object lock applied",
		slog.String("bucket", resourceName),
		slog.String("mode", policy.Mode),
		slog.Int("years", policy.Years),
	)

	return nil
}
