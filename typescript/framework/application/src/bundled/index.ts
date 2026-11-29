export { registerModuleLoader, loadRegisteredModule, hasRegisteredModules } from './module-registry';
export { generatedLoaderKey, generatedLoaderPlugins, generatedLoaderSlot } from './loader-slot';
export { type BundledStartGuard, registerBundledStartGuard, reportPendingBundledStartGuard } from './start-guard';
export {
  API_ROUTE_FILES,
  GENERATE_COMMAND,
  holdsRouteFile,
  MissingGeneratedRoutesError,
  PAGE_ROUTE_FILES,
} from './missing-routes';
