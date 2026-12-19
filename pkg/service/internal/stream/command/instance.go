package command

import (
	"context"
	"fmt"
	"strings"

	"github.com/lhjnilsson/foreverbull/internal/stream"
	st "github.com/lhjnilsson/foreverbull/pkg/service/stream"
)

// InstanceInterview asks the running worker for its algorithm and stores it.
// READY is written only after that store and after the worker is stopped.
func InstanceInterview(ctx context.Context, message stream.Message) error {
	var command st.InstanceInterviewCommand

	err := message.ParsePayload(&command)
	if err != nil {
		return fmt.Errorf("error unmarshalling InstanceInterview payload: %w", err)
	}

	db, runtime, err := interviewDeps(message)
	if err != nil {
		return err
	}

	return runInterview(ctx, db, runtime, command.Image, command.ID, "")
}

// InstanceSanityCheck waits until each worker answers GetServiceInfo.
// It does not store an algorithm. A failure marks the service ERROR and
// stops the workers. The interview that follows is what stores the algorithm.
func InstanceSanityCheck(ctx context.Context, message stream.Message) error {
	var command st.InstanceSanityCheckCommand

	err := message.ParsePayload(&command)
	if err != nil {
		return fmt.Errorf("error unmarshalling InstanceSanityCheck payload: %w", err)
	}

	db, runtime, err := interviewDeps(message)
	if err != nil {
		return err
	}

	return sanityCheck(ctx, db, runtime, command.Image, command.IDs)
}

func InstanceStop(ctx context.Context, message stream.Message) error {
	instance := st.InstanceStopCommand{}

	err := message.ParsePayload(&instance)
	if err != nil {
		return fmt.Errorf("error unmarshalling InstanceStop payload: %w", err)
	}

	if strings.TrimSpace(instance.ID) == "" {
		return fmt.Errorf("instance id is empty")
	}

	db, runtime, err := interviewDeps(message)
	if err != nil {
		return err
	}

	// A canceled command must not cancel the stop, and the stop must not
	// wait longer than a register stop.
	stopCtx, stopCancel := context.WithTimeout(context.WithoutCancel(ctx), interviewStopWait)
	err = stopInstance(stopCtx, db, runtime, instance.ID)
	stopCancel()
	return err
}
