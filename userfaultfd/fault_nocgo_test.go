//go:build linux && !cgo

package userfaultfd_test

import (
	"testing"

	"github.com/alexfalkowski/go-linux/v2/internal/test"
	"github.com/alexfalkowski/go-linux/v2/internal/testenv"
	"github.com/stretchr/testify/require"
)

func TestNativeFaultWorkerRequiresCgo(t *testing.T) {
	test.RequireUserfaultFD(t, 0)
	options, err := testenv.FromEnvironment()
	require.NoError(t, err)

	const reason = "native userfaultfd workers require cgo"
	require.False(t, options.Required(), reason)
	t.Skip(reason)
}

func TestNativeForkWorkerRequiresCgo(t *testing.T) {
	test.RequireUserfaultFDFork(t)
	options, err := testenv.FromEnvironment()
	require.NoError(t, err)

	const reason = "native userfaultfd fork workers require cgo"
	require.False(t, options.Required(), reason)
	t.Skip(reason)
}
