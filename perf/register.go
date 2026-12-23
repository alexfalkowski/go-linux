//go:build linux

package perf

import (
	"math"
	"os"
	"unsafe"

	"golang.org/x/sys/unix"
)

// SampleUserRegisters selects the user SIMD register block with no scalar registers.
// Use OpenRegisterSampler to specify masks and widths.
const SampleUserRegisters SampleFields = unix.PERF_SAMPLE_REGS_USER

// SampleInterruptRegisters selects the interrupt SIMD block with no scalar registers.
const SampleInterruptRegisters SampleFields = unix.PERF_SAMPLE_REGS_INTR

const registerFields = SampleUserRegisters | SampleInterruptRegisters

// RegisterConfig selects vector and predicate registers by architecture-specific
// bit number. Set masks only for the blocks requested in SamplingConfig.Fields.
// Each selected block needs at least one register. Widths apply to both blocks.
type RegisterConfig struct {
	// UserVectors selects user-mode vector registers.
	UserVectors uint64
	// InterruptVectors selects interrupt-context vector registers.
	InterruptVectors uint64
	// UserPredicates selects user-mode predicate registers.
	UserPredicates uint32
	// InterruptPredicates selects interrupt-context predicate registers.
	InterruptPredicates uint32
	// VectorWords is the number of 64-bit words per vector, zero when unused.
	VectorWords uint16
	// PredicateWords is the number of 64-bit words per predicate, zero when unused.
	PredicateWords uint16
}

// OpenRegisterSampler opens a disabled sampler with Linux 7.4 SIMD registers.
// Ownership and polling follow OpenSampler. Unsupported masks, widths and PMU
// capabilities preserve kernel errno. No shorter attribute layout is retried.
// For example, select SampleInterruptRegisters with InterruptVectors 0xffff
// and VectorWords 2 to request XMM0 through XMM15 on a capable x86 PMU.
func OpenRegisterSampler(target Target, config SamplingConfig, registers RegisterConfig) (*Sampler, error) {
	fields := config.Fields & registerFields
	if fields == 0 || !registers.valid(fields) {
		return nil, os.NewSyscallError("perf_event_open", os.ErrInvalid)
	}
	return openSampler(target, config, &registers)
}

func (r RegisterConfig) valid(fields SampleFields) bool {
	user := r.UserVectors != 0 || r.UserPredicates != 0
	interrupt := r.InterruptVectors != 0 || r.InterruptPredicates != 0
	vectors := r.UserVectors|r.InterruptVectors != 0
	predicates := r.UserPredicates|r.InterruptPredicates != 0
	selected := user == (fields&SampleUserRegisters != 0) && interrupt == (fields&SampleInterruptRegisters != 0)
	return selected && vectors == (r.VectorWords != 0) && predicates == (r.PredicateWords != 0)
}

// PERF_ATTR_SIZE_VER10 appends the SIMD fields after config3 and config4.
// The vendored x/sys prefix ends with sig_data.
type registerAttr struct {
	base                                 unix.PerfEventAttr
	_                                    [2]uint64
	enabled, predicateWords, vectorWords uint16
	_                                    uint16
	interruptPredicates, userPredicates  uint32
	interruptVectors, userVectors        uint64
}

var _ [176]byte = [unsafe.Sizeof(registerAttr{})]byte{}

func (r RegisterConfig) open(attr unix.PerfEventAttr, pid, cpu int) (int, error) {
	native := registerAttr{
		base: attr, enabled: 1, predicateWords: r.PredicateWords, vectorWords: r.VectorWords,
		interruptPredicates: r.InterruptPredicates, userPredicates: r.UserPredicates,
		interruptVectors: r.InterruptVectors, userVectors: r.UserVectors,
	}
	native.base.Size = uint32(unsafe.Sizeof(native))
	fd, err := unix.PerfEventOpen(&native.base, pid, cpu, -1, unix.PERF_FLAG_FD_CLOEXEC)
	if err != nil {
		return -1, os.NewSyscallError("perf_event_open", err)
	}
	return fd, nil
}

// RegisterBlock is one register context. Values are in ascending selected bit
// order. The byte slices borrow the record's payload and use native byte order.
type RegisterBlock struct {
	// Vectors contains packed vectors, VectorWords 64-bit words per register.
	Vectors []byte
	// Predicates contains packed predicates, PredicateWords words per register.
	Predicates []byte
	// ABI is the Linux register ABI bit mask. Zero indicates unavailable registers.
	ABI uint64
	// VectorWords is the width of a vector in 64-bit words.
	VectorWords int
	// PredicateWords is the width of a predicate in 64-bit words.
	PredicateWords int
}

// Registers decodes the register suffix of a sample. Use the same Fields as
// at acquisition. Unselected blocks are zero. Invalid layouts match os.ErrInvalid.
func (r Record) Registers(fields SampleFields) (user, interrupt RegisterBlock, err error) {
	if r.Header.Type != RecordSample || fields&registerFields == 0 || fields & ^(supportedSampleFields|registerFields) != 0 {
		return RegisterBlock{}, RegisterBlock{}, os.ErrInvalid
	}
	data := r.Payload
	if fields&SampleUserRegisters != 0 {
		user, data, err = registerBlock(data)
		if err != nil {
			return RegisterBlock{}, RegisterBlock{}, err
		}
	}
	if fields&SampleInterruptRegisters != 0 {
		interrupt, data, err = registerBlock(data)
		if err != nil {
			return RegisterBlock{}, RegisterBlock{}, err
		}
	}
	if len(data) != 0 {
		return RegisterBlock{}, RegisterBlock{}, os.ErrInvalid
	}
	return user, interrupt, nil
}

func registerBlock(data []byte) (RegisterBlock, []byte, error) {
	if len(data) < wordSize {
		return RegisterBlock{}, nil, os.ErrInvalid
	}
	abi := readWord(data, 0)
	data = data[wordSize:]
	if abi == 0 {
		return RegisterBlock{}, data, nil
	}
	const simd = 4
	validABI := abi == simd|unix.PERF_SAMPLE_REGS_ABI_32 || abi == simd|unix.PERF_SAMPLE_REGS_ABI_64
	if !validABI || len(data) < 4*wordSize {
		return RegisterBlock{}, nil, os.ErrInvalid
	}
	vectors, vectorWords := readWord(data, 0), readWord(data, 1)
	predicates, predicateWords := readWord(data, 2), readWord(data, 3)
	data = data[4*wordSize:]
	// Bound every factor to its UAPI field before computing byte counts.
	if !validRegisterSize(vectors, vectorWords, 64) || !validRegisterSize(predicates, predicateWords, 32) {
		return RegisterBlock{}, nil, os.ErrInvalid
	}
	split := vectors * vectorWords * wordSize
	end := split + predicates*predicateWords*wordSize
	if end > uint64(len(data)) {
		return RegisterBlock{}, nil, os.ErrInvalid
	}
	block := RegisterBlock{
		ABI: abi, VectorWords: int(vectorWords), PredicateWords: int(predicateWords), //nolint:gosec // Both widths fit the 16-bit UAPI fields.
		Vectors: data[:split:split], Predicates: data[split:end:end],
	}
	return block, data[end:], nil
}

func validRegisterSize(count, width, limit uint64) bool {
	return count <= limit && width <= math.MaxUint16 && (count == 0 || width != 0)
}
