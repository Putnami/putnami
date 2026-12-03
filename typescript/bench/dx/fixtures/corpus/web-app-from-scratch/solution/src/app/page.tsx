import { page } from '@putnami/web';

export default page().render(function HomePage() {
  return (
    <>
      <h1>Books</h1>
      <a href='/books'>Reading list</a>
    </>
  );
});
