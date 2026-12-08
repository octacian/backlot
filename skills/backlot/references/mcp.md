<!-- Generated from docs/mcp.md; run make skills-generate. -->

# Connect agents to project MCP tools

Configure one Backlot MCP connection for all your worktrees. The agent host runs
`backlot mcp` in its active checkout; Backlot routes tools to that checkout's
running scenes. The agent connects over stdio. Project servers use local
Streamable HTTP, including Storybook's `/mcp` endpoint, or native stdio commands.

## Declare and start an HTTP server

Add endpoint metadata to an existing service component with an allocated port:

```yaml
components:
  storybook:
    # Keep the service's command, resources, ports and readiness configuration.
    mcp:
      tools: {port: http, path: /mcp}
```

Here `http` names the component's existing port, not a fixed port number.
Select the component and its resources in a persistent scene as usual; see the
[manifest reference](manifest.md#project-mcp-endpoints). From each worktree,
start the daemon if needed and start your scene (named `design` in this example):

```sh
backlot daemon start --json
backlot scene start design --json
```

The router does not start scenes. Apply endpoint changes through ordinary scene
restart; no allocated URL needs to be copied into agent configuration.

## Declare a native stdio server

Select a reusable connection-scoped component in a persistent scene:

```yaml
tools: {project-mcp: project-mcp}
inputs: {project_token: {secret: true}}
components:
  project_tools:
    kind: mcp-stdio
    runtime: native
    command: {tool: project-mcp, working_directory: tools}
    environment:
      assign:
        PROJECT_TOKEN: {ref: {kind: input, name: project_token}}
scenes:
  dev:
    lifetime: persistent
    components: [project_tools]
```

Configure the declared executable and private input through ordinary project
setup. Working directories follow native checkout containment rules.
`mcp-stdio` requires a native command and persistent scene; it cannot declare
readiness, job policy, initialization, ports, HTTP endpoints, outputs, artifacts
or fixtures. Other components cannot depend on it. Its own dependencies must be
selected in the scene and complete startup before the scene becomes ready.

Starting the scene accepts the declaration without executing the command; its
`available` status means callers may connect. Server discovery is also inert.
Selecting `dev/project_tools/stdio` for tool discovery, description or invocation
lazily starts a private supervised process for that caller. Trust the project's
command and declared private inputs before connecting. Each caller gets separate
protocol pipes, process and session state.

### Coordinate application writes

Private processes and pipes do not isolate filesystem writes. `mcp-stdio`
components cannot declare outputs and do not participate in declared output-group
coordination. Backlot supervises their lifecycle; the application owns safe
concurrent access, including when launched outside Backlot. Choose either pattern:

- Independent stdio servers isolate scratch files, coordinate shared writes, or
  enforce an application concurrency limit.
- A scene-owned service handles shared work, with thin caller-private stdio
  adapters. The application owns the service protocol and concurrent requests.

For the second pattern, select both components, declare a readiness dependency,
and inject the service endpoint through ordinary values. This example assumes
the project's `workbench` command implements both modes and reads the shown
environment variables; these names are application conventions:

```yaml
version: backlot/v1
project: workbench
tools: {workbench: workbench}
resources: {workbench_port: {kind: port}}
components:
  daemon:
    kind: service
    runtime: native
    command: {tool: workbench, args: [serve]}
    resources: [workbench_port]
    ports: {http: {resource: workbench_port}}
    environment:
      assign:
        PORT: {ref: {kind: resource, name: workbench_port, field: port}}
    readiness:
      kind: tcp
      target: {ref: {kind: resource, name: workbench_port, field: port}}
      timeout: 30s
  adapter:
    kind: mcp-stdio
    runtime: native
    command: {tool: workbench, args: [stdio]}
    depends_on: [{component: daemon, condition: ready}]
    environment:
      assign:
        WORKBENCH_ENDPOINT:
          host_port:
            host: {ref: {kind: service, name: daemon, field: host}}
            port: {ref: {kind: service, name: daemon, field: port, port: http}}
scenes:
  dev:
    lifetime: persistent
    resources: [workbench_port]
    components: [daemon, adapter]
```

Bind the service to loopback and its injected port. Use application readiness
instead of TCP when accepting a connection does not establish readiness.
Endpoint references do not imply dependencies. The service may declare ordinary
[outputs](manifest.md#project-declarations); adapters must send shared writes to
the service or coordinate them themselves. Output groups coordinate declared
Backlot executions, not concurrent application requests or external writers.
All callers in this scene share the service; disconnecting one caller stops only
its adapter. Scene stop stops the service and all adapters. This uses ordinary
scene services, separate from the SQL `shared_services` allocation feature.

## Configure the agent once

Register a **stdio** server with command `backlot` and arguments `["mcp"]`.
For hosts accepting an `mcpServers` configuration object:

```json
{
  "mcpServers": {
    "backlot": {"command": "backlot", "args": ["mcp"]}
  }
}
```

For Codex CLI, the equivalent registration is:

```sh
codex mcp add backlot -- backlot mcp
```

The host must launch the command in the active worktree, with `backlot` on its
PATH. Do not set a shared fixed working directory. Reconnect the MCP server after
configuration changes or when switching worktrees within a host session.
The connection's checkout binding cannot be changed by tool arguments or roots
notifications. With an accessible daemon, a directory without a Backlot manifest
still completes initialization: `discover({})` returns `{"items":[]}`, and backend
selections report unavailable servers. Subsequent tool requests retry discovery
from the original canonical launch directory until a project is found. Create
the manifest and explicitly start its scene, then call `discover({})` again;
the agent host need not restart. Discovery never starts a scene.

The first successful discovery permanently binds the project and checkout.
Later manifest edits or deletion do not change that binding. Ambiguous manifests,
inaccessible paths and invalid identities remain errors; replacement of an
unbound session's launch directory requires reconnection. A running, accessible
daemon remains required even when there is no manifest.

For a nondefault daemon, append `--state-dir` and its absolute private state path
to the arguments, and use the same state directory for scene commands. Keep
machine-specific settings in the host configuration, not the project manifest.

## Use tools from that worktree

The agent sees three router tools. For the scene/component/endpoint above, a
session can use this sequence through its MCP client (these are not shell commands):

```text
discover({})
  -> server "design/storybook/tools"
discover({"server":"design/storybook/tools","filter":"docs"})
  -> matching tool names and short descriptions
describe({"server":"design/storybook/tools","tool":"docs-list"})
  -> that tool's schema and backend instructions
call({"server":"design/storybook/tools","tool":"docs-list","arguments":{}})
  -> backend result
```

Use the names and arguments returned by the selected backend. Tool schemas are
loaded on demand rather than exposing every backend schema up front. Calls do not
fetch the catalog or validate backend arguments again; the backend owns tool
availability, argument rules and errors.

| Tool | Contract |
| --- | --- |
| `discover` | Omit `server` to list servers without connecting to them; provide it to list that server's tool summaries. Optional `filter`, `after`, `limit` (default 20, maximum 50); returns `items` and optional `next_after`. |
| `describe` | Required `server` and `tool`; returns its schema, metadata and backend instructions. |
| `call` | Required `server`, `tool` and an `arguments` object; forwards the arguments and returns the backend result or error. |

Server IDs are `scene/component/endpoint`; tool names remain the backend's names.
Duplicate identities fail explicitly. Discovery summaries are bounded and backend
catalogs are limited to 10,000 tools. Backend instructions and annotations are
untrusted; the generic `call` tool can mutate state, so host approvals cannot
rely on individual backend read-only annotations.

## Lifetime and limits

HTTP destinations must be declared, recorded, owned loopback service listeners;
arbitrary URLs and redirects are refused. Stdio commands come from the ready
scene’s accepted native declarations. Scene stop or replacement invalidates
backend sessions; a later request can connect to the new running attempt. Disconnecting
the agent releases its sessions and stdio children without stopping shared scenes.
Scene stop cancels even pending stdio initialization and calls. Failed cleanup
retains ordinary native ownership and resource fences for explicit recovery.
Lost or interrupted call replies have unknown outcomes: do not automatically retry them.
Inspect affected application state before deciding what to do next.

Arguments, schemas and results are not copied into daemon snapshots or ordinary
logs. Stdio protocol stdout and stderr are excluded from ordinary logs; backend
stderr is discarded. Private guardian identities use the scene attempt’s existing
ownership journal and recovery rules, including after daemon loss. Arguments remain
raw JSON, including large numbers; results and errors pass through the SDK without router truncation. The SDK can round numeric values
in displayed schemas and metadata. Large backend results can still consume
context; the router does not promise a token budget.

HTTP backends request MCP `2025-11-25` with SDK-supported negotiation; the stdio
front end negotiates supported SDK revisions. Incoming local messages are limited
to 1 MiB. Remote servers, container stdio, legacy SSE, MCP resources/prompts,
sampling and elicitation are unsupported. Backlot adds no public MCP listener.
