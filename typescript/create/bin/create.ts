#!/usr/bin/env bun
/**
 * The bin `bun create @putnami` runs: bun create <template> runs the package
 * create-<template>, and a scope alone names <scope>/create.
 */
import { run } from '../src/cli';

process.exitCode = run(process.argv.slice(2), {
  out: (line) => process.stdout.write(`${line}\n`),
  err: (line) => process.stderr.write(`${line}\n`),
  cwd: process.cwd(),
});
