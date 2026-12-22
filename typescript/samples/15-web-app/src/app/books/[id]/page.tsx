// src/app/books/[id]/page.tsx
import { CsrfInput, Form, Link, page, useLoaderData } from '@putnami/web';
import type { Book } from '../../../books/books.table';

export default page().render(function BookPage() {
  const { book } = useLoaderData<{ book: Book }>();
  return (
    <>
      <h1>{book.title}</h1>
      <Form method='post'>
        <CsrfInput />
        <button type='submit' name='intent' value='toggle'>
          {book.read ? 'Mark unread' : 'Mark read'}
        </button>
      </Form>
      <Form method='post'>
        <CsrfInput />
        <input name='title' defaultValue={book.title} required />
        <button type='submit' name='intent' value='rename'>
          Rename
        </button>
      </Form>
      <Link to='/'>All books</Link>
    </>
  );
});
