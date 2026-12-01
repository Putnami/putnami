/**
 * A stand-in for the `src/main.ts` of a task's project. The hidden checks'
 * helper imports `../../src/main` from the project's test/dx-bench-check/;
 * from fixtures/corpus/check/ that path is this file, so the corpus
 * type-checks in this repository against the framework of the tree.
 */
import { application, http } from '@putnami/application';

export const app = () => application().use(http());
