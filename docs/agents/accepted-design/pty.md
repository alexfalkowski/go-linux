# pty

Part of the [accepted-design index](../accepted-design.md).

## Peer acquisition

Open the devpts multiplexer at `/dev/ptmx`, unlock its slave, and acquire
the matched peer with `TIOCGPTPEER`. Resolving a slave pathname via the
terminal number would bind acquisition to the caller's mount view, which
may hide the slave or expose another devpts instance. The ioctl selects
the devpts peer of the open master. Access to the multiplexer and permission
for the terminal operations are still required. [Linux PTY peer ioctl](https://man7.org/linux/man-pages/man2/TIOCGPTPEER.2const.html)

## Ownership and child attachment

Return separate blocking `*os.File` values with close-on-exec set at
acquisition. Blocking files preserve ordinary terminal I/O for inherited
stdio. The caller explicitly passes the slave to `os/exec` and owns both
files. No file is returned on failure. Use a borrowed file for window-size
changes and leave terminal modes and process lifecycle with the caller.
See the [usage guide](../../pty.md).
