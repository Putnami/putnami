import { loader } from '@putnami/web';

export default loader().handle(async () => ({ posts: ['first', 'second'] }));
