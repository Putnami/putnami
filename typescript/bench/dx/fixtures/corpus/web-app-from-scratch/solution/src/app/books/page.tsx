import { Form, page, useLoaderData } from '@putnami/web';
import type { Book } from './store';

export default page().render(function BooksPage() {
  const { books } = useLoaderData<{ books: Book[] }>();
  return (
    <>
      <h1>Reading list</h1>
      <Form method='post'>
        <input name='title' required maxLength={200} />
        <input name='author' required />
        <button type='submit'>Add</button>
      </Form>
      <ul>
        {books.map((book) => (
          <li key={book.id}>
            {book.title} by {book.author}
          </li>
        ))}
      </ul>
    </>
  );
});
