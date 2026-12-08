package registry

import (
	"fmt"
	"log/slog"
	"strings"

	"github.com/pulumi/pulumi-aws/sdk/v7/go/aws"
	"github.com/pulumi/pulumi-aws/sdk/v7/go/aws/iam"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"
)

// ProjectReleaseRoleConfig is a publish identity stated from a release
// override, for a caller that chooses the role's name and repositories itself
// (DeployReleaseRoles derives both from the project's name).
type ProjectReleaseRoleConfig struct {
	// Role names the identity: the IAM role is release-<Role>.
	Role string

	// Source says which workflow runs may assume it: SubjectPrefix and
	// TagPattern are both required here (nothing is derived), WorkflowRefs
	// narrows as on any release role. SourceRepo is not read: the subject
	// prefix names the repository.
	Source ReleaseOverride

	// ExtraTagPatterns are more tag families of the same repository (ref
	// suffixes after refs/tags/) that may assume the role, each with the
	// same rights as Source.TagPattern (CheckReleaseExtraTagPatterns).
	ExtraTagPatterns []string

	// RepositoryARNs are the ECR repositories the role may push to
	// (ProjectRepositoriesARN for all of a project's). Nothing is added: a
	// role that exports to the warm BuildKit cache lists that repository.
	RepositoryARNs []string

	// AccountID is the registry account the role lives in.
	AccountID string

	// HumanSSOPermissionSet names the permission set whose roles in the
	// account may assume the role by hand. Empty: no human trust.
	HumanSSOPermissionSet string

	// PermissionsBoundaryARN caps the role. Empty means no boundary.
	PermissionsBoundaryARN string
}

// DeployProjectReleaseRole declares the role release-<Role> through
// DeployReleaseRole, so with the same resource names: trusted for the tags of
// Source.TagPattern and ExtraTagPatterns (never a branch) and, with
// HumanSSOPermissionSet, by that permission set's roles.
//
// Further grants go on the role by name (DeployArchivePutGrant,
// ecrcache.DeployPullThroughGrant); order them after the returned role with
// pulumi.DependsOn, or IAM may refuse a policy on a role not yet there.
func DeployProjectReleaseRole(
	c *pulumi.Context,
	logger *slog.Logger,
	awsProvider *aws.Provider,
	oidcProviderARN pulumi.StringOutput,
	cfg ProjectReleaseRoleConfig,
) (*iam.Role, error) {
	switch {
	case cfg.AccountID == "":
		return nil, fmt.Errorf("release role %s: AccountID is required", cfg.Role)
	case cfg.Source.SubjectPrefix == "" || cfg.Source.TagPattern == "":
		return nil, fmt.Errorf("release role %s: subject_prefix and tag_pattern are required", cfg.Role)
	}

	if err := CheckReleaseExtraTagPatterns(cfg.Source.TagPattern, cfg.ExtraTagPatterns); err != nil {
		return nil, fmt.Errorf("release role %s: %w", cfg.Role, err)
	}

	var human []string
	if cfg.HumanSSOPermissionSet != "" {
		human = []string{SSOPermissionSetRolePattern(cfg.AccountID, cfg.HumanSSOPermissionSet)}
	}

	return DeployReleaseRole(c, logger, awsProvider, oidcProviderARN, ReleaseRoleConfig{
		Project:              cfg.Role,
		SubjectPatterns:      ReleaseTagSubjects(cfg.Source.SubjectPrefix, cfg.Source.TagPattern, cfg.ExtraTagPatterns),
		WorkflowRefPatterns:  cfg.Source.WorkflowRefs,
		PermissionsBoundary:  cfg.PermissionsBoundaryARN,
		RepositoryARNs:       cfg.RepositoryARNs,
		OwnerAccountID:       cfg.AccountID,
		HumanRoleARNPatterns: human,
	})
}

// ProjectRepositoriesARN matches every ECR repository of a project,
// <project>/*, in one account and region.
func ProjectRepositoriesARN(region, accountID, project string) string {
	return fmt.Sprintf("arn:aws:ecr:%s:%s:repository/%s/*", region, accountID, project)
}

// ReleaseTagSubjects are the OIDC subjects of a repository's release tags:
// tagPattern first, then each extra family, all under refs/tags/. There is no
// way to state a branch.
func ReleaseTagSubjects(subjectPrefix, tagPattern string, extra []string) []string {
	out := make([]string, 0, 1+len(extra))
	out = append(out, fmt.Sprintf("%s:ref:refs/tags/%s", subjectPrefix, tagPattern))

	for _, e := range extra {
		out = append(out, fmt.Sprintf("%s:ref:refs/tags/%s", subjectPrefix, e))
	}

	return out
}

// CheckReleaseExtraTagPatterns refuses an extra tag family of a publish role
// that is not a plain ref suffix, has no wildcard or no literal text before it,
// or repeats the role's own tagPattern. DeployProjectReleaseRole runs it; a
// caller runs it too to fail while it loads its configuration.
func CheckReleaseExtraTagPatterns(tagPattern string, extra []string) error {
	for _, e := range extra {
		switch {
		case e == "" || strings.HasPrefix(e, "refs/") || strings.ContainsAny(e, " \t\n:"):
			return fmt.Errorf("release extra tag pattern %q must be a ref suffix after refs/tags/", e)
		case strings.IndexAny(e, "*?") <= 0:
			return fmt.Errorf("release extra tag pattern %q needs a literal prefix before its wildcard", e)
		case e == tagPattern:
			return fmt.Errorf("release extra tag pattern %q repeats tag_pattern", e)
		}
	}

	return nil
}
