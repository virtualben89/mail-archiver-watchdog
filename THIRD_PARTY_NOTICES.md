# Third-party notices

## Source code

The source code of this repository is licensed under the MIT License,
Copyright (c) virtualben89, see [LICENSE](LICENSE). It has no third-party Go
module dependencies (standard library only, no `go.sum`).

## Container image

The image `ghcr.io/virtualben89/mail-archiver-watchdog` is built `FROM scratch`
and additionally contains:

| Component | License | Copyright | License text in the image |
|---|---|---|---|
| This program | MIT | virtualben89 | `/licenses/LICENSE` |
| Go runtime and standard library (linked into the binary, including the embedded `time/tzdata`) | BSD-3-Clause | The Go Authors | `/licenses/go/LICENSE` |
| Mozilla CA certificate bundle (`/etc/ssl/certs/ca-certificates.crt`, from Alpine's `ca-certificates` package) | MPL-2.0 | Mozilla Foundation and contributors | `/licenses/ca-certificates/LICENSE` |

The image label `org.opencontainers.image.licenses` is the SPDX expression
`MIT AND BSD-3-Clause AND MPL-2.0`.

The Mozilla CA bundle is unmodified data. MPL-2.0 applies to it as a file;
its source is the Mozilla `certdata.txt` as packaged by Alpine Linux
(<https://gitlab.alpinelinux.org/alpine/ca-certificates>,
<https://hg.mozilla.org/mozilla-central/file/tip/security/nss/lib/ckfw/builtins/certdata.txt>).
The MPL-2.0 text is kept in `third_party/ca-certificates/LICENSE` because the
build image does not ship it.

To read the texts from a pulled image without a shell:

```sh
id=$(docker create ghcr.io/virtualben89/mail-archiver-watchdog:latest)
docker cp "$id:/licenses" ./licenses && docker rm "$id"
```
