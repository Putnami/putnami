export interface Todo {
  id: number;
  title: string;
}

const todos: Todo[] = [];
let nextId = 1;

export function addTodo(title: string): Todo {
  const todo = { id: nextId++, title };
  todos.push(todo);
  return todo;
}

export function listTodos(): Todo[] {
  return [...todos];
}
