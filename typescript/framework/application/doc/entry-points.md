# Entry points

`@putnami/application` exports its default path from the package root: what an
application that serves HTTP and API routes loads whatever it uses. Each optional
feature lives on its own subpath, so an application that does not use a feature
does not load its code. A tasks API that serves `/health` and a few routes over
`@putnami/database` loads 267 framework modules instead of 354, and 1.6 MB of
source instead of 2.5 MB.

| Entry point | What it exports |
|-------------|-----------------|
| `@putnami/application` | `application()`, modules and plugins, `http()`, `api()`, `endpoint()`, routes, middleware, `logger()`, `platform()`, configuration, sessions, telemetry, the bundled loader registry, the capability and design-graph contracts a plugin implements |
| `@putnami/application/openapi` | `openapi()`, `generateOpenApiSpec`, the OpenAPI document types |
| `@putnami/application/grpc` | `grpc()`, the Connect protocol and the protobuf codec |
| `@putnami/application/proto` | `proto()`, `generateProto` |
| `@putnami/application/oauth` | `oAuth2()`, `OAuthService`, `accessToken()` |
| `@putnami/application/security` | `authenticate()`, the strategies, `SecurityMiddleware`, the keyring, secret digests |
| `@putnami/application/static` | `staticFiles()`, `publicFolder()` |
| `@putnami/application/cache` | `cache()`, `evictCache()`, `clearCache()`, the cache storages |
| `@putnami/application/capabilities` | the capability manifest producer and validators |
| `@putnami/application/features` | the design graph builder, feature evidence and verification |
| `@putnami/application/darc` | the DARC runtime components |
| `@putnami/application/architecture` | the architecture contract types and import validator |
| `@putnami/application/contracts` | the contract IR, its emitters and `contractTwins()` |
| `@putnami/application/http-routes` | the HTTP route inventory |
| `@putnami/application/testing` | `createTestApp()`, `createGrpcTestClient()`, test helpers |
| `@putnami/application/conformance` | the health-probe conformance pack |

`@putnami/database` follows the same rule: the test provider (`provision`,
`TestProviderSkip`, `ENV_TEST_BINDING`) is on `@putnami/database/testing`, and the
database session store (`DatabaseSessionStore`, `sessionMigrations`) is on
`@putnami/database/session`.

## Migrating from a single entry point

Only import paths change; every name keeps its behaviour. Split an import that
names a moved export:

| Before | After |
|--------|-------|
| `import { api, openapi } from '@putnami/application'` | `import { api } from '@putnami/application'` and `import { openapi } from '@putnami/application/openapi'` |
| `import { grpc, encodeProto } from '@putnami/application'` | `import { grpc, encodeProto } from '@putnami/application/grpc'` |
| `import { proto } from '@putnami/application'` | `import { proto } from '@putnami/application/proto'` |
| `import { oAuth2, accessToken } from '@putnami/application'` | `import { oAuth2, accessToken } from '@putnami/application/oauth'` |
| `import { authenticate, apiKeyStrategy, SecurityMiddleware } from '@putnami/application'` | `import { authenticate, apiKeyStrategy, SecurityMiddleware } from '@putnami/application/security'` |
| `import { staticFiles } from '@putnami/application'` | `import { staticFiles } from '@putnami/application/static'` |
| `import { cache, clearCache } from '@putnami/application'` | `import { cache, clearCache } from '@putnami/application/cache'` |
| `import { buildDesignGraph } from '@putnami/application'` | `import { buildDesignGraph } from '@putnami/application/features'` |
| `import { DarcPlugin } from '@putnami/application'` | `import { DarcPlugin } from '@putnami/application/darc'` |
| `import { contractTwins } from '@putnami/application'` | `import { contractTwins } from '@putnami/application/contracts'` |
| `import { provision } from '@putnami/database'` | `import { provision } from '@putnami/database/testing'` |
| `import { DatabaseSessionStore } from '@putnami/database'` | `import { DatabaseSessionStore } from '@putnami/database/session'` |

A name that is no longer exported from the root fails the type check with
`has no exported member`; the table above names its new entry point. A plugin
that contributes to the design graph keeps importing `DesignBuilder`,
`designServiceNode` and the other contributor contracts from the root.
