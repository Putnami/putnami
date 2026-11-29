// The root entry point holds the default path: what an application that serves
// HTTP and API routes loads whatever it uses. Every optional feature lives on
// its own subpath (`@putnami/application/openapi`, `/grpc`, `/oauth`, `/static`,
// `/security`, `/cache`, `/capabilities`, `/features`, ...), so an application
// that does not use a feature does not load its code. See
// decisions/root-barrel-holds-the-default-path.json.
export * from './api';
export * from './application';
export { application as app } from './application';
export {
  type CapabilityProvenanceContributor,
  type CapabilityProvenanceMetadata,
  isCapabilityProvenanceContributor,
} from './capabilities/provenance';
export {
  type CapabilityRequirement,
  type RequiredCapabilityContributor,
  isRequiredCapabilityContributor,
} from './capabilities/requirement';
export {
  type LifecycleContribution,
  type LifecycleContributor,
  isLifecycleContributor,
} from './capabilities/lifecycle';
export * from './config';
export * from './features/design-contract';
export type { DesignBuilder } from './features/design-graph';
export * from './http';
export * from './platform';
export * from './session';
export * from './bundled';
export * from './telemetry';
