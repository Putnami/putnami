import { Form, page, useLoaderData } from '@putnami/web';
import type { Todo } from './store';

export default page().render(function TodosPage() {
  const { todos } = useLoaderData<{ todos: Todo[] }>();
  return (
    <main>
      <h1>Todos</h1>
      <Form method='post'>
        <input name='title' required />
        <button type='submit'>Add</button>
      </Form>
      <ul>
        {todos.map((todo) => (
          <li key={todo.id}>{todo.title}</li>
        ))}
      </ul>
    </main>
  );
});
