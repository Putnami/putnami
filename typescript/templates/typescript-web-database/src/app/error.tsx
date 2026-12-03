import { error } from '@putnami/web';

export default error().render(function ErrorPage() {
  return (
    <>
      <h1>Something went wrong</h1>
      <p>Please try again later.</p>
    </>
  );
});
