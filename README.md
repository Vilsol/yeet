# Yeet [![build](https://github.com/Vilsol/yeet/actions/workflows/build.yml/badge.svg)](https://github.com/Vilsol/yeet/actions/workflows/build.yml) ![GitHub go.mod Go version](https://img.shields.io/github/go-mod/go-version/vilsol/yeet) ![GitHub tag (latest by date)](https://img.shields.io/github/v/tag/vilsol/yeet)

CLI Usage: [Docs](./docs/yeet.md)

## Features

* Fast
* 0 setup
* Local fs support
* S3 support
* Redis-backed S3 support
* Cuckoo filter for Redis-S3
* File watching (local only)
* Browser caching and range requests

## Behaviour

* Folders serve their index file (`--index-file`), so `/docs` and `/docs/` both serve `/docs/index.html`.
* `--paths .` serves the whole folder or bucket.
* Files and folders that start with a dot return a 404, except `/.well-known/`. Use `--hidden-files` to serve them.
* On `SIGTERM` or Ctrl+C, running downloads get up to 30 seconds to finish. Docker only waits 10 seconds by default, use `docker stop -t 30` or `stop_grace_period` to change that.
* All requested files stay in memory. With `--max-memory 512MB`, the least recently used ones are dropped and loaded again when needed.
  The limit is for the files, the whole process can need about twice as much. A file larger than the limit still needs its full size while it is being sent.
* `--compression` sends text files with Brotli or gzip. Every file is compressed once in the background, the first visitor gets the original.
* Files are sent with `ETag`, `Last-Modified` and `Cache-Control: no-cache`. Browsers keep them, but check for changes every time.
  Behind a CDN this also makes the CDN check every time. Use `--cache-control` to change the header, or `--cache-control ""` to not send it.
  An S3 object's own `Cache-Control` always wins, except when it is served as the 404 fallback.

## Docker

```
docker run -v /path/to/data:/www -p 8080:8080 ghcr.io/vilsol/yeet:latest
```

## Benchmarks (GOMAXPROCS=1)

Measured with Go 1.27 on an AMD Ryzen 5 7600X.

### Baseline

```
BenchmarkServerGet1ReqPerConn                             518497              1165 ns/op              48 B/op          1 allocs/op
BenchmarkServerGet2ReqPerConn                             674730               841 ns/op              48 B/op          1 allocs/op
BenchmarkServerGet10ReqPerConn                           1047085               549 ns/op              48 B/op          1 allocs/op
BenchmarkServerGet10KReqPerConn                          1212960               499 ns/op              48 B/op          1 allocs/op
BenchmarkServerGet1ReqPerConn10KClients                   413830              1283 ns/op              58 B/op          1 allocs/op
BenchmarkServerGet2ReqPerConn10KClients                   621836               909 ns/op              52 B/op          1 allocs/op
BenchmarkServerGet10ReqPerConn10KClients                  871802               597 ns/op              51 B/op          1 allocs/op
BenchmarkServerGet100ReqPerConn10KClients                1198024               525 ns/op              50 B/op          1 allocs/op
```

### With cache expiry

```
BenchmarkServerGet1ReqPerConnExpiry                       521864              1155 ns/op              48 B/op          1 allocs/op
BenchmarkServerGet2ReqPerConnExpiry                       712425               874 ns/op              48 B/op          1 allocs/op
BenchmarkServerGet10ReqPerConnExpiry                     1017972               574 ns/op              48 B/op          1 allocs/op
BenchmarkServerGet10KReqPerConnExpiry                    1000000               524 ns/op              48 B/op          1 allocs/op
BenchmarkServerGet1ReqPerConn10KClientsExpiry             398202              1288 ns/op              55 B/op          1 allocs/op
BenchmarkServerGet2ReqPerConn10KClientsExpiry             562123               958 ns/op              53 B/op          1 allocs/op
BenchmarkServerGet10ReqPerConn10KClientsExpiry            871999               635 ns/op              51 B/op          1 allocs/op
BenchmarkServerGet100ReqPerConn10KClientsExpiry          1162974               498 ns/op              49 B/op          1 allocs/op
```
