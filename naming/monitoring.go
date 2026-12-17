/*
 * Tencent is pleased to support the open source community by making
 * trpc-agent-naming-polarismesh available.
 *
 * Copyright (C) 2026 Tencent. All rights reserved.
 *
 * trpc-agent-naming-polarismesh is licensed under the Apache License Version 2.0.
 */

package naming

import (
	"time"

	"github.com/polarismesh/polaris-go/api"
	"github.com/polarismesh/polaris-go/pkg/model"
	a2aclientv0 "trpc.group/trpc-go/trpc-a2a-go/client"
	a2aprotocolv0 "trpc.group/trpc-go/trpc-a2a-go/protocol"
	a2aclient "trpc.group/trpc-go/trpc-a2a-go/v2/client"
	a2aprotocol "trpc.group/trpc-go/trpc-a2a-go/v2/protocol"
	adaptermetrics "trpc.group/trpc-go/trpc-agent-naming-polarismesh/internal/metrics"
)

// a2aCallResultKind is the protocol-independent kind of a decoded A2A result.
type a2aCallResultKind string

const (
	a2aCallResultNone    a2aCallResultKind = ""
	a2aCallResultMessage a2aCallResultKind = "message"
	a2aCallResultTask    a2aCallResultKind = "task"
)

// a2aTaskState is the normalized A2A Task state shared by the v0.2.x and v1.0
// clients. v0.2.x reports lowercase states while v1.0 reports TASK_STATE_*.
type a2aTaskState string

const (
	a2aTaskStateUnspecified a2aTaskState = ""
	a2aTaskStateSubmitted   a2aTaskState = "submitted"
	a2aTaskStateWorking     a2aTaskState = "working"
	a2aTaskStateInput       a2aTaskState = "input-required"
	a2aTaskStateCompleted   a2aTaskState = "completed"
	a2aTaskStateCanceled    a2aTaskState = "canceled"
	a2aTaskStateFailed      a2aTaskState = "failed"
	a2aTaskStateRejected    a2aTaskState = "rejected"
	a2aTaskStateAuth        a2aTaskState = "auth-required"
	a2aTaskStateUnknown     a2aTaskState = "unknown"
)

// a2aCallCompletion is the unified service-call observation mapped from either
// the v0.2.x or v1.0 A2A client completion type.
type a2aCallCompletion struct {
	Operation        string
	HTTPStatus       int
	ResultKind       a2aCallResultKind
	TaskState        a2aTaskState
	Err              error
	StreamEventError error
	CompletedAt      time.Time
	Duration         time.Duration
}

func a2aCallFromV2(call a2aclient.CallCompletion) a2aCallCompletion {
	kind := a2aCallResultNone
	switch call.ResultKind {
	case a2aclient.CallResultMessage:
		kind = a2aCallResultMessage
	case a2aclient.CallResultTask:
		kind = a2aCallResultTask
	}
	return a2aCallCompletion{
		Operation:        call.Operation,
		HTTPStatus:       call.HTTPStatus,
		ResultKind:       kind,
		TaskState:        a2aTaskStateFromV2(call.TaskState),
		Err:              call.Err,
		StreamEventError: call.StreamEventError,
		CompletedAt:      call.CompletedAt,
		Duration:         call.Duration,
	}
}

func a2aTaskStateFromV2(state a2aprotocol.TaskState) a2aTaskState {
	switch state {
	case a2aprotocol.TaskStateSubmitted:
		return a2aTaskStateSubmitted
	case a2aprotocol.TaskStateWorking:
		return a2aTaskStateWorking
	case a2aprotocol.TaskStateInputRequired:
		return a2aTaskStateInput
	case a2aprotocol.TaskStateCompleted:
		return a2aTaskStateCompleted
	case a2aprotocol.TaskStateCanceled:
		return a2aTaskStateCanceled
	case a2aprotocol.TaskStateFailed:
		return a2aTaskStateFailed
	case a2aprotocol.TaskStateRejected:
		return a2aTaskStateRejected
	case a2aprotocol.TaskStateAuthRequired:
		return a2aTaskStateAuth
	case a2aprotocol.TaskStateUnspecified:
		return a2aTaskStateUnspecified
	default:
		return a2aTaskStateUnknown
	}
}

func a2aCallFromV0(call a2aclientv0.CallCompletion) a2aCallCompletion {
	kind := a2aCallResultNone
	switch call.ResultKind {
	case a2aclientv0.CallResultMessage:
		kind = a2aCallResultMessage
	case a2aclientv0.CallResultTask:
		kind = a2aCallResultTask
	}
	return a2aCallCompletion{
		Operation:        call.Operation,
		HTTPStatus:       call.HTTPStatus,
		ResultKind:       kind,
		TaskState:        a2aTaskStateFromV0(call.TaskState),
		Err:              call.Err,
		StreamEventError: call.StreamEventError,
		CompletedAt:      call.CompletedAt,
		Duration:         call.Duration,
	}
}

func a2aTaskStateFromV0(state a2aprotocolv0.TaskState) a2aTaskState {
	switch state {
	case a2aprotocolv0.TaskStateSubmitted:
		return a2aTaskStateSubmitted
	case a2aprotocolv0.TaskStateWorking:
		return a2aTaskStateWorking
	case a2aprotocolv0.TaskStateInputRequired:
		return a2aTaskStateInput
	case a2aprotocolv0.TaskStateCompleted:
		return a2aTaskStateCompleted
	case a2aprotocolv0.TaskStateCanceled:
		return a2aTaskStateCanceled
	case a2aprotocolv0.TaskStateFailed:
		return a2aTaskStateFailed
	case a2aprotocolv0.TaskStateRejected:
		return a2aTaskStateRejected
	case a2aprotocolv0.TaskStateAuthRequired:
		return a2aTaskStateAuth
	case a2aprotocolv0.TaskStateUnknown:
		return a2aTaskStateUnknown
	default:
		return a2aTaskStateUnknown
	}
}

func reportA2ACall(reporter *adaptermetrics.CallReporter, instance model.Instance, call a2aCallCompletion) {
	status := a2aCallStatus(call)
	reporter.Submit(&api.ServiceCallResult{ServiceCallResult: model.ServiceCallResult{
		CalledInstance: instance,
		InstanceType:   model.InstanceTypeA2A,
		Method:         call.Operation,
		HTTPStatus:     call.HTTPStatus,
		CompletedAt:    call.CompletedAt,
		RetStatus:      status,
		RetCode:        adaptermetrics.CallRetCode(status, call.HTTPStatus),
		Delay:          &call.Duration,
		Timestamp:      call.CompletedAt.Add(-call.Duration),
	}}, call.StreamEventError != nil)
}

func a2aCallStatus(call a2aCallCompletion) model.RetStatus {
	if call.Err != nil {
		return adaptermetrics.CallErrorStatus(call.Err)
	}
	switch call.ResultKind {
	case a2aCallResultMessage:
		return model.RetSuccess
	case a2aCallResultTask:
		switch call.TaskState {
		case a2aTaskStateCompleted:
			return model.RetSuccess
		case a2aTaskStateFailed, a2aTaskStateRejected:
			return model.RetFail
		default:
			return model.RetUnknown
		}
	default:
		return model.RetFail
	}
}
