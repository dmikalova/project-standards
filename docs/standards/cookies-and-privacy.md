# Cookies and privacy

Every site follows this standard. ADR 0012 gives the reasons.

This standard is not legal advice.

## Cookies

A site sets only first-party cookies. Each cookie must be one of these:

- **Strictly necessary.** The site cannot give the service that the visitor
  asked for without it. Examples: a login session cookie, a CSRF cookie.
- **A preference that the visitor chose.** Examples: `kf-theme` and
  `kf-theme-mode` (the theme), `tz` (the time zone, to find the visitor's
  local day).

Rules for each cookie:

- Set the shortest lifetime that the purpose needs.
- Set `Secure` on HTTPS.
- Set `SameSite=Lax` or `SameSite=Strict`.
- Set `HttpOnly` if no script reads the cookie.
- Do not put an ID in a preference cookie.
- Do not use a cookie to count or follow a visitor.

These cookies do not need consent under the EU ePrivacy Directive, Art. 5(3).
So a site shows no cookie banner. If a site needs a cookie that is not in the
list above, do not add it. Write an ADR first.

## Third-party resources

- Self-host every script, font and style.
- Do not load a third-party script, iframe or embed that sets cookies or
  tracks.
- Do not use these, or a resource like them:
  - Google Analytics and Google Tag Manager (`googletagmanager.com`,
    `google-analytics.com`)
  - Ad pixels, such as the Meta pixel (`connect.facebook.net`)
  - Social widgets and embeds
  - Google One Tap (`accounts.google.com/gsi`)
  - Google Fonts and CDN-hosted scripts or styles
- Use a plain link to a third party, not an embed.
- Images from the project's own buckets are first-party resources.

## Analytics

A site can have analytics only if all of these are true:

- The analytics set no cookie and use no other storage on the device.
- The analytics run on the server, or count in aggregate in the first party.
- No third party gets the page views.

## Privacy section

Each site has a privacy section in its About dialog. The section contains:

- Each cookie, with its name, its purpose and its lifetime.
- The localStorage keys, at a summary level (for example "puzzle progress").
- The data that the server keeps, and for how long.
- A statement that the site does not track the visitor.
- After accounts launch: how to delete an account and how to export its data.

Update the privacy section in the same change that adds a cookie, a
localStorage key or server-side data.

## Accounts

These rules apply when a site adds accounts:

- Make account data private by default.
- Use the contract (GDPR Art. 6(1)(b)) as the lawful basis for account data.
  Do not ask for consent for data that the account needs.
- Build account deletion before accounts launch.
- Build data export before accounts launch.
- Keep only the account data that the service needs.

## Review

Check each change against this standard if the change adds one of these:

- A cookie
- A localStorage key
- A third-party script, style, font, iframe or embed
- Server-side data about a visitor
