package stream

import (
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/lhjnilsson/foreverbull/internal/stream"
	pb "github.com/lhjnilsson/foreverbull/pkg/pb/service"
)

type UpdateServiceStatusCommand struct {
	Image  string
	Status pb.Service_Status_Status
	Reason string
}

type ServiceStartCommand struct {
	Image        string
	InstanceID   string
	OHLCProvider string
	Backtest     string
	BacktestID   string
	// OwnerID is the account that registered the image. Empty while
	// authentication is off, when the image is the row.
	OwnerID string
}

func NewUpdateServiceStatusCommand(image string, status pb.Service_Status_Status, reason string) (stream.Message, error) {
	entity := &UpdateServiceStatusCommand{
		Image:  image,
		Status: status,
		Reason: reason,
	}

	msg, err := stream.NewMessage("service", "service", "status", entity)
	if err != nil {
		return nil, fmt.Errorf("error creating message: %w", err)
	}

	return msg, nil
}

func NewInstanceID() string {
	return uuid.New().String()
}

func NewServiceStartCommand(image, instanceID string) (stream.Message, error) {
	return newServiceStart(image, instanceID, "")
}

// NewServiceStartForOwner is NewServiceStartCommand for one account's row.
func NewServiceStartForOwner(image, instanceID, ownerID string) (stream.Message, error) {
	return newServiceStart(image, instanceID, ownerID)
}

func newServiceStart(image, instanceID, ownerID string) (stream.Message, error) {
	entity := &ServiceStartCommand{
		Image:      image,
		InstanceID: instanceID,
		OwnerID:    ownerID,
	}

	msg, err := stream.NewMessage("service", "service", "start", entity)
	if err != nil {
		return nil, fmt.Errorf("error creating message: %w", err)
	}

	return msg, nil
}

// InterviewStep is one stage of register, in the order it runs.
type InterviewStep struct {
	Name     string
	Messages []stream.Message
}

// InterviewPlan is the register order. service.start runs every stage
// after the pod is up, in this order, instead of publishing the later
// messages: they need that pod's address, and a second copy would interview
// the worker twice. Fallback is what a failed stage ends as: stop the
// worker and mark ERROR. The sentence on that ERROR is the one the failed
// stage stored. This list does not carry it, so a raw dial or database
// error is not copied into the plan.
type InterviewPlan struct {
	Steps    []InterviewStep
	Fallback []stream.Message
}

// NewServiceInterviewOrchestration lists start, sanity check, interview,
// then stop and READY. Stop is before READY: a worker that is still up
// is not marked ready. INTERVIEW is written by the start command once the
// pod is up, not as a message beside it. A message beside start can replace
// a start failure with INTERVIEW.
func NewServiceInterviewOrchestration(image string) (*InterviewPlan, error) {
	image = strings.TrimSpace(image)
	if image == "" {
		return nil, errors.New("service image is empty")
	}

	instanceID := NewInstanceID()

	start, err := NewServiceStartCommand(image, instanceID)
	if err != nil {
		return nil, err
	}
	sanity, err := NewInstanceSanityCheckCommand(image, []string{instanceID})
	if err != nil {
		return nil, err
	}
	interview, err := NewInstanceInterviewCommand(image, instanceID)
	if err != nil {
		return nil, err
	}
	stop, err := NewInstanceStopCommand(instanceID)
	if err != nil {
		return nil, err
	}
	ready, err := NewUpdateServiceStatusCommand(image, pb.Service_Status_READY, "")
	if err != nil {
		return nil, err
	}
	fallbackStop, err := NewInstanceStopCommand(instanceID)
	if err != nil {
		return nil, err
	}
	fallbackStatus, err := NewUpdateServiceStatusCommand(image, pb.Service_Status_ERROR, "")
	if err != nil {
		return nil, err
	}

	return &InterviewPlan{
		Steps: []InterviewStep{
			{Name: "start service", Messages: []stream.Message{start}},
			{Name: "sanity check", Messages: []stream.Message{sanity}},
			{Name: "interview", Messages: []stream.Message{interview}},
			{Name: "stop service", Messages: []stream.Message{stop, ready}},
		},
		Fallback: []stream.Message{fallbackStop, fallbackStatus},
	}, nil
}
