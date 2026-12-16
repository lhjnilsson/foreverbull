package api

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestSessionKeepaliveIsAboutAMinute(t *testing.T) {
	require.Equal(t, 50*time.Second, SessionKeepaliveTime)
	require.Equal(t, 10*time.Second, SessionKeepaliveTimeout)
	require.Equal(t, time.Minute, SessionKeepaliveTime+SessionKeepaliveTimeout)
}

func TestExecutionStatusWriteTimeout(t *testing.T) {
	require.Equal(t, 10*time.Second, executionStatusTimeout)
}
