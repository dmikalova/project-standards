# 10. Shared HTTP middleware lives in the web packages

Status: accepted.

This decision records where the Go services get shared HTTP middleware.

## Context

On 2026-11-29 and 2026-11-30, ClaudeBot sent about 30,000 requests an hour to
gallery.keyforge.cards from one IP. It crawled the facet links, and each
combination of facets is a page. GPTBot did the same to the gallery's old
host on 2026-11-27 and 2026-11-28. The crawl cost about $7 a day in Cloud Run
CPU and egress. A robots.txt stopped both crawlers, but a crawler that does
not read robots.txt can do the same thing again.

Each Go service copies its own small middleware, such as `securityHeaders`.
Every Go service already requires this module for its mage targets (ADR 0002).
A rate limit in each service would be one more copy to keep the same.

The options:

| Option | Cost a month | Covers | Stops one IP that floods |
| --- | --- | --- | --- |
| A package in this module | $0 | the Go services | yes |
| Cloudflare in front of Cloud Run | $0 | every host | yes, but one free rule |
| A load balancer and Cloud Armor | about $25 | every host | yes |

Cloudflare's proxy can break the certificate renewal of Cloud Run domain
mappings. Cloud Armor costs more than the rest of the bill.

## Decision

**Shared HTTP middleware for the Go services is a package under `web/` in
this module. The first is `web/ratelimit`.**

- `web/ratelimit` gives each client IP a short bucket for bursts and an
  hourly bucket. The defaults are 20 requests a second, bursts of 100, and
  2,000 requests an hour. `/static/`, `/health` and `/robots.txt` are exempt.
- The client IP is the last entry of `X-Forwarded-For`, which Cloud Run
  appends. A client cannot forge it.
- The buckets are in the memory of each instance. No store is added.
- Refusals are logged as one `rate limit` summary a minute per instance: the
  number of refused requests and IPs, and the 5 IPs with the most refusals.
  A line per refusal made dozens of lines a second from one scanner, and a
  crawler at 30,000 requests an hour would add a paid log volume.
- A client that keeps sending after the 429 gets a ban (added 2026-12-20).
  100 refusals in 15 minutes block all its requests for 1 hour. A repeat
  within a week gets 6 hours, then 1 day, then 1 week. A scraper at one
  search every 3 seconds got 2,000 requests an hour through the hourly
  bucket. The ban stops it with no manual block list. Each ban is one
  `rate limit ban` warning. A deploy clears the bans.
- `RATE_LIMIT_DISABLED=true` turns the limit off without new code.
- A package under `web/` imports only the standard library and
  `golang.org/x` modules, so a service does not get a large dependency graph.

## Consequences

- A Go service adds the limit with one line around its routes.
- The limit is per instance, so N instances allow up to N times the limit.
  The services run at most 2 instances.
- The TypeScript services do not get the limit. Most of them move to Go
  (ADR 0008).
- A crawler that uses many IPs is not stopped. That needs a proxy in front of
  Cloud Run.
