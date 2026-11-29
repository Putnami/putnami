import { loader } from '@putnami/web';
import { listTodos } from './store';

export default loader(() => ({ todos: listTodos() }));
