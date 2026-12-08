import { page } from '@putnami/web';

/** A page whose loader answers 404 for every book: the nearest not-found page renders in its place. */
export default page().render(function BookPage() {
  return <section data-testid='page'>Book</section>;
});
