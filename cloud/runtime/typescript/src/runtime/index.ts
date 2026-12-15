// Remote config + secrets sources (priority 50 / 55).
export {
  RemoteConfigSource,
  RemoteConfigError,
  configServerURLIsResolveEndpoint,
} from './remote-config-source';
export type { ResolveResponse } from './remote-config-source';
export { RemoteSecretsSource } from './remote-secrets-source';

// Identity / token sources: the env-var and GCP-metadata token sources.
export {
  discoverTokenSource,
  EnvVarTokenSource,
  GcpMetadataTokenSource,
  parseJWTExpiry,
} from './token-source';
export type { TokenSource } from './token-source';

// Strict managed Event Server destination. The framework owns provider-neutral
// request/retry semantics; Cloud owns generation pinning and Google identity.
export {
  eventServerDestination,
  googleEventServerTokenSource,
} from './event-server-destination';
export type {
  EventServerCredentialCacheOptions,
  EventServerDestinationOptions,
  EventServerRouteDescriptor,
  GoogleEventServerTokenSourceOptions,
  ManagedEventServerBinding,
  ManagedEventServerEventsConfig,
} from './event-server-destination';

// Telemetry credential: a Google ID token for the workspace collector.
export { cloudTelemetryTokenSource } from './telemetry-token-source';

// The Putnami workload token Config issues for the revision's boot reference.
export {
  discoverWorkloadTokens,
  PLATFORM_COLLECTOR_ENV,
  WorkloadTokens,
} from './workload-token';
export type { WorkloadTokenTimer, WorkloadTokensOptions } from './workload-token';

// Registration entry point for the framework config loader.
export { register } from './register';
export type { CloudRuntimeRegistrar, SourceDiscoverer } from './register';
