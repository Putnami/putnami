import { describe, expect, it } from 'bun:test';
import { getHttpStatusText } from '@putnami/runtime';
import { httpStatusText } from '../../src/client/form/status-text';

describe('the client status text table', () => {
  it('gives every status the text the runtime gives it, and names no other', () => {
    for (let status = 100; status < 600; status++) {
      expect({ status, text: httpStatusText(status) }).toEqual({ status, text: getHttpStatusText(status) });
    }
  });
});
