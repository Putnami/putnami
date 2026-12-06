# ADR 0002 — Data and request security remain server-authoritative

## Decision

Authorization runs on the server, at every endpoint a route generates. A
layout's middleware wraps every descendant page, loader endpoint, action
endpoint and not-found boundary, lazy modules included, and a page's middleware
wraps the page and its colocated data endpoints. Loader and action builders
validate their declared input and resolve their injected dependencies on the
server before the handler runs. In the browser, a route's security is a hint for
conditional UI only: hydration serializes `authenticated`, resolved roles and
scopes, never tokens or general claims, and a function guard reads as denied
there while the server runs it.

Every value SSR embeds, loader and action data, errors, basename and security
hints, is escaped for a script context, and each request owns its document
metadata and CSP nonce. React routes apply a CSP by default: SSR gives every
framework script the request's nonce, and a prerendered page allows the inline
scripts of its head by the sha256 hashes recorded when it rendered, and no other
inline script. Action POSTs require the CSRF token, echoed in a header or the
hidden `CsrfInput` field, so enhanced and no-JavaScript forms pass one check.
Opting out of either is explicit. The default page-cache key includes a stable
fingerprint of the authenticated user and the query string, and a redirect is
not cached.

## Why

A caller can reach a generated loader or action endpoint directly, or with
JavaScript off: a guard on the rendered page alone, or a decision taken from
browser state, leaves the data open. Script content has its own termination
rules, cached HTML can hold one user's data, and a progressive form needs the
same CSRF boundary as a scripted one.

## What would reopen it

A route whose data the browser must read or change through an endpoint that
cannot carry the server middleware of its route.
