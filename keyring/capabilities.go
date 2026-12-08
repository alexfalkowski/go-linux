//go:build linux

package keyring

import (
	"os"
	"unsafe"

	"golang.org/x/sys/unix"
)

// GetCapabilities reports features advertised by the running Linux keyring
// subsystem. Security policy and permissions can still deny an operation.
func GetCapabilities() (Capabilities, error) {
	// Linux reports the full vector size and copies as many bytes as fit.
	// Start with the two bytes defined at the Linux 7.0 baseline.
	features := make(Capabilities, 2)
	length, err := readCapabilities(features)
	if err != nil {
		return nil, err
	}
	if length > len(features) {
		features = make(Capabilities, length)
		length, err = readCapabilities(features)
		if err != nil {
			return nil, err
		}
		if length > len(features) {
			return nil, os.NewSyscallError("keyctl capabilities", unix.EAGAIN)
		}
	}
	return features[:length:length], nil
}

// Capability is a bit index in the Linux keyring capability vector, starting
// at bit zero of the first byte.
type Capability uint

// CapabilityDiscovery indicates that Linux can report keyring capabilities.
const CapabilityDiscovery Capability = 0

// CapabilityPersistentKeyrings indicates support for user persistent rings.
const CapabilityPersistentKeyrings Capability = 1

// CapabilityDiffieHellman indicates support for in-kernel DH computation.
const CapabilityDiffieHellman Capability = 2

// CapabilityPublicKey indicates support for asymmetric key operations.
const CapabilityPublicKey Capability = 3

// CapabilityBigKey indicates availability of the big_key type.
const CapabilityBigKey Capability = 4

// CapabilityInvalidate indicates support for [KeyID.Invalidate].
const CapabilityInvalidate Capability = 5

// CapabilityRestrictLinks indicates support for [RingID.RestrictLinks].
const CapabilityRestrictLinks Capability = 6

// CapabilityMove indicates support for [RingID.Move].
const CapabilityMove Capability = 7

// CapabilityNamespaceRingNames indicates that keyring names are scoped to a user namespace.
const CapabilityNamespaceRingNames Capability = 8

// CapabilityNamespaceKeyTags indicates that Linux can tag keys by namespace.
const CapabilityNamespaceKeyTags Capability = 9

// CapabilityNotifications indicates support for key notifications on a watch queue.
const CapabilityNotifications Capability = 10

// Capabilities holds the complete byte vector returned by Linux, including any
// unrecognized bits. Each result from [GetCapabilities] is caller-owned.
type Capabilities []byte

// Has reports whether the kernel advertised feature. Bits beyond the vector
// and all bits in a zero-value vector report false.
func (features Capabilities) Has(feature Capability) bool {
	index := feature / 8
	return index < Capability(len(features)) && features[index]&(1<<(feature%8)) != 0
}

func readCapabilities(buffer Capabilities) (int, error) {
	// Unlike keyctl commands that target a key ID, this one starts with
	// the buffer and length immediately after the command number.
	length, _, errno := unix.Syscall6(unix.SYS_KEYCTL, unix.KEYCTL_CAPABILITIES, uintptr(unsafe.Pointer(unsafe.SliceData(buffer))), uintptr(len(buffer)), 0, 0, 0)
	if errno != 0 {
		return 0, os.NewSyscallError("keyctl capabilities", errno)
	}

	return int(length), nil
}
