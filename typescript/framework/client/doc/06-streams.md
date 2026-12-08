# Streams

Generated first-party streams go through `BaseClient`:

| Method | Declared shape | Transport |
| --- | --- | --- |
| `serviceStream` | `stream: 'server'` | the declared transports, in declared order, with a fallback before admission |
| `serviceClientStream` | `stream: 'client'` | WebSocket |
| `serviceBidiStream` | `stream: 'bidirectional'` | WebSocket |

Facts to rely on:

- The socket is opened the way a browser must open it:
  `new WebSocket(url, 'putnami.service.v1')`. No header, no credential in the
  URL, no token in the subprotocol list. Identity, credentials, budget and
  propagation context travel in the `init` frame.
- Every stream, SSE or WebSocket, traverses one `StreamSession`: five phases
  (`connecting → admitted → active → terminal → closed`), one terminal, one call
  measurement, one breaker verdict, four budgets (`handshakeMs`, `idleMs`,
  `maxFrameBytes`, `maxBufferedMessages`) distinct from the declared duration.
- Admission is the provider's protocol acceptance, never the first message.
  Retry is legal only before admission.
- A wire refusal carries the contract's own diagnostic code on
  `error.contractCode` (`client_contract.*`), the same code the Go client and
  both providers report for the same scene.
- `resumed: true` is accepted only when this client asked for a resume on a
  transport that declares one.
- A 401 or 403 admission refusal invalidates the credential exactly once and
  never replays the operation.

## Declared preference and fallback

`serviceStream` walks the declared transports in order and opens the first it can
carry. It opens the **next** one only when the provider *answered* that this wire
is not served at this path: HTTP 404, 405 or 426, gRPC status 12
`UNIMPLEMENTED`, or a completed handshake that did not select
`putnami.service.v1`. Every other answer is a fact about the call and is
surfaced as it is.

A fallback is only legal for an operation the provider declared `safe` or
`idempotent`, and there is none after admission. `serviceClientStream` and
`serviceBidiStream` never fall back: the caller's own messages would travel
twice.

## Declared resume

A server stream continues over a new socket after a transport break when the
transport declares `websocket.resume`, the operation declares
`resilience.stream.reconnect`, and the operation is declared `safe`. The
continuation presents the token the previous `ready` issued and the sequence of
the last message the caller completely received, re-resolves its credentials
before it dials, and is bounded by `MAX_STREAM_RESUME_ATTEMPTS` (5). A provider
that answers it with a fresh stream is refused rather than consumed. Nothing
continues unless the declaration says so.

`websocket.resume` is one of two second halves: an SSE transport that declares
`sse.continuation` satisfies the same `reconnect`, and
[Declared SSE continuation](#declared-sse-continuation) holds its rules. In
both, the binding's `credentials()` is resolved again on every reopening, so
each connection carries a credential valid when it dials
(`test/runtime/sse-continuation.test.ts`, "continues on another instance after
the last position the caller received, with a renewed credential").

## Provider-owned WebSocket wires

An operation whose `websocket` transport declares `wire: "provider"` emits a
method returning `Promise<ByteStream>` (encoding `binary`: `readable`,
`writable`, `closed`, `close()`) or `FrameStream<Send, Message>` (encoding
`json`: `send()`, `close()` and the observer callbacks). `BaseClient` opens them
with `serviceByteStream` and `serviceFrameStream`. The socket is opened with the
upgrade request's own headers and exactly the declared token; a runtime whose
`WebSocket` cannot carry headers (a browser) fails with
`ClientTransportUnavailableError` before dialing. A refused upgrade is a
`ClientResponseContractError`: the platform hides its status. Frames are
validated against the declared schemas, octets are split under the declared
frame budget, a normal close completes and any other close fails with its code.

## Declared SSE continuation

An SSE transport that declares `sse.continuation` (clientcontract ADR an-sse-stream-declares-how-it-continues-and-a-negotiated-stream-ends-explicitly)
speaks the negotiated wire on every connection: the request carries
`X-Putnami-Stream-Wire: putnami.sse.v1`, and a response without that
acknowledgment is a contract error before any message, with no fallback. The
stream ends only at `event: complete` or a typed error; an end of body before
either is an interruption. With `resilience.stream.reconnect` on a safe stream,
an interruption reopens the same operation in the same session:

- **Cursor mode** reopens with the declared query parameter set to the cursor of
  the **last message the subscribed caller received**. A value is handed over
  only while `onMessage` has a handler, so a received value is one the caller
  took; values decoded before the caller subscribed are dropped on the
  reopening and sent again by the provider. Nothing arrives twice.
- **Best-effort mode** reopens with the original query and keeps its queue.
  Messages produced while no connection was open may be missing or repeated.
- Credentials are resolved again for every reopening. A reopening refused with
  401 re-mints a forwarded user credential once through the binding's `refresh`;
  the first opening never re-mints.
- Reopenings share `MAX_STREAM_RESUME_ATTEMPTS` with WebSocket resume. A typed
  error, a contract error, cancellation or an expired budget never reopens.
- One session, one breaker verdict, one terminal and one call measurement,
  whichever connection carried the stream.

A generated client whose contract declares a continuation calls
`requireClientRuntimeCapabilities(['sse-continuation'])` when it loads.
