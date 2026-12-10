# quota

`github.com/alexfalkowski/go-linux/v7/quota` reads the space and inodes
charged to an existing filesystem project. Ext4 with project accounting is
covered by the [mount verification suite](verification.md#mount-verification).

## Read project usage

Open a directory or regular file on the filesystem. Pass that file and the
project ID to `quota.ProjectUsage`. The file selects the filesystem, and the
ID selects the account. For example, a storage monitor can open the workload
root and reuse that directory handle to poll multiple projects.

```go
import (
	"os"

	"github.com/alexfalkowski/go-linux/v7/quota"
)

func readUsage(root string, projectID uint32) (quota.Usage, error) {
	dir, err := os.Open(root)
	if err != nil {
		return quota.Usage{}, err
	}
	defer dir.Close()

	return quota.ProjectUsage(dir, projectID)
}
```

`UsedBytes` is the space Linux charges in bytes. It reflects allocation and
can include reservations. `UsedInodes` counts charged inodes. A file can
remain charged after its last name is removed until the last open reference
is released. An unused ID can return zero usage.

## Prerequisites and errors

Enable project accounting on the filesystem and assign the workload's files
to the project before querying. The operator owns project assignment,
accounting configuration, and any quota limits. Linux requires
`CAP_SYS_ADMIN` in the initial user namespace and a writable mount.
The kernel can wait for filesystem activity or reject
a read-only mount with `EROFS`. [Linux quota queries](https://man7.org/linux/man-pages/man2/quotactl.2.html)

The file stays usable after a successful or failed query. Use `errors.Is`
or `errors.As` to inspect the error. For example, ext4 returns `ESRCH` when
project accounting is disabled. The returned usage is zero on error.
