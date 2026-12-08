//go:build linux

package testenv

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/alexfalkowski/go-linux/v7/cgroup"
	"golang.org/x/sys/unix"
)

// DmemFixtureDevice is the disposable guest's test provider device.
const DmemFixtureDevice = "/dev/go-linux-dmem"

// DmemFixtureRegion is the key registered by the test provider.
const DmemFixtureRegion cgroup.DmemRegion = "go-linux/fixture"

// DmemFixtureCharge is the number of bytes charged by each successful open.
const DmemFixtureCharge = 4096

// CheckDmemFixture confirms the test provider's region and character device
// without opening the device and charging the current cgroup.
func CheckDmemFixture() (uint64, error) {
	capacity, err := dmemFixtureCapacity()
	if err != nil {
		return 0, fmt.Errorf("dmem-fixture requires the visible hierarchy root: %w", err)
	}
	if capacity[DmemFixtureRegion] < 2*DmemFixtureCharge {
		return 0, errors.New("dmem-fixture requires the registered go-linux/fixture region with capacity for two charges")
	}

	var stat unix.Stat_t
	if err := unix.Lstat(DmemFixtureDevice, &stat); err != nil {
		return 0, fmt.Errorf("stat dmem-fixture device: %w", err)
	}
	if stat.Mode&unix.S_IFMT != unix.S_IFCHR {
		return 0, errors.New("dmem-fixture device must be a character device")
	}

	number, err := os.ReadFile("/sys/class/misc/go-linux-dmem/dev")
	if err != nil {
		return 0, fmt.Errorf("read dmem-fixture device identity: %w", err)
	}

	device := fmt.Sprintf("%d:%d", unix.Major(stat.Rdev), unix.Minor(stat.Rdev))
	if strings.TrimSpace(string(number)) != device {
		return 0, errors.New("dmem-fixture device must match the registered test provider")
	}
	return capacity[DmemFixtureRegion], nil
}

func dmemFixtureCapacity() (map[cgroup.DmemRegion]uint64, error) {
	root, err := cgroup.Open("/sys/fs/cgroup")
	if err != nil {
		return nil, err
	}
	defer root.Close()
	capacity, err := root.DmemCapacity()
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}

		// A private cgroup namespace lacks the root-only control. The container
		// launcher exposes that single host file through a read-only bind mount.
		data, err := os.ReadFile("/run/go-linux-dmem.capacity")
		if err != nil {
			return nil, err
		}

		return cgroup.ParseDmemCapacity(data)
	}
	return capacity, nil
}
