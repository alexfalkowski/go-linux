//go:build linux

package procfs

import (
	"bytes"
	"os"
	"slices"
	"strconv"
	"strings"
)

var mountEscapes = strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)

// MountInfo describes the selected mountinfo fields. Propagation/other optional
// fields and mountstats are deliberately outside this initial API.
type MountInfo struct {
	// Options maps per-mount option names to values; bare options have empty values.
	Options map[string]string
	// SuperOptions maps superblock option names to values with the same convention.
	SuperOptions map[string]string
	// Root is the decoded root within the mounted filesystem.
	Root string
	// MountPoint is the decoded path relative to the inspected process's root.
	MountPoint string
	// Filesystem is the Linux filesystem type, such as proc or tmpfs.
	Filesystem string
	// Source is the decoded filesystem source, not necessarily a usable pathname.
	Source string
	// ID is the mount ID, which may be reused after an unmount.
	ID int
	// ParentID identifies the parent mount, possibly outside the visible root.
	ParentID int
	// Device identifies the filesystem's device as decimal major/minor numbers.
	Device Device
}

// Mounts reads [proc_pid_mountinfo(5)] in file order, skipping malformed
// records. A successful result can be incomplete or empty. Open and read
// errors return no mounts and preserve the filesystem error.
//
// The source can be empty or a literal dash. Linux's \040, \011, \012 and \134
// pathname escapes are decoded once. Unknown escapes and option values
// are retained. Each call returns independent maps. Mount IDs and paths
// can become stale immediately.
//
// [proc_pid_mountinfo(5)]: https://man7.org/linux/man-pages/man5/proc_pid_mountinfo.5.html
func (p *Process) Mounts() ([]MountInfo, error) {
	path, err := p.path("mountinfo")
	if err != nil {
		return nil, err
	}

	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	mounts := make([]MountInfo, 0)
	for line := range bytes.SplitSeq(data, []byte{'\n'}) {
		mount, ok := parseMount(path, string(line))
		if ok {
			mounts = append(mounts, mount)
		}
	}
	return mounts, nil
}

func parseMount(path, line string) (MountInfo, bool) {
	fields, suffix, ok := mountFields(line)
	if !ok {
		return MountInfo{}, false
	}

	id, err := strconv.Atoi(fields[0])
	if err != nil || id <= 0 {
		return MountInfo{}, false
	}

	parent, err := strconv.Atoi(fields[1])
	if err != nil || parent < 0 {
		return MountInfo{}, false
	}

	device, err := parseDevice(path, fields[2], 10)
	if err != nil {
		return MountInfo{}, false
	}

	return MountInfo{
		ID: id, ParentID: parent, Device: device,
		Root: mountEscapes.Replace(fields[3]), MountPoint: mountEscapes.Replace(fields[4]),
		Filesystem: suffix[0], Source: mountEscapes.Replace(suffix[1]),
		Options: mountOptions(fields[5]), SuperOptions: mountOptions(suffix[2]),
	}, true
}

func mountFields(line string) ([]string, []string, bool) {
	// A source of "-" can repeat the separator in the suffix.
	before, after, _ := strings.Cut(line, " - ")

	// Keep optional fields after the six required fields together.
	fields := strings.SplitN(before, " ", 7)
	validFields := len(fields) >= 6 && !slices.Contains(fields, "")

	// Filesystems such as 9p can include spaces in superblock option values.
	suffix := strings.SplitN(after, " ", 3)
	validSuffix := len(suffix) == 3 && suffix[0] != "" && suffix[2] != ""
	return fields, suffix, validFields && validSuffix
}

func mountOptions(text string) map[string]string {
	options := make(map[string]string)
	for option := range strings.SplitSeq(text, ",") {
		name, value, _ := strings.Cut(option, "=")
		options[name] = value
	}
	return options
}
