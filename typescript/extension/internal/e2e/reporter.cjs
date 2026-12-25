// The reporter test --e2e adds beside the ones the project's config names. It
// appends one JSON line per event to the file PUTNAMI_E2E_EVENTS names, as the
// suite runs: each test attempt that ended, then the counts of the run.
const { appendFileSync } = require('node:fs');
const { relative } = require('node:path');

const write = (event) => appendFileSync(process.env.PUTNAMI_E2E_EVENTS, `${JSON.stringify(event)}\n`);

/** The first line of a failure's message, without its colors, cut at 300 characters. */
function firstLine(error) {
  const text = error?.message ?? error?.value ?? '';
  // biome-ignore lint/suspicious/noControlCharactersInRegex: an ANSI color starts with the escape character
  return text.replace(/\u001b\[[0-9;]*m/g, '').split('\n')[0].slice(0, 300);
}

module.exports = class ProgressReporter {
  onBegin(_config, suite) {
    this.suite = suite;
    this.total = suite.allTests().length;
    // The tests whose last attempt ended: a retried serial group runs again the ones that passed.
    this.done = new Set();
    this.failed = new Set();
  }

  onTestEnd(test, result) {
    const failure = result.status === 'interrupted' || result.status === 'skipped' ? false : !passed(test, result);
    if (!failure || result.retry >= test.retries) this.done.add(test);
    if (failure && result.retry >= test.retries) this.failed.add(test);
    const event = { done: this.done.size, total: this.total, failed: this.failed.size };
    if (failure) {
      event.failure = {
        // The entries: the empty root suite, the project, the file, which `file` names, then the titles.
        title: test
          .titlePath()
          .filter((entry, i) => entry && i !== 2)
          .join(' › '),
        file: `${relative(process.cwd(), test.location.file).replaceAll('\\', '/')}:${test.location.line}`,
        attempt: result.retry + 1,
        attempts: test.retries + 1,
        error: firstLine(result.error),
      };
    }
    write(event);
  }

  onEnd() {
    const counts = { passed: 0, failed: 0, skipped: 0, flaky: 0 };
    for (const test of this.suite?.allTests() ?? []) {
      switch (test.outcome()) {
        case 'expected':
          counts.passed++;
          break;
        case 'flaky':
          // It failed, then passed on a retry: Playwright passes the run.
          counts.passed++;
          counts.flaky++;
          break;
        case 'unexpected':
          counts.failed++;
          break;
        default:
          counts.skipped++;
      }
    }
    write({ counts });
  }

  printsToStdio() {
    return false;
  }
};

/** Whether the attempt ended as the test expects: `test.fail()` expects a failure. */
function passed(test, result) {
  return result.status === test.expectedStatus;
}
