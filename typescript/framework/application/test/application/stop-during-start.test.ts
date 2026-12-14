import { afterEach, beforeEach, describe, expect, it, mock } from 'bun:test';
import { currentLogLevel, resetConfigLoader, resetLoggerConfig } from '@putnami/runtime';
import { specTest } from '@putnami/runtime/spectest';
import { type Application, application, type Plugin } from '../../src/application';

const SHUTDOWN = { feature: 'typescript/application-lifecycle', requirement: 'shutdown-order' } as const;

const ORIGINAL_CONFIG_DATA = process.env['CONFIG_DATA'];

/** A promise that resolves when `release` runs. */
function gate(): { promise: Promise<void>; release: () => void } {
  let release = (): void => {};
  const promise = new Promise<void>((resolve) => {
    release = resolve;
  });
  return { promise, release };
}

/** Lets every pending timer, I/O callback and microtask run once. */
const nextTurn = (): Promise<void> => new Promise((resolve) => setImmediate(resolve));

describe('stop() during start()', () => {
  let app: Application | undefined;

  beforeEach(() => {
    resetConfigLoader();
    resetLoggerConfig();
  });

  afterEach(async () => {
    await app?.stop();
    app = undefined;
    if (ORIGINAL_CONFIG_DATA === undefined) delete process.env['CONFIG_DATA'];
    else process.env['CONFIG_DATA'] = ORIGINAL_CONFIG_DATA;
    resetConfigLoader();
    resetLoggerConfig();
  });

  specTest(
    'a stop during start stops the application once it started, its logger.level watcher with it',
    { ...SHUTDOWN, check: 'a-stop-during-start-stops-the-started-application' },
    async () => {
      process.env['CONFIG_DATA'] = 'logger:\n  level: warn\n  refreshSeconds: 0.01\n';
      const pending = gate();
      const stopped = mock(() => Promise.resolve());
      app = application().use({ start: () => pending.promise, stop: stopped } satisfies Plugin);

      const starting = app.start();
      let stopResolved = false;
      const stopping = app.stop().then(() => {
        stopResolved = true;
      });
      try {
        await nextTurn();
        // The startup has not settled: the stop waits for it.
        expect(stopResolved).toBe(false);
      } finally {
        pending.release();
      }
      await starting;
      await stopping;
      expect(app.isRunning()).toBe(false);
      expect(stopped).toHaveBeenCalledTimes(1);

      // No watcher outlives the stop: a later logger.level change is not applied.
      process.env['CONFIG_DATA'] = 'logger:\n  level: error\n  refreshSeconds: 0.01\n';
      await Bun.sleep(60);
      expect(currentLogLevel()).toBe('warn');
    },
  );

  specTest(
    'concurrent stops run one shutdown',
    { ...SHUTDOWN, check: 'concurrent-stops-run-one-shutdown' },
    async () => {
      const hook = mock(() => Promise.resolve());
      const stopped = mock(() => Promise.resolve());
      app = application().use({ stop: stopped } satisfies Plugin);
      app.onStop(hook);
      await app.start();

      await Promise.all([app.stop(), app.stop(), app.stop()]);
      expect(stopped).toHaveBeenCalledTimes(1);
      expect(hook).toHaveBeenCalledTimes(1);
      expect(app.isRunning()).toBe(false);
    },
  );

  it('a stop requested during startup stops the application without running the runner', async () => {
    const pending = gate();
    const runner = mock(() => Promise.resolve());
    const hook = mock(() => Promise.resolve());
    const stopped = mock(() => Promise.resolve());
    app = application()
      .use({ start: () => pending.promise, stop: stopped } satisfies Plugin)
      .run(runner);
    app.onStop(hook);

    const starting = app.start();
    const stopping = app.stop();
    pending.release();
    await starting;
    await stopping;
    expect(runner).not.toHaveBeenCalled();
    expect(stopped).toHaveBeenCalledTimes(1);
    expect(hook).toHaveBeenCalledTimes(1);
    expect(app.isRunning()).toBe(false);
  });

  it('a stop while the runner runs does not wait for the runner', async () => {
    const started = gate();
    const runnerEnded = gate();
    // The runner ends only once a plugin is stopped: a stop that waited for it would never end.
    app = application()
      .use({
        startupCompleted: () => started.release(),
        stop: async () => runnerEnded.release(),
      } satisfies Plugin)
      .run(() => runnerEnded.promise);

    const starting = app.start();
    // start() runs on synchronously from startupCompleted() into the runner.
    await started.promise;
    expect(app.isRunning()).toBe(true);
    await app.stop();
    await starting;
    expect(app.isRunning()).toBe(false);
  });

  it('a runner that fails while the application runs is undone through one stop', async () => {
    const failure = new Error('runner failed');
    const hook = mock(() => Promise.resolve());
    const stopped = mock(() => Promise.resolve());
    app = application()
      .use({ start: async () => {}, stop: stopped } satisfies Plugin)
      .run(async () => {
        throw failure;
      });
    app.onStop(hook);

    await expect(app.start()).rejects.toBe(failure);
    expect(stopped).toHaveBeenCalledTimes(1);
    expect(hook).toHaveBeenCalledTimes(1);
    expect(app.isRunning()).toBe(false);
  });

  it('a runner that fails during its own shutdown shares that shutdown', async () => {
    const started = gate();
    const runnerGoesOn = gate();
    const failure = new Error('runner failed');
    const hook = mock(() => Promise.resolve());
    // Stopping the plugin ends the runner, inside the shutdown.
    const stopped = mock(async () => runnerGoesOn.release());
    app = application()
      .use({ start: async () => {}, startupCompleted: () => started.release(), stop: stopped } satisfies Plugin)
      .run(async () => {
        await runnerGoesOn.promise;
        throw failure;
      });
    app.onStop(hook);

    const starting = app.start();
    starting.catch(() => {});
    await started.promise;
    await app.stop();
    await expect(starting).rejects.toBe(failure);
    expect(stopped).toHaveBeenCalledTimes(1);
    expect(hook).toHaveBeenCalledTimes(1);
    expect(app.isRunning()).toBe(false);
  });

  it('a runner that fails after a stop does not undo the application a second time', async () => {
    const started = gate();
    const runnerGoesOn = gate();
    const failure = new Error('runner failed');
    const hook = mock(() => Promise.resolve());
    const stopped = mock(() => Promise.resolve());
    app = application()
      // A plugin that starts: a second unwind would stop it again.
      .use({ start: async () => {}, startupCompleted: () => started.release(), stop: stopped } satisfies Plugin)
      .run(async () => {
        await runnerGoesOn.promise;
        throw failure;
      });
    app.onStop(hook);

    const starting = app.start();
    starting.catch(() => {});
    await started.promise;
    await app.stop();
    runnerGoesOn.release();
    await expect(starting).rejects.toBe(failure);
    expect(stopped).toHaveBeenCalledTimes(1);
    expect(hook).toHaveBeenCalledTimes(1);
    expect(app.isRunning()).toBe(false);
  });

  it('a runner that fails after its run stopped leaves a later run of the same application alone', async () => {
    const firstStarted = gate();
    const firstRunnerFails = gate();
    const secondStartup = gate();
    const failure = new Error('first runner failed');
    let starts = 0;
    let runs = 0;
    const stopped = mock(() => Promise.resolve());
    app = application()
      .use({
        start: () => (++starts === 1 ? Promise.resolve() : secondStartup.promise),
        startupCompleted: () => firstStarted.release(),
        stop: stopped,
      } satisfies Plugin)
      .run(async () => {
        runs += 1;
        if (runs === 1) {
          await firstRunnerFails.promise;
          throw failure;
        }
      });

    const first = app.start();
    first.catch(() => {});
    await firstStarted.promise;
    await app.stop();

    const second = app.start();
    firstRunnerFails.release();
    secondStartup.release();
    await expect(first).rejects.toBe(failure);
    await second;
    expect(runs).toBe(2);
    expect(stopped).toHaveBeenCalledTimes(1);
    expect(app.isRunning()).toBe(true);
  });

  it('a stop during a start that fails resolves once the failed start is undone', async () => {
    const pending = gate();
    const failure = new Error('plugin start failed');
    app = application().use({
      start: async () => {
        await pending.promise;
        throw failure;
      },
    } satisfies Plugin);

    const starting = app.start();
    starting.catch(() => {});
    const stopping = app.stop();
    pending.release();
    await expect(starting).rejects.toBe(failure);
    await stopping;
    expect(app.isRunning()).toBe(false);
  });
});
