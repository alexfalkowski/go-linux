//go:build linux

package test_test

import (
	"reflect"
	"testing"

	"github.com/alexfalkowski/go-linux/v2/cgroup"
	"github.com/alexfalkowski/go-linux/v2/epoll"
	"github.com/alexfalkowski/go-linux/v2/eventfd"
	"github.com/alexfalkowski/go-linux/v2/fanotify"
	"github.com/alexfalkowski/go-linux/v2/inotify"
	"github.com/alexfalkowski/go-linux/v2/internal/test"
	"github.com/alexfalkowski/go-linux/v2/landlock"
	"github.com/alexfalkowski/go-linux/v2/memfd"
	"github.com/alexfalkowski/go-linux/v2/mount"
	"github.com/alexfalkowski/go-linux/v2/namespace"
	"github.com/alexfalkowski/go-linux/v2/netlink"
	"github.com/alexfalkowski/go-linux/v2/netlink/route"
	"github.com/alexfalkowski/go-linux/v2/perf"
	"github.com/alexfalkowski/go-linux/v2/pidfd"
	"github.com/alexfalkowski/go-linux/v2/socket"
	"github.com/alexfalkowski/go-linux/v2/timerfd"
	"github.com/stretchr/testify/require"
)

func TestResourcesKeepDescriptorAccessPrivate(t *testing.T) {
	for _, resource := range []struct {
		name  string
		owner any
	}{
		{name: "memory file", owner: &memfd.File{}},
		{name: "event counter", owner: &eventfd.Counter{}},
		{name: "filesystem watcher", owner: &inotify.Watcher{}},
		{name: "filesystem permission group", owner: &fanotify.Group{}},
		{name: "timer", owner: &timerfd.Timer{}},
		{name: "process", owner: &pidfd.Process{}},
		{name: "message socket", owner: &socket.Conn{}},
		{name: "netlink request connection", owner: &netlink.Conn{}},
		{name: "netlink multicast listener", owner: &netlink.Listener{}},
		{name: "routing request connection", owner: &route.Conn{}},
		{name: "routing multicast listener", owner: &route.Listener{}},
		{name: "filesystem configuration", owner: &mount.Config{}},
		{name: "mount", owner: &mount.Handle{}},
		{name: "namespace", owner: &namespace.Handle{}},
		{name: "cgroup", owner: &cgroup.Group{}},
		{name: "cgroup event watcher", owner: &cgroup.EventWatcher{}},
		{name: "Landlock ruleset", owner: &landlock.Ruleset{}},
		{name: "readiness set", owner: &epoll.Poller{}},
		{name: "readiness registration", owner: &epoll.Registration{}},
		{name: "performance counter", owner: &perf.Counter{}},
		{name: "performance counter group", owner: &perf.Group{}},
	} {
		t.Run(resource.name, func(t *testing.T) {
			require.NotImplements(t, (*test.DescriptorConnection)(nil), resource.owner)
			require.NotImplements(t, (*interface{ Fd() uintptr })(nil), resource.owner)

			typeOf := reflect.TypeOf(resource.owner).Elem()
			for field := range typeOf.Fields() {
				require.False(t, field.IsExported(), "resource must hide field %s", field.Name)
			}
		})
	}
}
