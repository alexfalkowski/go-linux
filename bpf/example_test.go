//go:build linux

package bpf_test

import (
	"encoding/binary"
	"fmt"
	"testing"

	"github.com/alexfalkowski/go-linux/v2/bpf"
	"github.com/alexfalkowski/go-linux/v2/internal/test"
	"github.com/alexfalkowski/go-linux/v2/internal/test/bpffixture"
	"github.com/stretchr/testify/require"
)

// This example uses a compiled ELF that declares a hash map with 32-bit
// keys and values. The kernel acknowledges Insert before Lookup reads it.
//
//	key 1: 42
func ExampleMap_Update() {
	collection, err := bpf.Load(bpffixture.Accounting())
	if err != nil {
		panic(err)
	}
	defer collection.Close()

	settings, err := collection.Map("plain_hash")
	if err != nil {
		panic(err)
	}
	defer settings.Close()

	key := binary.NativeEndian.AppendUint32(nil, 1)
	value := binary.NativeEndian.AppendUint32(nil, 42)
	if err := settings.Update(key, value, bpf.Insert); err != nil {
		panic(err)
	}
	value, err = settings.Lookup(key)
	if err != nil {
		panic(err)
	}
	fmt.Printf("key 1: %d\n", binary.NativeEndian.Uint32(value))
}

func TestMapUpdateExample(t *testing.T) {
	test.RequireBPF(t)
	require.Equal(t, "key 1: 42\n", test.ExampleOutput(t, ExampleMap_Update))
}
