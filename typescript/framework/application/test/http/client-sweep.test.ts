import { describe, expect, it, jest } from 'bun:test';
import {
  CLIENT_FOLLOW,
  CLIENT_GONE,
  CLIENT_LEFT,
  CLIENT_SWEEP_INTERVAL_MS,
  ClientSweep,
  SWEEP_NEXT,
  SWEEP_PREV,
  isSwept,
  NOT_SWEPT,
  SWEEP_TICK,
  type SweptClient,
} from '../../src/http/client-sweep';

const sleep = (ms: number) => new Promise((resolve) => setTimeout(resolve, ms));

/**
 * Runs `body` on fake timers: `advance(ms)` runs every sweep tick due within
 * `ms`, at once, so no assertion depends on how late the host wakes a timer.
 */
function withClock(body: (advance: (ms: number) => void) => void): void {
  jest.useFakeTimers();
  try {
    body((ms) => jest.advanceTimersByTime(ms));
  } finally {
    jest.useRealTimers();
  }
}

/** A request as the sweep sees it: whether its client left, and what the sweep did with it. */
class Entry implements SweptClient {
  [SWEEP_PREV]: SweptClient | undefined = undefined;
  [SWEEP_NEXT]: SweptClient | undefined = undefined;
  [SWEEP_TICK] = NOT_SWEPT;
  left = false;
  aborted = 0;
  followed = 0;
  onLeft: () => void = () => {};

  [CLIENT_LEFT](): boolean {
    return this.left;
  }

  [CLIENT_GONE](): void {
    this.aborted++;
    this.onLeft();
  }

  [CLIENT_FOLLOW](): void {
    this.followed++;
  }
}

describe('ClientSweep', () => {
  it('sweeps every 2 to 5 ms by default', () => {
    expect(CLIENT_SWEEP_INTERVAL_MS).toBeGreaterThanOrEqual(2);
    expect(CLIENT_SWEEP_INTERVAL_MS).toBeLessThanOrEqual(5);
  });

  it('aborts an entry whose client left within its first interval, without following it', () => {
    withClock((advance) => {
      const sweep = new ClientSweep(20);
      const entry = new Entry();
      sweep.add(entry);
      entry.left = true;
      advance(19);
      expect(entry.aborted).toBe(0);
      advance(1);
      expect(entry.aborted).toBe(1);
      expect(entry.followed).toBe(0);
      expect(sweep.size).toBe(0);
      expect(isSwept(entry)).toBe(false);
    });
  });

  it('follows an entry still held after a whole interval, once, and sweeps it no more', () => {
    withClock((advance) => {
      const sweep = new ClientSweep(20);
      const entry = new Entry();
      sweep.add(entry);
      // The first tick only reads it; the second, a whole interval later, follows it.
      advance(20);
      expect(entry.followed).toBe(0);
      expect(sweep.size).toBe(1);
      advance(19);
      expect(entry.followed).toBe(0);
      advance(1);
      expect(entry.followed).toBe(1);
      expect(sweep.size).toBe(0);
      expect(sweep.armed).toBe(false);
      entry.left = true;
      advance(60);
      expect(entry.aborted).toBe(0);
      expect(entry.followed).toBe(1);
    });
  });

  it('never touches an entry removed before its first tick', () => {
    withClock((advance) => {
      const sweep = new ClientSweep(10);
      const entry = new Entry();
      sweep.add(entry);
      sweep.remove(entry);
      sweep.remove(entry);
      entry.left = true;
      advance(40);
      expect(entry.aborted).toBe(0);
      expect(entry.followed).toBe(0);
    });
  });

  it('arms its timer only while it holds an entry', () => {
    withClock((advance) => {
      const sweep = new ClientSweep(5);
      expect(sweep.armed).toBe(false);
      const a = new Entry();
      const b = new Entry();
      sweep.add(a);
      sweep.add(b);
      sweep.add(a);
      expect(sweep.size).toBe(2);
      expect(sweep.armed).toBe(true);
      sweep.remove(a);
      sweep.remove(b);
      // A tick that finds nothing does not arm again.
      advance(5);
      expect(sweep.armed).toBe(false);
      // The timer arms again for a later entry, which holds it until it goes.
      const c = new Entry();
      sweep.add(c);
      expect(sweep.armed).toBe(true);
      advance(5);
      expect(sweep.armed).toBe(true);
      advance(5);
      expect(c.followed).toBe(1);
      expect(sweep.armed).toBe(false);
    });
  });

  it('keeps no entry once each one is removed, followed or aborted, from the head, the middle or the tail', () => {
    withClock((advance) => {
      const sweep = new ClientSweep(10);
      const entries = Array.from({ length: 6 }, () => new Entry());
      for (const entry of entries) sweep.add(entry);
      sweep.remove(entries[0]);
      sweep.remove(entries[3]);
      sweep.remove(entries[5]);
      expect(sweep.size).toBe(3);
      entries[1].left = true;
      advance(20);
      expect(entries.map((entry) => [entry.aborted, entry.followed])).toEqual([
        [0, 0],
        [1, 0],
        [0, 1],
        [0, 0],
        [0, 1],
        [0, 0],
      ]);
      expect(sweep.size).toBe(0);
      expect(
        entries.every((entry) => !isSwept(entry) && entry[SWEEP_PREV] === undefined && entry[SWEEP_NEXT] === undefined),
      ).toBe(true);
    });
  });

  it('leaves an entry added while it sweeps for its next tick', () => {
    withClock((advance) => {
      const sweep = new ClientSweep(10);
      const late = new Entry();
      const first = new Entry();
      first.left = true;
      first.onLeft = () => {
        late.left = true;
        sweep.add(late);
      };
      sweep.add(first);
      advance(10);
      expect(first.aborted).toBe(1);
      expect(late.aborted).toBe(0);
      advance(10);
      expect(late.aborted).toBe(1);
    });
  });

  it('sweeps every entry due on a tick when a listener of that tick removes or adds another entry', () => {
    for (const change of ['remove', 'remove and add again'] as const) {
      withClock((advance) => {
        const sweep = new ClientSweep(10);
        const a = new Entry();
        const b = new Entry();
        const c = new Entry();
        a.left = true;
        c.left = true;
        a.onLeft = () => {
          sweep.remove(b);
          if (change === 'remove and add again') sweep.add(b);
        };
        sweep.add(a);
        sweep.add(b);
        sweep.add(c);
        // One tick runs whole within one advance: what it left is read once it returns.
        advance(10);
        expect(a.aborted).toBe(1);
        // c was swept on a's tick; b, added again, is a new entry of that tick and waits for the next one.
        expect({ c: c.aborted, b: [b.aborted, b.followed], size: sweep.size }).toEqual({
          c: 1,
          b: [0, 0],
          size: change === 'remove' ? 0 : 1,
        });
        sweep.remove(b);
      });
    }
  });

  it('keeps one timer when a listener of a tick adds an entry', () => {
    withClock((advance) => {
      const sweep = new ClientSweep(40);
      const late = new Entry();
      const first = new Entry();
      first.left = true;
      first.onLeft = () => sweep.add(late);
      sweep.add(first);
      advance(40);
      expect(first.aborted).toBe(1);
      // A second timer would tick again with the first one and follow late one interval after it came.
      advance(79);
      expect(late.followed).toBe(0);
      advance(1);
      expect(late.followed).toBe(1);
      expect(sweep.armed).toBe(false);
    });
  });

  it('keeps its timer when the log of a failed entry throws, and sweeps the next entries at the next tick', async () => {
    const runtime = Bun.resolveSync('@putnami/runtime', import.meta.dir);
    const sweepPath = new URL('../../src/http/client-sweep.ts', import.meta.url).pathname;
    const script = `
      import { Logger, setRootLogger } from ${JSON.stringify(runtime)};
      import { ClientSweep, CLIENT_LEFT, CLIENT_GONE, CLIENT_FOLLOW, SWEEP_PREV, SWEEP_NEXT, SWEEP_TICK, NOT_SWEPT } from ${JSON.stringify(sweepPath)};
      let thrown = 0;
      process.on('uncaughtException', () => { thrown++; });
      setRootLogger(new Logger([{ write() { throw new Error('sink failed'); } }]));
      const entry = (clientLeft) => ({ [SWEEP_PREV]: undefined, [SWEEP_NEXT]: undefined, [SWEEP_TICK]: NOT_SWEPT,
        aborted: 0, [CLIENT_LEFT]: clientLeft, [CLIENT_GONE]() { this.aborted++; }, [CLIENT_FOLLOW]() {} });
      const sweep = new ClientSweep(5);
      const thrower = entry(() => { throw new Error('signal failed'); });
      const after = entry(() => true);
      sweep.add(thrower);
      sweep.add(after);
      for (let turn = 0; turn < 200 && after.aborted === 0; turn++) await Bun.sleep(5);
      console.log(JSON.stringify({ thrown, aborted: after.aborted, size: sweep.size, armed: sweep.armed }));
    `;
    const child = Bun.spawn([process.execPath, '-e', script], { stdout: 'pipe', stderr: 'pipe' });
    const exited = await Promise.race([child.exited, sleep(5000).then(() => 'timeout' as const)]);
    if (exited === 'timeout') child.kill();
    expect(exited).toBe(0);
    expect(JSON.parse(await new Response(child.stdout).text())).toEqual({
      thrown: 1,
      aborted: 1,
      size: 0,
      armed: false,
    });
  });

  it('sweeps the next entries when one of them throws, and drops the one that threw', () => {
    withClock((advance) => {
      const sweep = new ClientSweep(10);
      const thrower = new Entry();
      thrower[CLIENT_LEFT] = () => {
        throw new Error('signal failed');
      };
      const after = new Entry();
      after.left = true;
      sweep.add(thrower);
      sweep.add(after);
      advance(10);
      expect(after.aborted).toBe(1);
      expect(sweep.size).toBe(0);
    });
  });

  it('does not keep the process alive', async () => {
    const script = `
      import { ClientSweep, CLIENT_LEFT, CLIENT_GONE, CLIENT_FOLLOW, SWEEP_PREV, SWEEP_NEXT, SWEEP_TICK, NOT_SWEPT } from ${JSON.stringify(new URL('../../src/http/client-sweep.ts', import.meta.url).pathname)};
      const sweep = new ClientSweep(5);
      sweep.add({ [SWEEP_PREV]: undefined, [SWEEP_NEXT]: undefined, [SWEEP_TICK]: NOT_SWEPT,
        [CLIENT_LEFT]: () => false, [CLIENT_GONE]() {}, [CLIENT_FOLLOW]() { sweep.add(this); } });
    `;
    const child = Bun.spawn([process.execPath, '-e', script], { stdout: 'ignore', stderr: 'pipe' });
    const exited = await Promise.race([child.exited, sleep(5000).then(() => 'timeout' as const)]);
    if (exited === 'timeout') child.kill();
    expect(exited).toBe(0);
  });
});
