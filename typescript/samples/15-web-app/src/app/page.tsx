// src/app/page.tsx
import { CsrfInput, Form, Link, page, useActionData, useLoaderData } from '@putnami/web';
import type { Book } from '../books/books.table';
import type { AddBookFailure } from './action';

export default page().render(function BooksPage() {
  const { books } = useLoaderData<{ books: Book[] }>();
  const result = useActionData<unknown, AddBookFailure>();
  const failed = result && !result.ok ? result : undefined;

  return (
    <>
      <h1>Books</h1>
      <table>
        <thead>
          <tr>
            <th>Title</th>
            <th>Author</th>
            <th>Read</th>
          </tr>
        </thead>
        <tbody>
          {books.map((book) => (
            <tr key={book.id}>
              <td>
                <Link to={`/books/${book.id}`}>{book.title}</Link>
              </td>
              <td>{book.author}</td>
              <td>{book.read ? 'yes' : 'no'}</td>
            </tr>
          ))}
        </tbody>
      </table>
      <Form method='post'>
        <CsrfInput />
        <input name='title' placeholder='Title' defaultValue={failed?.title} />
        <input name='author' placeholder='Author' defaultValue={failed?.author} />
        {failed && <p role='alert'>{failed.error}</p>}
        <button type='submit'>Add</button>
      </Form>
    </>
  );
});
