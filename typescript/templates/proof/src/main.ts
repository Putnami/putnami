/**
 * The database the rendered templates' tests run on. The build derives a
 * project's infra/requirements.json from the tables its application declares,
 * so this application declares one on the `default` datasource: `putnami test`
 * then provisions a PostgreSQL server and hands its binding to the rendered
 * projects. Nothing reads or writes the table.
 */
import { application } from '@putnami/application';
import { Key, provideRepository, sql, Table, Uuid } from '@putnami/database';

export const ProofTable = Table('template_proof', { id: Key(Uuid) });

export const app = () => application().use(sql()).register(provideRepository(ProofTable));
