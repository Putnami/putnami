import { loader } from '@putnami/web';

export default loader(() => {
  throw new Response('No such book', { status: 404 });
});
