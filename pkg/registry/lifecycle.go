package registry

import (
	"fmt"
	"log/slog"

	"github.com/pulumi/pulumi-aws/sdk/v7/go/aws"
	"github.com/pulumi/pulumi-aws/sdk/v7/go/aws/ecr"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"
)

type (
	// ECRLifecyclePolicy defines ECR image retention for one repository kind.
	//
	// Deliberately a single count, with NO tag patterns. The previous shape
	// carried three pattern-matched rules — keep `v*-rc.*` forever, keep the
	// last 10 `v*-dev.*`, expire untagged beyond 1 — and pruned NOTHING for
	// months, because the images are tagged `1.21.3-47b33c45-nightly`: no `v`
	// prefix, and `-nightly` is not `-dev.`. A rule keyed to a naming habit
	// fails silently the moment the habit changes, and reports no error while
	// doing so.
	//
	// The untagged rule could not compensate either. A multi-arch build
	// publishes one tagged manifest list plus ~4 children (measured: 5.01
	// images per build on url-shortener/log), and ECR will not expire a child
	// that a live manifest still references — so untagged cleanup is blocked
	// for exactly as long as the parent tags survive, which was forever.
	//
	// Counting every image, tagged or not, has neither failure mode.
	ECRLifecyclePolicy struct {
		// KeepLast is how many images to retain, newest first, regardless of
		// tag. Zero means append-only: no policy is written at all.
		//
		// Note the unit is IMAGES, not builds. At ~5 images per multi-arch
		// build, 750 images is roughly 150 builds.
		KeepLast int

		// MaxAgeDays, when set, replaces KeepLast with the pinned age rule:
		// every image is expired
		// MaxAgeDays after it was pushed, unless it carries a tag starting
		// with PinTagPrefix. Set only on preview repositories; KeepLast and
		// MaxAgeDays are mutually exclusive.
		//
		// The pinner's contract, for whichever controller runs it:
		//   - A digest is pinned while any declared preview or ephemeral
		//     lane renders it: its Freight in a preview Warehouse, or its
		//     digest in that lane's gitops values.
		//   - The pinner adds the tag "<PinTagPrefix><lane>" to each pinned
		//     digest (preview repositories are MUTABLE, so it may), and
		//     removes it once no lane of that name renders the digest. A
		//     digest pinned by two lanes carries two tags.
		//   - Untagging is the only way an image becomes collectable again;
		//     the pinner never deletes images itself. ECR acts within a day,
		//     so a pin must land well inside MaxAgeDays of the push.
		//   - Stable repositories are never pinned: they have no lifecycle.
		MaxAgeDays int

		// PinTagPrefix is the tag prefix the pinner writes ("pin-").
		PinTagPrefix string
	}
)

const (
	// DefaultPinTagPrefix is the prefix of the pinner's tags.
	DefaultPinTagPrefix = "pin-"

	// pinnedCountNumber is the count a protecting rule keeps. ECR protects
	// an image matched by a higher-priority rule from every lower-priority
	// rule, so "keep up to this many pinned images" is how ECR says "never
	// expire a pinned image"; no estate pins anywhere near this many.
	pinnedCountNumber = 10000

	lifecycleCountTypeSincePushed = "sinceImagePushed"
	lifecycleCountUnitDays        = "days"
)

// PinnedPreviewECRLifecycle is the pinned preview retention: expire 14 days
// after push unless pinned. A deployment switches to it only once
// the pinner runs; before that it would expire images that lanes still use.
func PinnedPreviewECRLifecycle() ECRLifecyclePolicy {
	return ECRLifecyclePolicy{MaxAgeDays: 14, PinTagPrefix: DefaultPinTagPrefix}
}

// Validate refuses a policy that sets both retention forms, or an age rule
// with no pin prefix (which would expire pinned images).
func (p ECRLifecyclePolicy) Validate() error {
	if p.MaxAgeDays > 0 && p.KeepLast > 0 {
		return fmt.Errorf("lifecycle: KeepLast (%d) and MaxAgeDays (%d) are mutually exclusive", p.KeepLast, p.MaxAgeDays)
	}

	if p.MaxAgeDays > 0 && p.PinTagPrefix == "" {
		return fmt.Errorf("lifecycle: MaxAgeDays needs a PinTagPrefix, or pinned images would expire")
	}

	return nil
}

// rules returns the lifecycle rules of the policy, highest priority first.
func (p ECRLifecyclePolicy) rules() []ecr.GetLifecyclePolicyDocumentRule {
	if p.MaxAgeDays > 0 {
		return []ecr.GetLifecyclePolicyDocumentRule{
			{
				Priority:    1,
				Description: stringPtr(fmt.Sprintf("Protect images tagged %s* (pinned by a lane)", p.PinTagPrefix)),
				Selection: ecr.GetLifecyclePolicyDocumentRuleSelection{
					TagStatus:      "tagged",
					TagPrefixLists: []string{p.PinTagPrefix},
					CountType:      lifecycleCountType,
					CountNumber:    pinnedCountNumber,
				},
				Action: &ecr.GetLifecyclePolicyDocumentRuleAction{Type: lifecycleAction},
			},
			{
				Priority:    2,
				Description: stringPtr(fmt.Sprintf("Expire images %d days after push", p.MaxAgeDays)),
				Selection: ecr.GetLifecyclePolicyDocumentRuleSelection{
					// "any", as for KeepLast: a manifest list and its
					// platform children age out together.
					TagStatus:   "any",
					CountType:   lifecycleCountTypeSincePushed,
					CountUnit:   stringPtr(lifecycleCountUnitDays),
					CountNumber: p.MaxAgeDays,
				},
				Action: &ecr.GetLifecyclePolicyDocumentRuleAction{Type: lifecycleAction},
			},
		}
	}

	if p.KeepLast > 0 {
		return []ecr.GetLifecyclePolicyDocumentRule{{
			Priority: 1,
			Description: stringPtr(fmt.Sprintf(
				"Keep the last %d images (any tag status)", p.KeepLast)),
			Selection: ecr.GetLifecyclePolicyDocumentRuleSelection{
				// "any", not "tagged": a manifest list and its platform children
				// must age out together, and no pattern may gate the rule.
				TagStatus:   "any",
				CountType:   lifecycleCountType,
				CountNumber: p.KeepLast,
			},
			Action: &ecr.GetLifecyclePolicyDocumentRuleAction{
				Type: lifecycleAction,
			},
		}}
	}

	return nil
}

// DefaultPreviewECRLifecycle is the retention for snapshot registries
// (the development account): keep a deep but bounded history.
//
// 750 was chosen to keep as much as practical while ending unbounded growth —
// one development account accumulated 42.7 GB in a single day at the observed build cadence.
func DefaultPreviewECRLifecycle() ECRLifecyclePolicy {
	return ECRLifecyclePolicy{KeepLast: 750}
}

// DefaultStableECRLifecycle is the retention for release registries: none.
//
// Stable is append-only by decision — a released artifact is never deleted, so
// that a rollback target cannot vanish. Immutable tags are the companion
// guarantee, set at repository creation rather than here.
func DefaultStableECRLifecycle() ECRLifecyclePolicy {
	return ECRLifecyclePolicy{KeepLast: 0}
}

// ConfigureLifecycle applies the retention policy to an ECR repository.
func ConfigureLifecycle(
	c *pulumi.Context,
	logger *slog.Logger,
	awsProvider *aws.Provider,
	repository *ecr.Repository,
	resourceName string,
	policy ECRLifecyclePolicy,
) error {
	ctx := c.Context()

	if err := policy.Validate(); err != nil {
		return err
	}

	rules := policy.rules()
	if len(rules) == 0 {
		logger.InfoContext(ctx, "skipping lifecycle policy (append-only mode)",
			slog.String("repository", resourceName),
		)
		return nil
	}

	if err := putLifecyclePolicy(c, awsProvider, repository, resourceName, rules); err != nil {
		return err
	}

	logger.InfoContext(ctx, "lifecycle policy applied",
		slog.String("repository", resourceName),
		slog.Int("keep_last", policy.KeepLast),
		slog.Int("max_age_days", policy.MaxAgeDays),
	)

	return nil
}

// putLifecyclePolicy renders the rules and attaches them to the repository.
func putLifecyclePolicy(
	c *pulumi.Context,
	awsProvider *aws.Provider,
	repository *ecr.Repository,
	resourceName string,
	rules []ecr.GetLifecyclePolicyDocumentRule,
) error {
	document, err := ecr.GetLifecyclePolicyDocument(c, &ecr.GetLifecyclePolicyDocumentArgs{
		Rules: rules,
	}, pulumi.Provider(awsProvider))
	if err != nil {
		return fmt.Errorf("generate lifecycle policy document: %w", err)
	}

	_, err = ecr.NewLifecyclePolicy(c, resourceName, &ecr.LifecyclePolicyArgs{
		Repository: repository.Name,
		Policy:     pulumi.String(document.Json),
	}, pulumi.Provider(awsProvider))
	if err != nil {
		return fmt.Errorf("create lifecycle policy: %w", err)
	}

	return nil
}

// stringPtr returns a pointer to the given string
func stringPtr(s string) *string {
	return &s
}
