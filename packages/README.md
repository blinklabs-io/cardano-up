# Packages

This directory hosts the `cardano-up` package itself, so that a new release
is immediately installable without waiting on a sync to a separate package
repository.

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
