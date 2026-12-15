/*
 * Tencent is pleased to support the open source community by making
 * trpc-agent-naming-polarismesh available.
 *
 * Copyright (C) 2026 Tencent. All rights reserved.
 *
 * trpc-agent-naming-polarismesh is licensed under the Apache License Version 2.0.
 */

package demo

import (
	"path/filepath"
	"testing"

	"github.com/polarismesh/polaris-go/api"
	polarisconfig "github.com/polarismesh/polaris-go/pkg/config"
	"github.com/polarismesh/polaris-go/pkg/log"
	"github.com/stretchr/testify/require"
)

func TestConfigureRuntimeDirectories(t *testing.T) {
	previousLogger, ok := api.GetBaseLogger().(log.DirLogger)
	require.True(t, ok)
	previousLogDir := previousLogger.GetLogDir()
	t.Cleanup(func() {
		require.NoError(t, api.SetLoggersDir(previousLogDir))
	})

	t.Run("default", func(t *testing.T) {
		t.Setenv(caseRootEnvironment, "")
		cfg := polarisconfig.NewDefaultConfiguration([]string{"127.0.0.1:8091"})

		require.NoError(t, configureRuntimeDirectories(cfg))
		require.False(t, cfg.GetConsumer().GetLocalCache().IsPersistEnable())
	})

	t.Run("configured", func(t *testing.T) {
		root := t.TempDir()
		t.Setenv(caseRootEnvironment, root)
		cfg := polarisconfig.NewDefaultConfiguration([]string{"127.0.0.1:8091"})

		require.NoError(t, configureRuntimeDirectories(cfg))
		require.True(t, cfg.GetConsumer().GetLocalCache().IsPersistEnable())
		require.Equal(t, filepath.Join(root, "polaris", "backup"),
			cfg.GetConsumer().GetLocalCache().GetPersistDir())
		require.DirExists(t, filepath.Join(root, "log"))
		require.DirExists(t, filepath.Join(root, "polaris", "backup"))

		baseLogger, ok := api.GetBaseLogger().(log.DirLogger)
		require.True(t, ok)
		require.Equal(t, filepath.Join(root, "log", "base"), baseLogger.GetLogDir())
	})
}
