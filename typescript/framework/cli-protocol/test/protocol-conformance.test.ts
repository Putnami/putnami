import { describe, expect, it } from 'bun:test';
import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { specTest } from '@putnami/spectest';
import {
  isResultV1,
  isResultError,
  RESULT_ERROR_CODE,
  RESULT_V1_SCHEMA_ID,
  RESULT_STATUS_V1,
  type ResultV1,
  type ResultError,
} from '../src/index';

// The canonical contract is the JSON schema in protocols/cli, also implemented
// in Go (protocols/cli/result.go, guarded by drift_test.go). Loading it here and
// asserting the hand-authored TypeScript types against it keeps
// @putnami/cli-protocol from silently drifting away from the shared envelope.
const SCHEMA_PATH = join(__dirname, '../../../../protocols/cli/schemas/result.json');

interface JsonSchema {
  $id: string;
  required: string[];
  properties: Record<string, { enum?: string[] }>;
  $defs: {
    resultError: {
      required: string[];
      properties: Record<string, { enum?: string[] }>;
    };
  };
}

const schema = JSON.parse(readFileSync(SCHEMA_PATH, 'utf8')) as JsonSchema;

describe('CLI result-envelope protocol conformance', () => {
  it('agrees with the schema $id constant', () => {
    expect(schema.$id).toBe(RESULT_V1_SCHEMA_ID);
  });

  it('ResultV1 fields match the schema properties', () => {
    // Required<ResultV1> forces every field (including the optional data/error) to
    // be present, so adding a field to the interface fails to compile until it
    // is listed here and, in turn, added to the schema.
    const sample: Required<ResultV1> = {
      command: 'build',
      status: 'success',
      data: null,
      error: { code: 'failure', message: 'x' },
      exitCode: 0,
    };
    expect(Object.keys(sample).sort()).toEqual(Object.keys(schema.properties).sort());
  });

  it('ResultError fields match the schema $defs/resultError', () => {
    const sample: Required<ResultError> = { code: 'failure', message: 'boom', next: 'putnami build --help' };
    expect(Object.keys(sample).sort()).toEqual(Object.keys(schema.$defs.resultError.properties).sort());
  });

  it('status enum matches the schema', () => {
    expect<unknown>(Object.values(RESULT_STATUS_V1).sort()).toEqual(
      [...(schema.properties['status'].enum ?? [])].sort(),
    );
  });

  it('error code enum matches the schema', () => {
    expect<unknown>(Object.values(RESULT_ERROR_CODE).sort()).toEqual(
      [...(schema.$defs.resultError.properties['code'].enum ?? [])].sort(),
    );
  });

  it('required fields cover the taxonomy minimum', () => {
    expect(schema.required.sort()).toEqual(['command', 'exitCode', 'status']);
    expect(schema.$defs.resultError.required.sort()).toEqual(['code', 'message']);
  });
});

describe('result guards', () => {
  specTest(
    'accepts a valid success result',
    {
      feature: 'typescript/cli-machine-output',
      requirement: 'recorded-output-stays-readable',
      check: 'the-version-1-envelope-stays-exported',
    },
    () => {
      // The version-1 envelope has no protocolVersion field at all: recorded
      // v1 output stays readable through the exported guard.
      expect(isResultV1({ command: 'build', status: 'success', data: { ok: true }, exitCode: 0 })).toBe(true);
    },
  );

  it('accepts a valid failure result with an error', () => {
    expect(
      isResultV1({
        command: 'cloud status',
        status: 'failure',
        error: { code: 'auth', message: 'expired' },
        exitCode: 3,
      }),
    ).toBe(true);
  });

  it('rejects malformed results', () => {
    expect(isResultV1(null)).toBe(false);
    expect(isResultV1({ status: 'success', exitCode: 0 })).toBe(false); // missing command
    expect(isResultV1({ command: 'x', status: 'done', exitCode: 0 })).toBe(false); // bad status
    expect(isResultV1({ command: 'x', status: 'success', exitCode: '0' })).toBe(false); // exitCode not a number
    expect(isResultV1({ command: 'x', status: 'failure', exitCode: 1, error: { code: 'nope', message: 'm' } })).toBe(
      false,
    ); // bad error code
  });

  it('rejects a document that carries protocolVersion', () => {
    const v1 = { command: 'build', status: 'success', exitCode: 0 };
    expect(isResultV1(v1)).toBe(true);
    expect(isResultV1({ ...v1, protocolVersion: 2 })).toBe(false);
    expect(isResultV1({ ...v1, protocolVersion: 1 })).toBe(false);
  });

  it('validates result errors', () => {
    expect(isResultError({ code: 'usage', message: 'bad flag' })).toBe(true);
    expect(isResultError({ code: 'usage', message: 'bad flag', next: 'putnami build --help' })).toBe(true);
    expect(isResultError({ code: 'nope', message: 'm' })).toBe(false);
    expect(isResultError({ code: 'api' })).toBe(false); // missing message
    expect(isResultError({ code: 'api', message: 'm', next: 42 })).toBe(false); // bad next
  });
});
