//go:build linux

package testenv

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"time"

	"github.com/alexfalkowski/go-linux/v2/bpf"
	"github.com/alexfalkowski/go-linux/v2/capability"
	"github.com/alexfalkowski/go-linux/v2/cgroup"
	"github.com/alexfalkowski/go-linux/v2/internal/test/bpffixture"
)

func checkBPF(report Report, options Options) (Report, error) {
	if options.Delegation == "" {
		const reason = "profile=bpf requires delegation=/absolute/disposable/cgroup"
		report.BPFProbe = reason
		if options.Required() {
			return report, errors.New(reason)
		}
		report.Skip = reason
		return report, nil
	}
	for _, required := range []struct {
		set  capability.Set
		name string
	}{
		{capability.BPF, "CAP_BPF"},
		{capability.NetAdmin, "CAP_NET_ADMIN"},
		{capability.SysAdmin, "CAP_SYS_ADMIN"},
	} {
		checked, err := checkInitialUserCapability(report, options, required.set, required.name)
		if err != nil {
			report.BPFProbe = err.Error()
			return report, err
		}
		if checked.Skip != "" {
			checked.BPFProbe = checked.Skip
			return checked, nil
		}
	}
	if err := probeBPF(options.Delegation); err != nil {
		report.BPFProbe = err.Error()
		return report, fmt.Errorf("profile=bpf prerequisite: %w", err)
	}
	report.BPFProbe = "available"
	return report, nil
}

func probeBPF(delegation string) (err error) {
	parent, err := cgroup.Open(delegation)
	if err != nil {
		return fmt.Errorf("open explicit cgroup delegation: %w", err)
	}
	defer func() { err = errors.Join(err, parent.Close()) }()

	name := fmt.Sprintf("go-linux-bpf-probe-%d-%d", os.Getpid(), time.Now().UnixNano())
	group, err := parent.New(name)
	if err != nil {
		return fmt.Errorf("create test-owned cgroup: %w", err)
	}
	defer func() { err = errors.Join(err, parent.Remove(name)) }()
	defer func() { err = errors.Join(err, group.Close()) }()

	events, err := group.Events()
	if err != nil {
		return fmt.Errorf("read probe cgroup state: %w", err)
	}
	if events.Frozen {
		return errors.New("probe cgroup is frozen by its delegation")
	}

	collection, err := bpf.Load(bpffixture.Accounting())
	if err != nil {
		return fmt.Errorf("load cgroup socket-buffer programs and hash and array maps: %w", err)
	}
	defer func() { err = errors.Join(err, collection.Close()) }()
	program, err := collection.Program("incoming")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, program.Close()) }()
	link, err := program.AttachCgroup(group, bpf.Ingress)
	if err != nil {
		return fmt.Errorf("create a cgroup BPF link: %w", err)
	}
	defer func() { err = errors.Join(err, link.Close()) }()

	return probeBPFNetwork(group)
}

func probeBPFNetwork(group *cgroup.Group) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// Start outside the delegation so even a concurrent freeze cannot block
	// the exec handshake. The pipe holds the child until placement completes.
	command := exec.CommandContext(ctx, "cat")
	command.SysProcAttr = &syscall.SysProcAttr{Cloneflags: syscall.CLONE_NEWNET}
	input, err := command.StdinPipe()
	if err != nil {
		return err
	}
	if err := command.Start(); err != nil {
		return fmt.Errorf("start the private network namespace probe: %w", err)
	}
	if err := group.AddProcess(command.Process.Pid); err != nil {
		cancel()
		return fmt.Errorf("place the probe child in the cgroup: %w", errors.Join(err, input.Close(), command.Wait()))
	}
	if err := input.Close(); err != nil {
		cancel()
		return errors.Join(err, command.Wait())
	}
	if err := command.Wait(); err != nil {
		return fmt.Errorf("wait for the network namespace probe: %w", errors.Join(ctx.Err(), err))
	}
	return nil
}
