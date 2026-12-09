package registry

import (
	"errors"
	"fmt"
	"strings"

	"github.com/pulumi/pulumi-aws/sdk/v7/go/aws/ecr"
)

type (
	// ECRLifecycleRule is one rule of an explicit ECR lifecycle policy, for a
	// repository whose retention the kind's default does not fit. Its action
	// is always "expire".
	//
	// A rule keyed to a tag pattern matches nothing, and reports no error,
	// once the tags change shape (see ECRLifecyclePolicy). Keep an "any" rule
	// last, so the repository stays bounded when that happens.
	ECRLifecycleRule struct {
		// Priority orders the rules, lowest first. Unique within a policy.
		Priority int `yaml:"priority"`
		// Description is optional.
		Description string `yaml:"description,omitempty"`
		// TagStatus is "tagged", "untagged" or "any".
		TagStatus string `yaml:"tag_status"`
		// TagPatterns (wildcards) or TagPrefixes select the images of a
		// "tagged" rule: exactly one of the two. Other rules take neither.
		TagPatterns []string `yaml:"tag_patterns,omitempty"`
		TagPrefixes []string `yaml:"tag_prefixes,omitempty"`
		// CountType is "imageCountMoreThan" or "sinceImagePushed".
		CountType string `yaml:"count_type"`
		// CountNumber is a number of images, or of days for
		// "sinceImagePushed".
		CountNumber int `yaml:"count_number"`
	}

	// ECRLifecycleRules is a whole lifecycle policy, stated rule by rule.
	ECRLifecycleRules []ECRLifecycleRule
)

const (
	tagStatusTagged   = "tagged"
	tagStatusUntagged = "untagged"
	tagStatusAny      = "any"

	// maxTagPatternWildcards is ECR's limit per tag pattern.
	maxTagPatternWildcards = 4
)

// Validate refuses what ECR would refuse at apply time: a policy with no
// rules, a repeated priority, a "tagged" rule without exactly one tag list, a
// tag list on another rule, a second "untagged" or "any" rule, or an "any"
// rule that does not have the highest priority number.
func (rules ECRLifecycleRules) Validate() error {
	if len(rules) == 0 {
		return errors.New("lifecycle: a rule list needs at least one rule")
	}

	priorities := make(map[int]bool, len(rules))
	statuses := make(map[string]int, len(rules))
	highest, anyPriority := 0, 0

	for _, r := range rules {
		if err := r.validate(); err != nil {
			return fmt.Errorf("lifecycle: rule %d: %w", r.Priority, err)
		}

		if priorities[r.Priority] {
			return fmt.Errorf("lifecycle: priority %d is used twice", r.Priority)
		}

		priorities[r.Priority] = true
		statuses[r.TagStatus]++
		highest = max(highest, r.Priority)

		if r.TagStatus == tagStatusAny {
			anyPriority = r.Priority
		}
	}

	for _, status := range []string{tagStatusUntagged, tagStatusAny} {
		if statuses[status] > 1 {
			return fmt.Errorf("lifecycle: only one %q rule is allowed", status)
		}
	}

	if anyPriority != 0 && anyPriority != highest {
		return fmt.Errorf("lifecycle: the %q rule (priority %d) must have the highest priority number (%d)", tagStatusAny, anyPriority, highest)
	}

	return nil
}

// validate checks one rule on its own.
func (r ECRLifecycleRule) validate() error {
	if r.Priority < 1 {
		return errors.New("priority must be 1 or more")
	}

	if r.CountNumber < 1 {
		return errors.New("count number must be 1 or more")
	}

	if r.CountType != lifecycleCountType && r.CountType != lifecycleCountTypeSincePushed {
		return fmt.Errorf("count type %q is neither %q nor %q", r.CountType, lifecycleCountType, lifecycleCountTypeSincePushed)
	}

	switch r.TagStatus {
	case tagStatusTagged:
		if (len(r.TagPatterns) == 0) == (len(r.TagPrefixes) == 0) {
			return errors.New("a tagged rule needs tag patterns or tag prefixes, and not both")
		}
	case tagStatusUntagged, tagStatusAny:
		if len(r.TagPatterns) > 0 || len(r.TagPrefixes) > 0 {
			return fmt.Errorf("an %q rule takes no tag patterns or prefixes", r.TagStatus)
		}
	default:
		return fmt.Errorf("tag status %q is not tagged, untagged or any", r.TagStatus)
	}

	for _, pattern := range r.TagPatterns {
		if pattern == "" || strings.Count(pattern, "*") > maxTagPatternWildcards {
			return fmt.Errorf("tag pattern %q is empty or has more than %d wildcards", pattern, maxTagPatternWildcards)
		}
	}

	for _, prefix := range r.TagPrefixes {
		if prefix == "" {
			return errors.New("empty tag prefix")
		}
	}

	return nil
}

// documentRules is the policy as the provider's document data source takes it.
func (rules ECRLifecycleRules) documentRules() []ecr.GetLifecyclePolicyDocumentRule {
	out := make([]ecr.GetLifecyclePolicyDocumentRule, 0, len(rules))

	for _, r := range rules {
		rule := ecr.GetLifecyclePolicyDocumentRule{
			Priority: r.Priority,
			Selection: ecr.GetLifecyclePolicyDocumentRuleSelection{
				TagStatus:       r.TagStatus,
				TagPatternLists: r.TagPatterns,
				TagPrefixLists:  r.TagPrefixes,
				CountType:       r.CountType,
				CountNumber:     r.CountNumber,
			},
			Action: &ecr.GetLifecyclePolicyDocumentRuleAction{Type: lifecycleAction},
		}

		if r.Description != "" {
			rule.Description = stringPtr(r.Description)
		}

		if r.CountType == lifecycleCountTypeSincePushed {
			rule.Selection.CountUnit = stringPtr(lifecycleCountUnitDays)
		}

		out = append(out, rule)
	}

	return out
}
