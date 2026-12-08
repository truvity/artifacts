package ecrcache

import (
	"errors"
	"fmt"

	"github.com/pulumi/pulumi-aws/sdk/v7/go/aws"
	"github.com/pulumi/pulumi-aws/sdk/v7/go/aws/iam"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"
)

// PullThroughGrant is a role's right to pull through one cache rule.
type PullThroughGrant struct {
	// Role is the IAM role's name, e.g. "release-shop".
	Role string

	// Region and AccountID are where the cache rule is.
	Region    string
	AccountID string

	// Prefix is the rule's local repository namespace (Upstream.Prefix).
	Prefix string
}

// PullThroughPolicyName is the inline policy a role carries for the cache rule
// of prefix. It is part of the grant's resource name, so state identity.
func PullThroughPolicyName(prefix string) string { return "pull-through-" + prefix }

// DeployPullThroughGrant puts PullThroughPolicy on the role as an inline
// policy, by role name, so it works on a role declared anywhere. The resource
// is named <role>-pull-through-<prefix>. The rule itself is Deploy's, and may
// be in another stack.
//
// When the same program makes the role, pass pulumi.DependsOn on it: the name
// is a plain string, so nothing else orders the two.
func DeployPullThroughGrant(
	c *pulumi.Context,
	awsProvider *aws.Provider,
	grant PullThroughGrant,
	opts ...pulumi.ResourceOption,
) error {
	if grant.Role == "" || grant.Region == "" || grant.AccountID == "" || grant.Prefix == "" || awsProvider == nil {
		return errors.New("pull-through grant: role, region, account, prefix and provider are required")
	}

	policy, err := PullThroughPolicy(grant.Region, grant.AccountID, grant.Prefix)
	if err != nil {
		return err
	}

	name := PullThroughPolicyName(grant.Prefix)

	if _, err := iam.NewRolePolicy(c, grant.Role+"-"+name, &iam.RolePolicyArgs{
		Name:   pulumi.String(name),
		Role:   pulumi.String(grant.Role),
		Policy: pulumi.String(policy),
	}, append([]pulumi.ResourceOption{pulumi.Provider(awsProvider)}, opts...)...); err != nil {
		return fmt.Errorf("pull-through policy for %s: %w", grant.Role, err)
	}

	return nil
}
