import { describe, expect, it } from 'bun:test';
import { type CompiledAnswer, CompiledRequest } from '../../src/http/compiled-route';
import type { HttpRequestContextInternal } from '../../src/http/http-context.type';
import { HttpResponse } from '../../src/http/http-response';
import type { MiddlewareForm } from '../../src/http/middleware-form';

/**
 * A request keeps the PASSED of its first forms in a bit set and the PASSED of
 * a later one, like every other state, in a list built on first use. A route
 * with more forms than the bit set holds must run the same hooks for the same
 * forms as one with a few.
 */
const FORMS = 33;
const ctx = {} as HttpRequestContextInternal;

type Trace = string[];

/**
 * Form `i` passes when `passing` holds it. Another enters with the state
 * `state i` when `i` is even and with none when it is odd, and leaves and
 * fails with a line of the state it was given.
 */
function forms(trace: Trace, passing: ReadonlySet<number>): MiddlewareForm<unknown>[] {
  return Array.from({ length: FORMS }, (_, i): MiddlewareForm<unknown> => {
    const state = i % 2 === 0 ? `state ${i}` : undefined;
    return {
      passes: () => passing.has(i),
      enter: () => {
        trace.push(`enter ${i}`);
        return state;
      },
      leave: (_c, response, given) => {
        trace.push(`leave ${i} ${String(given)}`);
        return response;
      },
      fail: (_c, _error, given) => {
        trace.push(`fail ${i} ${String(given)}`);
      },
    };
  });
}

const answerError = (_ctx: unknown, _served: unknown, error: unknown) =>
  new HttpResponse((error as Error).message, { status: 599 });

function run(list: MiddlewareForm<unknown>[], inner: () => HttpResponse): CompiledAnswer {
  return new CompiledRequest(ctx, list, undefined, answerError).run(
    {
      runRoute: (_ctx, _handler, continuation) => {
        try {
          return continuation.answered(_ctx, inner());
        } catch (error) {
          return continuation.failed(_ctx, error);
        }
      },
    },
    () => undefined,
  );
}

/** The lines `enter` and `leave` write for the forms `kept` holds, in the order a request runs them. */
function expectedRun(kept: (i: number) => boolean): Trace {
  const indexes = Array.from({ length: FORMS }, (_, i) => i).filter(kept);
  return [
    ...indexes.map((i) => `enter ${i}`),
    ...indexes.reverse().map((i) => `leave ${i} ${i % 2 === 0 ? `state ${i}` : 'undefined'}`),
  ];
}

describe('CompiledRequest with more forms than it keeps PASSED bits for', () => {
  it('runs no hook of a form that passes, whatever its index, and every hook of the others', () => {
    // 5 is in the bit set, 30 and 32 are not; 32 must not pass form 0 with it.
    const passing = new Set([5, 30, 32]);
    const trace: Trace = [];
    const ok = new HttpResponse('ok');
    expect(run(forms(trace, passing), () => ok)).toBe(ok);
    expect(trace).toEqual(expectedRun((i) => !passing.has(i)));
  });

  it('builds its states after earlier forms passed, for a form past the bit set too', () => {
    // The first thirty forms pass, then forms enter with a state, with none, and pass.
    const passing = new Set([...Array.from({ length: 30 }, (_, i) => i), 31]);
    const trace: Trace = [];
    const ok = new HttpResponse('ok');
    expect(run(forms(trace, passing), () => ok)).toBe(ok);
    expect(trace).toEqual(['enter 30', 'enter 32', 'leave 32 state 32', 'leave 30 state 30']);
  });

  it('runs no hook at all when every form passes', () => {
    const trace: Trace = [];
    const ok = new HttpResponse('ok');
    const all = new Set(Array.from({ length: FORMS }, (_, i) => i));
    expect(run(forms(trace, all), () => ok)).toBe(ok);
    expect(trace).toEqual([]);
  });

  it('hands an error to the fail of each form that did not pass, innermost first, with its state', () => {
    const passing = new Set([5, 30, 32]);
    const trace: Trace = [];
    const answer = run(forms(trace, passing), () => {
      throw new Error('handler failed');
    }) as HttpResponse;
    expect(answer.status).toBe(599);
    const entered = Array.from({ length: FORMS }, (_, i) => i).filter((i) => !passing.has(i));
    expect(trace.slice(entered.length)).toEqual(
      entered.reverse().map((i) => `fail ${i} ${i % 2 === 0 ? `state ${i}` : 'undefined'}`),
    );
  });
});
