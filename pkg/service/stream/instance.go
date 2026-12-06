package stream

import (
	"fmt"

	"github.com/lhjnilsson/foreverbull/internal/stream"
)

type InstanceInterviewCommand struct {
	ID    string
	Image string
}

func NewInstanceInterviewCommand(image, instanceID string) (stream.Message, error) {
	entity := &InstanceInterviewCommand{
		ID:    instanceID,
		Image: image,
	}

	msg, err := stream.NewMessage("service", "instance", "interview", entity)
	if err != nil {
		return nil, fmt.Errorf("error creating message: %w", err)
	}

	return msg, nil
}

type InstanceStopCommand struct {
	ID string
}

func NewInstanceStopCommand(instanceID string) (stream.Message, error) {
	entity := &InstanceStopCommand{
		ID: instanceID,
	}

	msg, err := stream.NewMessage("service", "instance", "stop", entity)
	if err != nil {
		return nil, fmt.Errorf("error creating message: %w", err)
	}

	return msg, nil
}

type InstanceSanityCheckCommand struct {
	IDs   []string
	Image string
}

func NewInstanceSanityCheckCommand(image string, instanceIDs []string) (stream.Message, error) {
	entity := &InstanceSanityCheckCommand{
		IDs:   instanceIDs,
		Image: image,
	}

	msg, err := stream.NewMessage("service", "instance", "sanity_check", entity)
	if err != nil {
		return nil, fmt.Errorf("error creating message: %w", err)
	}

	return msg, nil
}
