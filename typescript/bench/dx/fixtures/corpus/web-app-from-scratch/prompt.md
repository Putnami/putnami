Make a small server-rendered web app, a reading list, as the TypeScript project `app/` of this workspace.

- Its `src/main.ts` exports `app`, a function that returns the application.
- The books live in PostgreSQL, in a `books` table of the application's `default` datasource, the one `database('default')` resolves. A migration creates the table, and the application applies its migrations when it starts.
- The `/books` page, under `src/app/books/`, is rendered on the server: its loader reads the books from the database, and the page shows a `Reading list` heading and the title and the author of every book, oldest first.
- A form on the page posts a book's `title` and `author` to the page's action. A missing or blank title or author, or a title longer than 200 characters, gets status 400 and stores nothing. Otherwise the action stores the book and answers.
- The project's own tests, under `test/`, cover the page and its action against a real PostgreSQL database, which the test run provisions for the database the project declares.
- The project's tests and its production build pass.
