<h1 align="center">cuebernetes</h1>
<p align="center">
    <a href="https://github.com/sondr3/cuebernetes/actions"><img alt="GitHub Actions Status" src="https://github.com/sondr3/cuebernetes/workflows/pipeline/badge.svg" /></a>
</p>

<p align="center">
    <b>A converter for Kubernetes files in Cue to KYAML</b>
</p>

> [!NOTE]
> This is in many ways a fork, or at the very least based on [cke-cue-kubernetes-resource-exporter](https://github.com/Kystverket/cke-cue-kubernetes-resource-exporter)

# Quickstart

```sh
go install github.com/sondr3/cuebernetes@latest
```

Or build it from source:

```sh
git clone https://github.com/sondr3/cuebernetes
cd cuebernetes
go install .
```

## Usage

You can either render directly to KYAML (the default) or write the files back
out to a output directory (defaults to `_yaml`). Use `--check` to verify that
the generated files on disk are up to date with their CUE sources without
writing anything; it exits with an error listing any missing, outdated or
orphaned files, which is useful in CI.

### Example data

You can either use exported fields or just a naked export. See the following
examples. One has exported named fields and one is just a single exported
namespace.

```cue
package kube

import (
	source "cue.dev/x/crd/fluxcd.io/source/v1"
	core "cue.dev/x/k8s.io/api/core/v1"
)

ns: core.#Namespace & {
    ...
}

repo: source.#HelmRepository & {
    ...
}
```

```cue
package kube

import (
	core "cue.dev/x/k8s.io/api/core/v1"
)

core.#Namespace & {
    ...
}
```

Manifests can also be nested inside structs or lists; anything with both an
`apiVersion` and a `kind` is exported, and nothing inside a manifest is treated
as a separate one. With `--split`, nested manifests are named after their path,
e.g. `objects: ns: {...}` in `app.cue` becomes `app-objects-ns.yaml`.

Each Cue file is evaluated on its own, not together with the other files in its
package, so a file cannot reference values from a sibling file. To share values
between files, put them in a separate package in the same module and import it.

### Straight out

Just point it at a file (or directory), and it'll print all the Cue files that are
Kubernetes manifests to `stdout`.

```shell
$ cuebernetes testdata/apps/podinfo.cue
# DO NOT EDIT -- generated from testdata/apps/podinfo.cue
{
  apiVersion: "v1",
  kind: "Namespace",
...
```

### Written out

> [!TIP]
> If you do `--out .` it'll write the KYAML file alongside the Cue files.

Point it at a file or directory, and it'll write those Cue manifests to the
output directory as a 1-to-1 mapping, essentially just changing the `.cue` to
`.yaml`.

```shell
$ cuebernetes -m write testdata/apps/podinfo.cue
Wrote 1 file(s)
```

Output paths mirror the source paths relative to the current directory. Sources
outside the current directory are placed relative to the file or directory you
pointed it at instead, so nothing is ever written outside the output directory.

If you want to split the exported fields in the Cue files, you can use `--split`
to write each file to its own file instead of a multi-document one.

### Orphaned files

When a Cue file or field is removed or renamed, the YAML generated from it is
left behind. `--mode write` removes such files and `--check` reports them. Only
files that start with the `# DO NOT EDIT -- generated from` header, and that
were generated from a source inside the path you pointed it at, are considered;
anything else in the output directory is left alone.

## GitHub Action

The repository doubles as an action that downloads a release binary, verifies
its checksum and runs it. It supports Linux and macOS runners.

```yaml
- uses: sondr3/cuebernetes@v0.2.0
  with:
    version: v0.2.0
    dir: clusters
    args: --check
```

Set `version` to a release tag for reproducible runs; it defaults to the latest
release, and pinning the action itself does not pin the binary it downloads.

# License

Apache.
