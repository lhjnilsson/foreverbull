package command_test

import (
	"context"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/lhjnilsson/foreverbull/internal/container"
	"github.com/lhjnilsson/foreverbull/internal/usercopy"
	pb "github.com/lhjnilsson/foreverbull/pkg/pb/service"
	"github.com/lhjnilsson/foreverbull/pkg/service/internal/repository"
	"github.com/lhjnilsson/foreverbull/pkg/service/internal/stream/command"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestRegisterLimitValues(t *testing.T) {
	require.Equal(t, 256, command.AlgorithmMaxFunctions)
	require.Equal(t, 256, command.AlgorithmMaxParameters)
	require.Equal(t, 256, command.AlgorithmMaxNameRunes)
	require.Equal(t, 256, command.AlgorithmMaxKeyRunes)
	require.Equal(t, 256, command.AlgorithmMaxTypeRunes)
	require.Equal(t, 4096, command.AlgorithmMaxDefaultRunes)
	require.Equal(t, 256, command.AlgorithmMaxNamespaces)
	require.Equal(t, 256, command.AlgorithmMaxNamespaceRunes)
	require.Equal(t, 4096, command.AlgorithmMaxPathRunes)
	require.Equal(t, 262144, command.AlgorithmMaxBytes)
}

func TestAlgorithmLimitAcceptsTheCapAndRefusesOneOver(t *testing.T) {
	const image = "ghcr.io/acme/algo:local"
	nameAt := strings.Repeat("n", command.AlgorithmMaxNameRunes)
	nameOver := strings.Repeat("n", command.AlgorithmMaxNameRunes+1)
	keyAt := strings.Repeat("k", command.AlgorithmMaxKeyRunes)
	keyOver := strings.Repeat("k", command.AlgorithmMaxKeyRunes+1)
	typeAt := strings.Repeat("t", command.AlgorithmMaxTypeRunes)
	typeOver := strings.Repeat("t", command.AlgorithmMaxTypeRunes+1)
	defaultAt := strings.Repeat("d", command.AlgorithmMaxDefaultRunes)
	defaultOver := strings.Repeat("d", command.AlgorithmMaxDefaultRunes+1)
	namespaceAt := strings.Repeat("s", command.AlgorithmMaxNamespaceRunes)
	namespaceOver := strings.Repeat("s", command.AlgorithmMaxNamespaceRunes+1)
	pathAt := strings.Repeat("p", command.AlgorithmMaxPathRunes)
	pathOver := strings.Repeat("p", command.AlgorithmMaxPathRunes+1)

	cases := []struct {
		name string
		algo *pb.Algorithm
		want string
	}{
		{
			name: "function count at the cap",
			algo: functionsNamed(command.AlgorithmMaxFunctions, "rebalance"),
		},
		{
			name: "function count one over",
			algo: functionsNamed(command.AlgorithmMaxFunctions+1, "rebalance"),
			want: usercopy.AlgorithmTooManyFunctions(image, command.AlgorithmMaxFunctions+1, command.AlgorithmMaxFunctions),
		},
		{
			name: "function name at the cap",
			algo: oneFunction(nameAt, nil),
		},
		{
			name: "function name one over",
			algo: oneFunction(nameOver, nil),
			want: usercopy.AlgorithmFunctionNameTooLong(image, nameOver, command.AlgorithmMaxNameRunes+1, command.AlgorithmMaxNameRunes),
		},
		{
			name: "parameter count at the cap",
			algo: oneFunction("rebalance", parameters(command.AlgorithmMaxParameters, "k", "int", nil)),
		},
		{
			name: "parameter count one over",
			algo: oneFunction("rebalance", parameters(command.AlgorithmMaxParameters+1, "k", "int", nil)),
			want: usercopy.AlgorithmTooManyParameters(image, "rebalance", command.AlgorithmMaxParameters+1, command.AlgorithmMaxParameters),
		},
		{
			name: "parameter count is per function",
			algo: &pb.Algorithm{
				FilePath: "a.py",
				Functions: []*pb.Algorithm_Function{
					{Name: "rebalance", Parameters: parameters(command.AlgorithmMaxParameters, "k", "int", nil)},
					{Name: "handle_data", Parameters: parameters(command.AlgorithmMaxParameters, "k", "int", nil)},
				},
			},
		},
		{
			name: "parameter key at the cap",
			algo: oneFunction("rebalance", parameters(1, keyAt, "int", nil)),
		},
		{
			name: "parameter key one over",
			algo: oneFunction("rebalance", parameters(1, keyOver, "int", nil)),
			want: usercopy.AlgorithmParameterKeyTooLong(image, "rebalance", keyOver, command.AlgorithmMaxKeyRunes+1, command.AlgorithmMaxKeyRunes),
		},
		{
			name: "parameter type at the cap",
			algo: oneFunction("rebalance", parameters(1, "k", typeAt, nil)),
		},
		{
			name: "parameter type one over",
			algo: oneFunction("rebalance", parameters(1, "k", typeOver, nil)),
			want: usercopy.AlgorithmParameterTypeTooLong(image, "rebalance", "k", command.AlgorithmMaxTypeRunes+1, command.AlgorithmMaxTypeRunes),
		},
		{
			name: "default at the cap",
			algo: oneFunction("rebalance", parameters(1, "lookback", "int", &defaultAt)),
		},
		{
			name: "default one over",
			algo: oneFunction("rebalance", parameters(1, "lookback", "int", &defaultOver)),
			want: usercopy.AlgorithmDefaultTooLong(image, "rebalance", "lookback", command.AlgorithmMaxDefaultRunes+1, command.AlgorithmMaxDefaultRunes),
		},
		{
			name: "namespace count at the cap",
			algo: &pb.Algorithm{
				FilePath:   "a.py",
				Functions:  []*pb.Algorithm_Function{{Name: "rebalance"}},
				Namespaces: repeated(command.AlgorithmMaxNamespaces, "signals"),
			},
		},
		{
			name: "namespace count one over",
			algo: &pb.Algorithm{
				FilePath:   "a.py",
				Functions:  []*pb.Algorithm_Function{{Name: "rebalance"}},
				Namespaces: repeated(command.AlgorithmMaxNamespaces+1, "signals"),
			},
			want: usercopy.AlgorithmTooManyNamespaces(image, command.AlgorithmMaxNamespaces+1, command.AlgorithmMaxNamespaces),
		},
		{
			name: "namespace name at the cap",
			algo: &pb.Algorithm{
				FilePath:   "a.py",
				Functions:  []*pb.Algorithm_Function{{Name: "rebalance"}},
				Namespaces: []string{namespaceAt},
			},
		},
		{
			name: "namespace name one over",
			algo: &pb.Algorithm{
				FilePath:   "a.py",
				Functions:  []*pb.Algorithm_Function{{Name: "rebalance"}},
				Namespaces: []string{namespaceOver},
			},
			want: usercopy.AlgorithmNamespaceTooLong(image, namespaceOver, command.AlgorithmMaxNamespaceRunes+1, command.AlgorithmMaxNamespaceRunes),
		},
		{
			name: "file path at the cap",
			algo: &pb.Algorithm{FilePath: pathAt, Functions: []*pb.Algorithm_Function{{Name: "rebalance"}}},
		},
		{
			name: "file path one over",
			algo: &pb.Algorithm{FilePath: pathOver, Functions: []*pb.Algorithm_Function{{Name: "rebalance"}}},
			want: usercopy.AlgorithmFilePathTooLong(image, command.AlgorithmMaxPathRunes+1, command.AlgorithmMaxPathRunes),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := command.AlgorithmLimit(image, tc.algo)
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestAlgorithmLimitCountsNameCharactersNotBytes(t *testing.T) {
	const image = "ghcr.io/acme/algo:local"
	at := strings.Repeat("é", command.AlgorithmMaxNameRunes)
	require.Greater(t, len(at), command.AlgorithmMaxNameRunes)
	require.Equal(t, command.AlgorithmMaxNameRunes, utf8.RuneCountInString(at))

	got, err := command.AlgorithmLimit(image, oneFunction(at, nil))
	require.NoError(t, err)
	require.Empty(t, got)

	over := strings.Repeat("é", command.AlgorithmMaxNameRunes+1)
	got, err = command.AlgorithmLimit(image, oneFunction(over, nil))
	require.NoError(t, err)
	require.Equal(t, usercopy.AlgorithmFunctionNameTooLong(image, over, command.AlgorithmMaxNameRunes+1, command.AlgorithmMaxNameRunes), got)
}

func TestAlgorithmLimitReportsTheFirstBrokenLimit(t *testing.T) {
	const image = "ghcr.io/acme/algo:local"
	longName := strings.Repeat("n", command.AlgorithmMaxNameRunes+1)
	longKey := strings.Repeat("k", command.AlgorithmMaxKeyRunes+1)
	longType := strings.Repeat("t", command.AlgorithmMaxTypeRunes+1)
	longDefault := strings.Repeat("d", command.AlgorithmMaxDefaultRunes+1)

	t.Run("name before parameter count", func(t *testing.T) {
		algo := oneFunction(longName, parameters(command.AlgorithmMaxParameters+1, "k", "int", nil))
		got, err := command.AlgorithmLimit(image, algo)
		require.NoError(t, err)
		require.Equal(t, usercopy.AlgorithmFunctionNameTooLong(image, longName, command.AlgorithmMaxNameRunes+1, command.AlgorithmMaxNameRunes), got)
	})

	t.Run("parameter count before key length", func(t *testing.T) {
		algo := oneFunction("rebalance", parameters(command.AlgorithmMaxParameters+1, longKey, longType, &longDefault))
		got, err := command.AlgorithmLimit(image, algo)
		require.NoError(t, err)
		require.Equal(t, usercopy.AlgorithmTooManyParameters(image, "rebalance", command.AlgorithmMaxParameters+1, command.AlgorithmMaxParameters), got)
	})

	t.Run("key before type and default", func(t *testing.T) {
		algo := oneFunction("rebalance", []*pb.Algorithm_FunctionParameter{{
			Key: longKey, ValueType: longType, DefaultValue: &longDefault,
		}})
		got, err := command.AlgorithmLimit(image, algo)
		require.NoError(t, err)
		require.Equal(t, usercopy.AlgorithmParameterKeyTooLong(image, "rebalance", longKey, command.AlgorithmMaxKeyRunes+1, command.AlgorithmMaxKeyRunes), got)
	})

	t.Run("type before default", func(t *testing.T) {
		algo := oneFunction("rebalance", []*pb.Algorithm_FunctionParameter{{
			Key: "lookback", ValueType: longType, DefaultValue: &longDefault,
		}})
		got, err := command.AlgorithmLimit(image, algo)
		require.NoError(t, err)
		require.Equal(t, usercopy.AlgorithmParameterTypeTooLong(image, "rebalance", "lookback", command.AlgorithmMaxTypeRunes+1, command.AlgorithmMaxTypeRunes), got)
	})

	t.Run("later function", func(t *testing.T) {
		algo := &pb.Algorithm{
			FilePath: "a.py",
			Functions: []*pb.Algorithm_Function{
				{Name: "rebalance", Parameters: parameters(1, "k", "int", nil)},
				{Name: "handle_data", Parameters: parameters(command.AlgorithmMaxParameters+1, "k", "int", nil)},
			},
		}
		got, err := command.AlgorithmLimit(image, algo)
		require.NoError(t, err)
		require.Equal(t, usercopy.AlgorithmTooManyParameters(image, "handle_data", command.AlgorithmMaxParameters+1, command.AlgorithmMaxParameters), got)
	})

	t.Run("namespace count before namespace name and file path", func(t *testing.T) {
		names := repeated(command.AlgorithmMaxNamespaces+1, strings.Repeat("s", command.AlgorithmMaxNamespaceRunes+1))
		algo := &pb.Algorithm{
			FilePath:   strings.Repeat("p", command.AlgorithmMaxPathRunes+1),
			Functions:  []*pb.Algorithm_Function{{Name: "rebalance"}},
			Namespaces: names,
		}
		got, err := command.AlgorithmLimit(image, algo)
		require.NoError(t, err)
		require.Equal(t, usercopy.AlgorithmTooManyNamespaces(image, command.AlgorithmMaxNamespaces+1, command.AlgorithmMaxNamespaces), got)
	})

	t.Run("namespace name before file path", func(t *testing.T) {
		algo := &pb.Algorithm{
			FilePath:   strings.Repeat("p", command.AlgorithmMaxPathRunes+1),
			Functions:  []*pb.Algorithm_Function{{Name: "rebalance"}},
			Namespaces: []string{strings.Repeat("s", command.AlgorithmMaxNamespaceRunes+1)},
		}
		got, err := command.AlgorithmLimit(image, algo)
		require.NoError(t, err)
		require.Equal(t, usercopy.AlgorithmNamespaceTooLong(image, strings.Repeat("s", command.AlgorithmMaxNamespaceRunes+1), command.AlgorithmMaxNamespaceRunes+1, command.AlgorithmMaxNamespaceRunes), got)
	})

	t.Run("file path before encoded size", func(t *testing.T) {
		algo := algorithmOfEncodedSize(t, command.AlgorithmMaxBytes)
		algo.FilePath = strings.Repeat("p", command.AlgorithmMaxPathRunes+1)
		encoded, err := repository.AlgorithmJSON(algo)
		require.NoError(t, err)
		require.Greater(t, len(encoded), command.AlgorithmMaxBytes)

		got, err := command.AlgorithmLimit(image, algo)
		require.NoError(t, err)
		require.Equal(t, usercopy.AlgorithmFilePathTooLong(image, command.AlgorithmMaxPathRunes+1, command.AlgorithmMaxPathRunes), got)
	})
}

func TestAlgorithmLimitEncodedSize(t *testing.T) {
	const image = "ghcr.io/acme/algo:local"

	t.Run("262144 bytes", func(t *testing.T) {
		algo := algorithmOfEncodedSize(t, command.AlgorithmMaxBytes)
		encoded, err := repository.AlgorithmJSON(algo)
		require.NoError(t, err)
		require.Len(t, encoded, 262144)

		got, err := command.AlgorithmLimit(image, algo)
		require.NoError(t, err)
		require.Empty(t, got)
	})

	t.Run("262145 bytes", func(t *testing.T) {
		algo := algorithmOfEncodedSize(t, command.AlgorithmMaxBytes+1)
		encoded, err := repository.AlgorithmJSON(algo)
		require.NoError(t, err)
		require.Len(t, encoded, 262145)

		got, err := command.AlgorithmLimit(image, algo)
		require.NoError(t, err)
		require.Equal(t, usercopy.AlgorithmTooLarge(image, 257), got)
	})
}

func TestInstanceInterviewStoresAnAlgorithmAtTheSizeLimit(t *testing.T) {
	const image = "ghcr.io/acme/algo:local"
	algo := algorithmOfEncodedSize(t, command.AlgorithmMaxBytes)
	host, port := startInfoServer(t, algo, nil)
	conn := &recordingConn{image: image, host: host, port: port}
	eng := new(container.MockEngine)
	eng.On("Remove", mock.Anything, "worker-1").Return(nil)

	err := command.InstanceInterview(context.Background(), interviewMessage(t, conn, eng, image, "worker-1"))
	require.NoError(t, err)

	raw := storedAlgorithmBytes(conn)
	require.Len(t, raw, 262144)
	require.NotNil(t, conn.storedAlgorithm())
	status, text, ok := conn.statusUpdate()
	require.True(t, ok)
	require.Equal(t, pb.Service_Status_READY, status)
	require.Empty(t, text)
	require.Less(t, algorithmExecIndex(conn), statusExecIndex(conn, pb.Service_Status_READY))
	eng.AssertNumberOfCalls(t, "Remove", 1)
}

func TestInstanceInterviewRefusesAnAlgorithmOverTheSizeLimit(t *testing.T) {
	const image = "ghcr.io/acme/algo:local"
	algo := algorithmOfEncodedSize(t, command.AlgorithmMaxBytes+1)
	host, port := startInfoServer(t, algo, nil)
	conn := &recordingConn{image: image, host: host, port: port}
	eng := new(container.MockEngine)
	eng.On("Remove", mock.Anything, "worker-1").Return(nil)

	assertInterviewError(t, conn, eng, image, usercopy.AlgorithmTooLarge(image, 257), "register limit")
	require.NotContains(t, usercopy.AlgorithmTooLarge(image, 257), "fbenv status")
}

func TestInstanceInterviewRefusesTooManyFunctionsWithoutStoring(t *testing.T) {
	const image = "ghcr.io/acme/algo:local"
	algo := functionsNamed(command.AlgorithmMaxFunctions+1, "rebalance")
	host, port := startInfoServer(t, algo, nil)
	conn := &recordingConn{image: image, host: host, port: port}
	eng := new(container.MockEngine)
	eng.On("Remove", mock.Anything, "worker-1").Return(nil)

	sentence := usercopy.AlgorithmTooManyFunctions(image, command.AlgorithmMaxFunctions+1, command.AlgorithmMaxFunctions)
	assertInterviewError(t, conn, eng, image, sentence, "register limit")
}

func functionsNamed(count int, name string) *pb.Algorithm {
	functions := make([]*pb.Algorithm_Function, count)
	for i := range functions {
		functions[i] = &pb.Algorithm_Function{Name: name}
	}
	return &pb.Algorithm{FilePath: "a.py", Functions: functions}
}

func oneFunction(name string, params []*pb.Algorithm_FunctionParameter) *pb.Algorithm {
	return &pb.Algorithm{
		FilePath:  "a.py",
		Functions: []*pb.Algorithm_Function{{Name: name, Parameters: params}},
	}
}

func parameters(count int, key, valueType string, def *string) []*pb.Algorithm_FunctionParameter {
	out := make([]*pb.Algorithm_FunctionParameter, count)
	for i := range out {
		out[i] = &pb.Algorithm_FunctionParameter{Key: key, ValueType: valueType, DefaultValue: def}
	}
	return out
}

func repeated(count int, value string) []string {
	out := make([]string, count)
	for i := range out {
		out[i] = value
	}
	return out
}

// algorithmOfEncodedSize builds an algorithm whose AlgorithmJSON is exactly
// target bytes. Defaults stay inside the default cap, and the other fields
// stay inside theirs, so target is a size-cap fixture.
func algorithmOfEncodedSize(t *testing.T, target int) *pb.Algorithm {
	t.Helper()
	first := "a"
	params := []*pb.Algorithm_FunctionParameter{{
		Key: "k", ValueType: "s", DefaultValue: &first,
	}}
	algo := &pb.Algorithm{
		FilePath: "a.py",
		Functions: []*pb.Algorithm_Function{{
			Name:       "rebalance",
			Parameters: params,
		}},
	}
	for step := 0; step < 80; step++ {
		encoded, err := repository.AlgorithmJSON(algo)
		require.NoError(t, err)
		if len(encoded) == target {
			return algo
		}
		require.Less(t, len(encoded), target)
		gap := target - len(encoded)
		last := params[len(params)-1]
		room := command.AlgorithmMaxDefaultRunes - utf8.RuneCountInString(*last.DefaultValue)
		if room > 0 {
			add := gap
			if add > room {
				add = room
			}
			grown := *last.DefaultValue + strings.Repeat("a", add)
			last.DefaultValue = &grown
			continue
		}
		probe := "a"
		params = append(params, &pb.Algorithm_FunctionParameter{
			Key: "k", ValueType: "s", DefaultValue: &probe,
		})
		algo.Functions[0].Parameters = params
		probed, err := repository.AlgorithmJSON(algo)
		require.NoError(t, err)
		require.LessOrEqual(t, len(params), command.AlgorithmMaxParameters)
		if len(probed) > target {
			overshoot := len(probed) - target
			prev := params[len(params)-2]
			require.GreaterOrEqual(t, len(*prev.DefaultValue), overshoot)
			shortened := (*prev.DefaultValue)[:len(*prev.DefaultValue)-overshoot]
			prev.DefaultValue = &shortened
			continue
		}
		extra := target - len(probed)
		if extra > command.AlgorithmMaxDefaultRunes-1 {
			extra = command.AlgorithmMaxDefaultRunes - 1
		}
		grown := probe + strings.Repeat("a", extra)
		params[len(params)-1].DefaultValue = &grown
	}
	t.Fatal("could not build an algorithm of the requested encoded size")
	return nil
}

func storedAlgorithmBytes(conn *recordingConn) []byte {
	for _, call := range conn.execs {
		if !strings.Contains(call.sql, "UPDATE service SET algorithm") {
			continue
		}
		if len(call.args) < 2 {
			continue
		}
		raw, ok := call.args[1].([]byte)
		if !ok {
			continue
		}
		return raw
	}
	return nil
}
