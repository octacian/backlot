# Go practices

## Packages and files

Group substantial systems by domain or responsibility. Keep executable entry
points under `cmd/`, implementation packages under `internal/`, and the shared
versioned wire contract under `api/`. Introduce packages as real behavior arrives.
Avoid broad `models`, `services`, `helpers`, or `utils` dumping grounds.

Within a package, group a type and its related behavior together. Split files
when responsibilities become distinct; do not split every method into its own
file. Match existing naming, errors, and public/private boundaries. Constructors
should make validation and side effects apparent; keep in-memory validation
separate from external resource allocation where practical.

Keep CLI actions and HTTP handlers thin. Put lifecycle decisions in package
APIs reusable by those adapters. Share contracts instead of copying struct
definitions or maintaining parallel field lists.

## Reuse and interfaces

Follow the [dependency policy](contributing.md). Prefer existing helpers and
libraries to a new implementation. Introduce a helper for a repeated invariant
or meaningful operation, not simply to shorten a line.

Accept the narrowest interface the consumer needs. Define interfaces near the
consumer when substitution is useful. Do not wrap every library in a mirrored
interface or introduce a provider framework for hypothetical implementations.
Keep persistence and operating-system boundaries explicit enough to exercise
failure and recovery behavior.

## Errors and concurrency

Return errors with useful operation context and preserve causes with `%w`.
Use `errors.Is` and `errors.As` for classification. Keep test exit status,
infrastructure failure, collection failure, and cleanup failure distinguishable.
Do not silently convert partial failures into success.

Pass `context.Context` explicitly into cancellable operations. Background work
must have an owner, cancellation path, and join/shutdown path. Use established
coordination primitives such as `errgroup` when appropriate. Avoid untracked
goroutines. Stop consumers before releasing resources they can still access;
honor a defined shutdown budget and report unfinished work.

## Documentation

Document all handwritten exported fields, functions, types, variables and constants
with GoDoc comments beginning with the identifier and using complete sentences.
Document unexported helpers when their preconditions, side effects, or behavior are not
obvious. Explain intent, invariants, ownership, and surprising ordering in complex
code; avoid narrating syntax.

Package documentation states purpose, ownership and boundaries.
Use `invariant:`, `authz:` and `shortcut: <limit>, <when to upgrade>` when they
clarify durable constraints or bounded debt. Every TODO needs an issue URL; review
tagged comments when their code changes. Document generated contracts at their
source and regenerate rather than editing output. Keep public behavior, error
cases and cancellation semantics current when implementations change.

## Shared contracts

Follow [the shared API contract](architecture.md#shared-api). Both client and
server marshal/unmarshal the same named Go types. Validate decoded values;
static Go typing does not validate untrusted JSON. Avoid `map[string]any` and
anonymous structs as endpoint contracts. Keep internal persistence and secret
values out of wire types unless the endpoint explicitly exposes them.

## CLI adapters

Use the pinned urfave/cli built-in parser and inherit the root `--json`. Register
options on their implementing commands, use `OnlyOnce` for singleton flags, and
mark repeatable flags explicitly. Do not add manual parsing, public
`SkipFlagParsing`, raw-argument scans, reordering or delimiter-position recovery.
Validate cardinality, option applicability and lifetime rules before effects.
Test Backlot command construction and semantics; trust upstream parser guarantees.

Install usage hooks on leaves and groups. When JSON is recognized, emit one typed
`invalid_arguments` error without automatic help on stdout or rejected values.
Main owns process exits and the final stderr diagnostic; suppress framework
duplicates. The [CLI reference](cli.md#cli-invocation-and-results) defines
framing, text exceptions and errors before JSON recognition.

Retain only validated snapshots matching the accepted identity/attempt. Preserve
independent outcomes and drift; label retained failure results as last observed
and strip private capabilities and hydrated startup values. Reject presentation
errors on daemon wire snapshots and never persist them. Missing mutation replies
mean unknown acceptance/completion, not permission to retry. See the
[decision](adr/20261027T183153280Z-use-framework-parsing-and-preserve-truthful-cli-results.md).

## Human CLI styles

Select visible facts in typed CLI renderers before styling. Use CLI-local
`humanSpan` roles and the shared destination renderer; never classify rendered
prefixes, prose, URLs or secret values. Keep labels bold, ordinary prose/values
and paths in the terminal default, URLs underlined cyan, recommended commands
bold cyan, opaque identities magenta, informational states cyan, successful
outcomes green, warnings/uncertainty yellow and failures red. Use ordinary ANSI
colours without backgrounds, dim text, emojis or generated hyperlinks. Explicit
words and labels must carry every distinction when colour is disabled.

Style independent facts separately: application success does not establish
successful collection or cleanup. Pass whole fields as plain text; escape controls
and invalid UTF-8 before adding renderer-owned ANSI. Measure escaped plain text,
never ANSI bytes. Trusted layout owns line breaks. Human log payloads stay neutral;
known metadata may carry roles. Disclosure remains the responsibility of the existing typed renderer, not a style or verbosity setting.

Resolve colour against each actual destination, preserving lifecycle writer
serialization. Auto requires a TTY, a non-dumb TERM and empty NO_COLOR; explicit
always overrides these checks, and never disables colour. Keep machine and raw
outputs outside this boundary, including schemas, licences, completion and MCP;
private terminal editors retain their byte ownership. Help and final diagnostics
use the same palette. Propagate write failures and retain main's single final
diagnostic and exit ownership. See the [CLI reference](cli.md#terminal-presentation-and-completion).

Use the shared pure table, field, list and block layouts with a thin I/O adapter.
Comparable records use borderless tables with two spaces between columns only
when every complete escaped cell fits the actual destination width. Otherwise
use indented labelled records; never shorten identities, omit columns or truncate
failures to fit. Unknown width, nonterminal destinations and dumb terminals use
plain labelled records without an assumed width. Colour forcing does not enable
tables. Long tokens can wrap at the terminal edge. Sample width for each finite
unit or newly appended event; append-only output does not own a resize watcher or
repaint earlier output. An attached screen renderer owns its screen lifecycle.

Render sets as ASCII `- ` lists, code/configuration and log payload lines as
indented blocks, and empty collections explicitly. Preserve declaration order;
sort map keys. Keep application newlines escaped inside fields, except for the
existing log-payload splitting with repeated record provenance. Explicit typed
views select facts; do not flatten JSON or infer semantics from rendered prose.

Reuse the existing layouts and `golang.org/x/term` rather than add a table or TUI
library: fitting complete cells and falling back to labelled records need no
wrapping engine, screen state or event loop. Standard-library `text/tabwriter`
aligns text but supplies neither the fit decision nor the lossless fallback.
Conservative Unicode cell budgets may choose labelled records earlier; they
preserve complete values without adding a grapheme-width dependency.

Attached presentation is the single owner of both streams when they share a
usable terminal. Consume typed attached records and the shared semantic layouts;
keep renderer-owned cursor controls in its dedicated sink, never application
text or another spinner. Resize reflows the transient authorized view without
private reads. Wrap complete fields, or explicitly fall back to complete plain
output when terminal height cannot fit the footer and logs. Restore the scrolling
region and styles before final diagnostics. Input and runtime authority remain
with the lifecycle coordinator; a legend describes only controls it supplies.
