import { application, http } from '@putnami/application';
import { react } from '@putnami/web';

export const app = () => application().use(http()).use(react());
