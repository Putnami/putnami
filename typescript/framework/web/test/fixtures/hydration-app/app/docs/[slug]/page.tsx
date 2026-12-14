import { page } from '@putnami/web';

/** A page under the docs layout whose loader answers 404 for every slug. */
export default page().render(function DocPage() {
  return <section data-testid='page'>Doc</section>;
});
