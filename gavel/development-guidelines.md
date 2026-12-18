# Development Guidelines

Use these coding practices. `AGENTS.md` governs the workflow.
Keep repo-specific practices in `## Project Practices`; the shared text above it is copied from the canon.

## Generated Artifact Propagation

- Propagate source-of-truth fixes to every template and rendered-example copy in the same change.
- Grep the full repo for the pattern being changed before considering a fix complete.
- Treat the template as authoritative when it diverges from rendered output.

## Testing Expectations

- Test every new function and error path in the implementation pass.
- Test each documented command against isolated test state: check its stdout, stderr, exit status and
  saved state.
- In the test of a failure, when its error names a recovery command, run it from the failed state, then
  check that the failed operation now succeeds.
- Document every coverage gap caused by out-of-scope mocking infrastructure.
- Label tests that require live systems or manual verification as `[Manual]`.

## CLI Usage Formatting

- Apply these rules to every command-line utility's help and version output.
- Give every new CLI flag a one-letter short form and a long form.
- Accept `-h`, `-?`, and `--help` as help flags in every utility.
- Accept `-v` and `--version` as version flags in every utility.
- Accept `help` and `version` as commands in every multi-command utility.
- Print requested help on stdout.
- Exit 0 after printing requested help.
- Print `<name> v<version>` for `--version`.
- Print the utility name in bold white followed by ` v<version>` in plain text as line one.
- Print a one-line description with no trailing period in gray as line two.
- Print the utility's URL alone, with no scheme, in dark gray as line three.
- Leave line four blank.
- Order sections as `Usage`, `Commands`, `Options`, one optional utility-specific section, `Examples`.
- Keep `Usage` and `Options` in every utility.
- Keep `Commands` only in a multi-command utility.
- Keep `Examples` last when present.
- Move help `Overview` content to the README and `Notes` content to `arch.md` Behavior.
- Keep a utility README's `### Usage` text block byte-equal to the utility's plain help output.
- Emit no escape sequence when output is not a color terminal.
- Describe each command by what it reads or writes.
- State whether each command changes files.

## Utility Results And Errors

- Check each result before reporting success: it comes from the named input and is current, and it is
  present, readable and non-blank when the command promises content.
- End each error with what failed and the exact command that recovers from the current state; when no
  command alone can, say so and name the next step.

## Go Practices

- Add single-line godoc comments to exported functions in shared Go packages.
- In each installable `cmd/<name>/main.go`, declare one constant `programVersion` on its own
  line, alone or in a `const` group. Use a double-quoted `"MAJOR.MINOR.PATCH"` literal with three
  decimal numbers and no leading zeroes. The explicit `string` type is optional.
- Raise a secondary utility's `programVersion` in the change that alters its behavior; prep sets the primary's.
- Bump the `go.mod` `go` directive and the `staticcheck` pin together, after the `staticcheck` release notes name the new Go version.
- Scan all `.go` and `.go.tmpl` files for stale import paths after a module rename.

## Project Practices
