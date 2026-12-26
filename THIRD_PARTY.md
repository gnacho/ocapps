# Third-party software

`ocapps` is distributed under the AGPL-3.0-only license (see [`LICENSE`](LICENSE)).

This inventory lists the modules the build and the tests actually compile, and
the license each upstream declares. It is generated, do not edit it by hand:

```sh
go run tools/thirdparty/main.go > THIRD_PARTY.md
```

CI regenerates it and fails if the committed file is out of date, so a new
dependency, or one whose license changed, cannot land without being listed here.

Resolved versions are deliberately **not** listed: they live in `go.mod` and
`go.sum`, which are the source of truth for them. Repeating them here only
created a second record that went stale on every upgrade.

## Vendored code

`third_party/goexif` is a modified copy of
[`rwcarlsen/goexif`](https://github.com/rwcarlsen/goexif), used through a
`replace` directive. Upstream is BSD-2-Clause, and its license text is kept
next to the code in [`third_party/goexif/LICENSE`](third_party/goexif/LICENSE).

No other dependency is vendored: everything else is fetched from the Go module
proxy at build time.

## Modules

| Module | License |
|---|---|
| `github.com/PuerkitoBio/goquery` | BSD-3-Clause |
| `github.com/andybalholm/cascadia` | BSD-2-Clause |
| `github.com/araddon/dateparse` | MIT |
| `github.com/aymerick/douceur` | MIT |
| `github.com/dustin/go-humanize` | MIT |
| `github.com/gen2brain/h265` | MIT |
| `github.com/go-shiori/dom` | MIT |
| `github.com/go-shiori/go-readability` | MIT |
| `github.com/gogs/chardet` | MIT |
| `github.com/google/uuid` | BSD-3-Clause |
| `github.com/gorilla/css` | BSD-3-Clause |
| `github.com/microcosm-cc/bluemonday` | BSD-3-Clause |
| `github.com/mmcdole/gofeed` | MIT |
| `github.com/mmcdole/goxpp/v2` | MIT |
| `github.com/remyoudompheng/bigfft` | BSD-3-Clause |
| `github.com/rwcarlsen/goexif` | BSD-2-Clause |
| `golang.org/x/crypto` | BSD-3-Clause |
| `golang.org/x/image` | BSD-3-Clause |
| `golang.org/x/net` | BSD-3-Clause |
| `golang.org/x/sync` | BSD-3-Clause |
| `golang.org/x/sys` | BSD-3-Clause |
| `golang.org/x/text` | BSD-3-Clause |
| `modernc.org/libc` | BSD-3-Clause |
| `modernc.org/mathutil` | BSD-3-Clause |
| `modernc.org/memory` | BSD-3-Clause |
| `modernc.org/sqlite` | BSD-3-Clause |

The license column is detected from the license file the module ships in the
module cache, at the version `go.mod` currently resolves to, so an upgrade that
changes a license changes this file too. `unrecognized` means no license file was
found, or its text did not match a known signature: check upstream before relying
on that module.
