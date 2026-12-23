import { loader } from '@putnami/web';
import { TagService } from '../../tags';

export default loader()
  .inject({ tags: TagService })
  .handle(async ({ tags }) => ({ tags: await tags.list() }));
