/*
 * Tencent is pleased to support the open source community by making
 * trpc-agent-naming-polarismesh available.
 *
 * Copyright (C) 2026 Tencent. All rights reserved.
 *
 * trpc-agent-naming-polarismesh is licensed under the Apache License Version 2.0.
 */

package harness

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/polarismesh/polaris-go/api"
	polarisconfig "github.com/polarismesh/polaris-go/pkg/config"
	"github.com/polarismesh/polaris-go/pkg/log"
	"github.com/stretchr/testify/require"
)

func TestSharedSkillProbeText(t *testing.T) {
	content := `---
name: shared
description: shared fixture
---

# Shared Integration Skill

When asked for the integration mark, answer exactly:

POLARIS_SKILL_MARKER=marker-run-1
`
	require.Equal(t,
		"POLARIS_SKILL_MARKER=marker-run-1",
		SharedSkill{Name: "shared", Content: content, Marker: "marker-run-1"}.ProbeText(),
	)
	require.Equal(t,
		"POLARIS_SKILL_MARKER=marker-run-1",
		SharedSkill{Name: "shared", Content: content}.ProbeText(),
	)

	general := `---
name: shared
description: external fixture
---

# External Skill

Use the shared reference document when answering.
`
	require.Equal(t,
		"Use the shared reference document when answering.",
		SharedSkill{Name: "shared", Content: general}.ProbeText(),
	)
	require.Equal(t, "shared", SharedSkill{Name: "shared"}.ProbeText())
}

func TestConnectSharedSkillRequiresEnvironment(t *testing.T) {
	t.Setenv("POLARIS_SKILL_NAME", "")
	t.Setenv("POLARIS_SKILL_VERSION", "")
	sdk, skill, err := (&Config{}).ConnectSharedSkill()
	require.Nil(t, sdk)
	require.Equal(t, SharedSkill{}, skill)
	require.ErrorContains(t, err, "POLARIS_SKILL_NAME")
	require.ErrorContains(t, err, "POLARIS_SKILL_VERSION")
}

func TestSkillContentFromPackage(t *testing.T) {
	var archive bytes.Buffer
	writer := zip.NewWriter(&archive)
	entry, err := writer.Create("package/SKILL.md")
	require.NoError(t, err)
	_, err = entry.Write([]byte("---\nname: shared\n---\n\n# Body\n"))
	require.NoError(t, err)
	require.NoError(t, writer.Close())

	content, err := skillContentFromPackage(archive.Bytes())
	require.NoError(t, err)
	require.Contains(t, content, "# Body")
}

func TestCaseRuntimeUsesConfiguredRoot(t *testing.T) {
	previousLogger, ok := api.GetBaseLogger().(log.DirLogger)
	require.True(t, ok)
	previousLogDir := previousLogger.GetLogDir()
	t.Cleanup(func() {
		require.NoError(t, api.SetLoggersDir(previousLogDir))
	})

	root := t.TempDir()
	t.Setenv(caseRootEnv, root)
	cfg := &Config{}

	cfg.prepareCaseRuntime(t)

	require.Equal(t, root, cfg.runtimeDir)
	require.DirExists(t, filepath.Join(root, "log"))
	require.DirExists(t, filepath.Join(root, "polaris", "backup"))
	baseLogger, ok := api.GetBaseLogger().(log.DirLogger)
	require.True(t, ok)
	require.Equal(t, filepath.Join(root, "log", "base"), baseLogger.GetLogDir())

	polarisCfg := polarisconfig.NewDefaultConfiguration([]string{"127.0.0.1:8091"})
	cfg.configureCaseRuntime(polarisCfg)
	require.True(t, polarisCfg.GetConsumer().GetLocalCache().IsPersistEnable())
	require.Equal(t, filepath.Join(root, "polaris", "backup"),
		polarisCfg.GetConsumer().GetLocalCache().GetPersistDir())

	_, err := os.Stat(filepath.Join(root, "polaris", "backup"))
	require.NoError(t, err)
}
