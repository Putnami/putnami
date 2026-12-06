# ADR 0001 — Visitor identity is a daily-rotating server-side hash unless the application asks for consent

## Decision

`@putnami/analytics` collects without cookies by default. The visitor id is
`base64url(HMAC-SHA256(dayKey, app + "\n" + clientIp + "\n" + uaFamily))`
truncated to 22 characters, with
`dayKey = HMAC-SHA256(secret, "putnami-analytics/v1/" + utcDay)`, so one person
gets unrelated ids on either side of UTC midnight by construction. The client
address and the raw user agent exist only inside that function: no network
address, raw `User-Agent`, query string, page title, form field, token or e-mail
is written to the database, a metric or a log. The plugin refuses to start
without a server-side key (`analytics.secret`, else `session.cookieSecret`), and
without a database it derives no visitor id at all.

A persistent visitor cookie (`mode: 'identified'`) is minted only after the
application's `consent(ctx)` callback returned `true`. It is signed server-side
and checked in constant time; a cookie that fails the check is no cookie.
`Sec-GPC: 1` and `DNT: 1`, both respected by default, force cookieless
collection before the consent callback runs. The browser is never told who it
is: the bootstrap it receives carries no visitor or user id.

## Why

Under the CNIL audience-measurement exemption, a measurement that cannot follow
a visitor across days, sites or sessions needs no consent banner, so an
application can compose the plugin with no UI or legal work. A durable visitor
is personal data, and asking for consent is the application's decision. A key
derived from the day rotates without a job that might not run, and an id the
browser never holds cannot be read and sent elsewhere by a script on the page.

## What would reopen it

A change in the exemption's conditions, or an audience need that identified mode
with the application's own consent cannot meet.
