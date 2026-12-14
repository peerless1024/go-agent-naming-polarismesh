/*
 * Tencent is pleased to support the open source community by making
 * trpc-agent-naming-polarismesh available.
 *
 * Copyright (C) 2026 Tencent. All rights reserved.
 *
 * trpc-agent-naming-polarismesh is licensed under the Apache License Version 2.0.
 */

package metrics

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/polarismesh/polaris-go/api"
	"github.com/polarismesh/polaris-go/pkg/model"
	"github.com/stretchr/testify/require"
	"trpc.group/trpc-go/trpc-go/log"
)

type callReportLog struct {
	log.Logger
	mu       sync.Mutex
	warnings []string
}

func (l *callReportLog) Warnf(format string, values ...interface{}) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.warnings = append(l.warnings, fmt.Sprintf(format, values...))
}

func captureCallReportLog(t *testing.T) *callReportLog {
	t.Helper()
	logger := &callReportLog{Logger: log.GetDefaultLogger()}
	log.SetLogger(logger)
	t.Cleanup(func() { log.SetLogger(logger.Logger) })
	return logger
}

func TestCallReporterDrainsAcceptedReportsAndLimitsDiagnostics(t *testing.T) {
	logger := captureCallReportLog(t)
	started, unblock := make(chan struct{}), make(chan struct{})
	var reports []*api.ServiceCallResult
	reporter := NewCallReporter(func(result *api.ServiceCallResult) error {
		if len(reports) == 0 {
			close(started)
			<-unblock
		}
		reports = append(reports, result)
		return fmt.Errorf("wrapped: %w", model.NewSDKError(model.ErrCodeInvalidStateError, nil, "secret error body"))
	}, model.InstanceTypeA2A)
	first := &api.ServiceCallResult{}
	reporter.Submit(first, true)
	defer reporter.Close()
	var release sync.Once
	defer release.Do(func() { close(unblock) })
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("call reporter did not start")
	}

	expected := []*api.ServiceCallResult{first}
	for i := 0; i < callReportQueueSize; i++ {
		result := &api.ServiceCallResult{}
		expected = append(expected, result)
		reporter.Submit(result, false)
	}
	var writers sync.WaitGroup
	for i := 0; i < 8; i++ {
		writers.Add(1)
		go func() {
			defer writers.Done()
			reporter.Submit(&api.ServiceCallResult{}, false)
		}()
	}
	writers.Wait()
	release.Do(func() { close(unblock) })
	reporter.Close()
	reporter.Submit(&api.ServiceCallResult{}, false)
	require.Len(t, reports, len(expected))
	for i, result := range expected {
		require.Same(t, result, reports[i], "enqueue order")
	}

	logger.mu.Lock()
	defer logger.mu.Unlock()
	require.Len(t, logger.warnings, 3)
	warnings := strings.Join(logger.warnings, "\n")
	require.Contains(t, warnings, "ErrCodeInvalidStateError")
	require.Contains(t, warnings, "dropped=8")
	require.Contains(t, warnings, "skipped invalid stream frames")
	require.NotContains(t, warnings, "secret error body")
}

func TestCallReporterCloseDropsQueuedReportsAfterDeadline(t *testing.T) {
	logger := captureCallReportLog(t)
	started, unblock := make(chan struct{}, 2), make(chan struct{})
	reporter := NewCallReporter(func(*api.ServiceCallResult) error {
		started <- struct{}{}
		<-unblock
		return errors.New("rejected")
	}, model.InstanceTypeMCP)
	var release sync.Once
	defer release.Do(func() { close(unblock) })
	reporter.Submit(&api.ServiceCallResult{}, false)
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("call reporter did not start")
	}
	reporter.Submit(&api.ServiceCallResult{}, false)
	closed := make(chan struct{})
	go func() {
		reporter.Close()
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(2 * callReportDrainTime):
		t.Fatal("closing waited for an in-progress report")
	}
	reporter.Submit(&api.ServiceCallResult{}, false)
	release.Do(func() { close(unblock) })
	select {
	case <-reporter.done:
	case <-time.After(time.Second):
		t.Fatal("report worker did not exit")
	}
	require.Empty(t, started, "no new SDK call can start after the drain deadline")

	logger.mu.Lock()
	defer logger.mu.Unlock()
	require.Contains(t, strings.Join(logger.warnings, "\n"), "discarded=1")
}
