package grpc

import (
	"context"
	"encoding/hex"
	"fmt"
	"net"
	"testing"

	"github.com/lhjnilsson/foreverbull/internal/usercopy"
	"github.com/stretchr/testify/require"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	spb "google.golang.org/genproto/googleapis/rpc/status"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	healthgrpc "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/proto"
)

// resultUnreadableStatusBin is user_copy_status(9, usercopy.ResultUnreadable())
// from foreverbull_zipline.user_sentence. The sentence is 204 bytes, so the
// status string's length is the two-byte varint cc 01, not a single byte.
const resultUnreadableStatusBin = "" +
	"080912cc01546865206261636b746573742066696e69736865642c2062757420666f7265766572" +
	"62756c6c20636f756c646e277420726561642069747320726573756c742e205468697320697320" +
	"612070726f626c656d20696e20666f726576657262756c6c2c206e6f7420696e20796f75722061" +
	"6c676f2e20506c65617365207265706f72742069742061742068747470733a2f2f676974687562" +
	"2e636f6d2f6c686a6e696c73736f6e2f666f726576657262756c6c2f6973737565732077697468" +
	"2074686973206d6573736167652e1a440a28747970652e676f6f676c65617069732e636f6d2f67" +
	"6f6f676c652e7270632e4572726f72496e666f12180a09555345525f434f5059120b666f726576" +
	"657262756c6c"

func TestUserSentenceRoundTrip(t *testing.T) {
	t.Parallel()

	err := UserSentence(codes.FailedPrecondition, "  hello  ")
	message, ok := UserSentenceMessage(err)
	require.True(t, ok)
	require.Equal(t, "hello", message)
	require.Equal(t, codes.FailedPrecondition, status.Code(err))

	st := status.Convert(err)
	var found bool
	for _, detail := range st.Details() {
		info, isInfo := detail.(*errdetails.ErrorInfo)
		if isInfo && info.GetReason() == UserCopyReason && info.GetDomain() == UserCopyDomain {
			found = true
		}
	}
	require.True(t, found)
}

func TestUserSentenceMessageRejectsAnUnmarkedStatus(t *testing.T) {
	t.Parallel()

	_, ok := UserSentenceMessage(status.Error(codes.FailedPrecondition, "markets.go:45: open profiles.yaml"))
	require.False(t, ok)

	other, err := status.New(codes.FailedPrecondition, "hello").WithDetails(&errdetails.ErrorInfo{
		Reason: UserCopyReason,
		Domain: "other",
	})
	require.NoError(t, err)
	_, ok = UserSentenceMessage(other.Err())
	require.False(t, ok)

	wrongReason, err := status.New(codes.InvalidArgument, "hello").WithDetails(&errdetails.ErrorInfo{
		Reason: "OTHER",
		Domain: UserCopyDomain,
	})
	require.NoError(t, err)
	_, ok = UserSentenceMessage(wrongReason.Err())
	require.False(t, ok)

	_, ok = UserSentenceMessage(UserSentence(codes.Internal, "   "))
	require.False(t, ok)
	_, ok = UserSentenceMessage(fmt.Errorf("not a status"))
	require.False(t, ok)
	_, ok = UserSentenceMessage(nil)
	require.False(t, ok)
}

func TestUserSentenceMessageReadsAWrappedStatus(t *testing.T) {
	t.Parallel()

	wrapped := fmt.Errorf("get current period: %w", UserSentence(codes.FailedPrecondition, "the benchmark SPY has no prices"))
	message, ok := UserSentenceMessage(wrapped)
	require.True(t, ok)
	require.Equal(t, "the benchmark SPY has no prices", message)
}

// The engine writes this exact grpc-status-details-bin for ResultUnreadable.
// test_user_sentence.py pins the same hex from user_copy_status.
func TestEngineStatusBinDecodesAsAUserSentence(t *testing.T) {
	t.Parallel()

	sentence := usercopy.ResultUnreadable()
	require.Greater(t, len(sentence), 127)
	raw, err := hex.DecodeString(resultUnreadableStatusBin)
	require.NoError(t, err)
	// The length of the status message is a two-byte varint. A one-byte
	// length cannot name a sentence this long.
	require.Equal(t, []byte{0x12, 0xcc, 0x01}, raw[2:5])

	decoded := &spb.Status{}
	require.NoError(t, proto.Unmarshal(raw, decoded))
	st := status.FromProto(decoded)
	message, ok := UserSentenceMessage(st.Err())
	require.True(t, ok)
	require.Equal(t, codes.FailedPrecondition, st.Code())
	require.Equal(t, sentence, message)
	require.True(t, proto.Equal(st.Proto(), status.Convert(UserSentence(codes.FailedPrecondition, sentence)).Proto()))
}

type statusHealth struct {
	healthgrpc.UnimplementedHealthServer
	err error
}

func (s statusHealth) Check(context.Context, *healthgrpc.HealthCheckRequest) (*healthgrpc.HealthCheckResponse, error) {
	return nil, s.err
}

func TestUserSentenceSurvivesGRPCTransport(t *testing.T) {
	t.Parallel()

	sentence := usercopy.ResultUnreadable()
	got := roundTripStatus(t, UserSentence(codes.FailedPrecondition, sentence))
	message, ok := UserSentenceMessage(got)
	require.True(t, ok)
	require.Equal(t, sentence, message)
	require.Equal(t, codes.FailedPrecondition, status.Code(got))

	raw := roundTripStatus(t, status.Error(codes.FailedPrecondition, "markets.go:45: open profiles.yaml"))
	_, ok = UserSentenceMessage(raw)
	require.False(t, ok)
	require.Contains(t, status.Convert(raw).Message(), "markets.go:45")
}

func roundTripStatus(t *testing.T, callErr error) error {
	t.Helper()
	listener := bufconn.Listen(1 << 20)
	server := grpc.NewServer()
	healthgrpc.RegisterHealthServer(server, statusHealth{err: callErr})
	go func() {
		_ = server.Serve(listener)
	}()
	t.Cleanup(server.Stop)

	conn, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) {
			return listener.Dial()
		}),
	)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	_, err = healthgrpc.NewHealthClient(conn).Check(context.Background(), &healthgrpc.HealthCheckRequest{})
	require.Error(t, err)
	return err
}
