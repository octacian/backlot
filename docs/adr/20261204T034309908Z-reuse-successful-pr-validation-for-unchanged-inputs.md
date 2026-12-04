---
title: "Reuse successful PR validation for unchanged inputs"
date: 2026-12-04
status: proposed
implementation: in-progress
summary: "Reuse actual successful PR gates only for unchanged tested base and relevant merge-tree inputs, with ordinary execution whenever evidence is uncertain."
tags: [ci, validation]
supersedes: []
superseded_by: []
related: []
tracking: ["https://github.com/octacian/backlot/issues/194"]
implemented_by: ["https://github.com/octacian/backlot/pull/195"]
---

# Reuse successful PR validation for unchanged inputs

## Context and Problem Statement

PR-wide path detection correctly selects gates for all changes against the base,
but also repeats completed runtime checks after prose-only updates. Go's build
cache does not avoid runtime execution, and test-result caching cannot reliably
track separately built binaries and external services.

## Considered Options

- Keep repeating selected gates: simplest, with avoidable runner cost.
- Cache tasks with Turbo: adds toolchain and input declarations without solving
  external-runtime evidence or commit-specific release outputs.
- Reuse successful GitHub Actions evidence for unchanged PR inputs: uses existing
  workflows and read-only APIs without another cache or service.

## Decision Outcome

Retain path selection and add conservative, PR-only validation reuse. A selected
workflow may omit heavy jobs only when a prior run of that same workflow and PR
actually completed every required heavy job successfully, the tested base commit
is identical, and relevant files in its tested merge tree are unchanged. Compare
file names, modes and contents, including additions, deletions, workflows,
validation scripts and documentation consumed by generators or runtime tests.

Use the local reusable changed-paths workflow's exact referenced commit from the
Actions run API to locate the prior tested merge commit. Verify the reference's
repository, workflow path and PR merge ref, fetch that immutable commit, and
verify its parents against the current base and the run-bound head SHA, rather
than mutable PR metadata. Run metadata and Git objects jointly establish identity;
overall workflow success alone does not establish executed validation.

Consider the newest relevant run and its latest attempt. Bind job evidence to
that attempt; a newer failed, cancelled or incomplete run for the same workflow,
PR, base and relevant inputs prevents reuse of an older success. Skipped jobs
and reused runs cannot become fresh success evidence. Bound history lookup;
missing, expired, inconsistent or inaccessible evidence runs the ordinarily
selected jobs.

Keep existing required-check names and report reuse with a link to the original
run. A force-validation PR label triggers validation and disables reuse. Docs
validation always runs. Main pushes, release packaging and tag verification keep
their existing execution policy because archives embed commit identity and time.

### Consequences

The selector gains read-only Actions access and a small Git/API decision script;
there is no new persistence, writer, service or runtime dependency. GitHub retains
the evidence; unavailable history only loses the optimization. Maintainers must
keep gate identities and executable inputs aligned with workflow changes, and
test predicates whose failure could silently omit validation. Existing uncached
runtime gates remain authoritative when they run. Reuse proves unchanged inputs
against earlier successful execution, not fresh observation of runner or provider
state; force validation and normal main execution remain available for that need.
