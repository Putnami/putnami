# ADR 0002 — Rich content crosses one allowlist boundary

## Decision

`MarkdownRenderer` passes every `html` prop through the exported
`sanitizeHtml()` immediately before its raw HTML sink. The sanitizer is a
dependency-free allowlist of the elements and attributes the document components
need. It removes executable and embedding elements, `<style>`, inline event
handlers, comments and inline `style`; script and style contents go with their
container, and other disallowed elements are unwrapped so their text survives. A
URL is entity-decoded and stripped of whitespace and control characters before
its scheme is checked: relative URLs and the documented safe schemes pass, and
`javascript:`, `vbscript:` and non-image `data:` are rejected. A
`target="_blank"` link gets `rel="noopener noreferrer"`.

Mermaid SVG is the one sink that bypasses the sanitizer, accepted only because
Mermaid loads with an integrity check and runs at `securityLevel: 'strict'`.
`MarkdownContent` sanitizes nothing: a caller that uses its raw HTML sink calls
`sanitizeHtml()` itself.

## Why

Rendered HTML can carry scripts, event attributes, CSS injection, embedded
browsing contexts and URL schemes hidden behind entities and control characters.
A blacklist grows one bypass at a time, and a markdown parser's configuration
can change, so the component that owns the sink owns its safety, and every
consumer of `@putnami/ui` gets the same boundary. This is sanitization, not
isolation.

## What would reopen it

Content that needs markup the allowlist cannot admit safely: it calls for a
sandboxed origin or iframe, not a wider allowlist.
