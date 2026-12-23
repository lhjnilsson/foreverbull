package api

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/lhjnilsson/foreverbull/internal/auth"
	"github.com/lhjnilsson/foreverbull/internal/environment"
	"github.com/lhjnilsson/foreverbull/internal/usercopy"
	servicePb "github.com/lhjnilsson/foreverbull/pkg/pb/finance/service"
)

func TestPinInstrumentRequiresAdminWhenAuthIsOn(t *testing.T) {
	t.Setenv(environment.AuthEnabled, "true")
	req := &servicePb.PinInstrumentRequest{
		Symbol: "BRK-B", ShareClassFigi: "BBG001S90346", CompositeFigi: "BBG000B9XRY4",
	}
	server := NewMarketdataServer(nil, nil)

	for _, role := range []string{auth.RoleViewer, auth.RoleEditor, auth.RolePending, auth.RoleNone} {
		t.Run(role, func(t *testing.T) {
			ctx := auth.WithAccount(context.Background(), auth.Account{ID: role, Role: role})
			_, err := server.PinInstrument(ctx, req)
			require.Equal(t, codes.PermissionDenied, status.Code(err))
			require.Equal(t, usercopy.PinForbidden(), status.Convert(err).Message())
		})
	}

	t.Run("no account", func(t *testing.T) {
		_, err := server.PinInstrument(context.Background(), req)
		require.Equal(t, codes.Unauthenticated, status.Code(err))
	})

	t.Run("read token", func(t *testing.T) {
		ctx := auth.WithAccount(context.Background(), auth.Account{
			ID: "admin", Role: auth.RoleAdmin, Scope: auth.ScopeRead,
		})
		_, err := server.PinInstrument(ctx, req)
		require.Equal(t, codes.PermissionDenied, status.Code(err))
		require.Equal(t, usercopy.PinForbidden(), status.Convert(err).Message())
	})

	t.Run("admin passes the role check", func(t *testing.T) {
		ctx := auth.WithAccount(context.Background(), auth.Account{ID: "admin", Role: auth.RoleAdmin})
		_, err := server.PinInstrument(ctx, req)
		require.Equal(t, codes.Internal, status.Code(err))
		require.Equal(t, usercopy.PinStore(), status.Convert(err).Message())
	})

	t.Run("auth off", func(t *testing.T) {
		t.Setenv(environment.AuthEnabled, "false")
		_, err := NewMarketdataServer(nil, nil).PinInstrument(context.Background(), req)
		require.Equal(t, codes.Internal, status.Code(err))
		require.Equal(t, usercopy.PinStore(), status.Convert(err).Message())
	})
}

func TestPinInstrumentRefusesABadTickerAndALongName(t *testing.T) {
	t.Setenv(environment.AuthEnabled, "false")
	server := NewMarketdataServer(nil, nil)
	_, err := server.PinInstrument(context.Background(), &servicePb.PinInstrumentRequest{
		Symbol: "has space", ShareClassFigi: "BBG001S90346", CompositeFigi: "BBG000B9XRY4",
	})
	require.Equal(t, codes.InvalidArgument, status.Code(err))
	require.Equal(t, usercopy.PinSymbol(), status.Convert(err).Message())

	_, err = server.PinInstrument(context.Background(), &servicePb.PinInstrumentRequest{
		Symbol: "BRK-B", ShareClassFigi: "NOPE", CompositeFigi: "BBG000B9XRY4",
	})
	require.Equal(t, codes.InvalidArgument, status.Code(err))
	require.Equal(t, usercopy.PinShareClassFIGI("BRK-B"), status.Convert(err).Message())

	_, err = server.PinInstrument(context.Background(), &servicePb.PinInstrumentRequest{
		Symbol: "BRK-B", ShareClassFigi: "BBG001S90346", CompositeFigi: "NOPE",
	})
	require.Equal(t, usercopy.PinCompositeFIGI("BRK-B"), status.Convert(err).Message())

	_, err = server.PinInstrument(context.Background(), &servicePb.PinInstrumentRequest{
		Symbol: "BRK-B", ShareClassFigi: "BBG001S90346", CompositeFigi: "BBG001S90346",
	})
	require.Equal(t, usercopy.PinFIGISame("BRK-B"), status.Convert(err).Message())

	_, err = server.PinInstrument(context.Background(), &servicePb.PinInstrumentRequest{
		Symbol: "AAPL", ShareClassFigi: "BBG001S5N8V8", CompositeFigi: "BBG000B9XRY4",
		Name: string(make([]byte, 201)),
	})
	require.Equal(t, usercopy.PinName("AAPL"), status.Convert(err).Message())

	_, err = server.PinInstrument(context.Background(), &servicePb.PinInstrumentRequest{
		Symbol: "BRK-B", ShareClassFigi: "BBG001S90346", CompositeFigi: "BBG000B9XRY4",
		Name: strings.Repeat("é", 200),
	})
	require.Equal(t, codes.Internal, status.Code(err))
	require.Equal(t, usercopy.PinStore(), status.Convert(err).Message())

	_, err = server.PinInstrument(context.Background(), &servicePb.PinInstrumentRequest{
		Symbol: "BRK-B", ShareClassFigi: "BBG001S90346", CompositeFigi: "BBG000B9XRY4",
		Name: strings.Repeat("é", 201),
	})
	require.Equal(t, codes.InvalidArgument, status.Code(err))
	require.Equal(t, usercopy.PinName("BRK-B"), status.Convert(err).Message())
}
