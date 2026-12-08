# 0002. The registry program moves here, helpers first

Status: accepted, 2026-12-09.

## Context

A company that publishes through this module still writes a program around it:
which projects get a release role, which grants that role carries, how the OIDC
subject is stated. Such programs start as copies of one another and drift. A fix
or a new kind of grant reaches only the copy it was written in.

For the first consumer to switch, about 450 lines of its program would move (an
estimate). No other consumer has agreed to switch.

## Decision

The shared registry program moves into this module, in stages, starting with the
helpers it is built from:

- the OIDC subject lookup (`pkg/githubsubject`);
- the project release role (`registry.DeployProjectReleaseRole`);
- the Lambda-archive put grant (`registry.DeployArchivePutGrant`);
- the pull-through grant (`ecrcache.DeployPullThroughGrant`).

The program itself (the loop over projects and accounts) follows, in a package
of its own.

ADR 0001 stands. These are plain functions that register directly under the
caller's stack, with no component and no alias. The module loads no file: who
may publish, from which tags, to which repositories and with which grants are
all inputs. A consumer switches with an empty preview; one that is not empty
stops the switch.

What the module decides, and a caller therefore cannot, is the shape: the
resource and inline policy names (docs/contract.md), the actions in each policy,
and that the project release role trusts tags and never a branch.

## Costs

- **A release hop on every IAM change.** A change to publish trust or to a grant
  made here is a pull request, a release and a version bump in the consumer,
  where it was one pull request.
- **Review moves away from the apply.** The change is reviewed in a public
  library, not beside the roles it alters.
- **A version bump can change IAM**, so every bump needs a preview.
- **No copy is removed yet.** With one consumer, lines move; other programs keep
  theirs until they switch, and nothing promises they will.
- **The module requires the GitHub provider.** Only `pkg/githubsubject` imports
  it, but every consumer's module graph carries the requirement.
- **A prefix is composed here**, which `pkg/registry` refuses to do. It is
  confined to `pkg/githubsubject`, which a caller picks knowing that its
  repositories are signed by immutable id (docs/contract.md).

## The road not taken

**Stop after the helpers, and move the program only when a second consumer
commits to it.** That keeps most IAM changes one pull request away from the
stack that applies them, and spends nothing on a shared program with one user.
It was not chosen. The aim is the whole move, so that a new consumer or project
is rows of its own data rather than a copied program, and the costs above are
accepted for that. The aim is not yet shown.

If the program turns out to fit only its first consumer, the helpers still
stand on their own.
