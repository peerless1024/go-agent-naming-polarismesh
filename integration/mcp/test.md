English | [Chinese](test.zh_CN.md)

# MCP Metadata, Service Contract, Discovery and Pool

## Tests

- `TestMCPMetadataContractDiscoveryAndPool` verifies registration, contract
  reporting for two Tools, two Resources with the same display name, and one
  Prompt. It also verifies discovery and tool calls.
- `TestMCPContractLifecycle` verifies same-version updates, empty catalogs,
  version isolation, and instance deregistration.

See [e2e_test.go](e2e_test.go).

## Processes

| Process | Count | Purpose |
| --- | --- | --- |
| Prebuilt test binary | 1 | Starts the MCP Streamable HTTP server, registers metadata, collects and reports the Service Contract, discovers the instance, and invokes the tool |
| MCP server | In-process | Uses the real `trpc-mcp-go` Streamable HTTP handler and a loopback listener |
| Polaris | External | Supplied by `POLARIS_SERVER`; the test does not start a Polaris server |

There is no standalone MCP server or client process. The test keeps the server
and Pool in one process so the wire path, registry write, discovery, and
cleanup can be asserted deterministically.

## Services and Resources

| Resource | Value |
| --- | --- |
| Namespace | `go-agent-naming-e2e` by default |
| Service | `gan-e2e-<run-id>-mcp`, `gan-e2e-<run-id>-mcp-lifecycle` |
| Type | `MCP_SERVER` |
| Instances | One in the discovery test, several over the lifecycle test |
| Instance host | `127.0.0.1` |
| Business port | Random loopback MCP port |
| Instance protocol | `mcp-streamable-http` |
| Instance version | `1.0.0`, `2.0.0` |
| Metadata | `mcp-server-name`, `mcp-protocol-version`, `mcp-endpoint-path` |
| Endpoint path | `/mcp` |
| Service Contract | Type `mcp`, with interfaces, content digest, and exact Tool/Resource/Prompt payloads |

## Call Relationship

```text
test MCP server ─► start local MCP listener
        └─► WrapRegistry.Register ─► register MCP instance in Polaris
                                 └─► read local catalog ─► report contract

test ConsumerAPI / MCP Pool
        │
        ├─► Polaris Discover ─► MCP instance ─► tools/call(echo)
        │
        └─► ConsumerAPI.GetServiceContract ─► verify content, digest, and interfaces
test Console HTTP ─► read stored features by contract ID
```

The Pool independently discovers the MCP instance and calls the native
`echo` tool. The contract query is through `ConsumerAPI`, not through the
local MCP listener.

The test enables `provider.reportServiceContractEnable` before reporting so the
real `ProviderAPI.ReportServiceContract` path is exercised.

## Cases

### [case 1.1 metadata and registration]

The test creates an MCP_SERVER service, configures a static endpoint through
`PrepareRegistryConfig`, and registers the instance through `WrapRegistry`.

Expected: one healthy instance is visible with the MCP service name, protocol
version, endpoint path, and `mcp-streamable-http` protocol.

### [case 1.2 Contract collection and reporting]

The wrapper connects to the local MCP route after registration, lists Tools,
Resources, and Prompts, and reports a contract of type `mcp` through `ProviderAPI`.
The declarations include `echo` and `add` Tool input/output schemas, two
`guide` Resources with distinct URIs, and a required Prompt argument.

### [case 1.3 Pool discovery and Tool call]

Operation: create an adapter MCP Pool with a real `ConsumerAPI`, refresh it
until the instance is available, and call `echo` with value `integration`.

Expected: the tool result contains `mcp|<service>|integration`.

### [case 1.4 Contract query]

The SDK returns the content, SHA-1 digest, and interfaces. The test compares
each Tool, Resource, and Prompt ID, description, and JSON payload with the
declaration. The Console returns the same features by contract ID, and the test
compares their type, name, description, content, and enabled status.

### Contract lifecycle

- Deregister the instance, wait for it to disappear from SDK discovery, and
  verify the contract is still queryable.
- Register the same service and version with a changed tool. Verify the same
  contract ID has the new digest and feature list.
- Register the same version with an empty catalog and verify the stored digest
  and revision stay the same.
- Report version `2.0.0` and query both versions by their own contract keys.

## Verification

The test asserts:

- Instance metadata `mcp-server-name`, `mcp-protocol-version`, and
  `mcp-endpoint-path`.
- MCP instance protocol and health.
- Contract type, digest, and interfaces.
- Tools `echo` and `add` IDs, descriptions, input schemas, and output schemas.
- Both `guide` Resources' IDs, descriptions, URIs, and MIME types, including
  the first Resource's size. Polaris stores each under its URI and retains the
  display name in the declaration.
- Prompt `summary` ID, description, arguments, and required flag.
- Console feature type, name, description, content, and enabled status.
- Pool discovery and successful Tool call.
- Service type and ownership cleanup.

## Cleanup

`t.Cleanup` deregisters the instances, shuts down HTTP, and removes the
test-owned contracts and services. The shared namespace remains available.
Retained mode runs the discovery test and defers its cleanup until signalled.

## Run

Run from the adapter repository with a reachable Polaris server.

```bash
GOWORK=off POLARIS_SERVER=your-polaris-host \
  go test -tags=integration \
  -count=1 -v -timeout=10m ./integration/mcp
```
