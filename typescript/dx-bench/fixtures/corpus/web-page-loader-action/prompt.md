Add a `/todos` page to the web project in `app/`, under `src/app/todos/`.

- The page's loader returns the todos; the page renders a `Todos` heading and the title of every todo.
- A form on the page posts a todo's `title` to the page's action. The action stores the todo in memory and answers with it; a missing, empty or blank title gets status 400 and stores nothing.
- The application starts with no todos.

Keep the existing pages and tests working, and add tests for the new page.
