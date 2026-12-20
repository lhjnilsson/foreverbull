package grpc

import (
	"errors"
	"strings"

	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	// UserCopyReason is the ErrorInfo reason on a status whose message is a
	// fixed sentence. The engine writes the same reason. A status without
	// it can carry a raw cause, so a caller must not show that message.
	UserCopyReason = "USER_COPY"
	// UserCopyDomain is the ErrorInfo domain that goes with UserCopyReason.
	// The engine writes the same domain.
	UserCopyDomain = "foreverbull"
)

// UserSentence is a gRPC status whose message is a fixed sentence. The
// status carries an ErrorInfo detail so a later hop can tell it from a raw
// error that uses the same code.
func UserSentence(code codes.Code, sentence string) error {
	info := &errdetails.ErrorInfo{Reason: UserCopyReason, Domain: UserCopyDomain}
	with, err := status.New(code, sentence).WithDetails(info)
	if err != nil {
		// ErrorInfo is a proto message, so WithDetails failing is a bug in
		// this function. Returning the unmarked status would hide the sentence.
		panic("user sentence detail: " + err.Error())
	}
	return with.Err()
}

// UserSentenceMessage is the status message when err is marked with
// UserSentence. A wrapped status is read from its GRPCStatus method, so
// the wrap's "rpc error:" text is not the sentence. An empty message, a
// different reason, or a missing detail is not a sentence.
func UserSentenceMessage(err error) (string, bool) {
	st, ok := grpcStatus(err)
	if !ok || !hasUserSentence(st) {
		return "", false
	}
	message := strings.TrimSpace(st.Message())
	if message == "" {
		return "", false
	}
	return message, true
}

// grpcStatus is the status err carries. status.FromError rewrites a wrapped
// status's message to err.Error(), which adds "rpc error:" around the
// sentence, so this reads GRPCStatus instead.
func grpcStatus(err error) (*status.Status, bool) {
	var gs interface{ GRPCStatus() *status.Status }
	if err == nil || !errors.As(err, &gs) {
		return nil, false
	}
	st := gs.GRPCStatus()
	if st == nil || st.Code() == codes.OK {
		return nil, false
	}
	return st, true
}

func hasUserSentence(st *status.Status) bool {
	for _, detail := range st.Details() {
		info, ok := detail.(*errdetails.ErrorInfo)
		if ok && info.GetReason() == UserCopyReason && info.GetDomain() == UserCopyDomain {
			return true
		}
	}
	return false
}
