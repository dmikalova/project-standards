# 12. Sites set no cookie that needs consent

Status: accepted.

This decision records which cookies and third-party resources a site can use,
and what a site tells its visitors about the data that it keeps.

This record is not legal advice. It gives the user's reading of the rules.

## Context

The user does not want cookie banners on the sites.

The sites set a small number of first-party cookies:

| Cookie | Purpose | Set by |
| --- | --- | --- |
| `kf-theme`, `kf-theme-mode` | The theme that the visitor chose | The theme picker (mklv-ui) |
| `tz` | The visitor's time zone, to find the visitor's local day | Pages with a daily puzzle |

The sites also keep some state in localStorage, such as puzzle progress. Some
sites plan to add accounts and a login session.

The EU ePrivacy Directive, Art. 5(3), requires consent before a site stores
or reads information on the visitor's device. The same article exempts
storage that is strictly necessary for a service that the visitor explicitly
asked for. EU regulators (the Article 29 Working Party, Opinion 04/2012) read
this exemption to include a login session cookie, a security cookie, and a
cookie that keeps a user-interface choice that the visitor made. The theme
and time zone cookies keep a choice or a setting for a page that the visitor
asked for. They do not identify the visitor across sites.

Third-party resources are different. Analytics, ad pixels, social widgets,
Google One Tap, and some CDNs set or read their own cookies, or let a third
party see each page view. These are not strictly necessary, so they need
consent, and consent needs a banner.

GDPR Art. 6 needs a lawful basis for each use of personal data. Art. 6(1)(b)
allows the use of data that is necessary to perform a contract with the data
subject. Account data is necessary to give the visitor the account that the
visitor asked for.

The options:

| Option | Banner | Cost | Insight into traffic |
| --- | --- | --- | --- |
| Only necessary and preference cookies, no third parties | No | Self-host every script, font and style | Server logs and first-party counts only |
| Third-party analytics with a consent banner | Yes | A consent tool, and a banner on every page | Full, for visitors who agree |
| Third-party analytics without consent | No | None | Full, but against the ePrivacy rules |

## Decision

**A site sets only first-party cookies that are strictly necessary or that
keep a preference that the visitor chose. A site loads no third-party
resource that sets cookies or tracks. So a site shows no cookie banner.**

The rules are in
[the cookie and privacy standard](../standards/cookies-and-privacy.md). In
short:

- A site self-hosts its scripts, fonts and styles.
- If a site adds analytics, the analytics are cookieless, and they run on
  the server or count in aggregate in the first party only.
- Each site has a privacy section in its About dialog. The section lists the
  cookies, the localStorage keys and the server-side data. It states that
  the site does not track the visitor.
- Account data is private by default. The lawful basis for account data is
  the contract (GDPR Art. 6(1)(b)), not consent. Account deletion and data
  export exist before accounts launch.
- A review of a change that adds a cookie or a third-party resource checks
  the change against the standard.
- The `trackers` check fails if a page source names a known tracker host.
  The standard lists the hosts. A project that serves no page turns the
  check off with `tools.trackers.skip` in `mklv.config.json`.

## Consequences

- No site needs a consent tool or a banner.
- The sites get no third-party analytics. Traffic data comes from server
  logs and first-party counts.
- A site cannot use Google One Tap, embedded videos, or social widgets that
  load from a third party. A plain link to the third party is allowed.
- Each site must keep its privacy section current when it adds a cookie, a
  localStorage key or server-side data.
- A launch of accounts waits for account deletion and data export.
- A change in the rules or in the regulators' reading can make this decision
  wrong. Check this decision again before a site adds a new kind of data.
