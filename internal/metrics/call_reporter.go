/*
 * Tencent is pleased to support the open source community by making
 * trpc-agent-naming-polarismesh available.
 *
 * Copyright (C) 2026 Tencent. All rights reserved.
 * trpc-agent-naming-polarismesh is licensed under the Apache License Version 2.0.
 */

package metrics

import (
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/polarismesh/polaris-go/api"
	"github.com/polarismesh/polaris-go/pkg/model"
	"trpc.group/trpc-go/trpc-go/log"
)

const (
	callReportQueueSize   = 256
	callReportDrainTime   = time.Second
	callReportLogInterval = time.Minute
)

// CallReporter submits completions to Polaris with a bounded queue and one worker.
type CallReporter struct {
	update       func(*api.ServiceCallResult) error
	instanceType model.InstanceType

	mu        sync.Mutex
	pending   chan *api.ServiceCallResult
	done      chan struct{}
	closed    bool
	stop      bool
	unstarted int

	dropped     atomic.Uint64
	frameErrors atomic.Uint64
}

// NewCallReporter creates a reporter that starts on its first submission.
func NewCallReporter(update func(*api.ServiceCallResult) error, instanceType model.InstanceType) *CallReporter {
	return &CallReporter{update: update, instanceType: instanceType}
}

// Submit queues a completion or drops it when the queue is full or closed.
func (r *CallReporter) Submit(report *api.ServiceCallResult, streamFrameError bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return
	}
	if streamFrameError {
		r.frameErrors.Add(1)
	}
	if r.pending == nil {
		r.pending = make(chan *api.ServiceCallResult, callReportQueueSize)
		r.done = make(chan struct{})
		go r.run()
	}
	select {
	case r.pending <- report:
		r.unstarted++
	default:
		r.dropped.Add(1)
	}
}

// Close stops taking completions and gives queued reports time to drain.
// UpdateServiceCallResult has no cancellation API. A started update may finish later.
func (r *CallReporter) Close() {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return
	}
	r.closed = true
	pending, done := r.pending, r.done
	if pending != nil {
		close(pending)
	}
	r.mu.Unlock()
	if done == nil {
		return
	}
	timer := time.NewTimer(callReportDrainTime)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
		r.mu.Lock()
		r.stop = true
		discarded := r.unstarted
		r.mu.Unlock()
		for range pending {
		}
		log.Warnf("Polaris call reporter drain timed out (instance_type=%s, discarded=%d, queue_full_drops=%d, calls_with_skipped_frames=%d)",
			r.instanceType, discarded, r.dropped.Swap(0), r.frameErrors.Swap(0))
	}
}

func (r *CallReporter) run() {
	defer close(r.done)
	var lastUpdateError, lastQueueFull, lastStreamFrameError time.Time
	for report := range r.pending {
		r.mu.Lock()
		if r.stop {
			r.mu.Unlock()
			return
		}
		r.unstarted--
		r.mu.Unlock()
		err := r.update(report)
		now := time.Now()
		if now.Sub(lastQueueFull) >= callReportLogInterval {
			if dropped := r.dropped.Swap(0); dropped > 0 {
				log.Warnf("Polaris call report queue is full (instance_type=%s, dropped=%d)", r.instanceType, dropped)
				lastQueueFull = now
			}
		}
		if now.Sub(lastStreamFrameError) >= callReportLogInterval {
			if calls := r.frameErrors.Swap(0); calls > 0 {
				log.Warnf("A2A calls skipped invalid stream frames (instance_type=%s, calls=%d)", r.instanceType, calls)
				lastStreamFrameError = now
			}
		}
		if err != nil && now.Sub(lastUpdateError) >= callReportLogInterval {
			var sdkErr model.SDKError
			code := model.ErrCodeUnknown
			if errors.As(err, &sdkErr) {
				code = sdkErr.ErrorCode()
			}
			log.Warnf("Polaris call report failed (instance_type=%s, sdk_error=%s)",
				r.instanceType, model.ErrCodeToString(code))
			lastUpdateError = now
		}
	}
	// Include any drops or skipped frames accumulated after the last warning
	// when the worker exits, even if there was no subsequent traffic.
	if dropped, frames := r.dropped.Swap(0), r.frameErrors.Swap(0); dropped > 0 || frames > 0 {
		log.Warnf("Polaris call reporter closed (instance_type=%s, queue_full_drops=%d, calls_with_skipped_frames=%d)",
			r.instanceType, dropped, frames)
	}
}
