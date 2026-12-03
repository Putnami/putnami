/**
 * Logs from the environment — the OTLP log sink `application()` routes the
 * root logger to when the environment names a collector (ADR 0007).
 */

import { type LogEntry, type Logger, type LogSink, useLogger } from '@putnami/runtime';
import { READY_LOG_KEY } from '@putnami/runtime/jobs';
import { OtlpLogSink } from './otlp-log.sink';
import { environmentEndpoint } from './telemetry.environment';

/** One application's hold on the log sink the environment attached. */
export interface LogSinkHold {
  /** Push the records the sink buffered. */
  flush(): Promise<void>;
  /**
   * Give the hold up. The last holder gives the logger its sinks back and
   * closes the sink, flushing its buffer; an earlier one flushes it.
   * Idempotent.
   */
  release(): Promise<void>;
}

interface Attachment {
  sink: OtlpLogSink;
  route: LogSink;
  holders: number;
  restore: () => void;
}

const attachments = new WeakMap<Logger, Attachment>();
const holds = new Set<LogSinkHold>();

/** Whether a record carries the readiness marker `putnami serve` reads on stdout. */
function carriesReadyMarker(entry: LogEntry): boolean {
  if (entry.context && READY_LOG_KEY in entry.context) return true;
  return (entry.data ?? []).some((item) => typeof item === 'object' && item !== null && READY_LOG_KEY in item);
}

/**
 * The sink the root logger writes to while the environment's log sink holds:
 * every record goes to the collector, and a readiness record also reaches the
 * stdout sinks it replaced.
 */
function exportRoute(sink: OtlpLogSink, stdout: readonly LogSink[]): LogSink {
  return {
    write(entry) {
      sink.write(entry);
      if (!carriesReadyMarker(entry)) return;
      for (const target of stdout) target.write(entry);
    },
    flush: () => sink.flush(),
  };
}

/**
 * Hold the OTLP log sink the environment routes `logger`, the root logger by
 * default, to: the first holder replaces the logger's stdout sinks (those whose
 * `writesTo` is `stdout`) by the sink for the collector
 * `OTEL_EXPORTER_OTLP_ENDPOINT` names, keeps every other sink, and every
 * application started in the same process shares it. A record that carries
 * the `putnami.ready` readiness marker also reaches the replaced sinks.
 * Answers `undefined`, routing nothing, when the environment names no
 * collector, turns telemetry off, or the logger holds an OTLP log sink the
 * application configured itself.
 */
export function attachLogSinkFromEnvironment(logger: Logger = useLogger()): LogSinkHold | undefined {
  const endpoint = environmentEndpoint();
  if (!endpoint) return undefined;

  let attachment = attachments.get(logger);
  if (!attachment || !logger.sinks.includes(attachment.route)) {
    if (logger.sinks.some((sink) => sink instanceof OtlpLogSink)) return undefined;
    const sink = new OtlpLogSink({ endpoint });
    const stdout = logger.sinks.filter((candidate) => candidate.writesTo === 'stdout');
    const route = exportRoute(sink, stdout);
    attachment = { sink, route, holders: 0, restore: logger.replaceSinks(stdout, [route]) };
    attachments.set(logger, attachment);
  }
  const held = attachment;
  held.holders += 1;

  let released = false;
  const hold: LogSinkHold = {
    flush: () => held.sink.flush(),
    async release() {
      if (released) return;
      released = true;
      holds.delete(hold);
      held.holders -= 1;
      if (held.holders > 0) {
        await held.sink.flush();
        return;
      }
      if (attachments.get(logger) === held) attachments.delete(logger);
      held.restore();
      await held.sink.close();
    },
  };
  holds.add(hold);
  return hold;
}

/** Whether any application holds a log sink the environment attached. */
export function logSinksHeld(): boolean {
  return holds.size > 0;
}

/** How long a fatal exit waits, by default, for the log sinks to push. */
export const LOG_SINK_EXIT_TIMEOUT_MS = 2000;

/**
 * Give up every hold on the environment's log sinks before the process exits
 * on a fatal path: the loggers get their stdout sinks back at once, so the
 * fatal error that follows reaches stdout, and each sink pushes what it
 * buffered, for at most `timeoutMs`. Never rejects.
 */
export async function releaseLogSinksForExit(timeoutMs = LOG_SINK_EXIT_TIMEOUT_MS): Promise<void> {
  let timer: ReturnType<typeof setTimeout> | undefined;
  const deadline = new Promise<void>((resolve) => {
    timer = setTimeout(resolve, timeoutMs);
  });
  await Promise.race([Promise.allSettled([...holds].map((hold) => hold.release())), deadline]);
  clearTimeout(timer);
}
