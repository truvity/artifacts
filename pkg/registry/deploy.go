package registry

import (
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"

	"github.com/pulumi/pulumi-aws/sdk/v7/go/aws"
	"github.com/pulumi/pulumi-aws/sdk/v7/go/aws/s3"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"
)

type (
	// DeployECRConfig holds configuration for ECR repository deployment.
	DeployECRConfig struct {
		// Project to deploy
		Project *ProjectConfig

		// Region is the AWS region for ECR repositories
		Region string

		// RepositoryKind: preview or stable
		Kind RepositoryKind

		// AWSProvider is the pre-created AWS provider for this region
		AWSProvider *aws.Provider

		// AccountID is the AWS account ID (owner)
		AccountID string

		// Reader accounts for cross-account access
		ReaderAccounts ReaderAccountIDs

		// Retiring names the project's ECR components marked for removal;
		// only those repositories get force-delete (Config.ForceDelete).
		Retiring []string

		// Lifecycle overrides the kind's default retention. Preview only:
		// a deployment sets PinnedPreviewECRLifecycle() here once the
		// pinner runs. A stable repository is append-only and refuses it.
		Lifecycle *ECRLifecyclePolicy

		// RepositoryRules states the whole lifecycle policy of single
		// repositories, keyed by component (an entry of Project.ECR). A
		// repository it names takes these rules instead of the kind's default
		// or Lifecycle; every other repository is unaffected, and nil changes
		// nothing. Preview only, like Lifecycle.
		RepositoryRules map[string]ECRLifecycleRules
	}

	// DeployS3Config holds configuration for S3 bucket deployment
	DeployS3Config struct {
		// Region is the AWS region for the S3 bucket
		Region string

		// RepositoryKind: preview or stable
		Kind RepositoryKind

		// AWSProvider is the pre-created AWS provider for this region
		AWSProvider *aws.Provider

		// AccountID is the AWS account ID (owner) the bucket lives in
		AccountID string

		// Vendor, when set, names the bucket `<vendor>-artifacts-<account-id>-<short
		// region>` (VendorBucketName) instead of `artifacts-<account-id>-<region>`.
		// It is how a vendor's nexus keeps its Lambda archives in a shared account
		// (shared-devel) beside another owner's `artifacts-...` bucket without a
		// clash, and how a new bucket follows NAME-2 and NAME-8. Empty keeps the
		// existing name, so a bucket already deployed does not move.
		Vendor string

		// Reader accounts for cross-account access
		ReaderAccounts ReaderAccountIDs

		// BreakGlassPrincipalARNs are the only principals the bucket policy
		// leaves able to use s3:BypassGovernanceRetention on a locked
		// (stable) bucket, matched against aws:PrincipalArn (patterns
		// allowed). Empty denies the bypass to everyone, so nothing can
		// remove a locked release until a break-glass path is named.
		BreakGlassPrincipalARNs []string

		// BreakGlassPermissionSet names an IAM Identity Center permission
		// set whose provisioned role in AccountID is break-glass. The
		// library turns it into the role pattern
		// arn:aws:iam::<AccountID>:role/aws-reserved/sso.amazonaws.com/*/AWSReservedSSO_<name>_*
		// (any region segment, any suffix: AWS changes the suffix when the
		// permission set is re-provisioned) and adds it to
		// BreakGlassPrincipalARNs.
		BreakGlassPermissionSet string
	}
)

// DeployECR creates ECR repositories for a single project with lifecycle and IAM policies.
// The AWS provider must be pre-created by the caller to avoid duplicate provider URNs
// when deploying to multiple regions.
func DeployECR(c *pulumi.Context, logger *slog.Logger, cfg DeployECRConfig) error {
	ctx := c.Context()

	repoNames := cfg.Project.RepositoryNames()

	logger.InfoContext(ctx, "deploying ECR repositories for project",
		slog.String("project", cfg.Project.Name),
		slog.String("kind", string(cfg.Kind)),
		slog.String("region", cfg.Region),
		slog.Int("ecr_repositories", len(repoNames)),
	)

	// Determine policies based on repository kind
	tagMutability := TagMutabilityForKind(cfg.Kind)
	tagMutabilityExclusionFilters := TagMutabilityExclusionFiltersForKind(cfg.Kind)
	lifecyclePolicy := ECRLifecyclePolicyForKind(cfg.Kind)
	if cfg.Lifecycle != nil {
		if cfg.Kind == RepositoryKindStable {
			return fmt.Errorf("deploy ECR %s: a stable repository is append-only and takes no lifecycle override", cfg.Project.Name)
		}

		lifecyclePolicy = *cfg.Lifecycle
	}

	if err := cfg.checkRepositoryRules(); err != nil {
		return fmt.Errorf("deploy ECR %s: %w", cfg.Project.Name, err)
	}

	readerAccounts := DefaultReaderAccountsForKind(cfg.Kind, cfg.ReaderAccounts)

	logger.InfoContext(ctx, "repository configuration",
		slog.String("tag_mutability", tagMutability),
		slog.Int("exclusion_filters", len(tagMutabilityExclusionFilters)),
		slog.Int("reader_accounts", len(readerAccounts)),
	)

	// Deploy ECR repositories
	for i, repoName := range repoNames {
		component := cfg.Project.ECR[i]
		if err := deployECRRepository(
			c, logger, cfg.AWSProvider,
			repoName, cfg.Region, cfg.AccountID,
			tagMutability, tagMutabilityExclusionFilters, lifecyclePolicy, cfg.RepositoryRules[component], readerAccounts,
			slices.Contains(cfg.Retiring, component),
		); err != nil {
			return fmt.Errorf("deploy ECR repository %s: %w", repoName, err)
		}
	}

	logger.InfoContext(ctx, "ECR repositories deployment completed",
		slog.String("project", cfg.Project.Name),
		slog.Int("ecr_repositories_created", len(repoNames)),
	)

	return nil
}

// checkRepositoryRules refuses, before any resource is declared, rules on a
// stable repository, rules for a component the project does not have (a typo
// would silently leave the default in place) and rules ECR would not take.
func (cfg DeployECRConfig) checkRepositoryRules() error {
	if len(cfg.RepositoryRules) == 0 {
		return nil
	}

	if cfg.Kind == RepositoryKindStable {
		return errors.New("a stable repository is append-only and takes no lifecycle rules")
	}

	for _, component := range slices.Sorted(maps.Keys(cfg.RepositoryRules)) {
		if !slices.Contains(cfg.Project.ECR, component) {
			return fmt.Errorf("lifecycle rules for %q, which is not one of the project's repositories", component)
		}

		if err := cfg.RepositoryRules[component].Validate(); err != nil {
			return fmt.Errorf("repository %q: %w", component, err)
		}
	}

	return nil
}

// DeployS3 creates S3 bucket for Lambda archives (not project-specific)
// Single bucket per kind (preview/stable) per region, shared across all projects.
// Call this function once per region to create buckets in multiple regions.
func DeployS3(c *pulumi.Context, logger *slog.Logger, cfg DeployS3Config) error {
	ctx := c.Context()

	logger.InfoContext(ctx, "deploying S3 bucket for Lambda archives",
		slog.String("kind", string(cfg.Kind)),
		slog.String("region", cfg.Region),
		slog.String("account_id", cfg.AccountID),
	)

	accountID := cfg.AccountID
	awsProvider := cfg.AWSProvider

	// Determine policies based on repository kind
	lifecyclePolicy := S3LifecyclePolicyForKind(cfg.Kind)
	objectLock := S3ObjectLockForKind(cfg.Kind)
	readerAccounts := DefaultReaderAccountsForKind(cfg.Kind, cfg.ReaderAccounts)

	// Deploy S3 bucket (single bucket per kind per region, shared across all projects)
	// Bucket name is generated from accountID and region (not project-specific)
	bucketResourceName := fmt.Sprintf("artifacts-%s-%s", string(cfg.Kind), cfg.Region)
	bucketName := ArtifactsBucketName(accountID, cfg.Region)
	if cfg.Vendor != "" {
		var err error
		if bucketName, err = VendorBucketName(cfg.Vendor, accountID, cfg.Region); err != nil {
			return fmt.Errorf("S3 bucket name: %w", err)
		}
		bucketResourceName = fmt.Sprintf("%s-artifacts-%s-%s", cfg.Vendor, string(cfg.Kind), cfg.Region)
	}
	bucket, err := deployS3Bucket(
		c, logger, awsProvider,
		bucketResourceName, bucketName, accountID, cfg.Region,
		lifecyclePolicy, objectLock, readerAccounts, cfg.breakGlassPrincipals(),
	)
	if err != nil {
		return fmt.Errorf("deploy S3 bucket: %w", err)
	}

	_ = bucket // Used for exports

	logger.InfoContext(ctx, "S3 bucket deployment completed",
		slog.String("kind", string(cfg.Kind)),
		slog.String("bucket_name", bucketName),
	)

	return nil
}

// deployECRRepository creates a single ECR repository with all layers.
// region is included in Pulumi resource names to avoid conflicts when deploying
// the same ECR repository in multiple regions (e.g., during migration).
func deployECRRepository(
	c *pulumi.Context,
	logger *slog.Logger,
	awsProvider *aws.Provider,
	name string,
	region string,
	ownerAccountID string,
	tagMutability string,
	tagMutabilityExclusionFilters []string,
	lifecyclePolicy ECRLifecyclePolicy,
	lifecycleRules ECRLifecycleRules,
	readerAccounts []string,
	forceDelete bool,
) error {
	ctx := c.Context()

	// Pulumi resource names use /<region> suffix for consistent multi-region naming
	repoResourceName := fmt.Sprintf("%s/%s", name, region)

	logger.InfoContext(ctx, "creating ECR repository",
		slog.String("repository", name),
		slog.String("region", region),
		slog.String("resource_name", repoResourceName),
	)

	// Layer 1: Create repository
	repository, err := CreateRepository(c, logger, awsProvider, repoResourceName, name, tagMutability, tagMutabilityExclusionFilters, false, forceDelete)
	if err != nil {
		return fmt.Errorf("create repository: %w", err)
	}

	// Layer 2: Configure lifecycle
	lifecycleResourceName := fmt.Sprintf("%s/lifecycle/%s", name, region)
	if lifecycleRules != nil {
		if err := putLifecyclePolicy(c, awsProvider, repository, lifecycleResourceName, lifecycleRules.documentRules()); err != nil {
			return fmt.Errorf("configure lifecycle: %w", err)
		}
	} else if err := ConfigureLifecycle(c, logger, awsProvider, repository, lifecycleResourceName, lifecyclePolicy); err != nil {
		return fmt.Errorf("configure lifecycle: %w", err)
	}

	// Layer 3: Configure access (IAM)
	policyResourceName := fmt.Sprintf("%s/policy/%s", name, region)
	accessConfig := AccessConfig{
		OwnerAccountID: ownerAccountID,
		ReaderAccounts: readerAccounts,
	}
	if err := ConfigureAccess(c, logger, awsProvider, repository, policyResourceName, accessConfig); err != nil {
		return fmt.Errorf("configure access: %w", err)
	}

	// Export repository URL
	ExportRepositoryURL(c, repository, repoResourceName)

	return nil
}

// deployS3Bucket creates an S3 bucket with lifecycle and access policies.
func deployS3Bucket(
	c *pulumi.Context,
	logger *slog.Logger,
	awsProvider *aws.Provider,
	name string,
	bucketName string,
	accountID string,
	region string,
	lifecyclePolicy S3LifecyclePolicy,
	objectLock S3ObjectLockPolicy,
	readerAccounts []string,
	breakGlassPrincipalARNs []string,
) (*s3.Bucket, error) {
	ctx := c.Context()

	logger.InfoContext(ctx, "creating S3 bucket",
		slog.String("bucket_name", bucketName),
		slog.String("region", region),
	)

	// Layer 1: Create bucket
	bucket, versioning, err := createS3Bucket(c, logger, awsProvider, name, accountID, region, bucketName)
	if err != nil {
		return nil, fmt.Errorf("create bucket: %w", err)
	}

	// Layer 1b: Object Lock (stable only), ordered after versioning
	if err := ConfigureS3ObjectLock(c, logger, awsProvider, bucket, versioning, name, objectLock); err != nil {
		return nil, fmt.Errorf("configure S3 object lock: %w", err)
	}

	// Layer 2: Configure lifecycle
	if err := ConfigureS3Lifecycle(c, logger, awsProvider, bucket, name, lifecyclePolicy); err != nil {
		return nil, fmt.Errorf("configure S3 lifecycle: %w", err)
	}

	// Layer 3: Configure access (IAM)
	accessConfig := AccessConfig{
		OwnerAccountID: accountID,
		ReaderAccounts: readerAccounts,
	}
	locked := S3LockedAccess{Locked: objectLock.Enabled(), BreakGlassPrincipalARNs: breakGlassPrincipalARNs}
	if err := configureS3Access(c, logger, awsProvider, bucket, name, accessConfig, locked); err != nil {
		return nil, fmt.Errorf("configure S3 access: %w", err)
	}

	// Export bucket URL
	ExportS3BucketURL(c, bucket, name)

	return bucket, nil
}

// SSOPermissionSetRolePattern is the ARN pattern of the role IAM Identity
// Center provisions for a permission set in an account. Region segment and
// suffix are wildcards: the suffix changes on every re-provision.
func SSOPermissionSetRolePattern(accountID, permissionSet string) string {
	return fmt.Sprintf("arn:aws:iam::%s:role/aws-reserved/sso.amazonaws.com/*/AWSReservedSSO_%s_*", accountID, permissionSet)
}

// breakGlassPrincipals is the explicit list plus the permission set's role.
func (cfg DeployS3Config) breakGlassPrincipals() []string {
	principals := slices.Clone(cfg.BreakGlassPrincipalARNs)
	if cfg.BreakGlassPermissionSet != "" {
		principals = append(principals, SSOPermissionSetRolePattern(cfg.AccountID, cfg.BreakGlassPermissionSet))
	}

	return principals
}
