# AGENTS.md

## Shared guidance

Follow [bin/AGENTS.md](bin/AGENTS.md) for shared skills, cross-repository
defaults, and the accepted-design workflow. The [accepted-design index](docs/agents/accepted-design.md)
links to go-linux decisions by area.

## Go and Linux conventions

- Use the module path and Go version in [go.mod](go.mod). Keep dependencies
  and packages limited to implemented features.
- Use plain Go filenames without a `_linux` suffix and start every
  repository-owned Go file, including tests and `doc.go`, with `//go:build linux`.
  Preserve the standard `_test.go` suffix. Leave dependency and submodule
  files untouched.
- Check `if err != nil` beside the operation before continuing. Use an
  explicit `else` when it clarifies the success branch. Extract inline
  callbacks and nested computations, and name distinct validation rules
  before combining them. Keep simple error and range checks direct. See the
  shared [Go conventions](bin/skills/go-standards/references/conventions.md#method-layout).
- Follow the local [API conventions](docs/agents/accepted-design/api.md) for
  typed behavior choices, descriptor access, ownership, and GoDoc fixtures.
  When replacing raw exports, migrate replacements, callers, docs, and tests
  together under the documented ownership and compatibility rules.
- Link every implemented public package from [README](README.md) to its usage
  guide in `docs/<package>.md`. Follow the shared [documentation standards](bin/skills/doc-standards/references/standards.md)
  for GoDoc, usage guides, and accepted-design notes.

## Tests and fixtures

- Use `github.com/stretchr/testify/require` for every Go test assertion and
  explicit failure, including timeouts. Reserve `t.Skip` for unavailable
  optional prerequisites.
- Keep `golang.org/x/sys/unix` and `syscall` imports out of test files. Put
  native operations, Linux constants, errno aliases, native wire fixtures, and
  independent kernel observations in [`internal/test`](internal/test), along
  with reusable setup, cleanup, descriptor inspection, subprocess, and
  synchronization helpers.
- Use the typed public API for ordinary caller tests. Keep real-kernel and ABI
  scenarios distinct and their behavioral assertions beside the actions.
  Preserve kernel evidence for ownership, cleanup, and prerequisites. Keep raw
  access, inspection methods, and test-only hooks out of the production API
  when their only purpose is to support assertions.
- Reread changed tests for readable scenarios before finishing. Prefer direct
  calls over callback tables that list operations. Apply the shared Go layout
  conventions to tests, examples, and fuzz tests. See the shared
  [testing principles](bin/skills/testing-standards/references/principles.md).

## Verification

- Keep CircleCI steps as calls to Make targets, scripts, or installed tools.
  Put shell logic for runner setup and report checks in `scripts/`.
- Discover targets with `make help`. Follow the [verification guide](docs/verification.md)
  for commands, profiles, fixture setup, runner requirements, and observed
  environments. See [support](docs/support.md) for supported platforms and
  [verification limits](docs/verification-limits.md) for missing runtime
  evidence. Keep detailed results in CI reports.
- Scope tests with `make specs package=<path>`. Use `profile=namespaces` to
  select namespace coverage. Selected prerequisites are required by default.
  Treat skips as uncovered behavior and use `make check-specs package=<path>
  tests="TestName"` to confirm that a named scenario passed.
- For [mount verification](docs/verification.md#mount-verification), run
  `make verify-mount-container image=<tag> arch=<amd64|arm64>` on a native Linux
  Docker host that permits privileged containers. Select the Go image from
  [CircleCI](.circleci/config.yml) and use `write-zeroes=true` only on the
  disposable runner required by the ext4 fixture.
- For [Netlink isolation](docs/verification.md#netlink-isolation), run
  `make verify-netlink-container image=<tag> arch=<amd64|arm64>` for all
  required suites in one standard test run. Verification launchers default to
  the [pinned stable patch](internal/testenv/kernel).
- Use `make check-kernel` to compare the pin with upstream and
  `make update-kernel` to refresh both guest images. See the
  [CircleCI host and guest coverage](docs/verification.md#track-the-stable-kernel).
- For [positive HugeTLB accounting](docs/verification.md#hugetlb-guest), run
  `make verify-hugetlb-vm arch=<amd64|arm64>`. CircleCI requires a pass on
  both architectures. Use `vm-only=true` to run the kernel check and guest jobs.
- For [Landlock pathname socket and UDP enforcement](docs/verification.md#landlock-guest),
  run `make verify-landlock-vm arch=<amd64|arm64>`. Ruleset creation and both
  enforcement tests must pass on the pinned patch on both architectures.
- Keep generated verification artifacts directly in `test/reports/`, using
  filename prefixes for distinct packages or runs. Scripts and Make targets
  must use existing report directories. Check in a `.keep` file before using a
  separate directory.
