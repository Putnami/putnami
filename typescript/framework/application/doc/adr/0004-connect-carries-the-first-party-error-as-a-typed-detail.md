# ADR 0004 — Connect carries the first-party error envelope as a typed detail

## Decision

Over Connect, an error's `code` is one of the sixteen Connect codes, and its
HTTP status is the one the Connect specification pairs with that code. The
first-party envelope travels in a Connect error detail of type
`putnami.client.v1.FrameworkError`:

```proto
message FrameworkError {
  string code = 1;         // the stable framework code
  int32 http_status = 2;   // the status the same error carries over REST
  string details_json = 3; // the declared `details` member, canonical JSON
}
```

The detail's `value` is the binary protobuf as unpadded base64, beside a `debug`
rendering no client may depend on. A validation failure also carries a
`google.rpc.BadRequest` detail. A generated Putnami client rebuilds from the
detail the same `ClientFrameworkError` a REST call raises; a third-party Connect
client reads a code it knows and ignores the detail it does not.

## Why

Connect admits no application-defined code: a code outside the sixteen makes a
conforming client ignore it and infer one from the HTTP status. A detail is the
protocol's own mechanism for typed error data, so the finer framework code and
the declared details reach a Putnami client without contradicting what any other
client reads. `details_json` is a string because the details schema differs per
operation: the descriptor stays fixed, and the payload stays the exact bytes a
client validates. Clients in every language decode this message, so its type
name and field numbers cannot change once published.

## What would reopen it

A Connect specification that admits application-defined codes, or details that
other clients must decode without the Putnami descriptor.
