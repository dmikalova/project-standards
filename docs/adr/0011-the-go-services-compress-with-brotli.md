# 11. The Go services compress with brotli

Status: accepted.

This decision records how the Go services compress their responses.

## Context

No Go service compressed its pages. Only vex sent compressed files, and only
its prebuilt static files. On 2026-11-30 a gallery results page was 123 KB.
Egress was the largest cost on the bill, and a crawler on 2026-11-29 made the
gallery send 26 GB of HTML in one day.

Pages and Datastar event streams change with each request, so they must be
compressed when they are sent. Versioned static files never change for their
URL, so they can be compressed once.

Each level on the 123 KB gallery page (Apple M-series, one core):

| Encoding | Bytes | Of raw | Time |
| --- | --- | --- | --- |
| gzip 1 | 18,901 | 15.3% | 0.45 ms |
| gzip 6 | 16,557 | 13.4% | 0.64 ms |
| gzip 9 | 16,326 | 13.2% | 3.58 ms |
| brotli 3 | 17,184 | 13.9% | 0.59 ms |
| brotli 4 | 15,966 | 12.9% | 0.82 ms |
| brotli 5 | 14,718 | 11.9% | 1.00 ms |
| brotli 6 | 14,687 | 11.9% | 1.03 ms |
| brotli 7 | 14,621 | 11.9% | 1.35 ms |
| brotli 11 | 12,991 | 10.5% | 80.90 ms |

Brotli 5 sends 11% fewer bytes than gzip 6 for 0.4 ms more. Levels 6 and 7
cost more time for almost no gain. Brotli 11 is too slow for each request,
but it is cheap if it runs once for each static file.

ADR 0010 says that a package under `web/` imports only the standard library
and `golang.org/x`. Neither has a brotli encoder.

## Decision

**The Go services wrap their routes with `web/compress`, which prefers
brotli and depends on `github.com/andybalholm/brotli`.**

- The client's Accept-Encoding picks brotli, then gzip, then no compression.
  Every response gets `Vary: Accept-Encoding`.
- A page or an event stream is compressed as it is sent, at brotli 5 or
  gzip 6, with pooled writers. Flush sends each Datastar event. Datastar's own
  compression stays off, so nothing is compressed twice.
- A response with `immutable` in its Cache-Control is compressed once, at
  brotli 11 or gzip 9, and kept in memory by URL, up to 32 MiB. Later
  requests get the stored bytes without the handler.
- The middleware skips a response that is already encoded, a body under
  1 KB, a type that does not compress (images, fonts, video, archives), HEAD
  and Range requests, and 204 and 304 responses.
- The service wraps it inside the rate limit, so a refused request costs no
  compression.
- `github.com/andybalholm/brotli` is an exception to ADR 0010. It is pure Go,
  has no dependencies, and vex already uses it.

## Consequences

- A page is sent in about 12% of its bytes.
- The first request for each static file takes up to about 100 ms longer on a
  new instance.
- The static cache uses up to 32 MiB of each instance's memory.
