import { notFound } from '@putnami/web';

export default notFound().render(function NotFoundPage() {
  return (
    <>
      <h1>404</h1>
      <p>Page not found</p>
    </>
  );
});
