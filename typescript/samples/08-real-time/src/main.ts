import { api, application, http } from '@putnami/application';
import { staticFiles } from '@putnami/application/static';

export const app = () => application().use(http()).use(api()).use(staticFiles());
