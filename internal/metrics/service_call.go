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
	"context"
	"errors"
	"net"

	"github.com/polarismesh/polaris-go/pkg/model"
)

// CallErrorStatus classifies errors even when net/http on Go 1.21 only
// indicates a timeout through net.Error.
func CallErrorStatus(err error) model.RetStatus {
	var networkErr net.Error
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return model.RetTimeout
	case errors.Is(err, context.Canceled):
		return model.RetUnknown
	case errors.As(err, &networkErr) && networkErr.Timeout():
		return model.RetTimeout
	default:
		return model.RetFail
	}
}

// CallRetCode uses the existing callee_result_code dimension for HTTP errors
// while keeping the SDK result status independent from HTTP status.
func CallRetCode(status model.RetStatus, httpStatus int) *int32 {
	var code int32
	switch {
	case httpStatus >= 400 && httpStatus < 600:
		code = int32(httpStatus)
	case status != model.RetSuccess:
		code = -1
	}
	return &code
}
