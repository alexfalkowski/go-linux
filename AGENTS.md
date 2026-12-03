# AGENTS.md

## Shared guidance

Use `bin/AGENTS.md` for shared skills and cross-repository defaults.

## Accepted design

Read the [accepted-design index](docs/agents/accepted-design.md) and the relevant
area files before proposing a change or recording a finding or audit entry.
Apply each decision within its recorded scope and record new owner-accepted
decisions in the relevant area file.

## Repository

- Known execution limits are in `docs/verification-limits.md`.
- Go library for Linux APIs; README lists implemented packages. `docs/verification.md` is a concise human contributor guide to commands, prerequisites, isolation/safety, reports, and a verified environment matrix. Keep detailed run results in CI reports and known execution limits in `docs/verification-limits.md`.
- Check `go.mod` for the module path and Go version.
- Keep dependencies and packages limited to implemented features.
- When choosing a variable's initial value conditionally, declare it once with `var` and assign the value in `if`/`else` or `switch` branches instead of initializing a default and then overwriting it. Use `:=` when the initial value is used, and avoid explicit initializers that are overwritten before use.
- Handle fallible Go operations error first: check `if err != nil` beside the operation and perform cleanup and error propagation there. Use an explicit `else` when grouping the success branch improves readability. Do not guard further operations with `if err == nil` and defer handling the accumulated error until a later check.
- Give nontrivial validation predicates and intermediate results descriptive local variable names before combining them in a condition. Extract inline callbacks, nested computations, and checks combining several distinct validation rules so the branch reads in domain terms. Keep simple error checks and range comparisons direct, and preserve short-circuit guards for indexing, nil access, side effects, and expensive work.
- Design public APIs and examples to read like standard-library Go while preserving Linux names, typed modes/flags, record boundaries, clock domains, errno identity, and ownership. Use familiar Go interfaces and explicit resource operations where their contracts fit. Follow the [GoDoc example conventions](docs/agents/accepted-design/api.md#godoc-examples) for output and fixture selection.
- Name Go behavior choices at the call site. Use typed modes for mutually exclusive choices, typed flags for independent options, and named operations for distinct actions. Apply this to option fields and positional arguments, including internal test helpers. Use `bool` for predicates, observed state, and signatures required by existing interfaces. See the [API conventions](docs/agents/accepted-design/api.md#standard-library-boundary).
- Keep descriptor access and syscall plumbing internal. Callers should use typed facility operations without obtaining descriptors, invoking syscalls, or managing duplication/poll registration themselves. Do not expose `SyscallConn`, `Fd`, raw callbacks, or underlying-file fields as a substitute for a concrete operation; avoid embedding that unintentionally exposes them. Migrate existing exports with their replacements, callers, docs, and tests together, preserving documented ownership and compatibility decisions.
- Creation and adoption APIs own failure cleanup: return no resource on error, close everything acquired or consumed, and never require caller error-path cleanup. `Adopt` consumes its input even on failure; borrowing operations leave caller-owned inputs open. See the [API conventions](docs/agents/accepted-design/api.md#ownership-and-lifetime).
- Use `github.com/stretchr/testify/require` for every Go test assertion and explicit failure, including timeout paths; do not use `t.Fatal`, `t.Fatalf`, `t.Error`, `t.Errorf`, `t.Fail`, or `t.FailNow`. Keep `t.Skip` for unavailable optional prerequisites.
- Keep each test focused on one named behavior, with only the setup, action, and assertions needed to demonstrate it. Split independent contracts into separate tests instead of appending configuration, notification, or error scenarios to an existing test. Use tables for variations of the same behavior; prefer direct calls over callback tables that merely list operations. A coherent lifecycle or ABI invariant may need several operations and assertions; preserve its ownership, cleanup, and boundary evidence.
- Review test readability before finishing: read every changed test as a short behavioral example, remove unrelated or already-covered checks, and move repeated resource setup to `internal/test` when it simplifies the scenarios. Keep the action and behavioral assertions visible; do not hide them in callback-driven frameworks or pursue shorter tests by weakening coverage.
- Separate test setup, actions, and assertions into readable paragraphs with blank lines at meaningful phase changes. Keep each operation beside its error check and related assertions, and keep short cleanup sequences together. Apply this spacing to ordinary tests, examples, and fuzz tests; do not add a blank line mechanically after every statement.
- Keep `golang.org/x/sys/unix` and `syscall` imports out of test files. Put native operations, Linux constants and errno aliases, native wire-fixture construction, and independent kernel observations needed by tests in `internal/test`.
- Put reusable test setup, resource cleanup, descriptor inspection, subprocess, and synchronization helpers in `internal/test`. Keep assertions that explain a package's behavior beside its scenarios; do not hide a scenario in a generic test framework.
- Write ordinary behavior tests as clients of the typed public API. Repeated `syscall`/`unix` calls or inspection of implementation state should trigger a review of the API/test boundary. Verify effects, returned values, errors, lifetime, and concurrency; do not add public raw access, inspection methods, or test-only production hooks merely to make assertions convenient.
- Preserve focused real-kernel/ABI checks when they establish a documented Linux contract. Keep their behavioral assertions beside the scenarios, with Linux constants, errno aliases, wire fixtures, and independent syscall observations supplied by `internal/test`. Keep these checks distinct from ordinary caller scenarios, and do not replace kernel evidence with mocks or weaken ownership, cleanup, or prerequisite coverage to avoid low-level code.
- Chosen Linux-only convention: use plain Go filenames without a `_linux` suffix and start every repository-owned Go file, including tests and `doc.go`, with `//go:build linux`. Preserve the standard `_test.go` suffix; leave dependency and submodule files unchanged.
- Link each implemented public package from README to its usage guide in `docs/<package>.md`. Keep accepted-design notes focused on decisions, alternatives, rationale, and consequences that add value beyond usage guides and GoDoc. Omit API inventories, implementation diaries, CI histories, and work-status lists.
- Before adding documentation, identify the reader's concrete need and check existing coverage. Update the authoritative document and link to it instead of duplicating it. Verify prose against current code and remove obsolete sketches and stale work references; keep unique runtime evidence in `docs/verification.md` and known execution limits in `docs/verification-limits.md`.

## Setup and commands

- Discover commands with `make help`; refresh dependencies with `make dep`.
- Quality checks: `make lint`, `make format`, `make specs`, `make sec`.
- Verification: `make test-environment`, `make vet`, and `make scripts-lint`; details and profile requirements are in `docs/verification.md`.
- Use `make specs profile=namespaces` for optional namespace coverage or add `required=true` to fail when its prerequisites are unavailable. JSON and JUnit results are written under `test/reports/`.
- Use `make verify-mount-container image=<tag> arch=<amd64|arm64>` for mount verification locally and in CI. Use the Go image reference from `.circleci/config.yml` on a native Linux Docker host that permits privileged containers. Add `write-zeroes=true` on a disposable runner to select CI's ext4 fixture. The container runs dependency setup and `make verify-mount` to record prerequisites and run required mount-only coverage.
- Keep generated verification artifacts directly in the existing `test/reports/` directory, using filename prefixes to distinguish packages or runs. Do not create subdirectories under `test/reports/` from scripts or Make targets. If a separate report directory is necessary, create and check it in with a `.keep` file so it exists in every checkout before use.
- Use `make verify-netlink-container image=<tag> arch=<amd64|arm64>` for both required isolated Netlink suites in one standard test run. Add `kernel=7.0` for exact-baseline evidence; CI requires this setting for both the rootless and Netlink architecture matrices. Reports use the standard `specs.json`, `specs.xml`, and `profile.cov` files directly under `test/reports/`.
- Scope tests with `package=<path> make specs` once feature packages exist.
- Generate coverage with `make coverage` after `make specs`.
- CircleCI configuration is in `.circleci/config.yml`.
