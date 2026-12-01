import { endpoint } from '@putnami/application';

function verify(token: string): Record<string, unknown> | undefined {
  const tokens = JSON.parse(process.env['API_TOKENS'] ?? '{}') as Record<string, Record<string, unknown>>;
  return tokens[token];
}

export default endpoint()
  .secure({ verify, roles: ['analyst'] })
  .handle((ctx) => ({ subject: String(ctx.user?.['sub'] ?? ''), reports: [] }));
