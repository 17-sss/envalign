#!/usr/bin/env node

import {spawn} from 'node:child_process';
import {readFileSync} from 'node:fs';
import {constants as osConstants} from 'node:os';
import {basename, dirname, join} from 'node:path';
import {fileURLToPath} from 'node:url';
import {ensureBinary} from '../scripts/npm-runtime.mjs';

function resolveInvokedName(argv1) {
  const base = basename(argv1 || '').toLowerCase().replace(/\.(cmd|ps1|exe)$/u, '');
  return base === 'envalign' ? 'envalign' : 'envalign-cli';
}

const invokedAs = resolveInvokedName(process.argv[1]);
const pkgRoot = dirname(dirname(fileURLToPath(import.meta.url)));
const pkg = JSON.parse(readFileSync(join(pkgRoot, 'package.json'), 'utf8'));

let binaryPath;
try {
  binaryPath = await ensureBinary({
    version: pkg.version,
    pkgRoot,
    preferVendor: false,
  });
} catch (error) {
  console.error(`${invokedAs}: ${error.message}`);
  process.exit(2);
}

const child = spawn(binaryPath, process.argv.slice(2), {
  stdio: 'inherit',
  env: {
    ...process.env,
    ENVALIGN_INVOKED_AS: invokedAs,
  },
});

const forwardSignal = (signal) => {
  if (!child.killed) {
    child.kill(signal);
  }
};

process.on('SIGINT', () => forwardSignal('SIGINT'));
process.on('SIGTERM', () => forwardSignal('SIGTERM'));

child.on('error', (error) => {
  console.error(`${invokedAs}: failed to launch ${binaryPath}: ${error.message}`);
  process.exit(2);
});

child.on('exit', (code, signal) => {
  if (signal) {
    const signalNumber = osConstants.signals[signal] ?? 1;
    process.exit(128 + signalNumber);
  }
  process.exit(code ?? 1);
});
