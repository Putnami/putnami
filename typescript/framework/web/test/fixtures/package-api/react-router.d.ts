// Stands in for React Router's type declarations, which the package no longer
// installs: the API walk treats a type declared here as one React Router
// declares, so test/fixtures/package-api/leaks.ts proves it finds each.

export interface Location {
  pathname: string;
  search: string;
  hash: string;
  state: unknown;
  key: string;
}

export interface Path {
  pathname: string;
  search: string;
  hash: string;
}

export type NavigateFunction = (to: string) => void;

export interface RouteObject {
  path?: string;
  children?: RouteObject[];
}
