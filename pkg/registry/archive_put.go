package registry

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/pulumi/pulumi-aws/sdk/v7/go/aws"
	"github.com/pulumi/pulumi-aws/sdk/v7/go/aws/iam"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"
)

// ArchivePutPolicyName is the inline policy a release role carries to publish
// Lambda archives. It is part of the grant's resource name, so state identity.
const ArchivePutPolicyName = "lambda-archives-put"

// ArchivePutGrant is a role's right to publish a project's Lambda archives.
type ArchivePutGrant struct {
	// Role is the IAM role's name, e.g. "release-shop".
	Role string

	// Bucket is the archive bucket DeployS3 made in the role's account:
	// VendorBucketName's with a vendor, else ArtifactsBucketName's.
	Bucket string

	// Project and Components say which objects: those under
	// <Project>/<component>/. No component, no grant.
	Project    string
	Components []string
}

// ArchivePutPolicy is the IAM policy document (JSON) to publish a project's
// Lambda archives into bucket: put (and abort a multipart upload) under
// <project>/<component>/ for each component, read back what is there, and list
// those prefixes. No delete: a release never removes an archive.
func ArchivePutPolicy(bucket, project string, components []string) (string, error) {
	if bucket == "" || project == "" || len(components) == 0 {
		return "", errors.New("archive put policy: bucket, project and at least one component are required")
	}

	var objects, prefixes []string

	for _, c := range components {
		if c == "" {
			return "", fmt.Errorf("archive put policy for %s: empty component", project)
		}

		objects = append(objects, fmt.Sprintf("arn:aws:s3:::%s/%s/%s/*", bucket, project, c))
		prefixes = append(prefixes, fmt.Sprintf("%s/%s/*", project, c))
	}

	doc := map[string]any{
		polVersion: polDocDate,
		polStatement: []map[string]any{
			{
				polSid:      "PutLambdaArchives",
				polEffect:   polAllow,
				polAction:   []string{"s3:PutObject", "s3:AbortMultipartUpload", "s3:GetObject"},
				polResource: objects,
			},
			{
				polSid:       "ListLambdaArchives",
				polEffect:    polAllow,
				polAction:    []string{"s3:ListBucket"},
				polResource:  "arn:aws:s3:::" + bucket,
				polCondition: map[string]any{"StringLike": map[string]any{"s3:prefix": prefixes}},
			},
		},
	}

	raw, err := json.Marshal(doc)
	if err != nil {
		return "", fmt.Errorf("encode archive put policy: %w", err)
	}

	return string(raw), nil
}

// DeployArchivePutGrant puts ArchivePutPolicy on the role as an inline policy,
// by role name, so it works on a role declared anywhere. The resource is named
// <role>-lambda-archives-put. A grant with no components declares nothing.
//
// When the same program makes the role, pass pulumi.DependsOn on it: the name
// is a plain string, so nothing else orders the two.
func DeployArchivePutGrant(
	c *pulumi.Context,
	awsProvider *aws.Provider,
	grant ArchivePutGrant,
	opts ...pulumi.ResourceOption,
) error {
	if len(grant.Components) == 0 {
		return nil
	}

	if grant.Role == "" || awsProvider == nil {
		return errors.New("archive put grant: role and provider are required")
	}

	policy, err := ArchivePutPolicy(grant.Bucket, grant.Project, grant.Components)
	if err != nil {
		return err
	}

	if _, err := iam.NewRolePolicy(c, grant.Role+"-"+ArchivePutPolicyName, &iam.RolePolicyArgs{
		Name:   pulumi.String(ArchivePutPolicyName),
		Role:   pulumi.String(grant.Role),
		Policy: pulumi.String(policy),
	}, append([]pulumi.ResourceOption{pulumi.Provider(awsProvider)}, opts...)...); err != nil {
		return fmt.Errorf("archive put policy for %s: %w", grant.Role, err)
	}

	return nil
}
