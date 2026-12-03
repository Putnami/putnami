import { loader } from '@putnami/web';
import { listBooks } from './store';

export default loader(async () => ({ books: await listBooks() }));
