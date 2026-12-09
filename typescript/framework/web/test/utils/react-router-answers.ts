import { expect } from 'bun:test';
import { existsSync, readFileSync, writeFileSync } from 'node:fs';
import { resolve } from 'node:path';

/**
 * React Router 7.18.1's answers, recorded for the router's parity suites.
 *
 * Until `@putnami/web` dropped React Router, each parity suite ran React Router
 * beside the Putnami router on the same input and asserted the same answer.
 * The answers those suites asserted are kept in
 * `test/fixtures/react-router-answers/<suite>.json`, one per key, and the
 * suites now compare the router to them. With `PUTNAMI_RECORD_ROUTER_ANSWERS=1`
 * a suite writes the router's answer in place of comparing it: only re-record
 * once a parity difference is understood, and say so in the change.
 */
export function reactRouterAnswers(suite: string): (key: string, value: unknown) => void {
  const file = resolve(import.meta.dir, '..', 'fixtures', 'react-router-answers', `${suite}.json`);
  const recording = process.env['PUTNAMI_RECORD_ROUTER_ANSWERS'] === '1';
  const answers: Record<string, unknown> = existsSync(file)
    ? (JSON.parse(readFileSync(file, 'utf8')) as Record<string, unknown>)
    : {};
  return (key, value) => {
    // Compared as JSON, as the answers are stored: an absent field and an undefined one agree.
    const plain = value === undefined ? null : JSON.parse(JSON.stringify(value));
    if (recording) {
      answers[key] = plain;
      writeFileSync(file, `${JSON.stringify(answers, null, 2)}\n`);
      return;
    }
    if (!(key in answers)) throw new Error(`No React Router answer recorded for "${key}" in ${suite}.json`);
    expect({ key, answer: plain }).toEqual({ key, answer: answers[key] });
  };
}
