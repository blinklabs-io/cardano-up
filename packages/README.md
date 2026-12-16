# Packages

This directory hosts the `cardano-up` package itself, so a new release's
manifest is committed here right after publishing, instead of waiting on a
sync to a separate package repository. Existing installations may still
serve a cached copy of the registry for up to 24 hours; run
`cardano-up update` to refresh it immediately.

Every other package lives in

github.com/blinklabs-io/cardano-up-packages

`cardano-up` queries this repository first and falls back to
`cardano-up-packages` for any package name not defined here (multi-repo
support). See the "Creating and maintaining packages" section of the root
[README.md](../README.md) for the package file format and local-testing
instructions.

## Version Maintenance

A new version of `cardano-up/cardano-up-{version}.yaml` is added and
committed to `main` automatically by
[`package-release.yml`](../.github/workflows/package-release.yml) once a
release is published. To do it by hand instead, or to validate package
files, use the existing `cardano-up` tooling:

```bash
cardano-up validate packages/
./scripts/add-version.sh cardano-up 0.20.0
```

`add-version.sh` requires GNU `sort -V` and GNU `sed -i` (both present in
the CI runner by default). On macOS, install GNU coreutils/sed (`brew
install coreutils gnu-sed`) and put the unprefixed commands ahead of the
BSD ones on `PATH` before running it, since the script calls plain `sort`
and `sed`, not `gsort`/`gsed`:

```bash
export PATH="$(brew --prefix coreutils)/libexec/gnubin:$(brew --prefix gnu-sed)/libexec/gnubin:$PATH"
```
