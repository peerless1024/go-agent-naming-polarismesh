English | [Chinese](README.zh_CN.md)

# Agent Skill From Polaris

This directory contains two Agent examples plus the shared publish/client demos:

- `agent/`: the `trpc-agent-go` official-style example using `SkillMode=names`
  with one explicit published Skill and an LLM `skill_load` flow.
- `dynamic-agent/`: a deterministic Agent without an LLM using
  `SkillMode=mounted` and periodic refresh. It starts with no mounted Skills,
  answers `/skill-list` with `No skills`, and hot-reloads Skills mounted on its
  AI_AGENT service through Console or the management API without restarting.
- `publish/`: publishes the example Skill; `client/`: discovers and calls an
  Agent through Polaris.

The published Skill contains `SKILL.md`, a reference document, and a script.

## Prerequisites

- Go 1.21+.
- A Polaris deployment with Skill Registry and AI Agent `extended_metadata`
  mount support.
- An OpenAI-compatible model endpoint is required only by
  `examples/skill/agent`; `examples/skill/dynamic-agent` needs no LLM key.

```bash
export POLARIS_SERVER=your-polaris-host

# Required only by examples/skill/agent:
export OPENAI_API_KEY=your-key
export OPENAI_BASE_URL=https://your-openai-compatible-endpoint/v1
```

## Fixed Skill Agent (LLM)

```text
publish -> Polaris Skill Registry
agent   -> SkillAPI.Install -> installed files -> Runtime.SkillRepository
        -> llmagent.WithSkills -> skill_load -> A2A Server -> Polaris
```

Publish the Skill, start the Agent, and call it:

```bash
go run ./examples/skill/publish
go run ./examples/skill/agent
go run ./examples/skill/client
```

The Client asks for the Polaris greeting. The Agent should load
`polaris-greeting` and return the marker from the published `SKILL.md`.

`examples/skill/agent` uses `SkillMode=names` with one explicit reference:

```go
cfg.SkillMode = adapterconfig.SkillModeNames
cfg.SkillRefs = []adapterconfig.SkillRef{{
    Namespace: "go-agent-naming-examples",
    Name:      "polaris-greeting",
    Version:   "1.0.0",
}}
cfg.SkillCacheDir = "./.skill-cache"
```

`Prepare` calls the real Skill data plane, installs the pinned version, and
returns a `skill.Repository` passed directly to `llmagent.WithSkills(repo)`.

The adapter also supports `published` mode (page through every published Skill
in the namespace) and `mounted` mode (read `extended_metadata` from the
AI_AGENT service). The fixed Agent uses `names` so the installed set stays
isolated and reproducible.

## Dynamic Mount Agent (No LLM)

`examples/skill/dynamic-agent` starts with `SkillMode=mounted` and refreshes the
mounted Skills every `500ms` by default. It first ensures an empty AI_AGENT
service exists and then registers an instance; before mounting,
`/skill-list` returns `No skills`.

Terminal 1 publishes the example Skill (`polaris-greeting@1.0.0`):

```bash
go run ./examples/skill/publish
```

Terminal 2 starts the dynamic Agent:

```bash
go run ./examples/skill/dynamic-agent
```

Terminal 3 checks the initial listing:

```bash
go run ./examples/skill/client \
  -service trpc.polaris.examples.dynamic-skill-agent \
  -stream=false \
  -message "/skill-list"
# Expected: No skills
```

In Polaris Console, open namespace `go-agent-naming-examples`, find
`trpc.polaris.examples.dynamic-skill-agent`, and mount `polaris-greeting@1.0.0`
from the Skill Mount page (or write the same `extended_metadata` through
`AgentAPI.MountSkills` / the management API). The Provider keeps running; wait
one refresh interval and call:

```bash
go run ./examples/skill/client \
  -service trpc.polaris.examples.dynamic-skill-agent \
  -stream=false \
  -message "/skill-list"
# Expected: polaris-greeting

go run ./examples/skill/client \
  -service trpc.polaris.examples.dynamic-skill-agent \
  -stream=false \
  -message "/skill polaris-greeting"
# Expected: skill name followed by its body, including:
# POLARIS_SKILL_GREETING=hello-from-1.0.0
```

Other messages return `Echo: <message>`. The key configuration is:

```go
cfg.SkillMode = adapterconfig.SkillModeMounted
cfg.SkillListRefresh = 500 * time.Millisecond
cfg.SkillCacheDir = defaultSkillCache
// No SkillRefs or MountSkills: mounts are written by Console or the management API.
```

During each refresh, the Runtime reads the AI_AGENT service mount data through
real Polaris, downloads the Skill again, and atomically swaps the Repository;
the Agent instance ID, registration port, and business port stay unchanged.

## Cleanup

```bash
./examples/skill/cleanup.sh --dry-run
./examples/skill/cleanup.sh --force --delete-service --polaris-server "$POLARIS_SERVER"
```

The script deletes both Agent services (`skill-agent` and
`dynamic-skill-agent`) and the example Skill. It checks the `examples.owner`
field before deleting the Skill.

## Useful Flags

| Flag | Example | Default |
| --- | --- | --- |
| `-namespace` | all | `go-agent-naming-examples` |
| `-skill` / `-skill-version` | `agent`, `publish` | `polaris-greeting` / `1.0.0` |
| `-service` | `agent` | `trpc.polaris.examples.skill-agent` |
| `-service` | `dynamic-agent` | `trpc.polaris.examples.dynamic-skill-agent` |
| `-skill-refresh` | `dynamic-agent` | `500ms` |
| `-skill-cache` | `agent`, `dynamic-agent` | system temp directory |
| `-port` | `agent` / `dynamic-agent` | `18193` / `18194` |

See the [Skill integration suite](../../integration/skill/e2e_test.go) for the
automated publish, pre-mount, console-agent, `skill_load`, and model-injection
assertions; `TestDynamicSkillMountAfterRegistration` in
[`integration/a2a/dynamic_skill_e2e_test.go`](../../integration/a2a/dynamic_skill_e2e_test.go)
covers the real-Polaris dynamic mount flow corresponding to `dynamic-agent`.
