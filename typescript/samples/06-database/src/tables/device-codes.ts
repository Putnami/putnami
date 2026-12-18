import { Column, Key, Optional, Table } from '@putnami/database';

// A once-only device code: redeemable exactly once via Repository.consumeOnce.
// The `consumed` flag is the still-unclaimed guard the claim transitions.
// `consumed_by` is NULL until the code is claimed: its property is string | null.
export const DeviceCodes = Table('device_codes', {
  code: Key(String),
  consumed: Column(Boolean, { default: 'false' }),
  consumedBy: Column(Optional(String), { columnName: 'consumed_by' }),
});
