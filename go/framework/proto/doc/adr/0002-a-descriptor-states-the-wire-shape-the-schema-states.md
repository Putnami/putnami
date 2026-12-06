# ADR 0002 — The descriptor states the wire shape the JSON schema states

## Decision

The Protobuf descriptor a Go provider publishes states exactly what its
published JSON schema states. Each field carries its kind, its wire number,
explicit proto3 presence (set exactly when the schema lets the property be
absent or null), its oneof group, and a map's key and value types. `int` is
`int64` and `uint` is `uint64`; a 32-bit width needs a 32-bit Go type. `[]byte`
is one `bytes` value. A non-struct request section is carried, not dropped.
The field set comes from the selector the schema and the body validator use,
so embedded structs flatten identically in all three.

A declaration proto3 cannot carry (a non-string map key, a nested list, a map
of lists) is refused at generation, naming the declaration and the remedy, and
the provider does not start with a wrong descriptor. No proto3 enum or oneof
is synthesized from a Go declaration: a contract enum stays a proto3 `string`,
so its values are byte-identical on both transports.

`Document.RouteMethods()` is the single join between a route and its protobuf
method identity; the OpenAPI projection and the Connect bridge read it instead
of recomputing an RPC name.

## Why

One Go declaration produces an OpenAPI document for REST clients and a
descriptor for Connect clients. A disagreement between them is silent: the
client compiles, calls, and decodes the wrong value. Once published, the
descriptor is what deployed `connect+proto` clients decode with.

## What would reopen it

A Go declaration kind that the schema and proto3 can both carry but would map
differently, or a need to emit native proto3 enums or oneofs from Go
declarations. Either changes values deployed clients decode and needs a new
contract version.
