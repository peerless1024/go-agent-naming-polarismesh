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
	"github.com/polarismesh/polaris-go/api"
	"github.com/polarismesh/polaris-go/pkg/model"
	a2aclient "trpc.group/trpc-go/trpc-a2a-go/v2/client"
	"trpc.group/trpc-go/trpc-a2a-go/v2/protocol"
	adaptermetrics "trpc.group/trpc-go/trpc-agent-naming-polarismesh/internal/metrics"
)

func reportA2ACall(reporter *adaptermetrics.CallReporter, instance model.Instance, call a2aclient.CallCompletion) {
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

func a2aCallStatus(call a2aclient.CallCompletion) model.RetStatus {
	if call.Err != nil {
		return adaptermetrics.CallErrorStatus(call.Err)
	}
	switch call.ResultKind {
	case a2aclient.CallResultMessage:
		return model.RetSuccess
	case a2aclient.CallResultTask:
		switch call.TaskState {
		case protocol.TaskStateCompleted:
			return model.RetSuccess
		case protocol.TaskStateFailed, protocol.TaskStateRejected:
			return model.RetFail
		default:
			return model.RetUnknown
		}
	default:
		return model.RetFail
	}
}
