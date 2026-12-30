English | [Chinese](test.zh_CN.md)

# Shared Skill Fixture, Publish, Mount, and Dynamic Refresh Verification

[e2e_test.go](e2e_test.go) contains three real-mode cases:

| Scenario | Test function | Agent service | Skill |
| --- | --- | --- | --- |
| `skill/published` | `TestPublishedSkillInstallAndModelInjection` | `gan-e2e-<run-id>-skill-published-agent` | Uses the cloud shared Skill |
| `skill/mounted` | `TestMountedSkillLoadedBeforeRegistration` | `gan-e2e-<run-id>-skill-mounted-agent` | Uses the cloud shared Skill |
| `skill/console_agent` | `TestConsoleAgentSkillRepeatedCalls` | `gan-e2e-<run-id>-skill-console-agent` | Uses the cloud shared Skill |

Two further real Skill scenarios live in other suites:

| Scenario | Test function | Location |
| --- | --- | --- |
| `a2a/dynamic_skill` | `TestDynamicSkillMountAfterRegistration` | [`../a2a/dynamic_skill_e2e_test.go`](../a2a/dynamic_skill_e2e_test.go) |
| `a2a/agentcard` | `TestAgentCardMountedSkill` | [`../a2a-agentcard/e2e_test.go`](../a2a-agentcard/e2e_test.go) |

## Shared Skill Reuse

Go Skill cases no longer create and publish a new Skill per case. The cloud
entrypoint calls `integration/cloud/fixtures.sh prepare` once to prepare one
shared Skill:

- With no `POLARIS_SKILL_NAME`, it creates and publishes
  `gan-e2e-<run-id>-shared-skill@1.0.0` with
  `POLARIS_SKILL_MARKER=marker-<run-id>` in its body.
- If `POLARIS_SKILL_NAME` (and optionally `POLARIS_SKILL_VERSION`) is set, the
  existing external Skill is validated and reused, never created or deleted.
- `fixtures.sh` writes `POLARIS_SKILL_NAME`, `POLARIS_SKILL_VERSION`, and
  `POLARIS_SKILL_MARKER` to `fixtures.env`; `run-e2e.sh` and
  `run-retained.sh` export them to every test process.
- Each case calls `Config.ConnectSharedSkill` to obtain a verified SDK and the
  shared Skill resource, then only runs `GetSkill`, `DownloadSkill`, load, or
  mount operations. It never creates, publishes, or deletes a Skill.

## Five Real Skill Scenarios

### skill/published

Reuses the shared Skill, verifies data-plane readability, prepares the Runtime
with `SkillModeNames`, injects the shared Skill body through the real
`skill_load` path, and verifies the `skill-loaded` A2A reply.

### skill/mounted

Mounts the shared Skill on an exclusive AI_AGENT service through Console
`AgentAPI.MountSkills` before Runtime preparation, then verifies
`SkillModeMounted` loads it and serves `/skill-list` and `/skill <name>`.

### skill/console_agent

Uses the shared Skill with one Runtime, Repository, and Agent across two
rounds of `/skill-list` and `/skill <name>`, verifying cache reuse and
unchanged instance, registration port, and business port.

### a2a/dynamic_skill

`TestDynamicSkillMountAfterRegistration` starts an AI_AGENT service with no
mount, verifies `No skills`, then mounts the shared Skill through Console and
verifies periodic refresh without runtime restart while instance identity and
ports remain unchanged. The Go adapter has one trpc-agent-go Runtime, so this
covers LangGraph/AgentScope-equivalent dynamic mount semantics.

### a2a/agentcard

`TestAgentCardMountedSkill` mounts the shared Skill on the AI_AGENT service,
adds it to the AgentCard, and verifies discovery reads the Skill ID and A2A
`/skill-list` and `/skill <name>` return its body.

## Lifecycle and Cleanup

- Ownership for a managed shared Skill lives at
  `integration/cloud/.logs/<run-id>/fixtures.json` and contains `owner`,
  `run_id`, `fixture_id`, and `activeVersion`.
- On normal exit `run-e2e.sh` calls `fixtures.sh cleanup` to delete a managed
  shared Skill; an external `POLARIS_SKILL_NAME` is never deleted.
- `run-e2e.sh --retain` and `run-retained.sh` keep the shared Skill fixture,
  processes, services, and instances until
  `integration/cloud/cleanup.sh --delete-services` verifies ownership and
  removes them.

## Run

```bash
make -C integration build
POLARIS_SERVER=your-polaris-host \
  POLARIS_SKILL_NAME=<shared-skill-name> \
  POLARIS_SKILL_VERSION=<active-version> \
  "integration/bin/$(go env GOOS)-$(go env GOARCH)/skill.test" \
  -test.count=1 -test.v -test.timeout=10m
```

For the complete cloud flow use
[`../cloud/run-e2e.sh`](../cloud/run-e2e.sh), which prepares or reuses the
shared Skill fixture automatically.
