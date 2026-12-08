---
title: "Default to concise human CLI summaries with explicit verbose detail"
date: 2026-12-08
status: accepted
implementation: implemented
summary: "Select actionable human summaries by default and additional safe detail with an inherited verbose flag, preserving machine contracts and lifecycle semantics."
tags: [cli, presentation, compatibility]
supersedes: []
superseded_by: []
related: [/docs/adr/20261027T183153280Z-use-framework-parsing-and-preserve-truthful-cli-results.md]
tracking: ["https://github.com/octacian/backlot/issues/208"]
implemented_by: ["https://github.com/octacian/backlot/pull/217"]
---

# Default to concise human CLI summaries with explicit verbose detail

## Context and Problem Statement

Human commands mix actionable results with operation, executable and provenance
detail, making ordinary results hard to scan. Some detailed human views currently
print indented JSON. Operators still need complete failure and recovery information,
and machine consumers depend on existing finite and streamed contracts.

## Considered Options

- Keep existing output: no compatibility change, but ordinary results remain noisy.
- Summarize only common lifecycle commands: smaller change, but leaves detail
  selection inconsistent across commands.
- Select command-specific summaries with an inherited verbose flag: one explicit
  convention while retaining detailed inspection without changing runtime behavior.

## Decision Outcome

Human output defaults to command-specific actionable summaries. An inherited
singleton `--verbose` (`-v`) includes additional safe observational and provenance
detail. The CLI reference documents each command's default and verbose choices.
Use the existing framework parser and typed result renderers rather than a new
parser or generic rendering framework.

Both modes retain material failures, uncertainty, ownership warnings, incomplete
evidence, blockers and recovery guidance. Preserve independent application exits,
orchestration, collection and cleanup outcomes, last-observed qualifications,
destructive review scope and selected-state-directory recovery commands. Successful
declared startup details remain visible; verbosity grants no disclosure authority.

Verbosity is a foreground presentation choice. It changes neither JSON/NDJSON,
raw schemas, license bytes, completion scripts or MCP protocol, nor execution,
observation, cancellation, secret retrieval or persistence semantics. Dedicated
service and interactive consent flows keep their existing contracts. Select detail
before writing; retain escaping and output-write failure handling on both streams.

### Consequences

Human output changes compatibility for callers that scrape it; machine consumers
should use the existing structured modes. Each renderer must deliberately classify
detail and preserve actionable failures, including commands that currently use
indented JSON as human output. Verbose detail remains bounded by the existing
result and pagination, not extra reads. This adds no state, API, dependency,
background work or lifecycle owner. Colour, layout and attachment changes remain
separate decisions.
