import { describe, expect, it } from 'bun:test';
import { runInContext, tryContext, useContext } from '../../src/context';

describe('context.utils', () => {
  describe('useContext', () => {
    it('should throw when called outside runInContext', () => {
      expect(() => useContext()).toThrow('useContext() called outside of runInContext()');
    });

    it('should return the context inside runInContext', async () => {
      const ctx = { traceId: 'test-123' };
      await runInContext(ctx, () => {
        const result = useContext<typeof ctx>();
        expect(result.traceId).toBe('test-123');
      });
    });
  });

  describe('tryContext', () => {
    it('should return undefined outside runInContext', () => {
      expect(tryContext()).toBeUndefined();
    });

    it('should return the context inside runInContext', async () => {
      const ctx = { traceId: 'try-456' };
      await runInContext(ctx, () => {
        const result = tryContext<typeof ctx>();
        expect(result?.traceId).toBe('try-456');
      });
    });
  });

  describe('runInContext', () => {
    it('should support async actions', async () => {
      const result = await runInContext({ traceId: 'async-1' }, async () => useContext<{ traceId: string }>().traceId);
      expect(result).toBe('async-1');
    });

    it('runs an action with the arguments passed after it, in the context', () => {
      const ctx = { traceId: 'args-1' };
      const action = (prefix: string, count: number) => `${prefix}:${useContext<typeof ctx>().traceId}:${count}`;
      const result: string | Promise<string> = runInContext(ctx, action, 'p', 2);
      expect(result).toBe('p:args-1:2');
      expect(tryContext()).toBeUndefined();
    });

    it('passes every argument as given, undefined ones too, and calls the action without a receiver', () => {
      let seen: unknown[] = [];
      let receiver: unknown = 'unset';
      function action(this: unknown, ...args: unknown[]): number {
        receiver = this;
        seen = args;
        return args.length;
      }
      expect(runInContext({}, action, undefined, 'b', undefined)).toBe(3);
      expect(seen).toEqual([undefined, 'b', undefined]);
      expect(receiver).toBeUndefined();
    });

    it('settles an async action run with arguments in the context, nested contexts too', async () => {
      const outer = { traceId: 'outer' };
      const inner = { traceId: 'inner' };
      const read = async (label: string) => {
        await Promise.resolve();
        return `${label}:${useContext<typeof outer>().traceId}`;
      };
      const result = await runInContext(
        outer,
        async (label: string) => {
          const nested = await runInContext(inner, read, `${label}-nested`);
          return [nested, await read(label)];
        },
        'run',
      );
      expect(result).toEqual(['run-nested:inner', 'run:outer']);
    });

    it('throws what an action run with arguments throws, and leaves the context', () => {
      const failing = (message: string): never => {
        throw new Error(message);
      };
      expect(() => runInContext({ traceId: 'x' }, failing, 'boom')).toThrow('boom');
      expect(tryContext()).toBeUndefined();
    });

    it('type-checks the arguments against the action', () => {
      const action = (name: string, count: number) => `${name}${count}`;
      // @ts-expect-error the second argument must be a number
      expect(() => runInContext({}, action, 'a', 'b')).not.toThrow();
      // @ts-expect-error an argument is missing
      expect(() => runInContext({}, action, 'a')).not.toThrow();
    });
  });
});
