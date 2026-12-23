// The reporter test --e2e adds beside the ones the project's config names. It
// writes the counts of the run, as JSON, to the file PUTNAMI_E2E_COUNTS names.
const { writeFileSync } = require('node:fs');

module.exports = class CountsReporter {
  onBegin(_config, suite) {
    this.suite = suite;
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
    writeFileSync(process.env.PUTNAMI_E2E_COUNTS, JSON.stringify(counts));
  }

  printsToStdio() {
    return false;
  }
};
