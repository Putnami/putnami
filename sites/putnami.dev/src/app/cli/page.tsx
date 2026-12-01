import { page, useLoaderData } from '@putnami/web';
import { CliView } from './cli-view';
import type { CliLoaderData } from './loader';

export default page()
  .static({ revalidate: { seconds: 3600, tags: ['docs'] } })
  .render(() => <CliView statuses={useLoaderData<CliLoaderData>().statuses} />);
