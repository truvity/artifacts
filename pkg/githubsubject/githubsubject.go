// Package githubsubject looks up the numeric ids GitHub signs into a
// repository's OIDC subject and states a registry.ReleaseConfig's subject
// prefixes from them, so that the caller keeps no copy of an id.
//
// It composes ONE form, the immutable-identifier one,
// "repo:<owner>@<owner id>/<repo>@<repo id>". A repository GitHub still signs
// by name takes a stated subject_prefix instead: a role trusting the wrong
// form matches no token. pkg/registry never composes a prefix; using this
// package is the caller's statement that every repository it names is signed in
// the immutable form (registry.CheckReleaseSubjects verifies that against
// GitHub).
//
// The lookups are data sources of the GitHub provider, so the program needs a
// credential for it (the provider's own, or a provider given as an invoke
// option). It is a package of its own so that pkg/registry does not link the
// GitHub provider.
package githubsubject

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/pulumi/pulumi-github/sdk/v6/go/github"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"

	"github.com/truvity/artifacts/pkg/registry"
)

// IDs are the numeric ids of one owner and of repositories it owns. Lookup
// asks GitHub for them; a caller that has them from elsewhere (another stack's
// outputs) builds the struct itself.
type IDs struct {
	// Owner is the login of the organization (or user).
	Owner string
	// OwnerID is its numeric id.
	OwnerID int64
	// Repositories are the numeric ids by repository name, without the owner.
	Repositories map[string]int64
}

// Prefix is the head of the OIDC subject GitHub signs for repo ("owner/name"),
// which must be a repository of ids.Owner with a known id.
func (ids IDs) Prefix(repo string) (string, error) {
	name, err := nameOf(ids.Owner, repo)
	if err != nil {
		return "", err
	}

	if ids.OwnerID <= 0 {
		return "", fmt.Errorf("no id for the owner %q", ids.Owner)
	}

	id := ids.Repositories[name]
	if id <= 0 {
		return "", fmt.Errorf("no id for the repository %s", repo)
	}

	return fmt.Sprintf("repo:%s@%d/%s@%d", ids.Owner, ids.OwnerID, name, id), nil
}

// nameOf is the name of repo ("owner/name"), which must be owner's: ids are
// kept by name, so a repository of another owner would answer for a namesake.
func nameOf(owner, repo string) (string, error) {
	o, name, ok := strings.Cut(repo, "/")
	if !ok || owner == "" || o != owner || name == "" {
		return "", fmt.Errorf("repository %q is not %s/<name>: one lookup covers one owner", repo, owner)
	}

	return name, nil
}

// Lookup asks GitHub for the id of owner and of each repository
// ("owner/name"). The owner is read with the `user` data source, which answers
// for an organization login with its numeric id.
func Lookup(ctx *pulumi.Context, owner string, repos []string, opts ...pulumi.InvokeOption) (IDs, error) {
	names := make([]string, len(repos))

	for i, repo := range repos {
		name, err := nameOf(owner, repo)
		if err != nil {
			return IDs{}, err
		}

		names[i] = name
	}

	user, err := github.GetUser(ctx, &github.GetUserArgs{Username: owner}, opts...)
	if err != nil {
		return IDs{}, fmt.Errorf("look up the owner %s on GitHub: %w", owner, err)
	}

	ownerID, err := strconv.ParseInt(user.Id, 10, 64)
	if err != nil || ownerID <= 0 {
		return IDs{}, fmt.Errorf("GitHub gave no numeric id for the owner %s (%q)", owner, user.Id)
	}

	ids := IDs{Owner: owner, OwnerID: ownerID, Repositories: map[string]int64{}}

	for i, repo := range repos {
		r, err := github.LookupRepository(ctx, &github.LookupRepositoryArgs{FullName: pulumi.StringRef(repo)}, opts...)
		if err != nil {
			return IDs{}, fmt.Errorf("look up the repository %s on GitHub: %w", repo, err)
		}

		if r.RepoId <= 0 {
			return IDs{}, fmt.Errorf("GitHub gave no id for the repository %s", repo)
		}

		ids.Repositories[names[i]] = int64(r.RepoId)
	}

	return ids, nil
}

// SourceRepositories are the repositories whose tags the release roles of
// release trust: the shared source repository and every override's, each once,
// sorted.
func SourceRepositories(release *registry.ReleaseConfig) []string {
	repos := []string{release.SourceRepo}

	for _, o := range release.Overrides {
		if o.SourceRepo != "" {
			repos = append(repos, o.SourceRepo)
		}
	}

	slices.Sort(repos)

	return slices.Compact(repos)
}

// Apply sets the subject_prefix of release and of every override that names a
// source repository, replacing what was stated. A source repository of another
// owner than ids.Owner is refused.
func Apply(release *registry.ReleaseConfig, ids IDs) error {
	prefix, err := ids.Prefix(release.SourceRepo)
	if err != nil {
		return fmt.Errorf("release: %w", err)
	}

	release.SubjectPrefix = prefix

	for _, name := range slices.Sorted(maps.Keys(release.Overrides)) {
		o := release.Overrides[name]
		if o.SourceRepo == "" {
			continue
		}

		if o.SubjectPrefix, err = ids.Prefix(o.SourceRepo); err != nil {
			return fmt.Errorf("release override %s: %w", name, err)
		}

		release.Overrides[name] = o
	}

	return nil
}

// Resolve is Lookup of SourceRepositories, for the owner of the shared source
// repository, followed by Apply. A nil release has nothing to resolve.
func Resolve(ctx *pulumi.Context, release *registry.ReleaseConfig, opts ...pulumi.InvokeOption) error {
	if release == nil {
		return nil
	}

	owner, _, ok := strings.Cut(release.SourceRepo, "/")
	if !ok {
		return errors.New(`release.source_repo is required, as "owner/name"`)
	}

	ids, err := Lookup(ctx, owner, SourceRepositories(release), opts...)
	if err != nil {
		return err
	}

	return Apply(release, ids)
}
