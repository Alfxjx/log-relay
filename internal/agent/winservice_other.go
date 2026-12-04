//go:build !windows

package agent

import (
	"context"
	"errors"
)

type unsupportedServiceController struct{}

func newServiceController() ServiceController {
	return unsupportedServiceController{}
}

func (unsupportedServiceController) Stop(context.Context, string) error {
	return errors.New("windows service control is only supported on windows")
}

func (unsupportedServiceController) Start(context.Context, string) error {
	return errors.New("windows service control is only supported on windows")
}

func newProcessController() ProcessController {
	return unsupportedServiceController{}
}

func (unsupportedServiceController) StopProcess(context.Context, string) error {
	return errors.New("windows process control is only supported on windows")
}

func (unsupportedServiceController) RunScheduledTask(context.Context, string) error {
	return errors.New("windows scheduled task control is only supported on windows")
}
